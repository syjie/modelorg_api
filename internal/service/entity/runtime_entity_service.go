package entity

import (
	"encoding/json"
	"errors"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	rulepkg "modelorg-api/internal/rules"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

// GetRuntimeEntity 返回按当前账号字段策略裁剪后的实体、字段、关系和布局元数据。
func GetRuntimeEntity(
	db *gorm.DB,
	entityID, uid int64,
	isSuper bool,
) (*EntityDetail, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if err := CanAccessEntity(
		db, detail.Entity, uid, isSuper, "can_view",
	); err != nil {
		return nil, err
	}
	policy, err := LoadRuntimeFieldPolicy(db, detail.Entity, detail.Fields, uid, isSuper)
	if err != nil {
		return nil, err
	}
	visibility := NewFieldVisibility(policy, detail.Fields)
	filtered := *detail
	// 元数据可通过流程菜单访问，独立记录操作仍必须具有实体菜单和对应角色权限。
	filtered.RecordPermissions = map[string]bool{"can_view": false, "can_create": false, "can_edit": false, "can_delete": false}
	if err := system.CheckRuntimeEntityAccess(db, system.Actor{UID: uid, IsSuper: isSuper}, entityID); err == nil {
		filtered.RecordPermissions["can_view"] = true
		for _, operation := range []string{"can_create", "can_edit", "can_delete"} {
			err := CanAccessEntity(db, detail.Entity, uid, isSuper, operation)
			if err != nil && !errors.Is(err, ErrNoPermission) {
				return nil, err
			}
			filtered.RecordPermissions[operation] = err == nil
		}
	} else if !errors.Is(err, system.ErrRuntimeForbidden) {
		return nil, err
	}
	entityCopy := *detail.Entity
	if !EntityTitleReadable(policy, detail.Entity, detail.Fields) {
		entityCopy.TitleField = ""
	}
	entityCopy.AclUIDJSON = []int64{}
	filtered.Entity = &entityCopy
	filtered.Acls = []model.EntityAcl{}
	runtimeRules, err := loadEntityRules(db, entityID)
	if err != nil {
		return nil, err
	}
	filtered.Rules = runtimeRules
	if policy.Restricts {
		filtered.Rules = visibleRuntimeRules(runtimeRules, visibility)
	}
	visibleFields := visibility.ReadableFields(detail.Fields)
	for index := range visibleFields {
		config, ok, configErr := FieldFormula(visibleFields[index])
		if configErr != nil || !ok {
			continue
		}
		if !visibility.CanRead(visibleFields[index].Field) {
			visibleFields[index].FormulaJSON = map[string]any{
				"result_type":     config.ResultType,
				"formula_version": config.FormulaVersion,
				"redacted":        true,
			}
		}
	}
	visibleIDs := make(map[int64]struct{}, len(visibleFields))
	for _, field := range visibleFields {
		visibleIDs[field.ID] = struct{}{}
	}
	relations := make([]model.EntityRelation, 0, len(detail.Relations))
	for _, relation := range detail.Relations {
		if relation.FieldID > 0 {
			if _, visible := visibleIDs[relation.FieldID]; !visible {
				continue
			}
		}
		cleaned, keep, err := scrubRuntimeRelation(
			db, relation, visibility, uid, isSuper,
		)
		if err != nil {
			return nil, err
		}
		if keep {
			relations = append(relations, cleaned)
		}
	}
	layouts := make([]model.EntityLayout, 0, len(detail.Layouts))
	for _, layout := range detail.Layouts {
		if policy.Restricts {
			layout.SchemaJSON = scrubLayoutMetadata(layout.SchemaJSON, visibility)
		}
		layouts = append(layouts, layout)
	}
	filtered.Fields = visibleFields
	filtered.Relations = relations
	filtered.Layouts = layouts
	return &filtered, nil
}

func visibleRuntimeRules(
	ruleList []rulepkg.Rule,
	visibility FieldVisibility,
) []rulepkg.Rule {
	result := make([]rulepkg.Rule, 0, len(ruleList))
	for _, rule := range ruleList {
		if runtimeRuleVisible(rule, visibility) {
			result = append(result, rule)
		}
	}
	return result
}

func runtimeRuleVisible(rule rulepkg.Rule, visibility FieldVisibility) bool {
	if !runtimeConditionVisible(rule.When, visibility) {
		return false
	}
	for _, action := range append(append([]rulepkg.Action{}, rule.Then...), rule.Else...) {
		if action.Target != "" && !visibility.CanRead(action.Target) {
			return false
		}
		if action.Target != "" &&
			(action.Action == rulepkg.ActionSet || action.Action == rulepkg.ActionClear ||
				action.Action == rulepkg.ActionFillLookup) && !visibility.CanWrite(action.Target) {
			return false
		}
		if action.LookupField != "" && !visibility.CanRead(action.LookupField) {
			return false
		}
	}
	return true
}

func runtimeConditionVisible(condition rulepkg.Condition, visibility FieldVisibility) bool {
	for _, operand := range []*rulepkg.Operand{condition.Left, condition.Right} {
		if operand != nil && (operand.Kind == "" || operand.Kind == "field") &&
			operand.Field != "" && !visibility.CanRead(operand.Field) {
			return false
		}
	}
	if condition.Left == nil && condition.Field != "" && !visibility.CanRead(condition.Field) {
		return false
	}
	if condition.Right == nil && condition.RightField != "" && !visibility.CanRead(condition.RightField) {
		return false
	}
	for _, child := range append(append([]rulepkg.Condition{}, condition.All...), condition.Any...) {
		if !runtimeConditionVisible(child, visibility) {
			return false
		}
	}
	return true
}

func scrubRuntimeRelation(
	db *gorm.DB,
	relation model.EntityRelation,
	sourceVisibility FieldVisibility,
	uid int64,
	isSuper bool,
) (model.EntityRelation, bool, error) {
	var target model.Entity
	if err := db.First(&target, relation.TargetEntityID).Error; err != nil {
		return model.EntityRelation{}, false, err
	}
	if target.Status != model.EntityStatusPublished {
		return model.EntityRelation{}, false, nil
	}
	if err := CanAccessEntity(db, &target, uid, isSuper, "can_view"); err != nil {
		if errors.Is(err, ErrNoPermission) {
			return model.EntityRelation{}, false, nil
		}
		return model.EntityRelation{}, false, err
	}
	var targetFields []model.EntityField
	if err := db.Where("entity_id = ? AND status = ?", target.ID, model.FieldStatusEnabled).
		Find(&targetFields).Error; err != nil {
		return model.EntityRelation{}, false, err
	}
	targetPolicy, err := LoadRuntimeFieldPolicy(db, &target, targetFields, uid, isSuper)
	if err != nil {
		return model.EntityRelation{}, false, err
	}
	targetVisibility := NewFieldVisibility(targetPolicy, targetFields)
	if (relation.TitleField == "" || relation.TitleField == "title") &&
		!EntityTitleReadable(targetPolicy, &target, targetFields) {
		return model.EntityRelation{}, false, nil
	}
	if relation.TitleField != "" && relation.TitleField != "title" &&
		!targetVisibility.CanRead(relation.TitleField) {
		return model.EntityRelation{}, false, nil
	}
	filters := make(map[string]any, len(relation.FieldFiltersJSON))
	for field, value := range relation.FieldFiltersJSON {
		if !targetVisibility.CanRead(field) {
			return model.EntityRelation{}, false, nil
		}
		filters[field] = value
	}
	relation.FieldFiltersJSON = filters
	sortConfig := cloneMap(relation.SortJSON)
	if field, _ := sortConfig["field"].(string); field != "" && !targetVisibility.CanRead(field) {
		delete(sortConfig, "field")
		delete(sortConfig, "direction")
	}
	relation.SortJSON = sortConfig
	display := make([]string, 0, len(relation.DisplayFieldsJSON))
	for _, field := range relation.DisplayFieldsJSON {
		if targetVisibility.CanRead(field) {
			display = append(display, field)
		}
	}
	relation.DisplayFieldsJSON = display
	writeback := make(map[string]any, len(relation.WritebackJSON))
	for targetField, sourceField := range relation.WritebackJSON {
		sourceName, _, ok := lookupWritebackMapping(sourceField)
		if !ok {
			continue
		}
		if sourceVisibility.CanRead(targetField) && targetVisibility.CanRead(sourceName) {
			writeback[targetField] = sourceField
		}
	}
	relation.WritebackJSON = writeback
	if IsMasterDetailRelationType(relation.Type) {
		if subtable, configErr := MasterDetailSubtableConfigOf(relation); configErr == nil &&
			relation.TitleField != "" &&
			masterDetailColumnPermission(
				subtable, relation.TitleField,
			) == MasterDetailColumnHidden {
			relation.TitleField = ""
		}
		relation.SubtableJSON = scrubRuntimeSubtableJSON(
			relation.SubtableJSON, targetVisibility, targetFields,
		)
	} else {
		relation.SubtableJSON = map[string]any{}
	}
	return relation, true, nil
}

// GetRuntimeLayout 返回按当前账号字段策略裁剪后的指定布局。
func GetRuntimeLayout(
	db *gorm.DB,
	entityID int64,
	layoutType string,
	uid int64,
	isSuper bool,
) (*model.EntityLayout, error) {
	if err := validateLayoutType(layoutType); err != nil {
		return nil, err
	}
	detail, err := GetRuntimeEntity(db, entityID, uid, isSuper)
	if err != nil {
		return nil, err
	}
	for index := range detail.Layouts {
		if detail.Layouts[index].LayoutType == layoutType {
			layout := detail.Layouts[index]
			return &layout, nil
		}
	}
	return nil, ErrLayoutNotFound
}

func scrubLayoutMetadata(schema map[string]any, visibility FieldVisibility) map[string]any {
	if schema == nil {
		return nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return map[string]any{}
	}
	var cloned any
	if err := jsoncodec.Unmarshal(raw, &cloned); err != nil {
		return map[string]any{}
	}
	cleaned, keep := scrubMetadataValue(cloned, visibility)
	if !keep {
		return map[string]any{}
	}
	result, _ := cleaned.(map[string]any)
	if result == nil {
		result = map[string]any{}
	}
	return result
}

func scrubMetadataValue(value any, visibility FieldVisibility) (any, bool) {
	switch item := value.(type) {
	case map[string]any:
		if field, ok := item["field"].(string); ok && field != "" && !isDisplaySystemColumn(field) && !visibility.CanRead(field) {
			return nil, false
		}
		for key, child := range item {
			cleaned, keep := scrubMetadataValue(child, visibility)
			if !keep {
				delete(item, key)
				continue
			}
			item[key] = cleaned
		}
		return item, true
	case []any:
		cleaned := make([]any, 0, len(item))
		for _, child := range item {
			next, keep := scrubMetadataValue(child, visibility)
			if keep {
				cleaned = append(cleaned, next)
			}
		}
		return cleaned, true
	default:
		return value, true
	}
}
