package entity

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrFieldInUse 表示字段仍被线上配置或在途实例强依赖，不能停用或更改关联语义。
var ErrFieldInUse = errors.New("字段仍被线上配置或在途实例引用")

// ErrEntityInUse 表示实体仍被线上流程或在途实例使用，不能下架。
var ErrEntityInUse = errors.New("实体仍被线上流程或在途实例引用")

// ReferenceState 引用所处的生命周期。
type ReferenceState string

const (
	ReferenceStateOnline  ReferenceState = "online"
	ReferenceStateDraft   ReferenceState = "draft"
	ReferenceStateHistory ReferenceState = "history"
)

// ReferenceSource 引用来源类型。
type ReferenceSource string

const (
	ReferenceSourceLayout       ReferenceSource = "layout"
	ReferenceSourceTitle        ReferenceSource = "title"
	ReferenceSourceView         ReferenceSource = "view"
	ReferenceSourceRelation     ReferenceSource = "relation"
	ReferenceSourceFlow         ReferenceSource = "flow"
	ReferenceSourceFlowInstance ReferenceSource = "flow_instance"
	ReferenceSourceFormula      ReferenceSource = "formula"
	ReferenceSourceAggregate    ReferenceSource = "aggregate"
	ReferenceSourceRule         ReferenceSource = "rule"
	ReferenceSourceUniqueRule   ReferenceSource = "unique_rule"
	ReferenceSourceAutomation   ReferenceSource = "automation"
)

// EntityReference 描述一个能够定位到具体配置项的字段引用。
type EntityReference struct {
	EntityID int64           `json:"entity_id"`
	FieldID  int64           `json:"field_id,omitempty"`
	Field    string          `json:"field"`
	Source   ReferenceSource `json:"source"`
	SourceID int64           `json:"source_id"`
	Name     string          `json:"name"`
	Version  int             `json:"version,omitempty"`
	State    ReferenceState  `json:"state"`
	Path     string          `json:"path"`
	JumpURL  string          `json:"jump_url"`
	Blocking bool            `json:"blocking"`
	Reason   string          `json:"reason,omitempty"`
}

// EntityReferenceResult 按字段分组的实体引用结果。
type EntityReferenceResult struct {
	EntityID   int64             `json:"entity_id"`
	Field      string            `json:"field,omitempty"`
	References []EntityReference `json:"references"`
	Counts     map[string]int    `json:"counts"`
	Blocking   map[string]bool   `json:"blocking"`
}

type referenceAccumulator struct {
	items []EntityReference
	seen  map[string]struct{}
}

func newReferenceAccumulator() *referenceAccumulator {
	return &referenceAccumulator{items: []EntityReference{}, seen: make(map[string]struct{})}
}

func (a *referenceAccumulator) add(ref EntityReference) {
	key := fmt.Sprintf(
		"%s:%d:%s:%s:%d:%s",
		ref.Field,
		ref.SourceID,
		ref.Source,
		ref.State,
		ref.Version,
		ref.Path,
	)
	if _, exists := a.seen[key]; exists {
		return
	}
	a.seen[key] = struct{}{}
	a.items = append(a.items, ref)
}

// CollectEntityReferences 收集布局、关系、流程、历史版本和在途实例中的字段引用。
// field 为空时返回实体全部字段的引用；非空时只返回该字段。
func CollectEntityReferences(db *gorm.DB, entityID int64, field string) (*EntityReferenceResult, error) {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntityNotFound
		}
		return nil, err
	}
	field = strings.TrimSpace(field)
	fields := make([]model.EntityField, 0)
	if err := db.Where("entity_id = ?", entityID).Order("sort asc, id asc").Find(&fields).Error; err != nil {
		return nil, err
	}
	fieldByName := make(map[string]model.EntityField, len(fields))
	for _, item := range fields {
		fieldByName[item.Field] = item
	}
	if field != "" {
		if _, ok := fieldByName[field]; !ok && field != e.TitleField {
			return nil, ErrFieldNotFound
		}
	}
	matches := func(name string) bool {
		return field == "" || name == field
	}

	acc := newReferenceAccumulator()
	if title, ok := fieldByName[e.TitleField]; ok && matches(e.TitleField) {
		acc.add(EntityReference{
			EntityID: e.ID, FieldID: title.ID, Field: title.Field, Source: ReferenceSourceTitle, SourceID: e.ID,
			Name: e.Name + " 的记录标题", State: ReferenceStateOnline, Path: "entity.title_field",
			JumpURL: fmt.Sprintf("/admin/entities/%d?tab=base", e.ID), Blocking: true, Reason: "记录标题字段需要保持启用",
		})
	}
	if err := collectLayoutReferences(db, &e, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	if err := collectViewReferences(db, &e, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	if err := collectRelationReferences(db, &e, fields, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	if err := collectFormulaReferences(&e, fields, matches, acc); err != nil {
		return nil, err
	}
	if err := collectAggregateReferences(
		db, &e, fields, fieldByName, matches, acc,
	); err != nil {
		return nil, err
	}
	if err := collectRuleReferences(db, &e, matches, acc); err != nil {
		return nil, err
	}
	if err := collectUniqueRuleReferences(db, &e, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	flowIDs, err := collectFlowReferences(db, &e, fieldByName, matches, acc)
	if err != nil {
		return nil, err
	}
	if err := collectAutomationReferences(db, e.ID, flowIDs, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	if err := collectFlowVersionReferences(db, flowIDs, fieldByName, matches, acc); err != nil {
		return nil, err
	}
	if err := collectInstanceReferences(db, &e, fieldByName, matches, acc); err != nil {
		return nil, err
	}

	result := &EntityReferenceResult{
		EntityID:   entityID,
		Field:      field,
		References: acc.items,
		Counts:     make(map[string]int),
		Blocking:   make(map[string]bool),
	}
	for _, ref := range result.References {
		result.Counts[ref.Field]++
		if ref.Blocking {
			result.Blocking[ref.Field] = true
		}
	}
	return result, nil
}

func collectLayoutReferences(
	db *gorm.DB,
	e *model.Entity,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	var layouts []model.EntityLayout
	if err := db.Where("entity_id = ?", e.ID).Order("layout_type asc, id asc").Find(&layouts).Error; err != nil {
		return err
	}
	for _, layout := range layouts {
		refs := scanMetadataFieldRefs(layout.SchemaJSON, "schema_json")
		for _, found := range refs {
			if !matches(found.field) {
				continue
			}
			fieldID := int64(0)
			if item, ok := fieldByName[found.field]; ok {
				fieldID = item.ID
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  fieldID,
				Field:    found.field,
				Source:   ReferenceSourceLayout,
				SourceID: layout.ID,
				Name:     layout.Name,
				State:    ReferenceStateOnline,
				Path:     found.path,
				JumpURL: fmt.Sprintf(
					"/admin/entities/%d?tab=layout&layoutType=%s&field=%s",
					e.ID,
					layout.LayoutType,
					found.field,
				),
				Blocking: true,
				Reason:   "布局在停用后会留下失效字段绑定",
			})
		}
	}
	return nil
}

func collectFormulaReferences(
	e *model.Entity,
	fields []model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled || len(field.FormulaJSON) == 0 {
			continue
		}
		config, ok, err := FieldFormula(field)
		if err != nil {
			return fmt.Errorf("%w：字段 %s 公式配置无法解析：%v", ErrValidateFailed, field.Field, err)
		}
		if !ok {
			continue
		}
		dependencies, err := formula.Dependencies(config.Expression)
		if err != nil {
			return fmt.Errorf("%w：字段 %s 公式依赖无法解析：%v", ErrValidateFailed, field.Field, err)
		}
		target := field
		if matches(target.Field) {
			acc.add(EntityReference{
				EntityID: e.ID, FieldID: target.ID, Field: target.Field,
				Source: ReferenceSourceFormula, SourceID: target.ID,
				Name: target.Label + " 的计算公式", State: ReferenceStateOnline,
				Path:     "fields." + target.Field + ".formula_json",
				JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=fields&field=%s&edit=1", e.ID, target.Field),
				Blocking: true, Reason: "字段当前由计算公式写入，移除公式前需保留只读约束",
			})
		}
		for _, dependency := range dependencies {
			if !matches(dependency) {
				continue
			}
			dependencyField, exists := fieldIndex(fields)[dependency]
			if !exists {
				continue
			}
			acc.add(EntityReference{
				EntityID: e.ID, FieldID: dependencyField.ID, Field: dependency,
				Source: ReferenceSourceFormula, SourceID: target.ID,
				Name: target.Label + " 的计算公式", State: ReferenceStateOnline,
				Path:     "fields." + target.Field + ".formula_json.expression",
				JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=fields&field=%s&edit=1", e.ID, target.Field),
				Blocking: true, Reason: "计算公式依赖该字段",
			})
		}
	}
	return nil
}

type aggregateDependency struct {
	ParentEntityID   int64
	ParentEntityName string
	ParentFieldID    int64
	ParentField      string
	ParentLabel      string
	SourceField      string
	Function         string
}

func incomingAggregateDependencies(
	db *gorm.DB,
	childEntityID int64,
) ([]aggregateDependency, error) {
	var relations []model.EntityRelation
	if err := db.Where(
		"target_entity_id = ? AND type IN ?",
		childEntityID,
		[]string{"master_detail", "masterDetail", "subform"},
	).Order("id asc").Find(&relations).Error; err != nil {
		return nil, err
	}
	dependencies := make([]aggregateDependency, 0)
	parentFieldsCache := make(map[int64][]model.EntityField)
	parentNameCache := make(map[int64]string)
	for _, relation := range relations {
		var relationField model.EntityField
		if err := db.Select("id", "field").
			First(&relationField, relation.FieldID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		parentFields, ok := parentFieldsCache[relation.EntityID]
		if !ok {
			if err := db.Where(
				"entity_id = ? AND status = ?",
				relation.EntityID,
				model.FieldStatusEnabled,
			).Order("sort asc, id asc").Find(&parentFields).Error; err != nil {
				return nil, err
			}
			parentFieldsCache[relation.EntityID] = parentFields
		}
		parentName, ok := parentNameCache[relation.EntityID]
		if !ok {
			var parent model.Entity
			if err := db.Select("id", "name").
				First(&parent, relation.EntityID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				return nil, err
			}
			parentName = parent.Name
			parentNameCache[relation.EntityID] = parentName
		}
		for _, field := range parentFields {
			config, found, err := FieldMasterDetailAggregate(field)
			if err != nil {
				return nil, fmt.Errorf("%w：字段 %s 聚合依赖无法解析：%v", ErrValidateFailed, field.Field, err)
			}
			if !found || config.SourceField == "" {
				continue
			}
			if config.RelationField != relationField.Field {
				continue
			}
			dependencies = append(dependencies, aggregateDependency{
				ParentEntityID:   relation.EntityID,
				ParentEntityName: parentName,
				ParentFieldID:    field.ID,
				ParentField:      field.Field,
				ParentLabel:      field.Label,
				SourceField:      config.SourceField,
				Function:         config.Function,
			})
		}
	}
	return dependencies, nil
}

func collectAggregateReferences(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	for _, target := range fields {
		if target.Status != model.FieldStatusEnabled {
			continue
		}
		config, ok, err := FieldMasterDetailAggregate(target)
		if err != nil {
			return fmt.Errorf("%w：字段 %s 聚合依赖无法解析：%v", ErrValidateFailed, target.Field, err)
		}
		if !ok {
			continue
		}
		if config.RelationField == "" || !matches(config.RelationField) {
			continue
		}
		dependency, exists := fieldByName[config.RelationField]
		if !exists {
			continue
		}
		acc.add(EntityReference{
			EntityID: e.ID,
			FieldID:  dependency.ID,
			Field:    dependency.Field,
			Source:   ReferenceSourceAggregate,
			SourceID: target.ID,
			Name:     target.Label + " 的跨行统计",
			State:    ReferenceStateOnline,
			Path:     "fields." + target.Field + ".props_json.aggregate.relation_field",
			JumpURL: fmt.Sprintf(
				"/admin/entities/%d?tab=fields&field=%s&edit=1",
				e.ID, target.Field,
			),
			Blocking: true,
			Reason:   "跨行统计依赖该主从关系，变更关系字段或目标实体会使聚合失效",
		})
	}
	dependencies, err := incomingAggregateDependencies(db, e.ID)
	if err != nil {
		return err
	}
	for _, dependency := range dependencies {
		if !matches(dependency.SourceField) {
			continue
		}
		field, exists := fieldByName[dependency.SourceField]
		if !exists {
			continue
		}
		acc.add(EntityReference{
			EntityID: e.ID,
			FieldID:  field.ID,
			Field:    dependency.SourceField,
			Source:   ReferenceSourceAggregate,
			SourceID: dependency.ParentFieldID,
			Name: dependency.ParentEntityName + " · " +
				dependency.ParentLabel + " 的跨行统计",
			State: ReferenceStateOnline,
			Path: "fields." + dependency.ParentField +
				".props_json.aggregate.source_field",
			JumpURL: fmt.Sprintf(
				"/admin/entities/%d?tab=fields&field=%s&edit=1",
				dependency.ParentEntityID, dependency.ParentField,
			),
			Blocking: true,
			Reason:   "跨行统计以该字段作为来源，停用或变更类型会使聚合失效",
		})
	}
	return nil
}

func ensureAggregateSourceCompatible(
	tx *gorm.DB,
	field *model.EntityField,
) error {
	dependencies, err := incomingAggregateDependencies(tx, field.EntityID)
	if err != nil {
		return err
	}
	for _, dependency := range dependencies {
		if dependency.SourceField != field.Field {
			continue
		}
		if dependency.Function == "count" {
			if _, err := ColumnSpecs(field); err != nil {
				return fmt.Errorf(
					"%w：%s 被 %s 的跨行统计作为来源，不能改为无真实列的类型",
					ErrFieldInUse, field.Field, dependency.ParentLabel,
				)
			}
			continue
		}
		fieldType, supported := FormulaFieldType(*field)
		if !supported || fieldType != "number" {
			return fmt.Errorf(
				"%w：%s 被 %s 的跨行统计作为数值来源，不能改为 %s",
				ErrFieldInUse, field.Field, dependency.ParentLabel, field.Type,
			)
		}
	}
	return nil
}

func collectRuleReferences(
	db *gorm.DB,
	e *model.Entity,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	ruleList, err := loadEntityRules(db, e.ID)
	if err != nil {
		return err
	}
	for _, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		for _, field := range uniqueFieldNames(ruleConditionFields(rule.When)) {
			if !matches(field) {
				continue
			}
			acc.add(EntityReference{
				EntityID: e.ID, Field: field,
				Source: ReferenceSourceRule, SourceID: 0, Name: rule.Name,
				State: ReferenceStateOnline, Path: "rules." + rule.ID + ".when",
				JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=rules", e.ID),
				Blocking: true, Reason: "联动规则条件依赖该字段",
			})
		}
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.LookupField != "" && matches(action.LookupField) {
				acc.add(EntityReference{
					EntityID: e.ID, Field: action.LookupField,
					Source: ReferenceSourceRule, SourceID: 0, Name: rule.Name,
					State: ReferenceStateOnline, Path: "rules." + rule.ID + ".actions",
					JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=rules", e.ID),
					Blocking: true, Reason: "联动规则读取该关联字段",
				})
			}
			if action.Target != "" && matches(action.Target) {
				acc.add(EntityReference{
					EntityID: e.ID, Field: action.Target,
					Source: ReferenceSourceRule, SourceID: 0, Name: rule.Name,
					State:    ReferenceStateOnline,
					Path:     "rules." + rule.ID + ".actions." + action.Action + "." + action.Target,
					JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=rules", e.ID),
					Blocking: true, Reason: "联动规则写入或控制该字段",
				})
			}
		}
	}
	return nil
}

func collectUniqueRuleReferences(
	db *gorm.DB,
	e *model.Entity,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	rulesList, err := ListUniqueRules(db, e.ID)
	if err != nil {
		return err
	}
	for _, rule := range rulesList {
		if !rule.Enabled {
			continue
		}
		for _, field := range rule.FieldsJSON {
			if !matches(field) {
				continue
			}
			fieldID := int64(0)
			if item, exists := fieldByName[field]; exists {
				fieldID = item.ID
			}
			acc.add(EntityReference{
				EntityID: e.ID, FieldID: fieldID, Field: field,
				Source: ReferenceSourceUniqueRule, SourceID: rule.ID, Name: rule.Name,
				State:    ReferenceStateOnline,
				Path:     "unique_rules." + rule.RuleKey + ".fields",
				JumpURL:  fmt.Sprintf("/admin/entities/%d?tab=rules", e.ID),
				Blocking: true, Reason: "启用的唯一规则依赖该字段",
			})
		}
	}
	return nil
}

type relationReferenceCandidate struct {
	field  string
	path   string
	reason string
}

func incomingRelationReferenceCandidates(
	relation model.EntityRelation,
) []relationReferenceCandidate {
	candidates := make([]relationReferenceCandidate, 0)
	if strings.TrimSpace(relation.TitleField) != "" {
		candidates = append(candidates, relationReferenceCandidate{
			field: relation.TitleField, path: "title_field",
			reason: "关联记录的展示字段依赖该字段",
		})
	}
	for index, display := range relation.DisplayFieldsJSON {
		candidates = append(candidates, relationReferenceCandidate{
			field:  display,
			path:   fmt.Sprintf("display_fields_json[%d]", index),
			reason: "关联记录的展示字段依赖该字段",
		})
	}
	filterFields := make([]string, 0, len(relation.FieldFiltersJSON))
	for field := range relation.FieldFiltersJSON {
		filterFields = append(filterFields, field)
	}
	sort.Strings(filterFields)
	for _, field := range filterFields {
		candidates = append(candidates, relationReferenceCandidate{
			field: field, path: "field_filters_json." + field,
			reason: "关联候选过滤条件依赖该字段",
		})
	}
	if field, _ := relation.SortJSON["field"].(string); field != "" {
		candidates = append(candidates, relationReferenceCandidate{
			field: field, path: "sort_json.field",
			reason: "关联候选排序依赖该字段",
		})
	}
	writebackTargets := make([]string, 0, len(relation.WritebackJSON))
	for target := range relation.WritebackJSON {
		writebackTargets = append(writebackTargets, target)
	}
	sort.Strings(writebackTargets)
	for _, target := range writebackTargets {
		source, _, ok := lookupWritebackMapping(
			relation.WritebackJSON[target],
		)
		if !ok {
			continue
		}
		candidates = append(candidates, relationReferenceCandidate{
			field: source,
			path: fmt.Sprintf(
				"writeback_json.%s.source_field",
				target,
			),
			reason: "关联带出来源字段依赖该字段",
		})
	}
	if config, err := MasterDetailSubtableConfigOf(relation); err == nil {
		for index, column := range config.Columns {
			field := strings.TrimSpace(column.Field)
			if field == "" {
				continue
			}
			candidates = append(candidates, relationReferenceCandidate{
				field: field,
				path: fmt.Sprintf(
					"subtable_json.columns[%d].field", index,
				),
				reason: "主从子表列依赖该字段",
			})
		}
	}
	return candidates
}

func outgoingRelationWritebackTargets(
	relation model.EntityRelation,
) []string {
	targets := make([]string, 0, len(relation.WritebackJSON))
	for target, rawSource := range relation.WritebackJSON {
		if _, _, ok := lookupWritebackMapping(rawSource); ok {
			targets = append(targets, target)
		}
	}
	sort.Strings(targets)
	return targets
}

func collectRelationReferences(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	fieldByID := make(map[int64]model.EntityField, len(fields))
	for _, item := range fields {
		fieldByID[item.ID] = item
	}
	var outgoing []model.EntityRelation
	if err := db.Where("entity_id = ?", e.ID).Order("id asc").Find(&outgoing).Error; err != nil {
		return err
	}
	for _, relation := range outgoing {
		if item, ok := fieldByID[relation.FieldID]; ok && matches(item.Field) {
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  item.ID,
				Field:    item.Field,
				Source:   ReferenceSourceRelation,
				SourceID: relation.ID,
				Name:     relation.RelationName,
				State:    ReferenceStateOnline,
				Path:     "field_id",
				JumpURL: fmt.Sprintf(
					"/admin/entities/%d?tab=fields&field=%s&edit=1",
					e.ID,
					item.Field,
				),
				Blocking: false,
				Reason:   "停用后保留列与关联映射；修改关联目标前仍会检查线上流程引用",
			})
		}
		for _, target := range outgoingRelationWritebackTargets(relation) {
			if !matches(target) {
				continue
			}
			field, exists := fieldByName[target]
			if !exists {
				continue
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  field.ID,
				Field:    target,
				Source:   ReferenceSourceRelation,
				SourceID: relation.ID,
				Name:     relation.RelationName,
				State:    ReferenceStateOnline,
				Path:     "writeback_json." + target,
				JumpURL: fmt.Sprintf(
					"/admin/entities/%d?tab=fields&field=%s&edit=1",
					e.ID,
					target,
				),
				Blocking: true,
				Reason:   "关联带出目标字段依赖该字段",
			})
		}
	}

	var incoming []model.EntityRelation
	if err := db.Where("target_entity_id = ?", e.ID).Order("id asc").Find(&incoming).Error; err != nil {
		return err
	}
	for _, relation := range incoming {
		candidates := incomingRelationReferenceCandidates(relation)
		var lookup model.EntityField
		if err := db.Select("id", "status", "props_json").First(&lookup, relation.FieldID).Error; err == nil {
			if lookup.Status == model.FieldStatusEnabled {
				for _, code := range lookupReferenceCodes(lookup) {
					candidates = append(candidates, relationReferenceCandidate{field: code, path: "props_json.reference_fields", reason: "实时引用节点依赖该来源字段"})
				}
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		for _, candidate := range candidates {
			if candidate.field == "" || !matches(candidate.field) {
				continue
			}
			if _, ok := fieldByName[candidate.field]; !ok {
				continue
			}
			var sourceField model.EntityField
			sourceFieldName := ""
			if err := db.Select("field").First(&sourceField, relation.FieldID).Error; err == nil {
				sourceFieldName = sourceField.Field
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			jumpEntityID := relation.EntityID
			jumpField := sourceFieldName
			if jumpField == "" {
				jumpEntityID = e.ID
				jumpField = candidate.field
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  fieldByName[candidate.field].ID,
				Field:    candidate.field,
				Source:   ReferenceSourceRelation,
				SourceID: relation.ID,
				Name:     relation.RelationName,
				State:    ReferenceStateOnline,
				Path:     candidate.path,
				JumpURL: fmt.Sprintf(
					"/admin/entities/%d?tab=fields&field=%s&edit=1",
					jumpEntityID,
					jumpField,
				),
				Blocking: true,
				Reason:   candidate.reason,
			})
		}
	}
	return nil
}

func collectFlowReferences(
	db *gorm.DB,
	e *model.Entity,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) ([]int64, error) {
	var definitions []model.FlowDefinition
	if err := db.Where("entity_id = ?", e.ID).Order("id asc").Find(&definitions).Error; err != nil {
		return nil, err
	}
	legacyFlowIDs := make([]int64, 0)
	for _, definition := range definitions {
		if len(definition.FlowJSON) == 0 {
			legacyFlowIDs = append(legacyFlowIDs, definition.ID)
		}
	}
	legacyNodesByFlow := make(map[int64][]model.FlowNode)
	if len(legacyFlowIDs) > 0 {
		var legacyNodes []model.FlowNode
		if err := db.Where("flow_id IN ?", legacyFlowIDs).Order("flow_id asc, sort asc, id asc").
			Find(&legacyNodes).Error; err != nil {
			return nil, err
		}
		for _, node := range legacyNodes {
			legacyNodesByFlow[node.FlowID] = append(legacyNodesByFlow[node.FlowID], node)
		}
	}
	flowIDs := make([]int64, 0, len(definitions))
	for _, definition := range definitions {
		flowIDs = append(flowIDs, definition.ID)
		state := ReferenceStateDraft
		blocking := false
		if definition.Status == model.FlowStatusPublished {
			state = ReferenceStateOnline
			blocking = true
		} else if definition.Status == model.FlowStatusOffline {
			state = ReferenceStateHistory
		}
		refs, err := scanDefinitionReferences(definition.FormJSON, definition.FillJSON, definition.FlowJSON, blocking)
		if err != nil {
			return nil, fmt.Errorf("流程 %d：%w", definition.ID, err)
		}
		for index, node := range legacyNodesByFlow[definition.ID] {
			nodeRefs := scanMetadataFieldRefs(map[string]any{
				"nodeProperty": node.NodePropertyJSON,
				"condition":    node.ConditionJSON,
			}, fmt.Sprintf("nodes[%d]", index))
			for i := range nodeRefs {
				nodeRefs[i].nodeID = node.NodeKey
			}
			refs = append(refs, nodeRefs...)
		}
		for _, found := range refs {
			if !matches(found.field) {
				continue
			}
			fieldID := int64(0)
			if item, ok := fieldByName[found.field]; ok {
				fieldID = item.ID
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  fieldID,
				Field:    found.field,
				Source:   ReferenceSourceFlow,
				SourceID: definition.ID,
				Name:     definition.Name,
				Version:  definition.Version,
				State:    state,
				Path:     found.path,
				JumpURL:  flowJumpURL(definition.ID, found.nodeID, found.field, found.path),
				Blocking: blocking,
				Reason:   flowReferenceReason(state),
			})
		}
	}
	return flowIDs, nil
}

func collectFlowVersionReferences(
	db *gorm.DB,
	flowIDs []int64,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	if len(flowIDs) == 0 {
		return nil
	}
	var drafts []model.FlowDesignDraft
	if err := db.Where("flow_id IN ?", flowIDs).Order("flow_id asc").Find(&drafts).Error; err != nil {
		return err
	}
	for _, draft := range drafts {
		form, _ := draft.DesignJSON["form_json"].(map[string]any)
		fill, _ := draft.DesignJSON["fill_json"].(map[string]any)
		rawNodes, _ := draft.DesignJSON["flow_json"].([]any)
		nodes := make([]map[string]any, len(rawNodes))
		for i, raw := range rawNodes {
			nodes[i], _ = raw.(map[string]any)
		}
		name := stringValue(draft.DesignJSON["name"])
		if name == "" {
			name = fmt.Sprintf("流程 %d 共享草稿", draft.FlowID)
		}
		refs := append(scanFlowMetadataReferences(form, fill, nodes), liveFormBindings(form)...)
		for _, found := range refs {
			field, exists := fieldByName[found.field]
			if !exists || !matches(found.field) {
				continue
			}
			acc.add(EntityReference{
				EntityID: field.EntityID, FieldID: field.ID, Field: found.field,
				Source: ReferenceSourceFlow, SourceID: draft.FlowID, Name: name,
				Version: int(draft.Revision), State: ReferenceStateDraft, Path: found.path,
				JumpURL: flowJumpURL(draft.FlowID, found.nodeID, found.field, found.path),
				Reason:  "流程共享草稿引用，发布前需确认字段仍可用",
			})
		}
	}
	var versions []model.FlowDesignVersion
	if err := db.Where("flow_id IN ?", flowIDs).Order("flow_id asc, version_no asc").Find(&versions).Error; err != nil {
		return err
	}
	for _, version := range versions {
		refs := append(scanFlowMetadataReferences(version.FormJSON, version.FillJSON, version.FlowJSON), liveFormBindings(version.FormJSON)...)
		for _, found := range refs {
			if !matches(found.field) {
				continue
			}
			fieldID := int64(0)
			if item, ok := fieldByName[found.field]; ok {
				fieldID = item.ID
			}
			acc.add(EntityReference{
				EntityID: fieldIDOwnerID(fieldByName, found.field),
				FieldID:  fieldID,
				Field:    found.field,
				Source:   ReferenceSourceFlow,
				SourceID: version.FlowID,
				Name:     version.Name,
				Version:  version.VersionNo,
				State:    ReferenceStateHistory,
				Path:     found.path,
				JumpURL:  flowJumpURL(version.FlowID, found.nodeID, found.field, found.path),
				Blocking: false,
				Reason:   "历史版本只读保留引用与字段映射",
			})
		}
	}
	return nil
}

func unfinishedInstances(db *gorm.DB, entityID int64) *gorm.DB {
	return db.Model(&model.FlowInstance{}).Where("entity_id = ? AND status IN ?", entityID,
		[]int{model.FlowInstanceStatusRunning, model.FlowInstanceStatusDraft, model.FlowInstanceStatusRejected})
}

func collectInstanceReferences(
	db *gorm.DB,
	e *model.Entity,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	var instances []model.FlowInstance
	if err := unfinishedInstances(db, e.ID).
		Order("id asc").Find(&instances).Error; err != nil {
		return err
	}
	for _, instance := range instances {
		refs, err := scanDefinitionReferences(
			instance.FormSnapshotJSON, instance.FillSnapshotJSON, instance.FlowSnapshotJSON, true,
		)
		if err != nil {
			return fmt.Errorf("在途实例 %d：%w", instance.ID, err)
		}
		for _, found := range refs {
			if !matches(found.field) {
				continue
			}
			fieldID := int64(0)
			if item, ok := fieldByName[found.field]; ok {
				fieldID = item.ID
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  fieldID,
				Field:    found.field,
				Source:   ReferenceSourceFlowInstance,
				SourceID: instance.ID,
				Name:     instance.Title,
				Version:  instance.Version,
				State:    ReferenceStateOnline,
				Path:     found.path,
				JumpURL:  instanceJumpURL(instance.ID, found.field),
				Blocking: true,
				Reason:   "在途实例仍可能读写该字段",
			})
		}
	}
	return nil
}

func fieldIDOwnerID(fieldByName map[string]model.EntityField, field string) int64 {
	if item, ok := fieldByName[field]; ok {
		return item.EntityID
	}
	return 0
}

func flowReferenceReason(state ReferenceState) string {
	switch state {
	case ReferenceStateOnline:
		return "线上流程依赖该字段"
	case ReferenceStateDraft:
		return "草稿流程需要先修复引用"
	default:
		return "历史版本只读保留引用与字段映射"
	}
}

type metadataFieldRef struct {
	field  string
	nodeID string
	path   string
}

var metadataFieldKeys = map[string]struct{}{
	"field":                 {},
	"fieldId":               {},
	"field_id":              {},
	"fieldKey":              {},
	"formDeptFieldId":       {},
	"form_dept_field_id":    {},
	"requiredFields":        {},
	"formMemberFieldIds":    {},
	"form_member_field_ids": {},
	"target":                {},
	"right_field":           {},
	"rightField":            {},
	"left_field":            {},
	"leftField":             {},
	"lookup_field":          {},
	"lookupField":           {},
	"sourceField":           {},
	"sourceFieldId":         {},
	"source_field":          {},
	"source_field_id":       {},
	"targetField":           {},
	"targetFieldId":         {},
	"target_field":          {},
	"target_field_id":       {},
}

// IsMetadataFieldKey 判断元数据键是否直接承载字段编码。
func IsMetadataFieldKey(key string) bool {
	_, exists := metadataFieldKeys[key]
	return exists
}

func liveFormBindings(form map[string]any) []metadataFieldRef {
	var result []metadataFieldRef
	var walk func(any, string)
	walk = func(value any, path string) {
		switch current := value.(type) {
		case []any:
			for i, rule := range current {
				walk(rule, fmt.Sprintf("%s[%d]", path, i))
			}
		case []map[string]any:
			for i, rule := range current {
				walk(rule, fmt.Sprintf("%s[%d]", path, i))
			}
		case model.JSONArray:
			walk([]map[string]any(current), path)
		case model.JSONObject:
			walk(map[string]any(current), path)
		case map[string]any:
			if field := stringValue(current["field"]); field != "" {
				result = append(result, metadataFieldRef{field: field, path: path + ".field"})
			}
			props, _ := current["props"].(map[string]any)
			kind := stringValue(props["formFieldType"])
			if kind == "" {
				kind = stringValue(current["type"])
			}
			switch strings.ToLower(kind) {
			case "subform", "masterdetail", "master_detail", "formlink":
				return
			}
			walk(current["children"], path+".children")
		}
	}
	walk(form["rule"], "form_json.rule")
	return result
}

func scanFlowMetadataReferences(
	formJSON map[string]any,
	fillJSON map[string]any,
	flowJSON []map[string]any,
) []metadataFieldRef {
	scan := metadataScanner{}
	scan.walk(formJSON, "form_json")
	return scan.remainingFlowRefs(fillJSON, flowJSON)
}

// 草稿和历史版本保留可解析的引用，只有线上设计与在途快照解析失败才阻断写入。
func scanDefinitionReferences(form, fill map[string]any, nodes []map[string]any, blocking bool) ([]metadataFieldRef, error) {
	scan := metadataScanner{}
	scan.walk(form, "form_json")
	if blocking && scan.formulaError != nil {
		return nil, scan.formulaError
	}
	return append(scan.remainingFlowRefs(fill, nodes), liveFormBindings(form)...), nil
}

type metadataScanner struct {
	refs         []metadataFieldRef
	formulaError error
}

func (scan *metadataScanner) remainingFlowRefs(fillJSON map[string]any, flowJSON []map[string]any) []metadataFieldRef {
	out := append(scan.refs, scanMetadataFieldRefs(fillJSON, "fill_json")...)
	for index, node := range flowJSON {
		nodeID := stringValue(node["nodeId"])
		refs := scanMetadataFieldRefs(node, fmt.Sprintf("flow_json[%d]", index))
		for i := range refs {
			refs[i].nodeID = nodeID
		}
		out = append(out, refs...)
	}
	return dedupeMetadataFieldRefs(out)
}

func scanMetadataFieldRefs(value any, prefix string) []metadataFieldRef {
	scan := metadataScanner{}
	scan.walk(value, prefix)
	return dedupeMetadataFieldRefs(scan.refs)
}

func (scan *metadataScanner) expression(expression, path string) {
	deps, err := formula.Dependencies(expression)
	if err != nil {
		if scan.formulaError == nil {
			scan.formulaError = fmt.Errorf("%w：%s 公式依赖无法解析", ErrValidateFailed, path)
		}
		return
	}
	for _, field := range deps {
		scan.refs = append(scan.refs, metadataFieldRef{field: field, path: path})
	}
}

func (scan *metadataScanner) walk(value any, path string) {
	switch current := value.(type) {
	case model.JSONObject:
		scan.walk(map[string]any(current), path)
	case model.JSONArray:
		scan.walk([]map[string]any(current), path)
	case map[string]any:
		for key, child := range current {
			childPath := key
			if path != "" {
				childPath = path + "." + key
			}
			if key == "expression" || key == "formula" && strings.HasPrefix(path, "form_json.rule[") {
				if expression := stringValue(child); expression != "" {
					scan.expression(expression, childPath)
				}
			}
			if key == "record_ref" && strings.HasSuffix(path, ".updateConfig") {
				if field, ok := strings.CutPrefix(stringValue(child), "field:"); ok && field != "" {
					scan.refs = append(scan.refs, metadataFieldRef{field: field, path: childPath})
				}
			}
			if _, isFieldKey := metadataFieldKeys[key]; isFieldKey && !(key == "source_field" && strings.HasSuffix(path, ".reference")) {
				for _, field := range stringValues(child) {
					scan.refs = append(scan.refs, metadataFieldRef{field: field, path: childPath})
				}
			}
			if key == "copyerConditionConfig" {
				if config, ok := child.(map[string]any); ok {
					for _, field := range stringValues(config["fields"]) {
						scan.refs = append(scan.refs, metadataFieldRef{
							field: field, path: childPath + ".fields",
						})
					}
					values, _ := config["values"].(map[string]any)
					keys := make([]string, 0, len(values))
					for field := range values {
						keys = append(keys, field)
					}
					sort.Strings(keys)
					for _, field := range keys {
						scan.refs = append(scan.refs, metadataFieldRef{
							field: field,
							path:  childPath + ".values." + field,
						})
					}
				}
			}
			scan.walk(child, childPath)
		}
	case []any:
		for index, child := range current {
			scan.walk(child, fmt.Sprintf("%s[%d]", path, index))
		}
	case []string:
		for index, child := range current {
			scan.walk(child, fmt.Sprintf("%s[%d]", path, index))
		}
	case []map[string]any:
		for index, child := range current {
			scan.walk(child, fmt.Sprintf("%s[%d]", path, index))
		}
	}
}

func stringValues(value any) []string {
	switch current := value.(type) {
	case string:
		if strings.TrimSpace(current) == "" {
			return nil
		}
		return []string{strings.TrimSpace(current)}
	case []string:
		out := make([]string, 0, len(current))
		for _, item := range current {
			if strings.TrimSpace(item) != "" {
				out = append(out, strings.TrimSpace(item))
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(current))
		for _, item := range current {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
		return out
	default:
		return nil
	}
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

func dedupeMetadataFieldRefs(items []metadataFieldRef) []metadataFieldRef {
	seen := make(map[string]struct{}, len(items))
	out := make([]metadataFieldRef, 0, len(items))
	for _, item := range items {
		// 控件自身的字段绑定由 liveFormBindings 处理，不能过滤 props 里的条件字段。
		if item.field == "" || strings.HasPrefix(item.path, "form_json.rule[") &&
			strings.HasSuffix(item.path, "].field") && !strings.Contains(item.path, ".props.") {
			continue
		}
		key := item.field + "\x00" + item.path
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func flowJumpURL(flowID int64, nodeID, field, path string) string {
	step := "2"
	if strings.HasPrefix(path, "form_json") {
		step = "0"
	} else if strings.HasPrefix(path, "fill_json") {
		step = "1"
	}
	parts := []string{"step=" + step, "field=" + url.QueryEscape(field), "property=" + url.QueryEscape(path)}
	if nodeID != "" {
		parts = append([]string{"node=" + url.QueryEscape(nodeID)}, parts...)
	}
	return fmt.Sprintf("/admin/flows/%d?%s", flowID, strings.Join(parts, "&"))
}

func instanceJumpURL(instanceID int64, field string) string {
	return fmt.Sprintf("/app/instances/%d?field=%s", instanceID, url.QueryEscape(field))
}

func collectViewReferences(
	db *gorm.DB,
	e *model.Entity,
	fieldByName map[string]model.EntityField,
	matches func(string) bool,
	acc *referenceAccumulator,
) error {
	var views []model.EntityView
	if err := db.Session(&gorm.Session{NewDB: true}).
		Where("entity_id = ?", e.ID).
		Order("id asc").
		Find(&views).Error; err != nil {
		return err
	}
	for _, view := range views {
		config, err := decodeViewConfig(view.ConfigJSON)
		if err != nil {
			continue
		}
		usages := make(map[string][]string)
		order := make([]string, 0)
		addUsage := func(field, path string) {
			if field == "" || !matches(field) {
				return
			}
			for _, existing := range usages[field] {
				if existing == path {
					return
				}
			}
			if _, exists := usages[field]; !exists {
				order = append(order, field)
			}
			usages[field] = append(usages[field], path)
		}
		for _, field := range config.Fields {
			addUsage(field, "fields")
		}
		for groupIndex, group := range config.FilterGroups {
			for filterIndex, filter := range group.Filters {
				addUsage(
					filter.Field,
					fmt.Sprintf("filter_groups[%d].filters[%d]", groupIndex, filterIndex),
				)
			}
		}
		for sortIndex, item := range config.Sorts {
			addUsage(item.Field, fmt.Sprintf("sorts[%d]", sortIndex))
		}
		for groupIndex, field := range config.GroupBy {
			addUsage(field, fmt.Sprintf("group_by[%d]", groupIndex))
		}
		if config.Kanban != nil {
			addUsage(config.Kanban.Field, "kanban.field")
		}
		if config.Calendar != nil {
			addUsage(config.Calendar.DateField, "calendar.date_field")
		}
		for _, field := range order {
			fieldID := int64(0)
			if meta, ok := fieldByName[field]; ok {
				fieldID = meta.ID
			}
			jumpURL := ""
			reason := "停用后该个人视图将不可用，需视图所有者修复"
			if view.Scope == ViewScopeShared {
				jumpURL = fmt.Sprintf(
					"/admin/entities/%d?tab=layout&layoutType=list&view=%d",
					e.ID, view.ID,
				)
				reason = "停用后该共享视图将不可用，可在视图设计中修复"
			}
			acc.add(EntityReference{
				EntityID: e.ID,
				FieldID:  fieldID,
				Field:    field,
				Source:   ReferenceSourceView,
				SourceID: view.ID,
				Name:     view.Name,
				State:    ReferenceStateOnline,
				Path:     "config_json: " + strings.Join(usages[field], "、"),
				JumpURL:  jumpURL,
				Blocking: false,
				Reason:   reason,
			})
		}
	}
	return nil
}

func ensureFieldDisableAllowed(tx *gorm.DB, field *model.EntityField) error {
	uniqueName, err := uniqueRuleReferencedByField(tx, field.EntityID, field.Field)
	if err != nil {
		return err
	}
	if uniqueName != "" {
		return fmt.Errorf("%w：%s（唯一规则 %s）", ErrFieldInUse, field.Field, uniqueName)
	}
	result, err := CollectEntityReferences(tx, field.EntityID, field.Field)
	if err != nil {
		return err
	}
	for _, ref := range result.References {
		if ref.Blocking &&
			!(ref.Source == ReferenceSourceRelation && ref.Path == "field_id") {
			return fmt.Errorf("%w：%s（%s）", ErrFieldInUse, field.Field, ref.Name)
		}
	}
	return nil
}

func ensureFieldRelationChangeAllowed(tx *gorm.DB, field *model.EntityField) error {
	result, err := CollectEntityReferences(tx, field.EntityID, field.Field)
	if err != nil {
		return err
	}
	for _, ref := range result.References {
		if ref.Blocking &&
			(ref.Source == ReferenceSourceFlow ||
				ref.Source == ReferenceSourceAutomation ||
				ref.Source == ReferenceSourceFlowInstance ||
				ref.Source == ReferenceSourceAggregate) {
			return fmt.Errorf("%w：%s（%s）", ErrFieldInUse, field.Field, ref.Name)
		}
	}
	return nil
}

func ensureEntityOfflineAllowed(tx *gorm.DB, entityID int64) error {
	result, err := CollectEntityReferences(tx, entityID, "")
	if err != nil {
		return err
	}
	var incomingRelations []model.EntityRelation
	if err := tx.Where(
		"target_entity_id = ? AND entity_id <> ?",
		entityID,
		entityID,
	).Find(&incomingRelations).Error; err != nil {
		return err
	}
	incomingRelationIDs := make(map[int64]struct{}, len(incomingRelations))
	for _, relation := range incomingRelations {
		incomingRelationIDs[relation.ID] = struct{}{}
	}
	for _, ref := range result.References {
		_, relationDependsOnEntity := incomingRelationIDs[ref.SourceID]
		if ref.Blocking && (ref.Source == ReferenceSourceFlow ||
			ref.Source == ReferenceSourceFlowInstance ||
			ref.Source == ReferenceSourceAutomation ||
			(ref.Source == ReferenceSourceRelation && relationDependsOnEntity)) {
			return fmt.Errorf("%w：%s", ErrEntityInUse, ref.Name)
		}
	}
	return nil
}

func lockField(tx *gorm.DB, fieldID int64) (*model.EntityField, error) {
	var field model.EntityField
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&field, fieldID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFieldNotFound
		}
		return nil, err
	}
	return &field, nil
}
