package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

var (
	// ErrTemplateNotFound 表示实体模板不存在。
	ErrTemplateNotFound = errors.New("实体模板不存在")
	// ErrTemplateNameConflict 表示实体模板名称已存在。
	ErrTemplateNameConflict = errors.New("实体模板名称已存在")
	// ErrTemplateSelectionInvalid 表示模板选择项或其依赖不合法。
	ErrTemplateSelectionInvalid = errors.New("实体模板选择不合法")
	// ErrTemplateInstantiateInvalid 表示模板预览存在阻断项，不能实例化。
	ErrTemplateInstantiateInvalid = errors.New("实体模板实例化检查未通过")
)

// EntityTemplateOptionSelection 限定某个选择类字段随模板复制的选项值。
type EntityTemplateOptionSelection struct {
	FieldID int64    `json:"field_id"`
	Values  []string `json:"values"`
}

// EntityTemplateSelection 选择要保存进模板的源实体配置。
type EntityTemplateSelection struct {
	FieldIDs      []int64                         `json:"field_ids"`
	Options       []EntityTemplateOptionSelection `json:"options"`
	RelationIDs   []int64                         `json:"relation_ids"`
	LayoutIDs     []int64                         `json:"layout_ids"`
	RuleKeys      []string                        `json:"rule_keys"`
	UniqueRuleIDs []int64                         `json:"unique_rule_ids"`
	ViewIDs       []int64                         `json:"view_ids"`
}

// EntityTemplateField 是可移植字段定义，不包含内部 ID、用户 ID 或时间戳。
type EntityTemplateField struct {
	Field         string           `json:"field"`
	Type          string           `json:"type"`
	Label         string           `json:"label"`
	ValidateJSON  model.JSONObject `json:"validate_json,omitempty"`
	OptionsJSON   model.JSONArray  `json:"options_json,omitempty"`
	PropsJSON     model.JSONObject `json:"props_json,omitempty"`
	FormulaJSON   model.JSONObject `json:"formula_json,omitempty"`
	DefaultSource string           `json:"default_source"`
	Sort          int              `json:"sort"`
	Status        int              `json:"status"`
	LabelsJSON    model.JSONObject `json:"labels_json,omitempty"`
	IsSystem      bool             `json:"is_system"`
}

// EntityTemplateRelation 是跨实体关系定义；外部目标在实例化时按 API 名称重新绑定。
type EntityTemplateRelation struct {
	Type                string         `json:"type"`
	Field               string         `json:"field"`
	TargetAPIName       string         `json:"target_api_name"`
	TargetEntityName    string         `json:"target_entity_name"`
	RelationName        string         `json:"relation_name"`
	InverseRelationName string         `json:"inverse_relation_name"`
	CascadeDelete       bool           `json:"cascade_delete"`
	FieldFiltersJSON    map[string]any `json:"field_filters_json,omitempty"`
	DisplayFieldsJSON   []string       `json:"display_fields_json,omitempty"`
	TitleField          string         `json:"title_field"`
	SortJSON            map[string]any `json:"sort_json,omitempty"`
	SubtableJSON        map[string]any `json:"subtable_json,omitempty"`
	WritebackJSON       map[string]any `json:"writeback_json,omitempty"`
}

// EntityTemplateLayout 是可复制的布局元数据，不包含角色或业务类型授权。
type EntityTemplateLayout struct {
	LayoutType    string         `json:"layout_type"`
	Name          string         `json:"name"`
	SchemaJSON    map[string]any `json:"schema_json"`
	SchemaVersion int            `json:"schema_version"`
	IsDefault     bool           `json:"is_default"`
}

// EntityTemplateUniqueRule 是可复制的唯一约束元数据；新实体建立自己的索引。
type EntityTemplateUniqueRule struct {
	RuleKey        string   `json:"rule_key"`
	Name           string   `json:"name"`
	Fields         []string `json:"fields"`
	IgnoreEmpty    bool     `json:"ignore_empty"`
	IgnoreCase     bool     `json:"ignore_case"`
	IncludeDeleted bool     `json:"include_deleted"`
	Enabled        bool     `json:"enabled"`
}

// EntityTemplateView 是可复制的视图查询配置，不包含所有者或角色授权。
type EntityTemplateView struct {
	Name     string           `json:"name"`
	ViewType string           `json:"view_type"`
	Config   EntityViewConfig `json:"config_json"`
}

// EntityTemplateDefinition 是实体模板的完整元数据快照。
type EntityTemplateDefinition struct {
	TitleField  string                     `json:"title_field"`
	Fields      []EntityTemplateField      `json:"fields"`
	Relations   []EntityTemplateRelation   `json:"relations"`
	Layouts     []EntityTemplateLayout     `json:"layouts"`
	Rules       []rules.Rule               `json:"rules"`
	UniqueRules []EntityTemplateUniqueRule `json:"unique_rules"`
	Views       []EntityTemplateView       `json:"views"`
}

// EntityTemplateSectionCounts 汇总模板中各类配置数量。
type EntityTemplateSectionCounts struct {
	Fields      int `json:"fields"`
	Relations   int `json:"relations"`
	Layouts     int `json:"layouts"`
	Rules       int `json:"rules"`
	UniqueRules int `json:"unique_rules"`
	Views       int `json:"views"`
}

// EntityTemplateSummary 是实体模板列表项。
type EntityTemplateSummary struct {
	ID                  int64                       `json:"id"`
	Name                string                      `json:"name"`
	Description         string                      `json:"description"`
	SourceEntityID      int64                       `json:"source_entity_id"`
	SourceEntityName    string                      `json:"source_entity_name"`
	SourceEntityAPIName string                      `json:"source_entity_api_name"`
	Revision            int                         `json:"revision"`
	Counts              EntityTemplateSectionCounts `json:"counts"`
	CreateUID           int64                       `json:"create_uid"`
	UpdateUID           int64                       `json:"update_uid"`
	CreateTime          time.Time                   `json:"create_time"`
	UpdateTime          time.Time                   `json:"update_time"`
}

// EntityTemplateDetail 是模板定义及其汇总信息。
type EntityTemplateDetail struct {
	EntityTemplateSummary
	Definition EntityTemplateDefinition `json:"definition"`
}

// EntityTemplateSaveInput 保存模板时提交的选择集。
type EntityTemplateSaveInput struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Selection   EntityTemplateSelection `json:"selection"`
}

// EntityTemplateInstantiateInput 是结构复制或模板实例化入参。
type EntityTemplateInstantiateInput struct {
	Name            string            `json:"name"`
	APIName         string            `json:"api_name"`
	RelationTargets map[string]string `json:"relation_targets"`
}

// EntityTemplateIssue 是可定位的模板实例化问题。
type EntityTemplateIssue struct {
	Code    string `json:"code"`
	Section string `json:"section"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// EntityTemplateRelationTarget 描述一个需要重新绑定的外部关系目标。
type EntityTemplateRelationTarget struct {
	SourceAPIName string `json:"source_api_name"`
	SourceName    string `json:"source_name"`
	MappedAPIName string `json:"mapped_api_name"`
	MappedName    string `json:"mapped_name"`
}

// EntityTemplatePreview 是模板实例化前的只读检查结果。
type EntityTemplatePreview struct {
	Name            string                         `json:"name"`
	APIName         string                         `json:"api_name"`
	Valid           bool                           `json:"valid"`
	Issues          []EntityTemplateIssue          `json:"issues"`
	Counts          EntityTemplateSectionCounts    `json:"counts"`
	RelationTargets []EntityTemplateRelationTarget `json:"relation_targets"`
}

// EntityTemplateInstantiationResult 是新草稿信息及本次复制配置数量；布局数量不含新建实体自带的默认布局。
type EntityTemplateInstantiationResult struct {
	EntityID        int64  `json:"entity_id"`
	EntityName      string `json:"entity_name"`
	EntityAPIName   string `json:"entity_api_name"`
	Status          int    `json:"status"`
	FieldCount      int    `json:"field_count"`
	RelationCount   int    `json:"relation_count"`
	LayoutCount     int    `json:"layout_count"`
	RuleCount       int    `json:"rule_count"`
	UniqueRuleCount int    `json:"unique_rule_count"`
	ViewCount       int    `json:"view_count"`
}

type templateInstantiationPlan struct {
	Definition     EntityTemplateDefinition
	ResolvedTarget map[string]int64
}

// ListEntityTemplates 返回全部实体模板汇总。
func ListEntityTemplates(db *gorm.DB) ([]EntityTemplateSummary, error) {
	var records []model.EntityTemplate
	if err := db.Order("update_time desc, id desc").Find(&records).Error; err != nil {
		return nil, err
	}
	result := make([]EntityTemplateSummary, 0, len(records))
	for index := range records {
		summary, err := entityTemplateSummary(db, &records[index])
		if err != nil {
			return nil, err
		}
		result = append(result, summary)
	}
	return result, nil
}

// GetEntityTemplate 返回模板完整定义。
func GetEntityTemplate(db *gorm.DB, templateID int64) (*EntityTemplateDetail, error) {
	record, err := loadEntityTemplate(db, templateID)
	if err != nil {
		return nil, err
	}
	summary, err := entityTemplateSummary(db, record)
	if err != nil {
		return nil, err
	}
	definition, err := decodeEntityTemplateDefinition(record.DefinitionJSON)
	if err != nil {
		return nil, err
	}
	return &EntityTemplateDetail{
		EntityTemplateSummary: summary,
		Definition:            definition,
	}, nil
}

// SaveEntityTemplate 从源实体保存可复用配置；不复制业务数据、发布状态或角色授权。
func SaveEntityTemplate(
	db *gorm.DB,
	uid, entityID int64,
	input EntityTemplateSaveInput,
) (*EntityTemplateDetail, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 128 {
		return nil, fmt.Errorf("%w：模板名称不能为空且不能超过 128 个字符", ErrTemplateSelectionInvalid)
	}
	if utf8.RuneCountInString(input.Description) > 500 {
		return nil, fmt.Errorf("%w：模板说明不能超过 500 个字符", ErrTemplateSelectionInvalid)
	}
	var saved model.EntityTemplate
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(
			`SELECT pg_advisory_xact_lock(hashtext(?))`,
			"entity_template:"+input.Name,
		).Error; err != nil {
			return err
		}
		var duplicate int64
		if err := tx.Model(&model.EntityTemplate{}).
			Where("name = ?", input.Name).Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			return ErrTemplateNameConflict
		}
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		definition, err := buildEntityTemplateDefinition(tx, entityID, input.Selection)
		if err != nil {
			return err
		}
		if issues := validateEntityTemplateDefinition(definition); len(issues) > 0 {
			return fmt.Errorf(
				"%w：%s",
				ErrTemplateSelectionInvalid,
				issues[0].Message,
			)
		}
		encoded, err := json.Marshal(definition)
		if err != nil {
			return err
		}
		definitionJSON := model.JSONObject{}
		if err := jsoncodec.Unmarshal(encoded, &definitionJSON); err != nil {
			return err
		}
		saved = model.EntityTemplate{
			Name:           input.Name,
			Description:    input.Description,
			SourceEntityID: entityID,
			Revision:       1,
			DefinitionJSON: definitionJSON,
			CreateUID:      uid,
			UpdateUID:      uid,
		}
		if err := tx.Create(&saved).Error; err != nil {
			return err
		}
		tableName := model.EntityTemplate{}.TableName()
		auditFields := []struct {
			name  string
			value string
		}{
			{name: "name", value: saved.Name},
			{name: "description", value: saved.Description},
			{name: "definition_json", value: string(encoded)},
		}
		for _, field := range auditFields {
			if err := audit.Record(
				tx, tableName, saved.ID, model.LogEventAdd,
				field.name, "", field.value, uid,
			); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetEntityTemplate(db, saved.ID)
}

// DeleteEntityTemplate 删除模板；已经生成的实体不受影响。
func DeleteEntityTemplate(db *gorm.DB, uid, templateID int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		record, err := loadEntityTemplate(tx, templateID)
		if err != nil {
			return err
		}
		if err := tx.Delete(&record).Error; err != nil {
			return err
		}
		return audit.Record(
			tx,
			model.EntityTemplate{}.TableName(),
			record.ID,
			model.LogEventDelete,
			"name",
			record.Name,
			"",
			uid,
		)
	})
}

// PreviewEntityTemplateInstantiation 只读检查模板依赖和目标实体编码冲突。
func PreviewEntityTemplateInstantiation(
	db *gorm.DB,
	templateID int64,
	input EntityTemplateInstantiateInput,
) (*EntityTemplatePreview, error) {
	var preview *EntityTemplatePreview
	err := db.Transaction(func(tx *gorm.DB) error {
		record, err := loadEntityTemplate(tx, templateID)
		if err != nil {
			return err
		}
		definition, err := decodeEntityTemplateDefinition(record.DefinitionJSON)
		if err != nil {
			return err
		}
		preview, _, err = planEntityTemplateInstantiation(tx, definition, input)
		return err
	})
	return preview, err
}

// InstantiateEntityTemplate 在一个事务内生成新草稿实体及所选配置。
func InstantiateEntityTemplate(
	db *gorm.DB,
	uid, templateID int64,
	input EntityTemplateInstantiateInput,
) (*EntityTemplateInstantiationResult, error) {
	var result *EntityTemplateInstantiationResult
	err := db.Transaction(func(tx *gorm.DB) error {
		record, err := loadEntityTemplate(tx, templateID)
		if err != nil {
			return err
		}
		definition, err := decodeEntityTemplateDefinition(record.DefinitionJSON)
		if err != nil {
			return err
		}
		if err := lockEntityAPIName(tx, input.APIName); err != nil {
			return err
		}
		preview, plan, err := planEntityTemplateInstantiation(tx, definition, input)
		if err != nil {
			return err
		}
		if !preview.Valid {
			return fmt.Errorf(
				"%w：%s",
				ErrTemplateInstantiateInvalid,
				templateIssueMessages(preview.Issues),
			)
		}
		created, err := instantiateTemplateDefinition(tx, uid, plan, input)
		if err != nil {
			return err
		}
		result = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// PreviewEntityStructureCopy 预览复制完整实体结构时需要的目标绑定。
func PreviewEntityStructureCopy(
	db *gorm.DB,
	entityID int64,
	input EntityTemplateInstantiateInput,
) (*EntityTemplatePreview, error) {
	var preview *EntityTemplatePreview
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		selection, err := allEntityTemplateSelection(tx, entityID)
		if err != nil {
			return err
		}
		definition, err := buildEntityTemplateDefinition(tx, entityID, selection)
		if err != nil {
			return err
		}
		preview, _, err = planEntityTemplateInstantiation(tx, definition, input)
		return err
	})
	return preview, err
}

// CopyEntityStructure 复制完整实体结构并生成新草稿，不复制记录、发布状态或角色授权。
func CopyEntityStructure(
	db *gorm.DB,
	uid, entityID int64,
	input EntityTemplateInstantiateInput,
) (*EntityTemplateInstantiationResult, error) {
	var result *EntityTemplateInstantiationResult
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		selection, err := allEntityTemplateSelection(tx, entityID)
		if err != nil {
			return err
		}
		definition, err := buildEntityTemplateDefinition(tx, entityID, selection)
		if err != nil {
			return err
		}
		if err := lockEntityAPIName(tx, input.APIName); err != nil {
			return err
		}
		preview, plan, err := planEntityTemplateInstantiation(tx, definition, input)
		if err != nil {
			return err
		}
		if !preview.Valid {
			return fmt.Errorf(
				"%w：%s",
				ErrTemplateInstantiateInvalid,
				templateIssueMessages(preview.Issues),
			)
		}
		created, err := instantiateTemplateDefinition(tx, uid, plan, input)
		if err != nil {
			return err
		}
		result = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func loadEntityTemplate(db *gorm.DB, templateID int64) (*model.EntityTemplate, error) {
	var record model.EntityTemplate
	if err := db.First(&record, templateID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTemplateNotFound
		}
		return nil, err
	}
	return &record, nil
}

func entityTemplateSummary(
	db *gorm.DB,
	record *model.EntityTemplate,
) (EntityTemplateSummary, error) {
	var source model.Entity
	if err := db.Select("id", "name", "api_name").First(&source, record.SourceEntityID).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return EntityTemplateSummary{}, err
		}
	}
	definition, err := decodeEntityTemplateDefinition(record.DefinitionJSON)
	if err != nil {
		return EntityTemplateSummary{}, err
	}
	return EntityTemplateSummary{
		ID:                  record.ID,
		Name:                record.Name,
		Description:         record.Description,
		SourceEntityID:      record.SourceEntityID,
		SourceEntityName:    source.Name,
		SourceEntityAPIName: source.APIName,
		Revision:            record.Revision,
		Counts:              entityTemplateCounts(definition),
		CreateUID:           record.CreateUID,
		UpdateUID:           record.UpdateUID,
		CreateTime:          record.CreateTime,
		UpdateTime:          record.UpdateTime,
	}, nil
}

func decodeEntityTemplateDefinition(value model.JSONObject) (EntityTemplateDefinition, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return EntityTemplateDefinition{}, err
	}
	var definition EntityTemplateDefinition
	if err := jsoncodec.Unmarshal(data, &definition); err != nil {
		return EntityTemplateDefinition{}, fmt.Errorf("实体模板定义损坏：%w", err)
	}
	if definition.Fields == nil {
		definition.Fields = []EntityTemplateField{}
	}
	if definition.Relations == nil {
		definition.Relations = []EntityTemplateRelation{}
	}
	if definition.Layouts == nil {
		definition.Layouts = []EntityTemplateLayout{}
	}
	if definition.Rules == nil {
		definition.Rules = []rules.Rule{}
	}
	if definition.UniqueRules == nil {
		definition.UniqueRules = []EntityTemplateUniqueRule{}
	}
	if definition.Views == nil {
		definition.Views = []EntityTemplateView{}
	}
	return definition, nil
}

func entityTemplateCounts(definition EntityTemplateDefinition) EntityTemplateSectionCounts {
	return EntityTemplateSectionCounts{
		Fields:      len(definition.Fields),
		Relations:   len(definition.Relations),
		Layouts:     len(definition.Layouts),
		Rules:       len(definition.Rules),
		UniqueRules: len(definition.UniqueRules),
		Views:       len(definition.Views),
	}
}

func buildEntityTemplateDefinition(
	db *gorm.DB,
	entityID int64,
	selection EntityTemplateSelection,
) (EntityTemplateDefinition, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return EntityTemplateDefinition{}, err
	}
	fieldIDs := int64Selection(selection.FieldIDs)
	selectedFields := make(map[int64]model.EntityField)
	for _, field := range detail.Fields {
		if _, selected := fieldIDs[field.ID]; selected {
			selectedFields[field.ID] = field
		}
	}
	for fieldID := range fieldIDs {
		if _, exists := selectedFields[fieldID]; !exists {
			return EntityTemplateDefinition{}, fmt.Errorf(
				"%w：字段 %d 不属于源实体", ErrTemplateSelectionInvalid, fieldID,
			)
		}
	}
	optionSelections := make(map[int64]map[string]struct{}, len(selection.Options))
	for _, option := range selection.Options {
		if _, selected := fieldIDs[option.FieldID]; !selected {
			return EntityTemplateDefinition{}, fmt.Errorf(
				"%w：选项所属字段 %d 未被选择", ErrTemplateSelectionInvalid, option.FieldID,
			)
		}
		values := make(map[string]struct{}, len(option.Values))
		for _, value := range option.Values {
			values[strings.TrimSpace(value)] = struct{}{}
		}
		optionSelections[option.FieldID] = values
	}
	definition := EntityTemplateDefinition{
		TitleField:  detail.Entity.TitleField,
		Fields:      make([]EntityTemplateField, 0, len(selectedFields)),
		Relations:   []EntityTemplateRelation{},
		Layouts:     []EntityTemplateLayout{},
		Rules:       []rules.Rule{},
		UniqueRules: []EntityTemplateUniqueRule{},
		Views:       []EntityTemplateView{},
	}
	selectedFieldCodes := map[string]struct{}{"title": {}}
	for _, field := range detail.Fields {
		if _, selected := selectedFields[field.ID]; !selected {
			continue
		}
		options := append(model.JSONArray{}, field.OptionsJSON...)
		if allowed, restricted := optionSelections[field.ID]; restricted {
			filtered := make(model.JSONArray, 0, len(options))
			for _, option := range options {
				if _, keep := allowed[templateOptionValue(option["value"])]; keep {
					filtered = append(filtered, option)
				}
			}
			if len(filtered) != len(allowed) {
				return EntityTemplateDefinition{}, fmt.Errorf(
					"%w：字段 %s 选择了不存在的选项", ErrTemplateSelectionInvalid, field.Field,
				)
			}
			options = filtered
		}
		selectedFieldCodes[field.Field] = struct{}{}
		definition.Fields = append(definition.Fields, EntityTemplateField{
			Field:         field.Field,
			Type:          field.Type,
			Label:         field.Label,
			ValidateJSON:  cloneJSONObject(field.ValidateJSON),
			OptionsJSON:   options,
			PropsJSON:     cloneJSONObject(field.PropsJSON),
			FormulaJSON:   cloneJSONObject(field.FormulaJSON),
			DefaultSource: field.DefaultSource,
			Sort:          field.Sort,
			Status:        field.Status,
			LabelsJSON:    cloneJSONObject(field.LabelsJSON),
			IsSystem:      field.IsSystem,
		})
	}
	if _, selected := selectedFieldCodes[detail.Entity.TitleField]; selected {
		definition.TitleField = detail.Entity.TitleField
	} else {
		definition.TitleField = "title"
	}
	sort.SliceStable(definition.Fields, func(i, j int) bool {
		if definition.Fields[i].Sort == definition.Fields[j].Sort {
			return definition.Fields[i].Field < definition.Fields[j].Field
		}
		return definition.Fields[i].Sort < definition.Fields[j].Sort
	})

	relationIDs := int64Selection(selection.RelationIDs)
	for _, relation := range detail.Relations {
		if _, selected := relationIDs[relation.ID]; !selected {
			continue
		}
		field, exists := selectedFields[relation.FieldID]
		if !exists {
			return EntityTemplateDefinition{}, fmt.Errorf(
				"%w：关系 %s 依赖的字段未选择", ErrTemplateSelectionInvalid, relation.RelationName,
			)
		}
		var target model.Entity
		if err := db.Select("id", "name", "api_name").First(&target, relation.TargetEntityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return EntityTemplateDefinition{}, fmt.Errorf(
					"%w：关系 %s 的目标实体不存在", ErrTemplateSelectionInvalid, relation.RelationName,
				)
			}
			return EntityTemplateDefinition{}, err
		}
		definition.Relations = append(definition.Relations, EntityTemplateRelation{
			Type:                relation.Type,
			Field:               field.Field,
			TargetAPIName:       target.APIName,
			TargetEntityName:    target.Name,
			RelationName:        relation.RelationName,
			InverseRelationName: relation.InverseRelationName,
			CascadeDelete:       relation.CascadeDelete,
			FieldFiltersJSON:    cloneMap(relation.FieldFiltersJSON),
			DisplayFieldsJSON:   append([]string{}, relation.DisplayFieldsJSON...),
			TitleField:          relation.TitleField,
			SortJSON:            cloneMap(relation.SortJSON),
			SubtableJSON:        cloneMap(relation.SubtableJSON),
			WritebackJSON:       cloneMap(relation.WritebackJSON),
		})
	}
	if len(relationIDs) > 0 {
		found := make(map[int64]struct{}, len(definition.Relations))
		for _, relation := range detail.Relations {
			found[relation.ID] = struct{}{}
		}
		for relationID := range relationIDs {
			if _, exists := found[relationID]; !exists {
				return EntityTemplateDefinition{}, fmt.Errorf(
					"%w：关系 %d 不属于源实体", ErrTemplateSelectionInvalid, relationID,
				)
			}
		}
	}

	layoutIDs := int64Selection(selection.LayoutIDs)
	for _, layout := range detail.Layouts {
		if _, selected := layoutIDs[layout.ID]; !selected {
			continue
		}
		definition.Layouts = append(definition.Layouts, EntityTemplateLayout{
			LayoutType:    layout.LayoutType,
			Name:          layout.Name,
			SchemaJSON:    cloneMap(layout.SchemaJSON),
			SchemaVersion: layout.SchemaVersion,
			IsDefault:     layout.IsDefault,
		})
	}
	if len(layoutIDs) > 0 {
		found := make(map[int64]struct{}, len(detail.Layouts))
		for _, layout := range detail.Layouts {
			found[layout.ID] = struct{}{}
		}
		for layoutID := range layoutIDs {
			if _, exists := found[layoutID]; !exists {
				return EntityTemplateDefinition{}, fmt.Errorf(
					"%w：布局 %d 不属于源实体", ErrTemplateSelectionInvalid, layoutID,
				)
			}
		}
	}

	ruleKeys := stringSelection(selection.RuleKeys)
	sourceRules, err := loadEntityRules(db, entityID)
	if err != nil {
		return EntityTemplateDefinition{}, err
	}
	foundRuleKeys := make(map[string]struct{}, len(sourceRules))
	for _, rule := range sourceRules {
		foundRuleKeys[rule.ID] = struct{}{}
		if _, selected := ruleKeys[rule.ID]; selected {
			definition.Rules = append(definition.Rules, rule)
		}
	}
	for ruleKey := range ruleKeys {
		if _, exists := foundRuleKeys[ruleKey]; !exists {
			return EntityTemplateDefinition{}, fmt.Errorf(
				"%w：规则 %s 不属于源实体", ErrTemplateSelectionInvalid, ruleKey,
			)
		}
	}

	uniqueRuleIDs := int64Selection(selection.UniqueRuleIDs)
	sourceUniqueRules, err := ListUniqueRules(db, entityID)
	if err != nil {
		return EntityTemplateDefinition{}, err
	}
	for _, rule := range sourceUniqueRules {
		if _, selected := uniqueRuleIDs[rule.ID]; !selected {
			continue
		}
		definition.UniqueRules = append(definition.UniqueRules, EntityTemplateUniqueRule{
			RuleKey:        rule.RuleKey,
			Name:           rule.Name,
			Fields:         append([]string{}, rule.FieldsJSON...),
			IgnoreEmpty:    rule.IgnoreEmpty,
			IgnoreCase:     rule.IgnoreCase,
			IncludeDeleted: rule.IncludeDeleted,
			Enabled:        rule.Enabled,
		})
	}
	if len(uniqueRuleIDs) > 0 {
		found := make(map[int64]struct{}, len(sourceUniqueRules))
		for _, rule := range sourceUniqueRules {
			found[rule.ID] = struct{}{}
		}
		for ruleID := range uniqueRuleIDs {
			if _, exists := found[ruleID]; !exists {
				return EntityTemplateDefinition{}, fmt.Errorf(
					"%w：唯一规则 %d 不属于源实体", ErrTemplateSelectionInvalid, ruleID,
				)
			}
		}
	}

	viewIDs := int64Selection(selection.ViewIDs)
	var sourceViews []model.EntityView
	if len(viewIDs) > 0 {
		if err := db.Where(
			"entity_id = ? AND scope = ?", entityID, ViewScopeShared,
		).Order("id asc").Find(&sourceViews).Error; err != nil {
			return EntityTemplateDefinition{}, err
		}
	}
	foundViews := make(map[int64]struct{}, len(sourceViews))
	for _, view := range sourceViews {
		foundViews[view.ID] = struct{}{}
		if _, selected := viewIDs[view.ID]; !selected {
			continue
		}
		config, err := decodeViewConfig(view.ConfigJSON)
		if err != nil {
			return EntityTemplateDefinition{}, err
		}
		definition.Views = append(definition.Views, EntityTemplateView{
			Name:     view.Name,
			ViewType: view.ViewType,
			Config:   config,
		})
	}
	for viewID := range viewIDs {
		if _, exists := foundViews[viewID]; !exists {
			return EntityTemplateDefinition{}, fmt.Errorf(
				"%w：视图 %d 不存在或不是共享视图", ErrTemplateSelectionInvalid, viewID,
			)
		}
	}
	counts := entityTemplateCounts(definition)
	if counts.Fields+counts.Relations+counts.Layouts+counts.Rules+
		counts.UniqueRules+counts.Views == 0 {
		return EntityTemplateDefinition{}, fmt.Errorf(
			"%w：至少选择一个字段、关系、布局、规则或视图", ErrTemplateSelectionInvalid,
		)
	}
	return definition, nil
}

func allEntityTemplateSelection(
	db *gorm.DB,
	entityID int64,
) (EntityTemplateSelection, error) {
	selection := EntityTemplateSelection{
		FieldIDs:      []int64{},
		Options:       []EntityTemplateOptionSelection{},
		RelationIDs:   []int64{},
		LayoutIDs:     []int64{},
		RuleKeys:      []string{},
		UniqueRuleIDs: []int64{},
		ViewIDs:       []int64{},
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return selection, err
	}
	for _, field := range detail.Fields {
		selection.FieldIDs = append(selection.FieldIDs, field.ID)
	}
	for _, relation := range detail.Relations {
		selection.RelationIDs = append(selection.RelationIDs, relation.ID)
	}
	for _, layout := range detail.Layouts {
		selection.LayoutIDs = append(selection.LayoutIDs, layout.ID)
	}
	sourceRules, err := loadEntityRules(db, entityID)
	if err != nil {
		return selection, err
	}
	for _, rule := range sourceRules {
		selection.RuleKeys = append(selection.RuleKeys, rule.ID)
	}
	sourceUniqueRules, err := ListUniqueRules(db, entityID)
	if err != nil {
		return selection, err
	}
	for _, rule := range sourceUniqueRules {
		selection.UniqueRuleIDs = append(selection.UniqueRuleIDs, rule.ID)
	}
	var views []model.EntityView
	if err := db.Where(
		"entity_id = ? AND scope = ?", entityID, ViewScopeShared,
	).Order("id asc").Find(&views).Error; err != nil {
		return selection, err
	}
	for _, view := range views {
		selection.ViewIDs = append(selection.ViewIDs, view.ID)
	}
	return selection, nil
}

func validateEntityTemplateDefinition(
	definition EntityTemplateDefinition,
) []EntityTemplateIssue {
	issues := make([]EntityTemplateIssue, 0)
	fields := make(map[string]EntityTemplateField, len(definition.Fields))
	modelFields := make([]model.EntityField, 0, len(definition.Fields))
	for _, field := range definition.Fields {
		if _, duplicate := fields[field.Field]; duplicate {
			issues = append(issues, templateIssue(
				"field.code_duplicate", "fields", "fields."+field.Field,
				fmt.Sprintf("字段编码 %s 重复", field.Field),
			))
			continue
		}
		fields[field.Field] = field
		modelField := templateFieldModel(field)
		modelFields = append(modelFields, modelField)
		relation := (*RelationInput)(nil)
		if field.Type == "lookup" || field.Type == "masterDetail" {
			relation = &RelationInput{TargetEntityID: 1}
		}
		if err := validateFieldInputBasics(FieldInput{
			Field:         field.Field,
			Type:          field.Type,
			Label:         field.Label,
			ValidateJSON:  map[string]any(field.ValidateJSON),
			OptionsJSON:   []map[string]any(field.OptionsJSON),
			PropsJSON:     map[string]any(field.PropsJSON),
			FormulaJSON:   map[string]any(field.FormulaJSON),
			DefaultSource: field.DefaultSource,
			Relation:      relation,
		}); err != nil {
			issues = append(issues, templateIssue(
				"field.invalid", "fields", "fields."+field.Field, err.Error(),
			))
		}
	}
	fields["title"] = EntityTemplateField{Field: "title", Type: "input", Label: "标题"}
	relationFields := make(map[string]struct{}, len(definition.Relations))
	for _, relation := range definition.Relations {
		if relation.Field == "" {
			issues = append(issues, templateIssue(
				"relation.field_required", "relations", "relations",
				fmt.Sprintf("关系 %s 缺少字段", relation.RelationName),
			))
			continue
		}
		if _, exists := fields[relation.Field]; !exists {
			issues = append(issues, templateIssue(
				"relation.field_missing", "relations", "relations."+relation.Field,
				fmt.Sprintf("关系 %s 依赖字段 %s，但模板未选择该字段", relation.RelationName, relation.Field),
			))
		}
		relationFields[relation.Field] = struct{}{}
		if IsMasterDetailRelationType(relation.Type) {
			if _, err := NormalizeMasterDetailSubtableConfig(relation.SubtableJSON); err != nil {
				issues = append(issues, templateIssue(
					"relation.subtable_invalid", "relations",
					"relations."+relation.Field+".subtable_json", err.Error(),
				))
			}
		}
	}
	for _, field := range definition.Fields {
		if field.Type != "lookup" && field.Type != "masterDetail" {
			continue
		}
		if _, exists := relationFields[field.Field]; !exists {
			issues = append(issues, templateIssue(
				"relation.missing", "relations", "fields."+field.Field,
				fmt.Sprintf("关联字段 %s 缺少对应关系配置", field.Field),
			))
		}
	}
	formulaDependencies := make(map[string][]string)
	for _, field := range definition.Fields {
		modelField := templateFieldModel(field)
		_, configured, err := FieldFormula(modelField)
		if err != nil {
			issues = append(issues, templateIssue(
				"field.formula_invalid", "fields", "fields."+field.Field+".formula_json", err.Error(),
			))
			continue
		}
		if !configured {
			continue
		}
		formulaFields := append(
			append([]model.EntityField{}, modelFields...),
			model.EntityField{
				Field: "title", Type: "input", Status: model.FieldStatusEnabled,
			},
		)
		for _, issue := range validateFieldFormula(&modelField, formulaFields, true) {
			issues = append(issues, templateIssue(
				"field.formula_invalid", "fields",
				"fields."+field.Field+".formula_json", issue.Message,
			))
		}
		config, _, _ := FieldFormula(modelField)
		for _, dependency := range config.Dependencies() {
			if strings.HasPrefix(dependency, "$") || IsSystemFormulaVariable(dependency) {
				continue
			}
			if _, exists := fields[dependency]; !exists {
				issues = append(issues, templateIssue(
					"field.formula_dependency_missing", "fields",
					"fields."+field.Field+".formula_json",
					fmt.Sprintf("公式字段 %s 依赖未选择的字段 %s", field.Field, dependency),
				))
				continue
			}
			formulaDependencies[field.Field] = append(
				formulaDependencies[field.Field], dependency,
			)
		}
	}
	for _, relation := range definition.Relations {
		if _, exists := fields[relation.Field]; !exists {
			continue
		}
		for _, target := range outgoingRelationWritebackTargets(
			templateRelationModel(relation),
		) {
			if _, exists := fields[target]; exists {
				formulaDependencies[relation.Field] = append(
					formulaDependencies[relation.Field], target,
				)
			}
		}
	}
	for _, field := range definition.Fields {
		modelField := templateFieldModel(field)
		aggregate, configured, err := FieldMasterDetailAggregate(modelField)
		if err != nil {
			issues = append(issues, templateIssue(
				"field.aggregate_invalid", "fields",
				"fields."+field.Field+".props_json.aggregate", err.Error(),
			))
			continue
		}
		if !configured {
			continue
		}
		path := "fields." + field.Field + ".props_json.aggregate"
		if field.Type != "number" {
			issues = append(issues, templateIssue(
				"field.aggregate_type_invalid", "fields", path,
				fmt.Sprintf("跨行统计字段 %s 必须是 number 类型", field.Field),
			))
		}
		if !masterDetailAggregateFunctions[aggregate.Function] {
			issues = append(issues, templateIssue(
				"field.aggregate_function_invalid", "fields", path,
				"跨行统计函数只支持 sum、avg、max、min、count",
			))
		}
		if field.IsSystem || IsComputedFieldByFormula(modelField) {
			issues = append(issues, templateIssue(
				"field.aggregate_conflict", "fields", path,
				fmt.Sprintf("字段 %s 不能同时配置计算公式和跨行统计", field.Field),
			))
		}
		relationField, exists := fields[aggregate.RelationField]
		if !exists || relationField.Type != "masterDetail" ||
			relationField.Status != model.FieldStatusEnabled {
			issues = append(issues, templateIssue(
				"field.aggregate_relation_missing", "fields", path,
				fmt.Sprintf(
					"跨行统计来源字段 %s 不是模板中启用的主从字段",
					aggregate.RelationField,
				),
			))
		} else if _, relationExists := masterDetailTemplateRelationForField(
			definition.Relations, aggregate.RelationField,
		); !relationExists {
			issues = append(issues, templateIssue(
				"field.aggregate_relation_missing", "fields", path,
				fmt.Sprintf("跨行统计来源字段 %s 缺少主从关系", aggregate.RelationField),
			))
		}
		formulaDependencies[field.Field] = append(
			formulaDependencies[field.Field], aggregate.RelationField,
		)
		if aggregate.SourceField == "" && aggregate.Function != "count" {
			issues = append(issues, templateIssue(
				"field.aggregate_source_missing", "fields", path,
				fmt.Sprintf("%s 聚合必须指定 source_field", aggregate.Function),
			))
		}
	}
	if cycle := templateFieldDependencyCycle(formulaDependencies); len(cycle) > 0 {
		issues = append(issues, templateIssue(
			"field.dependency_cycle", "fields", "fields",
			"字段创建依赖存在环路："+strings.Join(cycle, " → "),
		))
	}
	for _, layout := range definition.Layouts {
		if err := validateLayoutType(layout.LayoutType); err != nil {
			issues = append(issues, templateIssue(
				"layout.type_invalid", "layouts", "layouts."+layout.Name, err.Error(),
			))
			continue
		}
		refs := layoutTemplateFieldReferences(layout.SchemaJSON)
		for _, ref := range refs {
			if _, exists := fields[ref.field]; !exists && !isDisplaySystemColumn(ref.field) {
				issues = append(issues, templateIssue(
					"layout.field_missing", "layouts",
					"layouts."+layout.Name+"."+ref.path,
					fmt.Sprintf("布局 %s 引用了未选择的字段 %s", layout.Name, ref.field),
				))
			}
		}
	}
	for _, rule := range definition.Rules {
		encoded, _ := json.Marshal(rule)
		var raw map[string]any
		if err := jsoncodec.Unmarshal(encoded, &raw); err != nil {
			issues = append(issues, templateIssue(
				"rule.invalid", "rules", "rules."+rule.ID, err.Error(),
			))
			continue
		}
		for _, ref := range scanMetadataFieldRefs(raw, "rules."+rule.ID) {
			if _, exists := fields[ref.field]; !exists {
				issues = append(issues, templateIssue(
					"rule.field_missing", "rules", ref.path,
					fmt.Sprintf("规则 %s 引用了未选择的字段 %s", rule.Name, ref.field),
				))
			}
		}
	}
	for _, rule := range definition.UniqueRules {
		if _, err := uniqueRuleFields(modelFields, rule.Fields); err != nil {
			issues = append(issues, templateIssue(
				"unique_rule.invalid", "unique_rules", "unique_rules."+rule.RuleKey, err.Error(),
			))
		}
	}
	for _, view := range definition.Views {
		refs := viewTemplateFieldReferences(view.Config)
		for _, ref := range refs {
			if _, exists := fields[ref.field]; !exists && !isDisplaySystemColumn(ref.field) {
				issues = append(issues, templateIssue(
					"view.field_missing", "views", fmt.Sprintf("views.%s.%s", view.Name, ref.path),
					fmt.Sprintf("视图 %s 引用了未选择的字段 %s", view.Name, ref.field),
				))
			}
		}
	}
	return issues
}

type templateFieldReference struct {
	field string
	path  string
}

func layoutTemplateFieldReferences(schema map[string]any) []templateFieldReference {
	refs := make([]templateFieldReference, 0)
	seen := make(map[string]struct{})
	add := func(field, path string) {
		field = strings.TrimSpace(field)
		if field == "" {
			return
		}
		key := field + "\x00" + path
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, templateFieldReference{field: field, path: path})
	}
	switch rawFields := schema["fields"].(type) {
	case []any:
		for index, raw := range rawFields {
			if item, ok := raw.(map[string]any); ok {
				if field, ok := item["field"].(string); ok {
					add(field, fmt.Sprintf("schema_json.fields[%d].field", index))
				}
			}
		}
	case []map[string]any:
		for index, item := range rawFields {
			if field, ok := item["field"].(string); ok {
				add(field, fmt.Sprintf("schema_json.fields[%d].field", index))
			}
		}
	}
	encoded, _ := json.Marshal(schema)
	var normalized map[string]any
	if jsoncodec.Unmarshal(encoded, &normalized) == nil {
		for _, ref := range scanMetadataFieldRefs(normalized, "schema_json") {
			path := ref.path
			if !strings.HasPrefix(path, "schema_json") {
				path = "schema_json." + path
			}
			add(ref.field, path)
		}
	}
	return refs
}

func viewTemplateFieldReferences(config EntityViewConfig) []templateFieldReference {
	refs := make([]templateFieldReference, 0)
	seen := make(map[string]struct{})
	add := func(field, path string) {
		field = strings.TrimSpace(field)
		if field == "" {
			return
		}
		key := field + "\x00" + path
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, templateFieldReference{field: field, path: path})
	}
	for _, field := range config.Fields {
		add(field, "config_json.fields")
	}
	for groupIndex, group := range config.FilterGroups {
		for filterIndex, filter := range group.Filters {
			add(filter.Field, fmt.Sprintf(
				"config_json.filter_groups[%d].filters[%d]", groupIndex, filterIndex,
			))
		}
	}
	for index, sortItem := range config.Sorts {
		add(sortItem.Field, fmt.Sprintf("config_json.sorts[%d]", index))
	}
	for index, field := range config.GroupBy {
		add(field, fmt.Sprintf("config_json.group_by[%d]", index))
	}
	if config.Kanban != nil {
		add(config.Kanban.Field, "config_json.kanban.field")
	}
	if config.Calendar != nil {
		add(config.Calendar.DateField, "config_json.calendar.date_field")
	}
	return refs
}

func templateFieldDependencyCycle(graph map[string][]string) []string {
	state := make(map[string]int, len(graph))
	stack := make([]string, 0)
	visited := make(map[string]struct{})
	for start := range graph {
		if state[start] != 0 {
			continue
		}
		var visit func(string) []string
		visit = func(node string) []string {
			state[node] = 1
			stack = append(stack, node)
			for _, dependency := range graph[node] {
				if state[dependency] == 1 {
					for index, item := range stack {
						if item == dependency {
							cycle := append([]string{}, stack[index:]...)
							return append(cycle, dependency)
						}
					}
				}
				if state[dependency] == 0 && len(graph[dependency]) > 0 {
					if cycle := visit(dependency); len(cycle) > 0 {
						return cycle
					}
				}
			}
			state[node] = 2
			stack = stack[:len(stack)-1]
			return nil
		}
		if cycle := visit(start); len(cycle) > 0 {
			for _, item := range cycle {
				if _, exists := visited[item]; exists {
					continue
				}
			}
			return cycle
		}
	}
	return nil
}

func planEntityTemplateInstantiation(
	db *gorm.DB,
	definition EntityTemplateDefinition,
	input EntityTemplateInstantiateInput,
) (*EntityTemplatePreview, *templateInstantiationPlan, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.APIName = strings.TrimSpace(input.APIName)
	issues := append([]EntityTemplateIssue{}, validateEntityTemplateDefinition(definition)...)
	if err := validateEntityName(input.Name); err != nil {
		issues = append(issues, templateIssue("entity.name_invalid", "entity", "name", err.Error()))
	}
	if err := IsValidAPIName(input.APIName); err != nil {
		issues = append(issues, templateIssue("entity.api_name_invalid", "entity", "api_name", err.Error()))
	} else {
		var count int64
		if err := db.Model(&model.Entity{}).Where("api_name = ?", input.APIName).Count(&count).Error; err != nil {
			return nil, nil, err
		}
		if count > 0 {
			issues = append(issues, templateIssue(
				"entity.api_name_conflict", "entity", "api_name",
				fmt.Sprintf("API 名称 %s 已存在", input.APIName),
			))
		}
	}
	modelFields := templateModelFields(definition)
	selectedNames := make(map[string]struct{}, len(modelFields)+1)
	selectedNames["title"] = struct{}{}
	for _, field := range modelFields {
		selectedNames[field.Field] = struct{}{}
	}
	if len(modelFields) > maxFieldCount-defaultFieldCount {
		issues = append(issues, templateIssue(
			"field.count_exceeded", "fields", "fields", ErrFieldCountExceeded.Error(),
		))
	}
	tempEntity := &model.Entity{
		Name:       input.Name,
		APIName:    input.APIName,
		TitleField: definition.TitleField,
		Status:     model.EntityStatusDraft,
	}
	if tempEntity.TitleField == "" {
		tempEntity.TitleField = "title"
	}
	validationFields := append([]model.EntityField{}, modelFields...)
	validationFieldIDs := make(map[string]int64, len(validationFields))
	for index := range validationFields {
		validationFields[index].ID = int64(index + 1)
		validationFieldIDs[validationFields[index].Field] = validationFields[index].ID
	}
	relations := make([]model.EntityRelation, 0, len(definition.Relations))
	for index, relation := range definition.Relations {
		relationModel := templateRelationModel(relation)
		relationModel.ID = int64(index + 1)
		relationModel.FieldID = validationFieldIDs[relation.Field]
		relations = append(relations, relationModel)
	}
	tempDetail := &EntityDetail{
		Entity:    tempEntity,
		Fields:    validationFields,
		Relations: relations,
	}
	for _, issue := range ValidateEntityRuleSet(tempDetail, definition.Rules).Issues {
		if issue.Severity != design.SeverityError {
			continue
		}
		issues = append(issues, templateIssue(
			"rule.validation", "rules", issue.Path, issue.Message,
		))
	}
	seenLayoutTypes := make(map[string]struct{}, len(definition.Layouts))
	for _, layout := range definition.Layouts {
		if _, duplicate := seenLayoutTypes[layout.LayoutType]; duplicate {
			issues = append(issues, templateIssue(
				"layout.type_duplicate", "layouts", "layouts."+layout.Name,
				fmt.Sprintf("同一布局类型 %s 只能选择一个布局", layout.LayoutType),
			))
			continue
		}
		seenLayoutTypes[layout.LayoutType] = struct{}{}
		allowed := make(map[string]struct{}, len(selectedNames))
		for name := range selectedNames {
			allowed[name] = struct{}{}
		}
		if _, err := normalizeLayoutSchema(layout.SchemaJSON, allowed); err != nil {
			issues = append(issues, templateIssue(
				"layout.invalid", "layouts", "layouts."+layout.Name, err.Error(),
			))
		}
	}
	for _, view := range definition.Views {
		if _, err := normalizeEntityViewConfig(
			tempEntity, modelFields, view.Config, view.ViewType,
		); err != nil {
			issues = append(issues, templateIssue(
				"view.invalid", "views", "views."+view.Name, err.Error(),
			))
		}
	}

	targetNames := make(map[string]string)
	for _, relation := range definition.Relations {
		if relation.TargetAPIName != "" {
			targetNames[relation.TargetAPIName] = relation.TargetEntityName
		}
	}
	targetKeys := make([]string, 0, len(targetNames))
	for apiName := range targetNames {
		targetKeys = append(targetKeys, apiName)
	}
	sort.Strings(targetKeys)
	resolved := make(map[string]int64, len(targetKeys))
	targetEntities := make(map[string]model.Entity, len(targetKeys))
	targetFields := make(map[string]map[string]model.EntityField, len(targetKeys))
	preview := &EntityTemplatePreview{
		Name:            input.Name,
		APIName:         input.APIName,
		Issues:          issues,
		Counts:          entityTemplateCounts(definition),
		RelationTargets: make([]EntityTemplateRelationTarget, 0, len(targetKeys)),
	}
	for _, sourceAPI := range targetKeys {
		mappedAPI := strings.TrimSpace(input.RelationTargets[sourceAPI])
		binding := EntityTemplateRelationTarget{
			SourceAPIName: sourceAPI,
			SourceName:    targetNames[sourceAPI],
			MappedAPIName: mappedAPI,
		}
		if mappedAPI == "" {
			preview.Issues = append(preview.Issues, templateIssue(
				"relation.target_unmapped", "relations", "relation_targets."+sourceAPI,
				fmt.Sprintf("关系目标 %s 尚未重新绑定", sourceAPI),
			))
			preview.RelationTargets = append(preview.RelationTargets, binding)
			continue
		}
		if input.APIName != "" && mappedAPI == input.APIName {
			preview.Issues = append(preview.Issues, templateIssue(
				"relation.target_self", "relations", "relation_targets."+sourceAPI,
				fmt.Sprintf("关系目标 %s 不能绑定到正在创建的新实体", sourceAPI),
			))
		}
		var target model.Entity
		findErr := db.Where("api_name = ?", mappedAPI).First(&target).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			preview.Issues = append(preview.Issues, templateIssue(
				"relation.target_not_found", "relations", "relation_targets."+sourceAPI,
				fmt.Sprintf("绑定目标实体 %s 不存在", mappedAPI),
			))
			preview.RelationTargets = append(preview.RelationTargets, binding)
			continue
		}
		if findErr != nil {
			return nil, nil, findErr
		}
		binding.MappedName = target.Name
		preview.RelationTargets = append(preview.RelationTargets, binding)
		resolved[sourceAPI] = target.ID
		targetEntities[sourceAPI] = target
		set, err := entityEnabledFieldMap(db, target.ID)
		if err != nil {
			return nil, nil, err
		}
		targetFields[sourceAPI] = set
	}
	for _, relation := range definition.Relations {
		targetSet, ok := targetFields[relation.TargetAPIName]
		if !ok {
			continue
		}
		relationModel := templateRelationModel(relation)
		if strings.TrimSpace(relationModel.TitleField) == "" {
			relationModel.TitleField = targetEntities[relation.TargetAPIName].TitleField
			if strings.TrimSpace(relationModel.TitleField) == "" {
				relationModel.TitleField = "title"
			}
		}
		for _, candidate := range incomingRelationReferenceCandidates(relationModel) {
			if _, exists := targetSet[candidate.field]; !exists {
				preview.Issues = append(preview.Issues, templateIssue(
					"relation.target_field_missing", "relations",
					"relations."+relation.Field+"."+candidate.path,
					fmt.Sprintf(
						"关系 %s 绑定的目标实体 %s 缺少字段 %s",
						relation.RelationName, relation.TargetAPIName, candidate.field,
					),
				))
			}
		}
		if config, configErr := MasterDetailSubtableConfigOf(relationModel); configErr == nil {
			for index, column := range config.Columns {
				if targetField, exists := targetSet[column.Field]; exists &&
					targetField.Type == "masterDetail" {
					preview.Issues = append(preview.Issues, templateIssue(
						"relation.subtable_column_nested", "relations",
						fmt.Sprintf(
							"relations.%s.subtable_json.columns[%d].field",
							relation.Field, index,
						),
						fmt.Sprintf(
							"主从关系 %s 的子表列 %s 不能嵌套主从明细",
							relation.RelationName, column.Field,
						),
					))
				}
			}
		}
		for _, localField := range outgoingRelationWritebackTargets(relationModel) {
			if _, exists := selectedNames[localField]; !exists {
				preview.Issues = append(preview.Issues, templateIssue(
					"relation.writeback_target_missing", "relations",
					"relations."+relation.Field+".writeback_json."+localField,
					fmt.Sprintf("关系 %s 写回字段 %s 未在模板中选择", relation.RelationName, localField),
				))
			}
		}
	}
	aggregateIssues, err := validateTemplateAggregateTargets(
		definition, targetFields,
	)
	if err != nil {
		return nil, nil, err
	}
	preview.Issues = append(preview.Issues, aggregateIssues...)
	masterDetailIssues, err := validateTemplateMasterDetailTargets(
		db, definition, resolved,
	)
	if err != nil {
		return nil, nil, err
	}
	preview.Issues = append(preview.Issues, masterDetailIssues...)
	preview.Issues = dedupeTemplateIssues(preview.Issues)
	preview.Valid = len(preview.Issues) == 0
	plan := &templateInstantiationPlan{
		Definition:     definition,
		ResolvedTarget: resolved,
	}
	return preview, plan, nil
}

func instantiateTemplateDefinition(
	tx *gorm.DB,
	uid int64,
	plan *templateInstantiationPlan,
	input EntityTemplateInstantiateInput,
) (*EntityTemplateInstantiationResult, error) {
	definition := plan.Definition
	created, err := CreateEntity(tx, uid, CreateInput{
		Name:       strings.TrimSpace(input.Name),
		APIName:    strings.TrimSpace(input.APIName),
		TitleField: definition.TitleField,
		AclMode:    model.AclModeAll,
	})
	if err != nil {
		return nil, err
	}
	if err := audit.Record(
		tx, model.Entity{}.TableName(), created.ID,
		model.LogEventAdd, "name", "", created.Name, uid,
	); err != nil {
		return nil, err
	}
	relationsByField := make(map[string]EntityTemplateRelation, len(definition.Relations))
	for _, relation := range definition.Relations {
		relationsByField[relation.Field] = relation
	}
	orderedFields, err := orderedTemplateFields(
		definition.Fields, definition.Relations,
	)
	if err != nil {
		return nil, err
	}
	createdFields := make([]*model.EntityField, 0, len(orderedFields))
	for _, field := range orderedFields {
		relation, hasRelation := relationsByField[field.Field]
		var relationInput *RelationInput
		if hasRelation {
			targetID := plan.ResolvedTarget[relation.TargetAPIName]
			relationInput = &RelationInput{
				TargetEntityID:      targetID,
				RelationName:        relation.RelationName,
				InverseRelationName: relation.InverseRelationName,
				CascadeDelete:       relation.CascadeDelete,
				FieldFiltersJSON:    cloneMap(relation.FieldFiltersJSON),
				DisplayFieldsJSON:   append([]string{}, relation.DisplayFieldsJSON...),
				TitleField:          relation.TitleField,
				SortJSON:            cloneMap(relation.SortJSON),
				SubtableJSON:        cloneMap(relation.SubtableJSON),
				WritebackJSON:       cloneMap(relation.WritebackJSON),
			}
		}
		added, err := AddField(tx, nil, uid, created.ID, FieldInput{
			Field:         field.Field,
			Type:          field.Type,
			Label:         field.Label,
			ValidateJSON:  map[string]any(field.ValidateJSON),
			OptionsJSON:   []map[string]any(field.OptionsJSON),
			PropsJSON:     map[string]any(field.PropsJSON),
			FormulaJSON:   map[string]any(field.FormulaJSON),
			DefaultSource: field.DefaultSource,
			Sort:          field.Sort,
			Relation:      relationInput,
		})
		if err != nil {
			return nil, err
		}
		createdFields = append(createdFields, added)
	}
	for index, added := range createdFields {
		field := orderedFields[index]
		if field.Status == model.FieldStatusDisabled || field.IsSystem {
			previous := *added
			updates := map[string]any{
				"update_uid":  uid,
				"update_time": time.Now(),
			}
			if field.Status == model.FieldStatusDisabled {
				updates["status"] = model.FieldStatusDisabled
			}
			if field.IsSystem {
				updates["is_system"] = true
			}
			if err := tx.Model(added).Updates(updates).Error; err != nil {
				return nil, err
			}
			if field.Status == model.FieldStatusDisabled {
				added.Status = model.FieldStatusDisabled
			}
			if field.IsSystem {
				added.IsSystem = true
			}
			if err := recordFieldAudit(
				tx, model.LogEventUpdate, &previous, added, uid,
			); err != nil {
				return nil, err
			}
		}
	}
	if len(definition.Rules) > 0 {
		if _, err := SaveEntityRules(tx, uid, created.ID, SaveEntityRulesInput{
			ExpectedRevision: 0,
			Rules:            definition.Rules,
		}); err != nil {
			return nil, err
		}
	}
	for _, rule := range definition.UniqueRules {
		if _, err := SaveUniqueRule(tx, uid, created.ID, UniqueRuleInput{
			RuleKey:        rule.RuleKey,
			Name:           rule.Name,
			Fields:         append([]string{}, rule.Fields...),
			IgnoreEmpty:    rule.IgnoreEmpty,
			IgnoreCase:     rule.IgnoreCase,
			IncludeDeleted: rule.IncludeDeleted,
			Enabled:        rule.Enabled,
		}); err != nil {
			return nil, err
		}
	}
	for _, layout := range definition.Layouts {
		if _, err := SaveLayout(tx, uid, created.ID, layout.LayoutType, SaveLayoutInput{
			Name:       layout.Name,
			SchemaJSON: cloneMap(layout.SchemaJSON),
		}); err != nil {
			return nil, err
		}
	}
	for _, view := range definition.Views {
		if _, err := CreateEntityView(tx, created.ID, uid, true, true, EntityViewInput{
			Name:      view.Name,
			Scope:     ViewScopeShared,
			ViewType:  view.ViewType,
			Config:    view.Config,
			RoleIDs:   []int64{},
			IsDefault: false,
		}); err != nil {
			return nil, err
		}
	}
	counts := entityTemplateCounts(definition)
	return &EntityTemplateInstantiationResult{
		EntityID:        created.ID,
		EntityName:      created.Name,
		EntityAPIName:   created.APIName,
		Status:          created.Status,
		FieldCount:      counts.Fields,
		RelationCount:   counts.Relations,
		LayoutCount:     counts.Layouts,
		RuleCount:       counts.Rules,
		UniqueRuleCount: counts.UniqueRules,
		ViewCount:       counts.Views,
	}, nil
}

func orderedTemplateFields(
	fields []EntityTemplateField,
	relations []EntityTemplateRelation,
) ([]EntityTemplateField, error) {
	byName := make(map[string]EntityTemplateField, len(fields))
	dependencies := make(map[string][]string, len(fields))
	writebackTargets := make(map[string][]string, len(relations))
	for _, relation := range relations {
		writebackTargets[relation.Field] = append(
			writebackTargets[relation.Field],
			outgoingRelationWritebackTargets(
				templateRelationModel(relation),
			)...,
		)
	}
	for _, field := range fields {
		byName[field.Field] = field
	}
	for _, field := range fields {
		modelField := templateFieldModel(field)
		config, configured, err := FieldFormula(modelField)
		if err != nil {
			return nil, err
		}
		if configured {
			for _, dependency := range config.Dependencies() {
				if _, exists := byName[dependency]; exists {
					dependencies[field.Field] = append(
						dependencies[field.Field], dependency,
					)
				}
			}
		}
		if aggregate, ok, aggregateErr := FieldMasterDetailAggregate(modelField); aggregateErr == nil && ok {
			if _, exists := byName[aggregate.RelationField]; exists {
				dependencies[field.Field] = append(
					dependencies[field.Field], aggregate.RelationField,
				)
			}
		}
		for _, target := range writebackTargets[field.Field] {
			if _, exists := byName[target]; exists {
				dependencies[field.Field] = append(
					dependencies[field.Field], target,
				)
			}
		}
	}
	state := make(map[string]int, len(fields))
	ordered := make([]EntityTemplateField, 0, len(fields))
	var visit func(string) error
	visit = func(name string) error {
		if state[name] == 2 {
			return nil
		}
		if state[name] == 1 {
			return fmt.Errorf("%w：字段创建依赖存在环路", ErrTemplateSelectionInvalid)
		}
		state[name] = 1
		for _, dependency := range dependencies[name] {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		state[name] = 2
		ordered = append(ordered, byName[name])
		return nil
	}
	for _, field := range fields {
		if err := visit(field.Field); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

func templateFieldModel(field EntityTemplateField) model.EntityField {
	return model.EntityField{
		Field:         field.Field,
		Type:          field.Type,
		Label:         field.Label,
		ValidateJSON:  cloneJSONObject(field.ValidateJSON),
		OptionsJSON:   append(model.JSONArray{}, field.OptionsJSON...),
		PropsJSON:     cloneJSONObject(field.PropsJSON),
		FormulaJSON:   cloneJSONObject(field.FormulaJSON),
		DefaultSource: field.DefaultSource,
		Sort:          field.Sort,
		Status:        field.Status,
		LabelsJSON:    cloneJSONObject(field.LabelsJSON),
		IsSystem:      field.IsSystem,
	}
}

func templateModelFields(definition EntityTemplateDefinition) []model.EntityField {
	result := make([]model.EntityField, 0, len(definition.Fields))
	for _, field := range definition.Fields {
		result = append(result, templateFieldModel(field))
	}
	return result
}

func templateRelationModel(relation EntityTemplateRelation) model.EntityRelation {
	return model.EntityRelation{
		Type:                relation.Type,
		TargetEntityID:      1,
		RelationName:        relation.RelationName,
		InverseRelationName: relation.InverseRelationName,
		CascadeDelete:       relation.CascadeDelete,
		FieldFiltersJSON:    cloneMap(relation.FieldFiltersJSON),
		DisplayFieldsJSON:   append([]string{}, relation.DisplayFieldsJSON...),
		TitleField:          relation.TitleField,
		SortJSON:            cloneMap(relation.SortJSON),
		SubtableJSON:        cloneMap(relation.SubtableJSON),
		WritebackJSON:       cloneMap(relation.WritebackJSON),
	}
}

func masterDetailTemplateRelationForField(
	relations []EntityTemplateRelation,
	field string,
) (EntityTemplateRelation, bool) {
	for _, relation := range relations {
		if relation.Field == field && IsMasterDetailRelationType(relation.Type) {
			return relation, true
		}
	}
	return EntityTemplateRelation{}, false
}

func validateTemplateAggregateTargets(
	definition EntityTemplateDefinition,
	targetFields map[string]map[string]model.EntityField,
) ([]EntityTemplateIssue, error) {
	fields := make(map[string]EntityTemplateField, len(definition.Fields))
	for _, field := range definition.Fields {
		fields[field.Field] = field
	}
	issues := make([]EntityTemplateIssue, 0)
	for _, field := range definition.Fields {
		aggregate, configured, err := FieldMasterDetailAggregate(
			templateFieldModel(field),
		)
		if err != nil || !configured {
			continue
		}
		if _, exists := fields[aggregate.RelationField]; !exists {
			continue
		}
		relation, exists := masterDetailTemplateRelationForField(
			definition.Relations, aggregate.RelationField,
		)
		if !exists {
			continue
		}
		sourceFields, mapped := targetFields[relation.TargetAPIName]
		if !mapped || (aggregate.SourceField == "" && aggregate.Function == "count") {
			continue
		}
		path := "fields." + field.Field + ".props_json.aggregate.source_field"
		if aggregate.SourceField == "" {
			continue
		}
		source, exists := sourceFields[aggregate.SourceField]
		if !exists {
			issues = append(issues, templateIssue(
				"field.aggregate_target_source_missing", "fields", path,
				fmt.Sprintf(
					"聚合来源字段 %s 在绑定目标实体 %s 中不存在或已停用",
					aggregate.SourceField, relation.TargetAPIName,
				),
			))
			continue
		}
		columns, columnErr := ColumnSpecs(&source)
		if columnErr != nil || len(columns) == 0 {
			issues = append(issues, templateIssue(
				"field.aggregate_target_source_invalid", "fields", path,
				fmt.Sprintf("聚合来源字段 %s 没有可读取的真实列", aggregate.SourceField),
			))
			continue
		}
		if aggregate.Function != "count" {
			fieldType, supported := FormulaFieldType(source)
			if !supported || fieldType != "number" {
				issues = append(issues, templateIssue(
					"field.aggregate_target_source_type", "fields", path,
					fmt.Sprintf("聚合来源字段 %s 必须是数值类型", aggregate.SourceField),
				))
			}
		}
	}
	return issues, nil
}

func validateTemplateMasterDetailTargets(
	db *gorm.DB,
	definition EntityTemplateDefinition,
	resolved map[string]int64,
) ([]EntityTemplateIssue, error) {
	issues := make([]EntityTemplateIssue, 0)
	seenTargets := make(map[int64]string)
	for _, relation := range definition.Relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		targetID, mapped := resolved[relation.TargetAPIName]
		if !mapped {
			continue
		}
		path := "relations." + relation.Field
		if previous, duplicate := seenTargets[targetID]; duplicate {
			issues = append(issues, templateIssue(
				"relation.master_detail_target_duplicate", "relations", path,
				fmt.Sprintf(
					"主从关系 %s 与 %s 绑定了同一目标实体",
					previous, relation.RelationName,
				),
			))
			continue
		}
		seenTargets[targetID] = relation.RelationName
		var incoming int64
		if err := db.Model(&model.EntityRelation{}).
			Where(
				"target_entity_id = ? AND type IN ?",
				targetID, MasterDetailRelationTypes(),
			).
			Count(&incoming).Error; err != nil {
			return nil, err
		}
		if incoming > 0 {
			issues = append(issues, templateIssue(
				"relation.master_detail_target_conflict", "relations", path,
				fmt.Sprintf(
					"绑定目标 %s 已有主从归属，单个 master_id 无法区分多个父关系",
					relation.TargetAPIName,
				),
			))
		}
		var outgoing int64
		if err := db.Model(&model.EntityRelation{}).
			Where("entity_id = ? AND type IN ?", targetID, MasterDetailRelationTypes()).
			Count(&outgoing).Error; err != nil {
			return nil, err
		}
		if outgoing > 0 {
			issues = append(issues, templateIssue(
				"relation.master_detail_target_nested", "relations", path,
				"仅支持一级主从明细，绑定目标实体不能已有子表",
			))
		}
	}
	return issues, nil
}

func entityEnabledFieldMap(
	db *gorm.DB,
	entityID int64,
) (map[string]model.EntityField, error) {
	var fields []model.EntityField
	if err := db.Model(&model.EntityField{}).
		Where("entity_id = ? AND status = ?", entityID, model.FieldStatusEnabled).
		Find(&fields).Error; err != nil {
		return nil, err
	}
	result := make(map[string]model.EntityField, len(fields)+1)
	for _, field := range fields {
		result[field.Field] = field
	}
	result["title"] = model.EntityField{
		Field: "title", Type: "input", Status: model.FieldStatusEnabled,
	}
	return result, nil
}

func lockEntityAPIName(tx *gorm.DB, apiName string) error {
	apiName = strings.TrimSpace(apiName)
	if apiName == "" {
		return nil
	}
	return tx.Exec(
		`SELECT pg_advisory_xact_lock(hashtext(?))`,
		"entity_api:"+apiName,
	).Error
}

func templateIssue(code, section, path, message string) EntityTemplateIssue {
	return EntityTemplateIssue{
		Code:    code,
		Section: section,
		Path:    path,
		Message: message,
	}
}

func dedupeTemplateIssues(issues []EntityTemplateIssue) []EntityTemplateIssue {
	result := make([]EntityTemplateIssue, 0, len(issues))
	seen := make(map[string]struct{}, len(issues))
	for _, issue := range issues {
		key := issue.Code + "\x00" + issue.Path + "\x00" + issue.Message
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, issue)
	}
	return result
}

func templateIssueMessages(issues []EntityTemplateIssue) string {
	messages := make([]string, 0, len(issues))
	for _, issue := range issues {
		messages = append(messages, issue.Message)
	}
	return strings.Join(messages, "；")
}

func int64Selection(values []int64) map[int64]struct{} {
	result := make(map[int64]struct{}, len(values))
	for _, value := range values {
		if value > 0 {
			result[value] = struct{}{}
		}
	}
	return result
}

func stringSelection(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			result[value] = struct{}{}
		}
	}
	return result
}

func templateOptionValue(value any) string {
	switch current := value.(type) {
	case string:
		return strings.TrimSpace(current)
	case json.Number:
		return current.String()
	case float64:
		return fmt.Sprint(current)
	case int:
		return fmt.Sprint(current)
	case int64:
		return fmt.Sprint(current)
	case bool:
		return fmt.Sprint(current)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(current))
	}
}

func cloneJSONObject(value model.JSONObject) model.JSONObject {
	if value == nil {
		return model.JSONObject{}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return model.JSONObject{}
	}
	var cloned model.JSONObject
	if jsoncodec.Unmarshal(encoded, &cloned) != nil {
		return model.JSONObject{}
	}
	return cloned
}
