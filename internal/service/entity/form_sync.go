package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrFieldNotInEntity 引用实体表单包含实体中不存在或已停用的字段。
var ErrFieldNotInEntity = errors.New("引用实体的表单只能使用已有启用字段")

// FieldSyncSpec 流程表单设计同步到实体字段的规格。
type FieldSyncSpec struct {
	Field         string
	Type          string
	Label         string
	ValidateJSON  map[string]any
	OptionsJSON   []map[string]any
	PropsJSON     map[string]any
	DefaultSource string
	// DefaultSourceSet 为 true 表示设计端显式指定了默认值来源（含“无”），同步时覆盖旧值。
	DefaultSourceSet bool
	Sort             int
	Relation         *RelationInput
}

// SyncFields 将表单字段列表同步到实体元数据与物理列。
// 规则：新增字段落库并加列；同名停用字段复用并恢复；移除字段只停用不删列。
func SyncFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec) error {
	return syncFields(db, uid, entityID, specs, true)
}

// SyncReferenceFields 同步引用实体表单字段：只更新已有启用字段，不新增或停用物理列。
func SyncReferenceFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec) error {
	return syncFields(db, uid, entityID, specs, false)
}

func syncFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec, allowSchemaChanges bool) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var e model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		var existing []model.EntityField
		if err := tx.Where("entity_id = ?", entityID).Order("sort asc, id asc").Find(&existing).Error; err != nil {
			return err
		}
		byField := make(map[string]model.EntityField, len(existing))
		for _, f := range existing {
			byField[f.Field] = f
		}
		seen := make(map[string]struct{}, len(specs))
		newCount := 0
		for i := range specs {
			spec := &specs[i]
			field := strings.TrimSpace(spec.Field)
			label := strings.TrimSpace(spec.Label)
			typ := strings.TrimSpace(spec.Type)
			defaultSource, ok := NormalizeDefaultSource(spec.DefaultSource)
			if !ok {
				return fmt.Errorf("字段 %s：default_source 不合法：%s", field, spec.DefaultSource)
			}
			spec.DefaultSource = defaultSource
			spec.DefaultSourceSet = spec.DefaultSourceSet || defaultSource != ""
			basics := FieldInput{
				Field:         field,
				Type:          typ,
				Label:         label,
				ValidateJSON:  spec.ValidateJSON,
				DefaultSource: spec.DefaultSource,
				Relation:      spec.Relation,
			}
			if err := validateFieldInputBasics(basics); err != nil {
				return fmt.Errorf("字段 %s：%w", field, err)
			}
			if _, exists := seen[field]; exists {
				return fmt.Errorf("%w：%s", ErrFieldNameExists, field)
			}
			seen[field] = struct{}{}
			old, exists := byField[field]
			if !allowSchemaChanges {
				if !exists || old.Status != model.FieldStatusEnabled || old.IsSystem {
					return fmt.Errorf("%w：%s", ErrFieldNotInEntity, field)
				}
				if old.Type != typ {
					return fmt.Errorf("%w：字段 %s 类型不可由 %s 改为 %s", ErrTypeImmutable, field, old.Type, typ)
				}
			}
			if !exists {
				newCount++
			}
			if typ == "lookup" || typ == "masterDetail" {
				if err := validateSyncRelation(tx, entityID, spec.Relation); err != nil {
					return fmt.Errorf("字段 %s：%w", field, err)
				}
			}
		}
		if allowSchemaChanges && len(existing)+newCount > maxFieldCount-defaultFieldCount {
			return ErrFieldCountExceeded
		}

		for _, spec := range specs {
			field := strings.TrimSpace(spec.Field)
			label := strings.TrimSpace(spec.Label)
			typ := strings.TrimSpace(spec.Type)
			old, exists := byField[field]
			if exists {
				if err := syncExistingField(tx, &e, uid, &old, spec, typ, label); err != nil {
					return err
				}
				byField[field] = old
				continue
			}
			if !allowSchemaChanges {
				return fmt.Errorf("%w：%s", ErrFieldNotInEntity, field)
			}
			f := &model.EntityField{
				EntityID:      entityID,
				Field:         field,
				Type:          typ,
				Label:         label,
				ValidateJSON:  spec.ValidateJSON,
				OptionsJSON:   spec.OptionsJSON,
				PropsJSON:     spec.PropsJSON,
				DefaultSource: spec.DefaultSource,
				Sort:          spec.Sort,
				Status:        model.FieldStatusEnabled,
				CreateUID:     uid,
				UpdateUID:     uid,
			}
			if e.Status == model.EntityStatusPublished {
				if err := acquirePublishLock(tx, entityID); err != nil {
					return err
				}
				stmts, err := buildFieldDDL(&e, f)
				if err != nil {
					return err
				}
				for _, stmt := range stmts {
					if err := tx.Exec(stmt).Error; err != nil {
						return fmt.Errorf("执行 DDL 失败: %s: %w", stmt, err)
					}
				}
			}
			if err := tx.Create(f).Error; err != nil {
				return err
			}
			if f.Type == "lookup" || f.Type == "masterDetail" {
				if err := tx.Create(relationModel(entityID, f.ID, f.Type, spec.Relation)).Error; err != nil {
					return err
				}
			}
			if err := audit.Record(tx, model.EntityField{}.TableName(), f.ID, model.LogEventAdd, "field", "", f.Field, uid); err != nil {
				return err
			}
		}

		if allowSchemaChanges {
			for _, old := range byField {
				if _, keep := seen[old.Field]; keep || old.IsSystem || old.Status == model.FieldStatusDisabled {
					continue
				}
				if err := tx.Model(&model.EntityField{}).Where("id = ?", old.ID).Updates(map[string]any{
					"status":      model.FieldStatusDisabled,
					"update_uid":  uid,
					"update_time": time.Now(),
				}).Error; err != nil {
					return err
				}
				if err := audit.Record(tx, model.EntityField{}.TableName(), old.ID, model.LogEventUpdate,
					"status", fmt.Sprintf("%d", old.Status), fmt.Sprintf("%d", model.FieldStatusDisabled), uid); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func validateSyncRelation(tx *gorm.DB, entityID int64, rel *RelationInput) error {
	if rel == nil || rel.TargetEntityID <= 0 {
		return ErrRelationRequired
	}
	var count int64
	if err := tx.Model(&model.Entity{}).Where("id = ?", rel.TargetEntityID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrRelationTarget
	}
	if rel.TargetEntityID == entityID {
		return ErrSelfRelation
	}
	return nil
}

func syncExistingField(
	tx *gorm.DB,
	e *model.Entity,
	uid int64,
	old *model.EntityField,
	spec FieldSyncSpec,
	typ, label string,
) error {
	if old.IsSystem {
		return fmt.Errorf("字段 %s 为系统字段，禁止通过表单设计修改", old.Field)
	}
	if old.Status == model.FieldStatusEnabled && old.Type != typ && e.Status == model.EntityStatusPublished {
		return fmt.Errorf("%w：字段 %s 类型不可由 %s 改为 %s", ErrTypeImmutable, old.Field, old.Type, typ)
	}
	if old.Status == model.FieldStatusDisabled && old.Type != typ && e.Status == model.EntityStatusPublished {
		return fmt.Errorf("%w：停用字段 %s 重新启用时类型必须保持 %s", ErrTypeImmutable, old.Field, old.Type)
	}
	prospective := *old
	prospective.Type = typ
	if spec.PropsJSON != nil {
		prospective.PropsJSON = spec.PropsJSON
	}
	if e.Status == model.EntityStatusPublished && ColumnSignature(old) != ColumnSignature(&prospective) {
		return fmt.Errorf("%w：字段 %s 的列签名发生变化", ErrTypeImmutable, old.Field)
	}

	defaultSource := spec.DefaultSource
	if !spec.DefaultSourceSet {
		defaultSource = old.DefaultSource
	}
	updates := map[string]any{
		"type":           typ,
		"label":          label,
		"default_source": defaultSource,
		"sort":           spec.Sort,
		"status":         model.FieldStatusEnabled,
		"update_uid":     uid,
		"update_time":    time.Now(),
	}
	if err := jsonbAssign(updates, "validate_json", spec.ValidateJSON); err != nil {
		return err
	}
	if err := jsonbAssign(updates, "options_json", spec.OptionsJSON); err != nil {
		return err
	}
	if err := jsonbAssign(updates, "props_json", spec.PropsJSON); err != nil {
		return err
	}
	if err := tx.Model(&model.EntityField{}).Where("id = ?", old.ID).Updates(updates).Error; err != nil {
		return err
	}
	if typ == "lookup" || typ == "masterDetail" {
		var rel model.EntityRelation
		err := tx.Where("field_id = ? AND entity_id = ?", old.ID, old.EntityID).Take(&rel).Error
		relModel := relationModel(old.EntityID, old.ID, typ, spec.Relation)
		if err == nil {
			relUpdates := map[string]any{
				"type":                  typ,
				"target_entity_id":      relModel.TargetEntityID,
				"relation_name":         relModel.RelationName,
				"inverse_relation_name": relModel.InverseRelationName,
				"cascade_delete":        relModel.CascadeDelete,
				"title_field":           relModel.TitleField,
				"update_time":           time.Now(),
			}
			if err := jsonbAssign(relUpdates, "field_filters_json", relModel.FieldFiltersJSON); err != nil {
				return err
			}
			if err := jsonbAssign(relUpdates, "display_fields_json", relModel.DisplayFieldsJSON); err != nil {
				return err
			}
			if err := jsonbAssign(relUpdates, "writeback_json", relModel.WritebackJSON); err != nil {
				return err
			}
			if err := tx.Model(&model.EntityRelation{}).Where("id = ?", rel.ID).Updates(relUpdates).Error; err != nil {
				return err
			}
		} else if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(relModel).Error; err != nil {
				return err
			}
		} else {
			return err
		}
	}
	if err := audit.Record(tx, model.EntityField{}.TableName(), old.ID, model.LogEventUpdate,
		"field", old.Label, label, uid); err != nil {
		return err
	}
	if old.Status != model.FieldStatusEnabled {
		if err := audit.Record(tx, model.EntityField{}.TableName(), old.ID, model.LogEventUpdate,
			"status", fmt.Sprintf("%d", old.Status), fmt.Sprintf("%d", model.FieldStatusEnabled), uid); err != nil {
			return err
		}
	}
	old.Type = typ
	old.Label = label
	old.ValidateJSON = spec.ValidateJSON
	old.OptionsJSON = spec.OptionsJSON
	old.PropsJSON = spec.PropsJSON
	old.DefaultSource = defaultSource
	old.Sort = spec.Sort
	old.Status = model.FieldStatusEnabled
	return nil
}
