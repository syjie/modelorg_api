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
	return syncFields(db, uid, entityID, specs, true, false)
}

// SyncReferenceFields 同步引用实体表单字段：只更新已有启用字段，不新增或停用物理列。
func SyncReferenceFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec) error {
	return syncFields(db, uid, entityID, specs, false, false)
}

// ValidateFlowBindings 仅检查流程字段与已存在的实体列是否兼容。
func ValidateFlowBindings(db *gorm.DB, entityID int64, specs []FieldSyncSpec) error {
	return syncFields(db, 0, entityID, specs, false, true)
}

func syncFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec, allowSchemaChanges, validateOnly bool) error {
	return db.Transaction(func(tx *gorm.DB) error {
		lock := lockLiveDesignWrite
		if !allowSchemaChanges {
			lock = LockEntityDesign
		}
		if err := lock(tx, entityID); err != nil {
			return err
		}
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
				if (validateOnly || e.PublishedVersionID != nil) && propsBool(old.PropsJSON, "multiple") != propsBool(spec.PropsJSON, "multiple") {
					return fmt.Errorf("%w：字段 %s 多值模式不一致", ErrTypeImmutable, field)
				}
			}
			if !exists {
				if typ == "signature" && e.Status == model.EntityStatusPublished {
					return ErrDesignDraftRequired
				}
				newCount++
			}
			if typ == "lookup" || typ == "masterDetail" {
				excludeID := int64(0)
				var existingField *model.EntityField
				if exists {
					var relation model.EntityRelation
					findErr := tx.Select("id", "target_entity_id").
						Where("entity_id = ? AND field_id = ?", entityID, old.ID).
						First(&relation).Error
					if findErr == nil {
						if !allowSchemaChanges && (validateOnly || e.PublishedVersionID != nil) && spec.Relation != nil && spec.Relation.TargetEntityID != 0 && spec.Relation.TargetEntityID != relation.TargetEntityID {
							return fmt.Errorf("%w：字段 %s 关联目标不一致", ErrTypeImmutable, field)
						}
						excludeID = relation.ID
						existingField = &old
					} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
						return findErr
					}
				}
				effectiveRelation, err := EffectiveSyncRelation(
					tx, entityID, existingField, spec.Relation, typ,
				)
				if err != nil {
					return err
				}
				if err := validateSyncRelation(
					tx, entityID, typ, effectiveRelation, excludeID,
				); err != nil {
					return fmt.Errorf("字段 %s：%w", field, err)
				}
			}
		}
		if err := validateSyncRelationsDesign(tx, entityID, specs); err != nil {
			return err
		}
		if validateOnly || !allowSchemaChanges && e.PublishedVersionID != nil {
			return nil
		}
		if allowSchemaChanges && len(existing)+newCount > maxFieldCount-defaultFieldCount {
			return ErrFieldCountExceeded
		}

		for _, spec := range specs {
			field := strings.TrimSpace(spec.Field)
			label := strings.TrimSpace(spec.Label)
			typ := strings.TrimSpace(spec.Type)
			old, exists := byField[field]
			var existingField *model.EntityField
			if exists {
				existingField = &old
			}
			effectiveRelation, err := EffectiveSyncRelation(
				tx, entityID, existingField, spec.Relation, typ,
			)
			if err != nil {
				return err
			}
			if typ == "masterDetail" && spec.Relation != nil && spec.Relation.TargetEntityID > 0 {
				excludeID := int64(0)
				if exists {
					var relation model.EntityRelation
					findErr := tx.Select("id").
						Where("entity_id = ? AND field_id = ?", entityID, old.ID).
						First(&relation).Error
					if findErr == nil {
						excludeID = relation.ID
					} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
						return findErr
					}
				}
				if err := ValidateMasterDetailConfig(
					tx,
					entityID,
					effectiveRelation.TargetEntityID,
					excludeID,
					effectiveRelation.SubtableJSON,
				); err != nil {
					return fmt.Errorf("字段 %s：%w", field, err)
				}
			}
			if exists {
				spec.Relation = effectiveRelation
				if err := syncExistingField(
					tx, &e, uid, &old, spec, typ, label,
				); err != nil {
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
			var candidateRelation *model.EntityRelation
			if (f.Type == "lookup" || f.Type == "masterDetail") &&
				effectiveRelation != nil && effectiveRelation.TargetEntityID > 0 {
				candidateRelation = relationModel(
					entityID, f.ID, f.Type, effectiveRelation,
				)
			}
			detail, err := GetEntity(tx, entityID)
			if err != nil {
				return err
			}
			detail = entityDetailWithFieldCandidate(
				detail, *f, candidateRelation,
			)
			if err := validateFieldAggregateCandidate(
				tx, detail, *f,
			); err != nil {
				return err
			}
			if err := ensureAggregateSourceCompatible(tx, f); err != nil {
				return err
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
			if err := recordFieldAudit(tx, model.LogEventAdd, nil, f, uid); err != nil {
				return err
			}
		}

		if allowSchemaChanges {
			for _, old := range byField {
				if _, keep := seen[old.Field]; keep || old.IsSystem || old.Status == model.FieldStatusDisabled {
					continue
				}
				if err := ensureFieldDisableAllowed(tx, &old); err != nil {
					return err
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
		if err := validateEntityDesignWrite(tx, entityID); err != nil {
			return err
		}
		detail, err := GetEntity(tx, entityID)
		if err != nil {
			return err
		}
		for _, issue := range ValidateEntityFormulaSet(detail, nil) {
			if !strings.HasPrefix(issue.Rule, "relation.writeback_") {
				continue
			}
			return fmt.Errorf("%w：%s", ErrValidateFailed, issue.Message)
		}
		return nil
	})
}

func validateSyncRelationsDesign(
	tx *gorm.DB,
	entityID int64,
	specs []FieldSyncSpec,
) error {
	detail, err := GetEntity(tx, entityID)
	if err != nil {
		return err
	}
	relations := append([]model.EntityRelation{}, detail.Relations...)
	for index, spec := range specs {
		typ := strings.TrimSpace(spec.Type)
		if typ != "lookup" && typ != "masterDetail" {
			continue
		}
		field := strings.TrimSpace(spec.Field)
		var existingField *model.EntityField
		for fieldIndex := range detail.Fields {
			if detail.Fields[fieldIndex].Field == field {
				existingField = &detail.Fields[fieldIndex]
				break
			}
		}
		effective, err := EffectiveSyncRelation(
			tx, entityID, existingField, spec.Relation, typ,
		)
		if err != nil {
			return err
		}
		fieldID := -int64(index + 1)
		if existingField != nil {
			fieldID = existingField.ID
		}
		relation := relationModel(entityID, fieldID, typ, effective)
		relation.ID = -int64(index + 1)
		replaced := false
		for relationIndex := range relations {
			if relations[relationIndex].FieldID != fieldID {
				continue
			}
			relation.ID = relations[relationIndex].ID
			relations[relationIndex] = *relation
			replaced = true
			break
		}
		if !replaced {
			relations = append(relations, *relation)
		}
	}
	result, err := ValidateEntityDesign(tx, entityID, &EntityDesignCandidate{
		Relations: &relations,
	})
	if err != nil {
		return err
	}
	if !result.Valid {
		return designValidationError(ErrValidateFailed, result)
	}
	return nil
}

func validateSyncRelation(
	tx *gorm.DB,
	entityID int64,
	fieldType string,
	rel *RelationInput,
	excludeRelationID int64,
) error {
	if rel == nil || rel.TargetEntityID <= 0 {
		return ErrRelationRequired
	}
	if err := validateOwnedTarget(tx, entityID, rel.TargetEntityID, fieldType); err != nil {
		return err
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
	if fieldType == "masterDetail" {
		return ValidateMasterDetailConfig(
			tx,
			entityID,
			rel.TargetEntityID,
			excludeRelationID,
			rel.SubtableJSON,
		)
	}
	return nil
}

// EffectiveSyncRelation 在设计检查和同步时复用省略的既有子表配置。
func EffectiveSyncRelation(
	tx *gorm.DB,
	entityID int64,
	old *model.EntityField,
	relation *RelationInput,
	fieldType string,
) (*RelationInput, error) {
	if relation == nil || fieldType != "masterDetail" ||
		relation.SubtableJSON != nil || old == nil {
		return relation, nil
	}
	var existing model.EntityRelation
	err := tx.Where(
		"entity_id = ? AND field_id = ?", entityID, old.ID,
	).Take(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return relation, nil
	}
	if err != nil {
		return nil, err
	}
	copied := *relation
	copied.SubtableJSON = cloneMap(existing.SubtableJSON)
	return &copied, nil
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
	var prospectiveRelation *model.EntityRelation
	if spec.Relation != nil && (typ == "lookup" || typ == "masterDetail") {
		prospectiveRelation = relationModel(
			old.EntityID, old.ID, typ, spec.Relation,
		)
	}
	detail, err := GetEntity(tx, old.EntityID)
	if err != nil {
		return err
	}
	detail = entityDetailWithFieldCandidate(
		detail, prospective, prospectiveRelation,
	)
	if err := validateFieldAggregateCandidate(
		tx, detail, prospective,
	); err != nil {
		return err
	}
	if err := ensureAggregateSourceCompatible(tx, &prospective); err != nil {
		return err
	}
	if old.Type == "masterDetail" || typ == "masterDetail" {
		var existing model.EntityRelation
		findErr := tx.Where(
			"field_id = ? AND entity_id = ?",
			old.ID, old.EntityID,
		).Take(&existing).Error
		switch {
		case findErr == nil:
			changed :=
				normalizeRelationType(existing.Type) !=
					normalizeRelationType(typ) ||
					(spec.Relation != nil &&
						existing.TargetEntityID != spec.Relation.TargetEntityID)
			if changed && old.Type == "masterDetail" {
				if err := ensureFieldRelationChangeAllowed(tx, old); err != nil {
					return err
				}
			}
		case errors.Is(findErr, gorm.ErrRecordNotFound):
		default:
			return findErr
		}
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
				"type":                  relModel.Type,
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
			if err := jsonbAssign(relUpdates, "subtable_json", relModel.SubtableJSON); err != nil {
				return err
			}
			writeback := mergeRelationWriteback(
				rel.WritebackJSON, relModel.WritebackJSON,
			)
			if err := jsonbAssign(relUpdates, "writeback_json", writeback); err != nil {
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
	next := *old
	next.Type = typ
	next.Label = label
	next.ValidateJSON = spec.ValidateJSON
	next.OptionsJSON = spec.OptionsJSON
	next.PropsJSON = spec.PropsJSON
	next.DefaultSource = defaultSource
	next.Sort = spec.Sort
	next.Status = model.FieldStatusEnabled
	if err := recordFieldAudit(tx, model.LogEventUpdate, old, &next, uid); err != nil {
		return err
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

func mergeRelationWriteback(
	existing, incoming map[string]any,
) map[string]any {
	if len(incoming) == 0 {
		return existing
	}
	if len(existing) == 0 {
		return incoming
	}
	merged := make(map[string]any, len(existing)+len(incoming))
	for key, value := range existing {
		merged[key] = value
	}
	for key, value := range incoming {
		merged[key] = value
	}
	return merged
}

// SyncInitialFlowFields keeps an unpublished private flow's form definition and
// its managed entity draft at the same revision without touching business tables.
func SyncInitialFlowFields(db *gorm.DB, uid, entityID int64, specs []FieldSyncSpec) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		var entity model.Entity
		if err := tx.First(&entity, entityID).Error; err != nil {
			return err
		}
		if !entity.IsSystem || entity.Status != model.EntityStatusDraft || entity.PublishedVersionID != nil {
			return ErrDesignDraftRequired
		}
		draft, err := GetDesignDraft(tx, entityID)
		if err != nil {
			return err
		}
		if draft == nil || draft.BaseVersionID != 0 {
			return ErrDesignDraftRequired
		}
		before, err := currentDesignSnapshot(tx, entityID)
		if err != nil {
			return err
		}
		metadata, err := designMetadata(before)
		if err != nil {
			return err
		}
		if !sameJSONValue(metadata, draft.DesignJSON) {
			return ErrVersionConflict
		}
		if err := SyncFields(publishingDesign(tx, entityID), uid, entityID, specs); err != nil {
			return err
		}
		after, err := currentDesignSnapshot(tx, entityID)
		if err != nil {
			return err
		}
		next, err := designMetadata(after)
		if err != nil {
			return err
		}
		if sameJSONValue(next, metadata) {
			return nil
		}
		result := tx.Model(&model.EntityDesignDraft{}).Where("entity_id = ? AND revision = ?", entityID, draft.Revision).
			Updates(map[string]any{"design_json": next, "revision": draft.Revision + 1, "update_uid": uid, "update_time": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrVersionConflict
		}
		return audit.Record(tx, draft.TableName(), entityID, model.LogEventUpdate, "revision", fmt.Sprint(draft.Revision), fmt.Sprint(draft.Revision+1), uid)
	})
}
