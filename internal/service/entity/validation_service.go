package entity

import (
	"fmt"
	"sort"
	"strings"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

// EntityDesignCandidate 覆盖本次待检查的配置；未提供的部分读取当前持久化数据。
type EntityDesignCandidate struct {
	Rules            *[]rules.Rule           `json:"rules"`
	Entity           *model.Entity           `json:"entity"`
	Fields           *[]model.EntityField    `json:"fields"`
	Relations        *[]model.EntityRelation `json:"relations"`
	Layouts          *[]model.EntityLayout   `json:"layouts"`
	ACLs             *[]model.EntityAcl      `json:"acls"`
	FieldPermissions *[]model.EntityFieldAcl `json:"field_permissions"`
	FieldACLEnabled  *bool                   `json:"field_acl_enabled"`
}

// ValidateEntityDesign 汇总实体字段、布局、关系和权限中的独立错误。
func ValidateEntityDesign(
	db *gorm.DB,
	entityID int64,
	candidate *EntityDesignCandidate,
) (design.Result, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return design.Result{}, err
	}
	e := detail.Entity
	fields := detail.Fields
	relations := detail.Relations
	layouts := detail.Layouts
	acls := detail.Acls
	var fieldPermissions []model.EntityFieldAcl
	if err := db.Where("entity_id = ?", entityID).Find(&fieldPermissions).Error; err != nil {
		return design.Result{}, err
	}
	if candidate != nil {
		if candidate.Entity != nil {
			copyEntity := *candidate.Entity
			copyEntity.ID = entityID
			e = &copyEntity
		}
		if candidate.FieldACLEnabled != nil {
			copyEntity := *e
			copyEntity.FieldAclEnabled = *candidate.FieldACLEnabled
			e = &copyEntity
		}
		if candidate.Fields != nil {
			fields = *candidate.Fields
		}
		if candidate.Relations != nil {
			relations = *candidate.Relations
		}
		if candidate.Layouts != nil {
			layouts = *candidate.Layouts
		}
		if candidate.ACLs != nil {
			acls = *candidate.ACLs
		}
		if candidate.FieldPermissions != nil {
			fieldPermissions = *candidate.FieldPermissions
		}
	}
	writebackTargetFields, err := loadWritebackTargetFields(db, relations)
	if err != nil {
		return design.Result{}, err
	}

	issues := make([]design.Issue, 0)
	if err := validateEntityName(strings.TrimSpace(e.Name)); err != nil {
		issues = append(issues, design.Issue{Rule: "entity.name_invalid", Severity: design.SeverityError, Step: "base", EntityID: entityID, Path: "entity.name", Message: err.Error()})
	}
	fieldByName := make(map[string]model.EntityField, len(fields))
	fieldByID := make(map[int64]model.EntityField, len(fields))
	issues = append(issues, collectPhysicalFieldIssues(entityID, fields)...)
	for _, field := range fields {
		fieldByID[field.ID] = field
		if previous, exists := fieldByName[field.Field]; exists {
			issues = append(issues, design.Issue{
				Rule:     "field.duplicate_code",
				Severity: design.SeverityError,
				Step:     "fields",
				EntityID: entityID,
				FieldID:  field.ID,
				Field:    field.Field,
				Path:     "fields." + field.Field + ".field",
				Message:  fmt.Sprintf("字段编码 %s 与字段 %d 重复", field.Field, previous.ID),
			})
		}
		fieldByName[field.Field] = field
		if field.Status == model.FieldStatusEnabled {
			if err := validateChoiceDefinition(field); err != nil {
				issues = append(issues, design.Issue{Rule: "field.choice_invalid", Severity: design.SeverityError, Step: "fields", EntityID: entityID, FieldID: field.ID, Field: field.Field, Message: err.Error()})
			}
			if field.Type == "signature" && (field.DefaultSource != "" || IsComputedField(field) || e.TitleField == field.Field) {
				issues = append(issues, design.Issue{Rule: "field.signature_invalid", Severity: design.SeverityError, Step: "fields", EntityID: entityID, FieldID: field.ID, Field: field.Field, Message: "手写签名须本人确认，不能配置默认值、计算或作为标题"})
			}
			component, _ := field.PropsJSON["designer_component"].(string)
			if (component == "calculate" && !IsComputedFieldByFormula(field)) || (component == "stat" && !IsMasterDetailAggregateField(field)) {
				issues = append(issues, design.Issue{
					Rule: "field.computation_missing", Severity: design.SeverityError, Step: "fields", EntityID: entityID,
					FieldID: field.ID, Field: field.Field, Path: "fields." + field.Field, Message: "请完成计算式或统计来源配置",
				})
			}
		}
		if strings.TrimSpace(field.Field) == "" || strings.TrimSpace(field.Label) == "" {
			issues = append(issues, design.Issue{
				Rule:     "field.metadata_missing",
				Severity: design.SeverityError,
				Step:     "fields",
				EntityID: entityID,
				FieldID:  field.ID,
				Field:    field.Field,
				Path:     "fields." + field.Field,
				Message:  "字段编码和名称均不能为空",
			})
		}
	}

	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled {
			if err := validateManagedComponentDefinition(field, fieldByName); err != nil {
				issues = append(issues, design.Issue{Rule: "field.component_invalid", Severity: design.SeverityError, Step: "fields", EntityID: entityID, FieldID: field.ID, Field: field.Field, Message: err.Error()})
			}
		}
	}
	if e.TitleField != "title" {
		titleField, exists := fieldByName[e.TitleField]
		switch {
		case !exists:
			issues = append(issues, design.Issue{
				Rule:       "entity.title_field_missing",
				Severity:   design.SeverityError,
				Step:       "base",
				EntityID:   entityID,
				Field:      e.TitleField,
				Path:       "entity.title_field",
				Message:    "标题字段不存在",
				Suggestion: "请选择当前实体的启用字段作为标题字段",
			})
		case titleField.Status != model.FieldStatusEnabled:
			issues = append(issues, design.Issue{
				Rule:       "entity.title_field_disabled",
				Severity:   design.SeverityError,
				Step:       "base",
				EntityID:   entityID,
				FieldID:    titleField.ID,
				Field:      titleField.Field,
				Path:       "entity.title_field",
				Message:    "标题字段已停用",
				Suggestion: "请重新选择标题字段",
			})
		}
	}

	requiredByLayout := make(map[string]bool)
	for _, layout := range layouts {
		layoutsType := strings.TrimSpace(layout.LayoutType)
		if _, valid := layoutTypeNames[layoutsType]; !valid {
			issues = append(issues, design.Issue{
				Rule:       "layout.type_invalid",
				Severity:   design.SeverityError,
				Step:       "layout",
				EntityID:   entityID,
				LayoutType: layoutsType,
				Path:       "layouts." + layoutsType,
				Message:    fmt.Sprintf("布局类型 %s 不受支持", layoutsType),
			})
			continue
		}
		if raw, exists := layout.SchemaJSON["search_fields"]; exists {
			codes, err := toStrSlice(raw)
			if err != nil {
				issues = append(issues, design.Issue{EntityID: entityID, Rule: "layout.search_invalid", Severity: design.SeverityError, Step: "layout", Message: "搜索字段配置无效"})
			}
			for _, code := range codes {
				if code != "title" && !entitySearchable(fieldByName[code]) {
					issues = append(issues, design.Issue{EntityID: entityID, Rule: "layout.search_invalid", Severity: design.SeverityError, Step: "layout", Field: code, Message: "搜索字段不可用或不是文本类型"})
				}
			}
		}
		if tree, configured := layout.SchemaJSON["form_layout"]; configured {
			if err := validateLayoutReferences(tree, fieldByName); err != nil {
				issues = append(issues, design.Issue{Rule: "layout.reference_invalid", Severity: design.SeverityError, Step: "layout", EntityID: entityID, LayoutType: layoutsType, Message: err.Error()})
			}
			allowed := map[string]struct{}{"title": {}}
			for _, field := range fields {
				if field.Status == model.FieldStatusEnabled {
					allowed[field.Field] = struct{}{}
				}
			}
			if _, err := normalizeLayoutSchema(layout.SchemaJSON, allowed); err != nil {
				issues = append(issues, design.Issue{
					Rule: "layout.form_tree_invalid", Severity: design.SeverityError, Step: "layout", EntityID: entityID,
					LayoutType: layoutsType, Path: "layouts." + layoutsType + ".form_layout", Message: err.Error(),
				})
			}
		}
		seen := make(map[string]struct{})
		rawFields, fieldsConfigured := layout.SchemaJSON["fields"].([]any)
		visibleCount := 0
		for index, raw := range rawFields {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name := stringValue(item["field"])
			if name == "" {
				continue
			}
			if _, duplicate := seen[name]; duplicate {
				issues = append(issues, design.Issue{
					Rule:       "layout.duplicate_binding",
					Severity:   design.SeverityError,
					Step:       "layout",
					EntityID:   entityID,
					LayoutType: layoutsType,
					Path:       fmt.Sprintf("layouts.%s.fields[%d]", layoutsType, index),
					Message:    fmt.Sprintf("%s布局重复绑定字段 %s", layoutsType, name),
				})
			}
			seen[name] = struct{}{}
			field, exists := fieldByName[name]
			// 内置标题列与 layoutAllowedFields 一致，无需自定义字段元数据。
			if name != "title" && !isDisplaySystemColumn(name) && (!exists || field.Status != model.FieldStatusEnabled) {
				issues = append(issues, design.Issue{
					Rule:       "layout.field_invalid",
					Severity:   design.SeverityError,
					Step:       "layout",
					EntityID:   entityID,
					Field:      name,
					LayoutType: layoutsType,
					Path:       fmt.Sprintf("layouts.%s.fields[%d].field", layoutsType, index),
					Message:    fmt.Sprintf("%s布局引用了不存在或已停用的字段 %s", layoutsType, name),
				})
				continue
			}
			visible, _ := item["visible"].(bool)
			if visible {
				visibleCount++
			}
			if layoutsType == "new" &&
				(ruleBool(field.ValidateJSON, "required") || ruleBool(field.ValidateJSON, "require")) {
				requiredByLayout[name] = visible
			}
		}
		if fieldsConfigured && visibleCount == 0 {
			issues = append(issues, design.Issue{
				Rule:       "layout.all_fields_hidden",
				Severity:   design.SeverityWarning,
				Step:       "layout",
				EntityID:   entityID,
				LayoutType: layoutsType,
				Path:       "layouts." + layoutsType + ".fields",
				Message:    fmt.Sprintf("%s布局主动隐藏了全部字段", layoutsType),
			})
		}
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled ||
			(!ruleBool(field.ValidateJSON, "required") && !ruleBool(field.ValidateJSON, "require")) {
			continue
		}
		if hasExplicitNewLayout(layouts) && !requiredByLayout[field.Field] {
			issues = append(issues, design.Issue{
				Rule:       "field.required_without_input",
				Severity:   design.SeverityError,
				Step:       "layout",
				EntityID:   entityID,
				FieldID:    field.ID,
				Field:      field.Field,
				LayoutType: "new",
				Path:       "layouts.new.fields." + field.Field,
				Message:    fmt.Sprintf("必填字段 %s 在新建布局中不可输入", field.Label),
			})
		}
	}

	targetFieldStatuses := make(map[int64]map[string]int)
	for _, relation := range relations {
		statuses, loaded := targetFieldStatuses[relation.TargetEntityID]
		if !loaded {
			statuses = make(map[string]int)
			var targetFields []model.EntityField
			if err := db.Select("field", "status", "type", "props_json").
				Where("entity_id = ?", relation.TargetEntityID).
				Find(&targetFields).Error; err != nil {
				return design.Result{}, err
			}
			for _, field := range targetFields {
				if lookupColumn(field) {
					statuses[field.Field] = field.Status
				}
			}
			targetFieldStatuses[relation.TargetEntityID] = statuses
		}
		if relation.Type != "lookup" &&
			!IsMasterDetailRelationType(relation.Type) {
			issues = append(issues, design.Issue{
				Rule:       "relation.type_invalid",
				Severity:   design.SeverityError,
				Step:       "relations",
				EntityID:   entityID,
				RelationID: relation.ID,
				Path:       fmt.Sprintf("relations.%d.type", relation.ID),
				Message:    fmt.Sprintf("关系 %d 类型不合法：%s", relation.ID, relation.Type),
			})
		}
		if relation.Type == "lookup" {
			checkColumn := func(code, path string) {
				if statuses[code] != model.FieldStatusEnabled {
					issues = append(issues, design.Issue{
						Rule: "relation.column_invalid", Severity: design.SeverityError,
						Step: "relations", EntityID: entityID, RelationID: relation.ID, Field: code,
						Path:    fmt.Sprintf("relations.%d.%s", relation.ID, path),
						Message: fmt.Sprintf("关联字段 %s 不存在、已停用或不是单值列", code),
					})
				}
			}
			for _, lookup := range fields {
				if lookup.ID != relation.FieldID {
					continue
				}
				for _, code := range lookupReferenceCodes(lookup) {
					checkColumn(code, "reference_fields")
				}
			}
			if code, _ := relation.SortJSON["field"].(string); code != "" {
				checkColumn(code, "sort_json.field")
			}
			for code, filter := range relation.FieldFiltersJSON {
				checkColumn(code, "field_filters_json."+code)
				if !validSimpleFilter(filter) {
					issues = append(issues, design.Issue{
						Rule: "relation.filter_invalid", Severity: design.SeverityError,
						Step: "relations", EntityID: entityID, RelationID: relation.ID, Field: code,
						Path:    fmt.Sprintf("relations.%d.field_filters_json.%s", relation.ID, code),
						Message: "查找条件必须为等值条件或非空的候选值列表",
					})
				}
			}
		}
		for index, displayField := range relation.DisplayFieldsJSON {
			if !relationTargetFieldAvailable(statuses, displayField) {
				issues = append(issues, design.Issue{
					Rule:       "relation.display_field_disabled",
					Severity:   design.SeverityError,
					Step:       "relations",
					EntityID:   entityID,
					RelationID: relation.ID,
					Field:      displayField,
					Path:       fmt.Sprintf("relations.%d.display_fields[%d]", relation.ID, index),
					Message:    fmt.Sprintf("关系展示字段 %s 不存在、已停用或不是单值列", displayField),
				})
			}
		}
		if relation.TitleField != "" && relation.TitleField != "title" {
			if !relationTargetFieldAvailable(
				statuses, relation.TitleField,
			) {
				issues = append(issues, design.Issue{
					Rule:       "relation.title_field_disabled",
					Severity:   design.SeverityError,
					Step:       "relations",
					EntityID:   entityID,
					RelationID: relation.ID,
					Field:      relation.TitleField,
					Path:       fmt.Sprintf("relations.%d.title_field", relation.ID),
					Message:    "关联标题字段不存在、已停用或不是单值列",
				})
			}
		}
	}
	relationDetail := &EntityDetail{
		Entity: e, Fields: fields, Relations: relations,
		writebackTargetFields: writebackTargetFields,
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		if err := validateFieldAggregateCandidate(
			db, relationDetail, field,
		); err != nil {
			issues = append(issues, design.Issue{
				Rule:     "field.aggregate_invalid",
				Severity: design.SeverityError,
				Step:     "fields",
				EntityID: entityID,
				FieldID:  field.ID,
				Field:    field.Field,
				Path:     fmt.Sprintf("fields.%s.props_json.aggregate", field.Field),
				Message:  err.Error(),
			})
		}
	}
	issues = append(issues, ValidateRelationDesign(db, relationDetail)...)
	ruleList, err := loadEntityRules(db, entityID)
	if err != nil {
		return design.Result{}, err
	}
	if candidate != nil && candidate.Rules != nil {
		ruleList = *candidate.Rules
	}
	definitions, err := loadEntityFlowDefinitions(db, entityID)
	if err != nil {
		return design.Result{}, err
	}
	issues = append(issues, ValidateEntityRuleSet(relationDetail, ruleList).Issues...)
	issues = append(
		issues,
		validateEntityCrossFlowDependencies(
			relationDetail, ruleList, definitions,
		)...,
	)
	uniqueIssues, err := ValidateUniqueRuleSet(db, relationDetail)
	if err != nil {
		return design.Result{}, err
	}
	issues = append(issues, uniqueIssues...)

	roleACL := make(map[int64]model.EntityAcl, len(acls))
	for _, acl := range acls {
		if _, duplicate := roleACL[acl.RoleID]; duplicate {
			issues = append(issues, design.Issue{
				Rule:     "permission.role_duplicate",
				Severity: design.SeverityError,
				Step:     "permissions",
				EntityID: entityID,
				Path:     fmt.Sprintf("acls.%d", acl.RoleID),
				Message:  fmt.Sprintf("角色 %d 存在重复配置", acl.RoleID),
			})
		}
		roleACL[acl.RoleID] = acl
	}
	if e.FieldAclEnabled {
		for _, acl := range acls {
			if !acl.CanCreate {
				continue
			}
			for _, field := range fields {
				if field.Status != model.FieldStatusEnabled || field.IsSystem || field.PropsJSON["designer_component"] == nil || !designRequired(field) ||
					field.Type == "serial" || IsComputedField(field) || field.DefaultSource != "" {
					continue
				}
				writable := false
				for _, permission := range fieldPermissions {
					if permission.RoleID == acl.RoleID && permission.FieldID == field.ID && permission.Access == FieldAccessEdit {
						writable = true
						break
					}
				}
				if !writable {
					issues = append(issues, design.Issue{Rule: "permission.required_without_input", Severity: design.SeverityError, Step: "permissions", EntityID: entityID,
						FieldID: field.ID, Field: field.Field, Path: fmt.Sprintf("field_permissions.%d.%d", acl.RoleID, field.ID), Message: fmt.Sprintf("角色 %d 无法填写必填字段 %s", acl.RoleID, field.Label)})
				}
			}
		}
		permissionSeen := make(map[string]struct{}, len(fieldPermissions))
		for _, permission := range fieldPermissions {
			key := fmt.Sprintf("%d:%d", permission.RoleID, permission.FieldID)
			if _, duplicate := permissionSeen[key]; duplicate {
				issues = append(issues, design.Issue{
					Rule:     "permission.field_duplicate",
					Severity: design.SeverityError,
					Step:     "permissions",
					EntityID: entityID,
					FieldID:  permission.FieldID,
					Path:     "field_permissions." + key,
					Message:  "同一角色与字段存在重复权限",
				})
			}
			permissionSeen[key] = struct{}{}
			field, exists := fieldByID[permission.FieldID]
			if !exists || field.Status != model.FieldStatusEnabled {
				issues = append(issues, design.Issue{
					Rule:     "permission.field_invalid",
					Severity: design.SeverityError,
					Step:     "permissions",
					EntityID: entityID,
					FieldID:  permission.FieldID,
					Path:     "field_permissions." + key,
					Message:  "字段权限引用了不存在或已停用的字段",
				})
			}
			if permission.Access != FieldAccessHidden &&
				permission.Access != FieldAccessRead &&
				permission.Access != FieldAccessEdit {
				issues = append(issues, design.Issue{
					Rule:     "permission.access_invalid",
					Severity: design.SeverityError,
					Step:     "permissions",
					EntityID: entityID,
					FieldID:  permission.FieldID,
					Path:     "field_permissions." + key + ".access",
					Message:  fmt.Sprintf("字段权限值不合法：%s", permission.Access),
				})
			}
			if acl, exists := roleACL[permission.RoleID]; !exists ||
				(!acl.CanView && !acl.CanCreate && !acl.CanEdit) {
				issues = append(issues, design.Issue{
					Rule:     "permission.contradiction",
					Severity: design.SeverityError,
					Step:     "permissions",
					EntityID: entityID,
					FieldID:  permission.FieldID,
					Path:     "field_permissions." + key,
					Message:  "角色没有查看、新增或编辑权限，却配置了字段权限",
				})
			}
		}
	}

	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].Severity != issues[j].Severity {
			return severityOrder(issues[i].Severity) < severityOrder(issues[j].Severity)
		}
		if issues[i].Rule != issues[j].Rule {
			return issues[i].Rule < issues[j].Rule
		}
		return issues[i].Path < issues[j].Path
	})
	return design.NormalizeResult(issues), nil
}

func relationTargetFieldAvailable(
	statuses map[string]int,
	field string,
) bool {
	if field == "title" {
		return true
	}
	status, exists := statuses[field]
	return exists && status == model.FieldStatusEnabled
}

func collectPhysicalFieldIssues(entityID int64, fields []model.EntityField) []design.Issue {
	owners := make(map[string]model.EntityField)
	issues := make([]design.Issue, 0)
	for _, field := range fields {
		columns, err := ColumnSpecs(&field)
		if err != nil {
			issues = append(issues, design.Issue{
				Rule:       "field.physical_invalid",
				Severity:   design.SeverityError,
				Step:       "fields",
				EntityID:   entityID,
				FieldID:    field.ID,
				Field:      field.Field,
				Path:       "fields." + field.Field + ".type",
				Message:    fmt.Sprintf("字段 %s 无法生成合法物理列：%v", field.Label, err),
				Suggestion: "修正字段编码或类型后再发布",
			})
			continue
		}
		for _, column := range columns {
			previous, exists := owners[column.Name]
			if exists && previous.ID != field.ID {
				issues = append(issues, design.Issue{
					Rule:       "field.physical_column_conflict",
					Severity:   design.SeverityError,
					Step:       "fields",
					EntityID:   entityID,
					FieldID:    field.ID,
					Field:      field.Field,
					Path:       "fields." + field.Field + ".columns." + column.Name,
					Message:    fmt.Sprintf("字段 %s 与 %s 映射到同一物理列 %s", field.Field, previous.Field, column.Name),
					Suggestion: "调整其中一个字段编码，停用字段的原列也不能复用",
				})
				continue
			}
			owners[column.Name] = field
		}
	}
	return issues
}

func designValidationError(base error, result design.Result) error {
	messages := make([]string, 0, 3)
	for _, issue := range result.Issues {
		if issue.Severity != design.SeverityError {
			continue
		}
		messages = append(messages, issue.Message)
		if len(messages) == 3 {
			break
		}
	}
	if len(messages) == 0 {
		return base
	}
	return fmt.Errorf("%w：%s", base, strings.Join(messages, "；"))
}

func hasExplicitNewLayout(layouts []model.EntityLayout) bool {
	for _, layout := range layouts {
		if layout.LayoutType != "new" {
			continue
		}
		_, ok := layout.SchemaJSON["fields"].([]any)
		return ok
	}
	return false
}

func severityOrder(value string) int {
	switch value {
	case design.SeverityError:
		return 0
	case design.SeverityWarning:
		return 1
	default:
		return 2
	}
}
