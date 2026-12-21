package entity

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// RelationInput 关联关系配置（lookup / masterDetail 字段必填）。
type RelationInput struct {
	ID                  int64          `json:"id"`
	TargetEntityID      int64          `json:"target_entity_id"`
	RelationName        string         `json:"relation_name"`
	InverseRelationName string         `json:"inverse_relation_name"`
	CascadeDelete       bool           `json:"cascade_delete"`
	FieldFiltersJSON    map[string]any `json:"field_filters_json"`
	DisplayFieldsJSON   []string       `json:"display_fields_json"`
	TitleField          string         `json:"title_field"`
	WritebackJSON       map[string]any `json:"writeback_json"`
}

// FieldInput 新增字段入参。
type FieldInput struct {
	Field         string           `json:"field"`
	Type          string           `json:"type"`
	Label         string           `json:"label"`
	ValidateJSON  map[string]any   `json:"validate_json"`
	OptionsJSON   []map[string]any `json:"options_json"`
	PropsJSON     map[string]any   `json:"props_json"`
	DefaultSource string           `json:"default_source"`
	Sort          int              `json:"sort"`
	Relation      *RelationInput   `json:"relation"`
}

// FieldUpdateInput 更新字段入参（label/校验/选项/属性/默认值/排序/关系）。
type FieldUpdateInput struct {
	Label         string           `json:"label"`
	ValidateJSON  map[string]any   `json:"validate_json"`
	OptionsJSON   []map[string]any `json:"options_json"`
	PropsJSON     map[string]any   `json:"props_json"`
	DefaultSource string           `json:"default_source"`
	Sort          int              `json:"sort"`
	Relation      *RelationInput   `json:"relation"`
}

// AddField 新增字段。
// 草稿/下架实体仅写元数据（发布时统一 DDL）；已发布实体立即执行加列（新列只增不删）。
func AddField(db, ddlDB *gorm.DB, uid, entityID int64, in FieldInput) (*model.EntityField, error) {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		return nil, ErrEntityNotFound
	}
	in.Field = strings.TrimSpace(in.Field)
	in.Label = strings.TrimSpace(in.Label)
	defaultSource, ok := NormalizeDefaultSource(in.DefaultSource)
	if !ok {
		return nil, fmt.Errorf("default_source 不合法：%s", in.DefaultSource)
	}
	in.DefaultSource = defaultSource
	if err := validateFieldInputBasics(in); err != nil {
		return nil, err
	}
	var count int64
	if err := db.Model(&model.EntityField{}).Where("entity_id = ? AND field = ?", entityID, in.Field).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, ErrFieldNameExists
	}
	var total int64
	if err := db.Model(&model.EntityField{}).Where("entity_id = ?", entityID).Count(&total).Error; err != nil {
		return nil, err
	}
	if total >= maxFieldCount-defaultFieldCount {
		return nil, ErrFieldCountExceeded
	}
	if in.Type == "lookup" || in.Type == "masterDetail" {
		var count int64
		if err := db.Model(&model.Entity{}).Where("id = ?", in.Relation.TargetEntityID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, ErrRelationTarget
		}
		if in.Relation.TargetEntityID == entityID {
			return nil, ErrSelfRelation
		}
	}

	f := &model.EntityField{
		EntityID:      entityID,
		Field:         in.Field,
		Type:          in.Type,
		Label:         in.Label,
		ValidateJSON:  in.ValidateJSON,
		OptionsJSON:   in.OptionsJSON,
		PropsJSON:     in.PropsJSON,
		DefaultSource: in.DefaultSource,
		Sort:          in.Sort,
		Status:        model.FieldStatusEnabled,
		CreateUID:     uid,
		UpdateUID:     uid,
	}

	exec := ddlDB
	if exec == nil {
		exec = db
	}
	err := exec.Transaction(func(tx *gorm.DB) error {
		if e.Status == model.EntityStatusPublished {
			if err := acquirePublishLock(tx, entityID); err != nil {
				return err
			}
			stmts, err := buildFieldDDL(&e, f)
			if err != nil {
				return err
			}
			for _, s := range stmts {
				if err := tx.Exec(s).Error; err != nil {
					return fmt.Errorf("执行 DDL 失败: %s: %w", s, err)
				}
			}
		}
		if err := tx.Create(f).Error; err != nil {
			return err
		}
		if in.Relation != nil && (in.Type == "lookup" || in.Type == "masterDetail") {
			if err := tx.Create(relationModel(entityID, f.ID, in.Type, in.Relation)).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = audit.Record(db, model.EntityField{}.TableName(), f.ID, model.LogEventAdd, "field", "", in.Field, uid)
	return f, nil
}

// UpdateField 更新字段。已发布实体禁止改字段名/类型/多值属性（列签名不得变化）。
func UpdateField(db, ddlDB *gorm.DB, uid, fieldID int64, in FieldUpdateInput) error {
	var f model.EntityField
	if err := db.First(&f, fieldID).Error; err != nil {
		return ErrFieldNotFound
	}
	var e model.Entity
	if err := db.First(&e, f.EntityID).Error; err != nil {
		return ErrEntityNotFound
	}
	if in.Label == "" {
		return ErrLabelRequired
	}
	defaultSource, ok := NormalizeDefaultSource(in.DefaultSource)
	if !ok {
		return fmt.Errorf("default_source 不合法：%s", in.DefaultSource)
	}
	in.DefaultSource = defaultSource
	if err := validateValidationRules(in.ValidateJSON); err != nil {
		return err
	}

	if e.Status == model.EntityStatusPublished {
		// 列签名对比：类型/多值/精度/小数位变化都会导致签名变化
		oldSig := ColumnSignature(&f)
		f2 := f
		mergeFieldUpdate(&f2, in)
		newSig := ColumnSignature(&f2)
		if oldSig != newSig {
			return ErrTypeImmutable
		}
	}

	updates := map[string]any{
		"label":          in.Label,
		"default_source": in.DefaultSource,
		"sort":           in.Sort,
		"update_uid":     uid,
		"update_time":    time.Now(),
	}
	if err := jsonbAssign(updates, "validate_json", in.ValidateJSON); err != nil {
		return err
	}
	if err := jsonbAssign(updates, "options_json", in.OptionsJSON); err != nil {
		return err
	}
	if err := jsonbAssign(updates, "props_json", in.PropsJSON); err != nil {
		return err
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&f).Updates(updates).Error; err != nil {
			return err
		}
		if in.Relation != nil && (f.Type == "lookup" || f.Type == "masterDetail") {
			if in.Relation.TargetEntityID == 0 {
				return nil
			}
			rel := relationModel(f.EntityID, f.ID, f.Type, in.Relation)
			if in.Relation.ID > 0 {
				if err := tx.Model(&model.EntityRelation{}).
					Where("id = ? AND entity_id = ?", in.Relation.ID, f.EntityID).
					Update("type", f.Type).Error; err != nil {
					return err
				}
				relUpdates := map[string]any{
					"target_entity_id":      rel.TargetEntityID,
					"relation_name":         rel.RelationName,
					"inverse_relation_name": rel.InverseRelationName,
					"cascade_delete":        rel.CascadeDelete,
					"title_field":           rel.TitleField,
					"update_time":           time.Now(),
				}
				for col, v := range map[string]any{
					"field_filters_json":  rel.FieldFiltersJSON,
					"display_fields_json": rel.DisplayFieldsJSON,
					"writeback_json":      rel.WritebackJSON,
				} {
					if err := jsonbAssign(relUpdates, col, v); err != nil {
						return err
					}
				}
				return tx.Model(&model.EntityRelation{}).Where("id = ? AND entity_id = ?", in.Relation.ID, f.EntityID).
					Updates(relUpdates).Error
			}
			return tx.Create(rel).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = audit.Record(db, model.EntityField{}.TableName(), f.ID, model.LogEventUpdate, "field", "", in.Label, uid)
	return nil
}

// DisableField 停用字段（隐藏 + 不可写，列保留）。
func DisableField(db *gorm.DB, uid, fieldID int64) error {
	var f model.EntityField
	if err := db.First(&f, fieldID).Error; err != nil {
		return ErrFieldNotFound
	}
	if f.IsSystem {
		return fmt.Errorf("系统标准字段不可停用")
	}
	return db.Model(&f).Updates(map[string]any{
		"status":      model.FieldStatusDisabled,
		"update_uid":  uid,
		"update_time": time.Now(),
	}).Error
}

func mergeFieldUpdate(f *model.EntityField, in FieldUpdateInput) {
	f.Label = in.Label
	f.ValidateJSON = in.ValidateJSON
	f.OptionsJSON = in.OptionsJSON
	f.PropsJSON = in.PropsJSON
	f.DefaultSource = in.DefaultSource
	f.Sort = in.Sort
}

func validDefaultSource(s string) bool {
	_, ok := NormalizeDefaultSource(s)
	return ok
}

// validateRelationRequired lookup/masterDetail 字段必须配置关联关系。
func validateRelationRequired(ftype string, rel *RelationInput) error {
	if ftype == "lookup" || ftype == "masterDetail" {
		if rel == nil || rel.TargetEntityID == 0 {
			return ErrRelationRequired
		}
	}
	return nil
}

// validateFieldInputBasics 新增字段的纯业务校验。
// 顺序固定：字段名 → 类型 → 关联关系 → 中文名 → 默认值来源，
// lookup/masterDetail 缺关联关系先于缺 label 报错，避免错误被掩盖。
func validateFieldInputBasics(in FieldInput) error {
	if err := IsValidFieldName(in.Field); err != nil {
		return err
	}
	if !IsValidFieldType(in.Type) {
		return ErrInvalidFieldType
	}
	if err := validateRelationRequired(in.Type, in.Relation); err != nil {
		return err
	}
	if in.Label == "" {
		return ErrLabelRequired
	}
	if in.DefaultSource != "" && !validDefaultSource(in.DefaultSource) {
		return fmt.Errorf("default_source 不合法：%s", in.DefaultSource)
	}
	if err := validateValidationRules(in.ValidateJSON); err != nil {
		return err
	}
	return nil
}

func validateValidationRules(rules map[string]any) error {
	pattern, ok := ruleString(rules, "pattern")
	if !ok || pattern == "" {
		return nil
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("validate_json.pattern 不是合法正则：%w", err)
	}
	return nil
}

func relationModel(entityID, fieldID int64, relType string, in *RelationInput) *model.EntityRelation {
	return &model.EntityRelation{
		EntityID:            entityID,
		Type:                relType,
		FieldID:             fieldID,
		TargetEntityID:      in.TargetEntityID,
		RelationName:        in.RelationName,
		InverseRelationName: in.InverseRelationName,
		CascadeDelete:       in.CascadeDelete,
		FieldFiltersJSON:    in.FieldFiltersJSON,
		DisplayFieldsJSON:   in.DisplayFieldsJSON,
		TitleField:          in.TitleField,
		WritebackJSON:       in.WritebackJSON,
	}
}

// buildFieldDDL 单字段加列（已发布实体）：ADD COLUMN IF NOT EXISTS + 索引。
func buildFieldDDL(e *model.Entity, f *model.EntityField) ([]string, error) {
	cols, err := ColumnSpecs(f)
	if err != nil {
		return nil, err
	}
	table := EntityTableName(e.APIName)
	var stmts []string
	for _, c := range cols {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s", table, c.DDL))
		if c.Index {
			stmts = append(stmts, lookupIndexSQL(e, *f))
		}
	}
	return stmts, nil
}

func acquirePublishLock(tx *gorm.DB, entityID int64) error {
	return tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, fmt.Sprintf("entity_publish:%d", entityID)).Error
}
