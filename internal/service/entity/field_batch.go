package entity

import (
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FieldBatchIssue 字段批量预检中的单行问题。
type FieldBatchIssue struct {
	Row      int    `json:"row"`
	Field    string `json:"field,omitempty"`
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// FieldPreviewRow 批量预检中的一行处理结果。
type FieldPreviewRow struct {
	Row           int      `json:"row"`
	Field         string   `json:"field"`
	Label         string   `json:"label,omitempty"`
	Type          string   `json:"type,omitempty"`
	Action        string   `json:"action"`
	WillAddColumn bool     `json:"will_add_column"`
	Warnings      []string `json:"warnings"`
}

// FieldBatchPreview 字段批量新增预检结果。
type FieldBatchPreview struct {
	EntityID  int64             `json:"entity_id"`
	Valid     bool              `json:"valid"`
	Rows      []FieldPreviewRow `json:"rows"`
	Issues    []FieldBatchIssue `json:"issues"`
	CanCommit bool              `json:"can_commit"`
	Mode      string            `json:"mode"`
}

// FieldBatchError 表示批量新增在最终写入前复核失败。
type FieldBatchError struct {
	Issues []FieldBatchIssue
}

func (e *FieldBatchError) Error() string {
	if len(e.Issues) == 0 {
		return "字段批量校验失败"
	}
	first := e.Issues[0]
	if first.Row > 0 {
		return fmt.Sprintf("字段批量校验失败：第 %d 行 %s", first.Row, first.Message)
	}
	return "字段批量校验失败：" + first.Message
}

// PreviewFields 对单字段或批量字段执行与落库相同的结构校验，不写数据库或 DDL。
func PreviewFields(db *gorm.DB, entityID int64, inputs []FieldInput) (*FieldBatchPreview, error) {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntityNotFound
		}
		return nil, err
	}
	return buildFieldBatchPreview(db, &e, inputs)
}

// BatchAddFields 在一个事务中批量创建字段；仅草稿实体允许，避免已发布实体绕过逐字段写入保护。
func BatchAddFields(db *gorm.DB, uid, entityID int64, inputs []FieldInput) ([]*model.EntityField, error) {
	if len(inputs) == 0 {
		return nil, errors.New("至少提供一个字段")
	}
	var saved []*model.EntityField
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var e model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if e.Status != model.EntityStatusDraft {
			return errors.New("批量新增字段仅允许草稿实体；已发布实体请逐字段预览并确认立即加列")
		}
		preview, err := buildFieldBatchPreview(tx, &e, inputs)
		if err != nil {
			return err
		}
		if !preview.Valid {
			return &FieldBatchError{Issues: preview.Issues}
		}
		for _, input := range inputs {
			field, err := AddField(tx, nil, uid, entityID, input)
			if err != nil {
				return err
			}
			saved = append(saved, field)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func buildFieldBatchPreview(db *gorm.DB, e *model.Entity, inputs []FieldInput) (*FieldBatchPreview, error) {
	var existing []model.EntityField
	if err := db.Where("entity_id = ?", e.ID).Find(&existing).Error; err != nil {
		return nil, err
	}
	existingNames := make(map[string]struct{}, len(existing))
	for _, item := range existing {
		existingNames[item.Field] = struct{}{}
	}
	seen := make(map[string]int, len(inputs))
	result := &FieldBatchPreview{
		EntityID:  e.ID,
		Rows:      make([]FieldPreviewRow, 0, len(inputs)),
		Issues:    make([]FieldBatchIssue, 0),
		CanCommit: e.Status == model.EntityStatusDraft,
		Mode:      "deferred_ddl",
	}
	if e.Status == model.EntityStatusPublished {
		result.Mode = "immediate_add_column"
	}
	if len(existing)+len(inputs) > maxFieldCount-defaultFieldCount {
		result.Issues = append(result.Issues, FieldBatchIssue{
			Code:     "field.limit_exceeded",
			Severity: "error",
			Message:  ErrFieldCountExceeded.Error(),
		})
	}

	for index, input := range inputs {
		rowNo := index + 1
		previousIssues := len(result.Issues)
		input.Field = strings.TrimSpace(input.Field)
		input.Label = strings.TrimSpace(input.Label)
		input.Type = strings.TrimSpace(input.Type)
		row := FieldPreviewRow{
			Row:           rowNo,
			Field:         input.Field,
			Label:         input.Label,
			Type:          input.Type,
			Action:        result.Mode,
			WillAddColumn: e.Status == model.EntityStatusPublished && input.Type != "masterDetail",
			Warnings:      []string{},
		}

		if input.Field == "" {
			result.Issues = append(result.Issues, FieldBatchIssue{
				Row: rowNo, Code: "field.name_required", Severity: "error", Message: "字段名不能为空",
			})
		} else if firstRow, duplicate := seen[input.Field]; duplicate {
			result.Issues = append(result.Issues, FieldBatchIssue{
				Row: rowNo, Field: input.Field, Code: "field.duplicate_in_batch", Severity: "error",
				Message: fmt.Sprintf("字段名与第 %d 行重复", firstRow),
			})
		} else {
			seen[input.Field] = rowNo
			if _, exists := existingNames[input.Field]; exists {
				result.Issues = append(result.Issues, FieldBatchIssue{
					Row: rowNo, Field: input.Field, Code: "field.duplicate", Severity: "error",
					Message: ErrFieldNameExists.Error(),
				})
			}
		}

		defaultSource, ok := NormalizeDefaultSource(input.DefaultSource)
		if !ok {
			result.Issues = append(result.Issues, FieldBatchIssue{
				Row: rowNo, Field: input.Field, Code: "field.default_source_invalid", Severity: "error",
				Message: fmt.Sprintf("default_source 不合法：%s", input.DefaultSource),
			})
		}
		input.DefaultSource = defaultSource
		if fieldErr := validateFieldInputBasics(input); fieldErr != nil {
			code := "field.invalid"
			switch {
			case errors.Is(fieldErr, ErrInvalidFieldName):
				code = "field.name_invalid"
			case errors.Is(fieldErr, ErrReservedField):
				code = "field.reserved"
			case errors.Is(fieldErr, ErrInvalidFieldType):
				code = "field.type_invalid"
			case errors.Is(fieldErr, ErrLabelRequired):
				code = "field.label_required"
			case errors.Is(fieldErr, ErrRelationRequired):
				code = "field.relation_required"
			}
			// 已单独报告的重复/空值不重复返回同类错误。
			if !(code == "field.name_invalid" && strings.TrimSpace(input.Field) == "") {
				result.Issues = append(result.Issues, FieldBatchIssue{
					Row: rowNo, Field: input.Field, Code: code, Severity: "error", Message: fieldErr.Error(),
				})
			}
		}
		if input.Type == "lookup" || input.Type == "masterDetail" {
			if input.Relation != nil && input.Relation.TargetEntityID > 0 {
				var count int64
				if err := db.Model(&model.Entity{}).Where("id = ?", input.Relation.TargetEntityID).Count(&count).Error; err != nil {
					return nil, err
				}
				switch {
				case count == 0:
					result.Issues = append(result.Issues, FieldBatchIssue{
						Row: rowNo, Field: input.Field, Code: "field.relation_target_missing", Severity: "error",
						Message: ErrRelationTarget.Error(),
					})
				case input.Relation.TargetEntityID == e.ID:
					result.Issues = append(result.Issues, FieldBatchIssue{
						Row: rowNo, Field: input.Field, Code: "field.self_relation", Severity: "error",
						Message: ErrSelfRelation.Error(),
					})
				}
			}
		}
		if len(result.Issues) == previousIssues {
			candidate := previewFieldCandidate(input, rowNo)
			candidate.EntityID = e.ID
			existing = append(existing, candidate)
			for _, issue := range ValidateFieldFormula(&candidate, existing) {
				result.Issues = append(result.Issues, FieldBatchIssue{
					Row: rowNo, Field: input.Field, Code: issue.Code, Severity: "error", Message: issue.Message,
				})
			}
		}
		if input.Type == "masterDetail" {
			row.Warnings = append(row.Warnings, "明细由从表保存，主表不新增列")
		} else if e.Status == model.EntityStatusPublished {
			row.Warnings = append(row.Warnings, "确认后将立即在实体物理表新增真实列")
		} else {
			row.Warnings = append(row.Warnings, "仅写字段元数据，发布时统一创建物理列")
		}
		result.Rows = append(result.Rows, row)
	}
	for _, issue := range collectPhysicalFieldIssues(e.ID, existing) {
		if issue.FieldID < 0 {
			result.Issues = append(result.Issues, FieldBatchIssue{
				Row: int(-issue.FieldID), Field: issue.Field, Code: issue.Rule, Severity: "error", Message: issue.Message,
			})
		}
	}
	result.Valid = len(result.Issues) == 0
	return result, nil
}

// 负数临时标识用于将公共校验结果定位回原始行，不写入字段表。
func previewFieldCandidate(input FieldInput, row int) model.EntityField {
	return model.EntityField{
		ID: -int64(row), Field: input.Field, Label: input.Label, Type: input.Type, LabelsJSON: input.LabelsJSON,
		PropsJSON: input.PropsJSON, FormulaJSON: input.FormulaJSON, ValidateJSON: input.ValidateJSON,
		DefaultSource: input.DefaultSource, OptionsJSON: input.OptionsJSON, Status: model.FieldStatusEnabled,
	}
}
