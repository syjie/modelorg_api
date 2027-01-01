package entity

import (
	"encoding/json"
	"errors"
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
	SortJSON            map[string]any `json:"sort_json"`
	SubtableJSON        map[string]any `json:"subtable_json"`
	WritebackJSON       map[string]any `json:"writeback_json"`
}

// FieldInput 新增字段入参。
type FieldInput struct {
	Field         string           `json:"field"`
	Type          string           `json:"type"`
	Label         string           `json:"label"`
	LabelsJSON    map[string]any   `json:"labels_json"`
	ValidateJSON  map[string]any   `json:"validate_json"`
	OptionsJSON   []map[string]any `json:"options_json"`
	PropsJSON     map[string]any   `json:"props_json"`
	FormulaJSON   map[string]any   `json:"formula_json"`
	DefaultSource string           `json:"default_source"`
	Sort          int              `json:"sort"`
	Relation      *RelationInput   `json:"relation"`
}

// FieldUpdateInput 更新字段入参（label/校验/选项/属性/默认值/排序/关系）。
type FieldUpdateInput struct {
	Label         string           `json:"label"`
	LabelsJSON    map[string]any   `json:"labels_json"`
	ValidateJSON  map[string]any   `json:"validate_json"`
	OptionsJSON   []map[string]any `json:"options_json"`
	PropsJSON     map[string]any   `json:"props_json"`
	FormulaJSON   map[string]any   `json:"formula_json"`
	DefaultSource string           `json:"default_source"`
	Sort          int              `json:"sort"`
	Relation      *RelationInput   `json:"relation"`
}

// ErrRelationNotFound 表示字段没有对应的关联关系，或关系 ID 不属于该字段。
var ErrRelationNotFound = errors.New("关联关系不存在")

// AddField 新增字段。
// 草稿/下架实体仅写元数据（发布时统一 DDL）；已发布实体立即执行加列（新列只增不删）。
func AddField(db, ddlDB *gorm.DB, uid, entityID int64, in FieldInput) (*model.EntityField, error) {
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
	f := &model.EntityField{
		EntityID:      entityID,
		Field:         in.Field,
		Type:          in.Type,
		Label:         in.Label,
		LabelsJSON:    in.LabelsJSON,
		ValidateJSON:  in.ValidateJSON,
		OptionsJSON:   in.OptionsJSON,
		PropsJSON:     in.PropsJSON,
		FormulaJSON:   stampFormulaActivation(nil, in.FormulaJSON, time.Now()),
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
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var e model.Entity
		if err := tx.First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		var count int64
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", entityID, in.Field).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrFieldNameExists
		}
		var total int64
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ?", entityID).
			Count(&total).Error; err != nil {
			return err
		}
		if total >= maxFieldCount-defaultFieldCount {
			return ErrFieldCountExceeded
		}
		if in.Type == "lookup" || in.Type == "masterDetail" {
			if err := validateOwnedTarget(tx, entityID, in.Relation.TargetEntityID, in.Type); err != nil {
				return err
			}
			if err := tx.Model(&model.Entity{}).
				Where("id = ?", in.Relation.TargetEntityID).
				Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrRelationTarget
			}
			if in.Relation.TargetEntityID == entityID {
				return ErrSelfRelation
			}
			if in.Type == "masterDetail" {
				config, err := NormalizeMasterDetailSubtableConfig(
					in.Relation.SubtableJSON,
				)
				if err != nil {
					return err
				}
				if err := validateMasterDetailSubtableConfigForTarget(
					tx, config, in.Relation.TargetEntityID,
				); err != nil {
					return err
				}
			}
		}
		var candidateRelation *model.EntityRelation
		if in.Relation != nil &&
			(f.Type == "lookup" || f.Type == "masterDetail") &&
			in.Relation.TargetEntityID > 0 {
			candidateRelation = relationModel(
				entityID, f.ID, f.Type, in.Relation,
			)
		}
		detail, err := GetEntity(tx, entityID)
		if err != nil {
			return err
		}
		detail = entityDetailWithFieldCandidate(
			detail, *f, candidateRelation,
		)
		for _, issue := range collectPhysicalFieldIssues(entityID, detail.Fields) {
			if issue.Field == f.Field {
				return fmt.Errorf("%w：%s", ErrValidateFailed, issue.Message)
			}
		}
		if !applyingCompleteDesign(tx, entityID) {
			if err := validateFieldAggregateCandidate(tx, detail, *f); err != nil {
				return err
			}
		}
		if err := ensureAggregateSourceCompatible(tx, f); err != nil {
			return err
		}
		if err := validateFieldFormulaCandidate(
			tx, entityID, *f, candidateRelation,
		); err != nil {
			return err
		}
		if f.Type == "masterDetail" && in.Relation != nil {
			if err := validateMasterDetailRelation(
				tx, entityID, in.Relation.TargetEntityID, 0,
			); err != nil {
				return err
			}
		}
		publishing, _ := tx.Statement.Context.Value(publishDesignKey{}).(int64)
		if e.Status == model.EntityStatusPublished && publishing != entityID {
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
		if err := validateEntityDesignWrite(tx, entityID); err != nil {
			return err
		}
		return recordFieldAudit(tx, model.LogEventAdd, nil, f, uid)
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

// UpdateField 更新字段。已发布实体禁止改字段名/类型/多值属性（列签名不得变化）。
func UpdateField(db, ddlDB *gorm.DB, uid, fieldID int64, in FieldUpdateInput) error {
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
	var locator model.EntityField
	if err := db.Select("entity_id").First(&locator, fieldID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrFieldNotFound
		}
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, locator.EntityID); err != nil {
			return err
		}
		locked, err := lockField(tx, fieldID)
		if err != nil {
			return err
		}
		var entity model.Entity
		if err := tx.First(&entity, locked.EntityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		oldField := *locked
		f := *locked
		f.FormulaJSON = stampFormulaActivation(
			oldField.FormulaJSON, in.FormulaJSON, time.Now(),
		)
		f.Label = in.Label
		if in.LabelsJSON != nil {
			f.LabelsJSON = in.LabelsJSON
		}
		f.ValidateJSON = in.ValidateJSON
		f.OptionsJSON = in.OptionsJSON
		f.PropsJSON = in.PropsJSON
		f.DefaultSource = in.DefaultSource
		f.Sort = in.Sort
		if fieldWriterChanged(oldField, f) {
			if err := guardLiveWriterChange(tx, f.EntityID); err != nil {
				return err
			}
		}

		relationType := f.Type == "lookup" || f.Type == "masterDetail"
		if in.Relation != nil && relationType {
			if err := validateRelationRequired(f.Type, in.Relation); err != nil {
				return err
			}
			if err := validateOwnedTarget(tx, f.EntityID, in.Relation.TargetEntityID, f.Type); err != nil {
				return err
			}
		}
		var existingRelation model.EntityRelation
		existingRelationFound := false
		existingRelationID := int64(0)
		if in.Relation != nil && relationType {
			query := tx.Where(
				"entity_id = ? AND field_id = ?",
				f.EntityID,
				f.ID,
			)
			if in.Relation.ID > 0 {
				query = query.Where("id = ?", in.Relation.ID)
			}
			findErr := query.First(&existingRelation).Error
			switch {
			case findErr == nil:
				existingRelationFound = true
				existingRelationID = existingRelation.ID
			case errors.Is(findErr, gorm.ErrRecordNotFound):
				if in.Relation.ID > 0 {
					return ErrRelationNotFound
				}
			default:
				return findErr
			}
		}
		effectiveRelation := in.Relation
		if in.Relation != nil && relationType &&
			in.Relation.SubtableJSON == nil &&
			existingRelationFound {
			copied := *in.Relation
			copied.SubtableJSON = cloneMap(existingRelation.SubtableJSON)
			effectiveRelation = &copied
		}
		if f.Type == "masterDetail" && effectiveRelation != nil {
			if err := ValidateMasterDetailConfig(
				tx,
				f.EntityID,
				effectiveRelation.TargetEntityID,
				existingRelationID,
				effectiveRelation.SubtableJSON,
			); err != nil {
				return err
			}
		}
		var candidateRelation *model.EntityRelation
		if effectiveRelation != nil && relationType {
			candidateRelation = relationModel(
				f.EntityID, f.ID, f.Type, effectiveRelation,
			)
			if existingRelationID > 0 {
				candidateRelation.ID = existingRelationID
			}
		}
		if err := validateFieldFormulaCandidate(
			tx, f.EntityID, f, candidateRelation,
		); err != nil {
			return err
		}
		detail, err := GetEntity(tx, f.EntityID)
		if err != nil {
			return err
		}
		detail = entityDetailWithFieldCandidate(
			detail, f, candidateRelation,
		)
		if !applyingCompleteDesign(tx, f.EntityID) {
			if err := validateFieldAggregateCandidate(tx, detail, f); err != nil {
				return err
			}
		}
		if err := ensureAggregateSourceCompatible(tx, &f); err != nil {
			return err
		}
		if entity.Status == model.EntityStatusPublished {
			oldSig := ColumnSignature(&oldField)
			f2 := f
			mergeFieldUpdate(&f2, in)
			if ColumnSignature(&f2) != oldSig {
				return ErrTypeImmutable
			}
		}
		relationSignatureChanged := false
		if in.Relation != nil && relationType {
			if !existingRelationFound {
				relationSignatureChanged = true
			} else {
				relationSignatureChanged =
					normalizeRelationType(existingRelation.Type) !=
						normalizeRelationType(f.Type) ||
						existingRelation.TargetEntityID !=
							in.Relation.TargetEntityID
			}
		}
		if relationSignatureChanged {
			if err := ensureFieldRelationChangeAllowed(tx, locked); err != nil {
				return err
			}
		}
		updates := map[string]any{
			"label":          f.Label,
			"default_source": f.DefaultSource,
			"sort":           f.Sort,
			"update_uid":     uid,
			"update_time":    time.Now(),
		}
		if in.LabelsJSON != nil {
			if err := jsonbAssign(updates, "labels_json", f.LabelsJSON); err != nil {
				return err
			}
		}
		if err := jsonbAssign(updates, "validate_json", f.ValidateJSON); err != nil {
			return err
		}
		if err := jsonbAssign(updates, "options_json", f.OptionsJSON); err != nil {
			return err
		}
		if err := jsonbAssign(updates, "props_json", f.PropsJSON); err != nil {
			return err
		}
		if err := jsonbAssign(updates, "formula_json", f.FormulaJSON); err != nil {
			return err
		}
		fieldUpdate := tx.Model(&model.EntityField{}).
			Where("id = ? AND entity_id = ?", f.ID, f.EntityID).
			Updates(updates)
		if fieldUpdate.Error != nil {
			return fieldUpdate.Error
		}
		if fieldUpdate.RowsAffected == 0 {
			return ErrFieldNotFound
		}
		if effectiveRelation != nil && relationType {
			rel := relationModel(f.EntityID, f.ID, f.Type, effectiveRelation)
			rel.ID = existingRelationID
			if existingRelationID > 0 {
				relUpdates := map[string]any{
					"type":                  rel.Type,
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
					"sort_json":           rel.SortJSON,
					"subtable_json":       rel.SubtableJSON,
					"writeback_json":      rel.WritebackJSON,
				} {
					if err := jsonbAssign(relUpdates, col, v); err != nil {
						return err
					}
				}
				relationUpdate := tx.Model(&model.EntityRelation{}).
					Where(
						"id = ? AND entity_id = ? AND field_id = ?",
						existingRelationID,
						f.EntityID,
						f.ID,
					).
					Updates(relUpdates)
				if relationUpdate.Error != nil {
					return relationUpdate.Error
				}
				if relationUpdate.RowsAffected == 0 {
					return ErrRelationNotFound
				}
			} else if err := tx.Create(rel).Error; err != nil {
				return err
			}
		}
		if err := validateEntityDesignWrite(tx, f.EntityID); err != nil {
			return err
		}
		return recordFieldAudit(tx, model.LogEventUpdate, &oldField, &f, uid)
	})
}

func validateEntityDesignWrite(tx *gorm.DB, entityID int64) error {
	// Managed publication validates the complete candidate before applying any
	// metadata and revalidates it after every field, relation and layout is saved.
	if applyingCompleteDesign(tx, entityID) {
		return nil
	}
	result, err := ValidateEntityDesign(tx, entityID, nil)
	if err != nil {
		return err
	}
	if !result.Valid {
		return designValidationError(ErrValidateFailed, result)
	}
	return nil
}

// DisableField 停用字段（隐藏 + 不可写，列保留）。
func DisableField(db *gorm.DB, uid, fieldID int64) error {
	var locator model.EntityField
	if err := db.Select("entity_id").First(&locator, fieldID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrFieldNotFound
		}
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, locator.EntityID); err != nil {
			return err
		}
		field, err := lockField(tx, fieldID)
		if err != nil {
			return err
		}
		if field.IsSystem {
			return fmt.Errorf("系统标准字段不可停用")
		}
		if err := ensureFieldDisableAllowed(tx, field); err != nil {
			return err
		}
		detail, err := GetEntity(tx, field.EntityID)
		if err != nil {
			return err
		}
		candidateFields := append([]model.EntityField{}, detail.Fields...)
		for index := range candidateFields {
			if candidateFields[index].ID == field.ID {
				candidateFields[index].Status = model.FieldStatusDisabled
				break
			}
		}
		validation, err := ValidateEntityDesign(
			tx,
			field.EntityID,
			&EntityDesignCandidate{Fields: &candidateFields},
		)
		if err != nil {
			return err
		}
		if !validation.Valid {
			return designValidationError(ErrValidateFailed, validation)
		}
		if err := tx.Model(field).Updates(map[string]any{
			"status":      model.FieldStatusDisabled,
			"update_uid":  uid,
			"update_time": time.Now(),
		}).Error; err != nil {
			return err
		}
		return audit.Record(tx, model.EntityField{}.TableName(), field.ID, model.LogEventUpdate,
			"status", fmt.Sprintf("%d", field.Status), fmt.Sprintf("%d", model.FieldStatusDisabled), uid)
	})
}

func mergeFieldUpdate(f *model.EntityField, in FieldUpdateInput) {
	f.Label = in.Label
	f.ValidateJSON = in.ValidateJSON
	f.OptionsJSON = in.OptionsJSON
	f.PropsJSON = in.PropsJSON
	f.FormulaJSON = in.FormulaJSON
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
		if rel == nil || rel.TargetEntityID <= 0 {
			return ErrRelationRequired
		}
		if ftype == "lookup" {
			for code, value := range rel.FieldFiltersJSON {
				if !validSimpleFilter(value) {
					return fmt.Errorf("%w：查找条件 %s 必须为等值条件或非空列表", ErrValidateFailed, code)
				}
			}
		}
		if _, err := NormalizeMasterDetailSubtableConfig(rel.SubtableJSON); err != nil {
			return err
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
	fieldFilters := in.FieldFiltersJSON
	if fieldFilters == nil {
		fieldFilters = map[string]any{}
	}
	displayFields := in.DisplayFieldsJSON
	if displayFields == nil {
		displayFields = []string{}
	}
	sortConfig := in.SortJSON
	if sortConfig == nil {
		sortConfig = map[string]any{}
	}
	writeback := in.WritebackJSON
	if writeback == nil {
		writeback = map[string]any{}
	}
	subtable := map[string]any{}
	if relType == "masterDetail" && in.SubtableJSON != nil {
		subtable = cloneMap(in.SubtableJSON)
		delete(subtable, "columns_restricted")
	}
	return &model.EntityRelation{
		EntityID:            entityID,
		Type:                normalizeRelationType(relType),
		FieldID:             fieldID,
		TargetEntityID:      in.TargetEntityID,
		RelationName:        in.RelationName,
		InverseRelationName: in.InverseRelationName,
		CascadeDelete:       in.CascadeDelete,
		FieldFiltersJSON:    fieldFilters,
		DisplayFieldsJSON:   displayFields,
		TitleField:          in.TitleField,
		SortJSON:            sortConfig,
		SubtableJSON:        subtable,
		WritebackJSON:       writeback,
	}
}

func formulaMetadataSignature(value map[string]any) string {
	if len(value) == 0 {
		return ""
	}
	copied := cloneMap(value)
	for _, key := range []string{"activated_at", "id", "name", "target"} {
		delete(copied, key)
	}
	data, err := json.Marshal(copied)
	if err != nil {
		return fmt.Sprint(copied)
	}
	return string(data)
}

func stampFormulaActivation(
	previous, next map[string]any,
	now time.Time,
) map[string]any {
	if len(next) == 0 || strings.TrimSpace(fmt.Sprint(next["expression"])) == "" {
		return nil
	}
	result := cloneMap(next)
	if formulaMetadataSignature(previous) == formulaMetadataSignature(result) {
		if activated, _ := previous["activated_at"].(string); activated != "" {
			result["activated_at"] = activated
			return result
		}
	}
	result["activated_at"] = now.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	return result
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

// LockEntityDesign 串行化同一实体的字段、规则和流程设计变更。
func LockEntityDesign(tx *gorm.DB, entityID int64) error {
	return acquirePublishLock(tx, entityID)
}
