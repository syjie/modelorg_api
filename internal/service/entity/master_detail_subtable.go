package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"

	"gorm.io/gorm"
)

const (
	// MasterDetailColumnEdit 表示子表列可查看并编辑。
	MasterDetailColumnEdit = "edit"
	// MasterDetailColumnRead 表示子表列只读。
	MasterDetailColumnRead = "read"
	// MasterDetailColumnHidden 表示子表列隐藏。
	MasterDetailColumnHidden = "hidden"

	masterDetailSummaryNone   = "none"
	masterDetailSummaryTop    = "top"
	masterDetailSummaryBottom = "bottom"
)

// MasterDetailColumnConfig 是子表列在关系级配置中的可见与编辑权限。
type MasterDetailColumnConfig struct {
	Field      string `json:"field"`
	Permission string `json:"permission"`
}

// MasterDetailSubtableConfig 是关系级子表行数、操作与展示配置。
type MasterDetailSubtableConfig struct {
	MinRows         int                        `json:"min_rows"`
	MaxRows         int                        `json:"max_rows"`
	AllowAdd        bool                       `json:"allow_add"`
	AllowDelete     bool                       `json:"allow_delete"`
	AllowCopy       bool                       `json:"allow_copy"`
	AllowSort       bool                       `json:"allow_sort"`
	Columns         []MasterDetailColumnConfig `json:"columns"`
	SummaryPosition string                     `json:"summary_position"`
	// ColumnsRestricted 标记空 Columns 仍表示严格白名单，用于裁剪后的运行态元数据。
	ColumnsRestricted bool `json:"columns_restricted,omitempty"`
}

type masterDetailSubtableConfigInput struct {
	MinRows         *int                       `json:"min_rows"`
	MaxRows         *int                       `json:"max_rows"`
	AllowAdd        *bool                      `json:"allow_add"`
	AllowDelete     *bool                      `json:"allow_delete"`
	AllowCopy       *bool                      `json:"allow_copy"`
	AllowSort       *bool                      `json:"allow_sort"`
	Columns         []MasterDetailColumnConfig `json:"columns"`
	SummaryPosition *string                    `json:"summary_position"`
}

// NormalizeMasterDetailSubtableConfig 校验并补齐关系级子表配置。
func NormalizeMasterDetailSubtableConfig(
	raw map[string]any,
) (MasterDetailSubtableConfig, error) {
	config := MasterDetailSubtableConfig{
		AllowAdd:        true,
		AllowDelete:     true,
		AllowCopy:       true,
		AllowSort:       true,
		Columns:         []MasterDetailColumnConfig{},
		SummaryPosition: masterDetailSummaryBottom,
	}
	if _, exists := raw["columns_restricted"]; exists {
		return config, errors.New("columns_restricted 仅用于运行态，不能保存")
	}
	if len(raw) == 0 {
		return config, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return config, fmt.Errorf("子表配置无法编码：%w", err)
	}
	var input masterDetailSubtableConfigInput
	if err := jsoncodec.Unmarshal(data, &input); err != nil {
		return config, fmt.Errorf("子表配置格式不正确：%w", err)
	}
	if input.MinRows != nil {
		config.MinRows = *input.MinRows
	}
	if input.MaxRows != nil {
		config.MaxRows = *input.MaxRows
	}
	if input.AllowAdd != nil {
		config.AllowAdd = *input.AllowAdd
	}
	if input.AllowDelete != nil {
		config.AllowDelete = *input.AllowDelete
	}
	if input.AllowCopy != nil {
		config.AllowCopy = *input.AllowCopy
	}
	if input.AllowSort != nil {
		config.AllowSort = *input.AllowSort
	}
	if input.SummaryPosition != nil {
		config.SummaryPosition = strings.ToLower(strings.TrimSpace(*input.SummaryPosition))
	}
	if config.MinRows < 0 || config.MinRows > maxMasterDetailRows {
		return config, fmt.Errorf("子表最少行数必须在 0 到 %d 之间", maxMasterDetailRows)
	}
	if config.MaxRows < 0 || config.MaxRows > maxMasterDetailRows {
		return config, fmt.Errorf("子表最多行数必须在 0 到 %d 之间", maxMasterDetailRows)
	}
	if config.MaxRows > 0 && config.MinRows > config.MaxRows {
		return config, errors.New("子表最少行数不能大于最多行数")
	}
	switch config.SummaryPosition {
	case masterDetailSummaryNone, masterDetailSummaryTop, masterDetailSummaryBottom:
	default:
		return config, errors.New("子表汇总位置只支持 none、top、bottom")
	}
	seen := make(map[string]bool, len(input.Columns))
	config.Columns = make([]MasterDetailColumnConfig, 0, len(input.Columns))
	for index, rawColumn := range input.Columns {
		field := strings.TrimSpace(rawColumn.Field)
		permission := strings.ToLower(strings.TrimSpace(rawColumn.Permission))
		if permission == "" {
			permission = MasterDetailColumnEdit
		}
		if field == "" {
			return config, fmt.Errorf("子表第 %d 列缺少字段", index+1)
		}
		if seen[field] {
			return config, fmt.Errorf("子表列 %s 重复", field)
		}
		switch permission {
		case MasterDetailColumnEdit, MasterDetailColumnRead, MasterDetailColumnHidden:
		default:
			return config, fmt.Errorf("子表列 %s 权限只支持 edit、read、hidden", field)
		}
		seen[field] = true
		config.Columns = append(config.Columns, MasterDetailColumnConfig{
			Field: field, Permission: permission,
		})
	}
	return config, nil
}

// MasterDetailSubtableConfigOf 读取一个关系的规范化子表配置。
func MasterDetailSubtableConfigOf(
	relation model.EntityRelation,
) (MasterDetailSubtableConfig, error) {
	return NormalizeMasterDetailSubtableConfig(map[string]any(relation.SubtableJSON))
}

func validateMasterDetailSubtableFields(
	config MasterDetailSubtableConfig,
	fields []model.EntityField,
) error {
	byName := make(map[string]model.EntityField, len(fields))
	for _, field := range fields {
		byName[field.Field] = field
	}
	for _, column := range config.Columns {
		field, exists := byName[column.Field]
		if !exists || field.Status != model.FieldStatusEnabled {
			return fmt.Errorf("子表列 %s 不存在或已停用", column.Field)
		}
		if field.Type == "masterDetail" {
			return fmt.Errorf("子表列 %s 不能再次嵌套主从明细", column.Field)
		}
	}
	return nil
}

func validateMasterDetailSubtableConfigForTarget(
	db *gorm.DB,
	config MasterDetailSubtableConfig,
	targetEntityID int64,
) error {
	if candidate := designOverride(db, targetEntityID); candidate != nil {
		return validateMasterDetailSubtableFields(config, candidate.Fields)
	}
	var fields []model.EntityField
	if err := db.Where(
		"entity_id = ? AND status = ?",
		targetEntityID, model.FieldStatusEnabled,
	).Find(&fields).Error; err != nil {
		return err
	}
	return validateMasterDetailSubtableFields(config, fields)
}

// ValidateMasterDetailConfig 校验子表配置、目标字段以及一级主从结构。
func ValidateMasterDetailConfig(
	db *gorm.DB,
	entityID, targetEntityID, excludeRelationID int64,
	raw map[string]any,
) error {
	config, err := NormalizeMasterDetailSubtableConfig(raw)
	if err != nil {
		return err
	}
	if err := validateMasterDetailSubtableConfigForTarget(
		db, config, targetEntityID,
	); err != nil {
		return err
	}
	return validateMasterDetailRelation(
		db, entityID, targetEntityID, excludeRelationID,
	)
}

func masterDetailColumnPermission(
	config MasterDetailSubtableConfig,
	field string,
) string {
	if len(config.Columns) == 0 {
		return MasterDetailColumnEdit
	}
	for _, column := range config.Columns {
		if column.Field == field {
			return column.Permission
		}
	}
	return MasterDetailColumnHidden
}

func validateMasterDetailWritableColumns(
	config MasterDetailSubtableConfig,
	fields map[string]any,
) error {
	for field := range fields {
		if masterDetailColumnPermission(config, field) != MasterDetailColumnEdit {
			return fmt.Errorf(
				"%w：子表列 %s 为只读或隐藏列",
				ErrNoPermission, field,
			)
		}
	}
	return nil
}

func masterDetailConfiguredFieldAccess(
	config MasterDetailSubtableConfig,
	field model.EntityField,
	baseAccess string,
) string {
	switch masterDetailColumnPermission(config, field.Field) {
	case MasterDetailColumnHidden:
		return MasterDetailColumnHidden
	case MasterDetailColumnRead:
		return FieldAccessRead
	default:
		if baseAccess != FieldAccessEdit {
			return FieldAccessRead
		}
		return FieldAccessEdit
	}
}

func orderedMasterDetailFields(
	fields []model.EntityField,
	config MasterDetailSubtableConfig,
) []model.EntityField {
	byName := make(map[string]model.EntityField, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled &&
			field.Type != "masterDetail" {
			byName[field.Field] = field
		}
	}
	result := make([]model.EntityField, 0, len(byName))
	seen := make(map[string]bool, len(byName))
	for _, column := range config.Columns {
		if column.Permission == MasterDetailColumnHidden ||
			seen[column.Field] {
			continue
		}
		field, exists := byName[column.Field]
		if !exists {
			continue
		}
		result = append(result, field)
		seen[column.Field] = true
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled ||
			field.Type == "masterDetail" ||
			seen[field.Field] ||
			masterDetailColumnPermission(config, field.Field) == MasterDetailColumnHidden {
			continue
		}
		result = append(result, field)
		seen[field.Field] = true
	}
	return result
}

func visibleMasterDetailSubtableConfig(
	config MasterDetailSubtableConfig,
	fields []model.EntityField,
	fieldAccess map[string]string,
) MasterDetailSubtableConfig {
	result := config
	result.ColumnsRestricted = len(config.Columns) > 0
	result.Columns = make([]MasterDetailColumnConfig, 0, len(fields))
	for _, field := range fields {
		permission := fieldAccess[field.Field]
		switch permission {
		case MasterDetailColumnEdit, MasterDetailColumnRead:
		default:
			permission = MasterDetailColumnRead
		}
		result.Columns = append(result.Columns, MasterDetailColumnConfig{
			Field: field.Field, Permission: permission,
		})
	}
	return result
}

func scrubRuntimeSubtableJSON(
	raw map[string]any,
	visibility FieldVisibility,
	fields []model.EntityField,
) map[string]any {
	config, err := NormalizeMasterDetailSubtableConfig(raw)
	if err != nil {
		return map[string]any{}
	}
	byName := make(map[string]model.EntityField, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled {
			byName[field.Field] = field
		}
	}
	columns := make([]map[string]any, 0, len(config.Columns))
	if len(config.Columns) == 0 && visibility.Restricts() {
		for _, field := range fields {
			if field.Type != "masterDetail" && field.Status == model.FieldStatusEnabled {
				config.Columns = append(config.Columns, MasterDetailColumnConfig{
					Field: field.Field, Permission: MasterDetailColumnEdit,
				})
			}
		}
	}
	for _, column := range config.Columns {
		if column.Permission == MasterDetailColumnHidden {
			continue
		}
		if _, exists := byName[column.Field]; !exists ||
			!visibility.CanRead(column.Field) {
			continue
		}
		permission := column.Permission
		if !visibility.CanWrite(column.Field) || !IsRuleWritableField(byName[column.Field]) {
			permission = MasterDetailColumnRead
		}
		columns = append(columns, map[string]any{
			"field": column.Field, "permission": permission,
		})
	}
	result := map[string]any{
		"min_rows":         config.MinRows,
		"max_rows":         config.MaxRows,
		"allow_add":        config.AllowAdd,
		"allow_delete":     config.AllowDelete,
		"allow_copy":       config.AllowCopy,
		"allow_sort":       config.AllowSort,
		"columns":          columns,
		"summary_position": config.SummaryPosition,
	}
	if len(config.Columns) > 0 {
		result["columns_restricted"] = true
	}
	return result
}

func removeMasterDetailHiddenFields(
	row map[string]any,
	fields []model.EntityField,
	config MasterDetailSubtableConfig,
) {
	for _, field := range fields {
		if masterDetailColumnPermission(config, field.Field) != MasterDetailColumnHidden {
			continue
		}
		delete(row, field.Field)
		delete(row, field.Field+"_id")
		delete(row, field.Field+"_title")
		if labels, ok := row["__organization_labels"].(map[string]any); ok {
			delete(labels, field.Field)
		}
		if refs, ok := row["__lookup_references"].(map[string]any); ok {
			delete(refs, field.Field)
		}
	}
}
