package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var masterDetailAggregateFunctions = map[string]bool{
	"sum":   true,
	"avg":   true,
	"max":   true,
	"min":   true,
	"count": true,
}

// MasterDetailAggregateConfig 是父字段 props_json.aggregate 中的跨行统计配置。
// RelationField 指向父实体的 masterDetail 字段，SourceField 指向子实体真实列。
type MasterDetailAggregateConfig struct {
	RelationField string `json:"relation_field"`
	SourceField   string `json:"source_field,omitempty"`
	Function      string `json:"function"`
}

// FieldMasterDetailAggregate 解析父字段的跨行统计元数据。
func FieldMasterDetailAggregate(
	field model.EntityField,
) (*MasterDetailAggregateConfig, bool, error) {
	raw, exists := field.PropsJSON["aggregate"]
	if !exists || raw == nil {
		return nil, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, true, fmt.Errorf("聚合元数据无法编码：%w", err)
	}
	var config MasterDetailAggregateConfig
	if err := jsoncodec.Unmarshal(data, &config); err != nil {
		return nil, true, fmt.Errorf("聚合元数据格式不正确：%w", err)
	}
	config.RelationField = strings.TrimSpace(config.RelationField)
	config.SourceField = strings.TrimSpace(config.SourceField)
	config.Function = strings.ToLower(strings.TrimSpace(config.Function))
	return &config, true, nil
}

// IsMasterDetailAggregateField 判断字段是否由完整数据库明细聚合计算。
func IsMasterDetailAggregateField(field model.EntityField) bool {
	_, ok, err := FieldMasterDetailAggregate(field)
	return err == nil && ok
}

func hasMasterDetailAggregates(fields []model.EntityField) bool {
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled &&
			IsMasterDetailAggregateField(field) {
			return true
		}
	}
	return false
}

func validateFieldAggregateCandidate(
	tx *gorm.DB,
	detail *EntityDetail,
	field model.EntityField,
) error {
	config, ok, err := FieldMasterDetailAggregate(field)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrValidateFailed, err)
	}
	if !ok {
		return nil
	}
	if field.Type != "number" {
		return fmt.Errorf(
			"%w：跨行统计字段 %s 必须是 number 类型",
			ErrValidateFailed, field.Field,
		)
	}
	if !masterDetailAggregateFunctions[config.Function] {
		return fmt.Errorf(
			"%w：跨行统计函数只支持 sum、avg、max、min、count",
			ErrValidateFailed,
		)
	}
	if field.IsSystem || IsComputedFieldByFormula(field) {
		return fmt.Errorf(
			"%w：字段 %s 不能同时配置计算公式和跨行统计",
			ErrValidateFailed, field.Field,
		)
	}
	relationField, exists := fieldIndex(detail.Fields)[config.RelationField]
	if !exists ||
		relationField.Type != "masterDetail" ||
		relationField.Status != model.FieldStatusEnabled {
		return fmt.Errorf(
			"%w：跨行统计来源字段 %s 不是启用的主从字段",
			ErrValidateFailed, config.RelationField,
		)
	}
	relation, err := masterDetailRelationForField(tx, detail, relationField.ID)
	if err != nil {
		return err
	}
	if relation == nil {
		return fmt.Errorf(
			"%w：跨行统计来源字段 %s 缺少主从关系",
			ErrValidateFailed, config.RelationField,
		)
	}
	if config.SourceField == "" {
		if config.Function == "count" {
			return nil
		}
		return fmt.Errorf(
			"%w：%s 聚合必须指定 source_field",
			ErrValidateFailed, config.Function,
		)
	}
	childDetail, err := GetEntity(tx, relation.TargetEntityID)
	if err != nil {
		return err
	}
	source, exists := fieldIndex(childDetail.Fields)[config.SourceField]
	if !exists || source.Status != model.FieldStatusEnabled {
		return fmt.Errorf(
			"%w：聚合来源字段 %s 不存在或已停用",
			ErrValidateFailed, config.SourceField,
		)
	}
	if columns, err := ColumnSpecs(&source); err != nil || len(columns) == 0 {
		return fmt.Errorf(
			"%w：聚合来源字段 %s 没有可读取的真实列",
			ErrValidateFailed, config.SourceField,
		)
	}
	if config.Function != "count" {
		fieldType, supported := FormulaFieldType(source)
		if !supported || fieldType != "number" {
			return fmt.Errorf(
				"%w：聚合来源字段 %s 必须是数值类型",
				ErrValidateFailed, config.SourceField,
			)
		}
	}
	return nil
}

func applyMasterDetailAggregates(
	tx *gorm.DB,
	detail *EntityDetail,
	values map[string]any,
) (map[string]any, error) {
	if detail == nil || !hasMasterDetailAggregates(detail.Fields) {
		return values, nil
	}
	result := cloneMap(values)
	parentRecordID, _ := toInt64Safe(result["id"])
	parentFields := fieldIndex(detail.Fields)
	for _, target := range detail.Fields {
		if target.Status != model.FieldStatusEnabled {
			continue
		}
		config, ok, err := FieldMasterDetailAggregate(target)
		if err != nil {
			return nil, fmt.Errorf(
				"%w：字段 %s 聚合配置损坏：%v",
				ErrValidateFailed, target.Label, err,
			)
		}
		if !ok {
			continue
		}
		if value, sampled := detail.sampleAggregates[target.Field]; sampled {
			result[target.Field] = value
			continue
		}
		relationField, exists := parentFields[config.RelationField]
		if !exists || relationField.Type != "masterDetail" ||
			relationField.Status != model.FieldStatusEnabled {
			return nil, fmt.Errorf(
				"%w：字段 %s 的聚合关系 %s 不存在或已停用",
				ErrValidateFailed, target.Label, config.RelationField,
			)
		}
		relation, err := masterDetailRelationForField(
			tx, detail, relationField.ID,
		)
		if err != nil {
			return nil, err
		}
		if relation == nil {
			return nil, fmt.Errorf(
				"%w：字段 %s 的聚合关系 %s 未绑定",
				ErrValidateFailed, target.Label, config.RelationField,
			)
		}
		childDetail, err := GetEntity(tx, relation.TargetEntityID)
		if err != nil {
			return nil, err
		}
		value, err := loadMasterDetailAggregateValue(
			tx,
			parentRecordID,
			childDetail,
			target,
			*config,
		)
		if err != nil {
			return nil, err
		}
		if !sameJSONValue(result[target.Field], value) {
			result[target.Field] = value
		}
	}
	return result, nil
}

func masterDetailRelationForField(
	tx *gorm.DB,
	detail *EntityDetail,
	fieldID int64,
) (*model.EntityRelation, error) {
	for index := range detail.Relations {
		item := &detail.Relations[index]
		if normalizeRelationType(item.Type) == "master_detail" &&
			item.FieldID == fieldID {
			return item, nil
		}
	}
	if detail.Entity == nil || detail.Entity.ID <= 0 {
		return nil, nil
	}
	var relation model.EntityRelation
	err := tx.Where(
		"entity_id = ? AND type IN ? AND field_id = ?",
		detail.Entity.ID,
		[]string{"master_detail", "masterDetail", "subform"},
		fieldID,
	).Take(&relation).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &relation, nil
}

func loadMasterDetailAggregateValue(
	tx *gorm.DB,
	parentRecordID int64,
	child *EntityDetail,
	target model.EntityField,
	config MasterDetailAggregateConfig,
) (any, error) {
	if !masterDetailAggregateFunctions[config.Function] {
		return nil, fmt.Errorf(
			"%w：不支持的聚合函数 %s",
			ErrValidateFailed, config.Function,
		)
	}
	table := EntityTableName(child.Entity.APIName)
	activeRows := tx.Table(table).Where("master_id = ? AND is_deleted = 0 AND status = 1", parentRecordID)
	if config.Function == "count" && config.SourceField == "" {
		var count int64
		if parentRecordID > 0 {
			if err := activeRows.Count(&count).Error; err != nil {
				return nil, err
			}
		}
		return formatAggregateNumber(
			new(big.Rat).SetInt64(count), target,
		)
	}
	source, exists := fieldIndex(child.Fields)[config.SourceField]
	if !exists || source.Status != model.FieldStatusEnabled {
		return nil, fmt.Errorf(
			"%w：聚合来源字段 %s 不存在或已停用",
			ErrValidateFailed, config.SourceField,
		)
	}
	if config.Function != "count" {
		sourceType, supported := FormulaFieldType(source)
		if !supported || sourceType != "number" {
			return nil, fmt.Errorf(
				"%w：聚合来源字段 %s 必须是数值类型",
				ErrValidateFailed, source.Field,
			)
		}
	}
	columns, err := ColumnSpecs(&source)
	if err != nil || len(columns) == 0 {
		return nil, fmt.Errorf(
			"%w：聚合来源字段 %s 没有可读取的真实列",
			ErrValidateFailed, source.Field,
		)
	}
	column := columns[0].Name
	rows := make([]map[string]any, 0)
	if parentRecordID > 0 {
		if err := activeRows.
			Clauses(clause.Select{Columns: []clause.Column{{Name: column}}}).
			Find(&rows).Error; err != nil {
			return nil, err
		}
	}
	return aggregateDetailRows(rows, column, source, target, config)
}

func aggregateDetailRows(rows []map[string]any, column string, source, target model.EntityField, config MasterDetailAggregateConfig) (any, error) {
	if config.Function == "count" {
		count := int64(0)
		for _, row := range rows {
			if !isEmpty(row[column]) {
				count++
			}
		}
		return formatAggregateNumber(
			new(big.Rat).SetInt64(count), target,
		)
	}
	numbers := make([]*big.Rat, 0, len(rows))
	for _, row := range rows {
		value := row[column]
		if isEmpty(value) {
			continue
		}
		if text, ok := value.([]byte); ok {
			value = string(text)
		}
		normalized, err := formula.NormalizeNumber(value)
		if err != nil {
			return nil, fmt.Errorf(
				"%w：明细字段 %s 含有非数值",
				ErrValidateFailed, source.Label,
			)
		}
		number, ok := new(big.Rat).SetString(normalized)
		if !ok {
			return nil, fmt.Errorf(
				"%w：明细字段 %s 含有非数值",
				ErrValidateFailed, source.Label,
			)
		}
		numbers = append(numbers, number)
	}
	if len(numbers) == 0 {
		total, err := calculateMasterDetailAggregate(
			config.Function, numbers,
		)
		if err != nil || total == nil {
			return nil, err
		}
		return formatAggregateNumber(total, target)
	}
	total, err := calculateMasterDetailAggregate(
		config.Function, numbers,
	)
	if err != nil || total == nil {
		return nil, err
	}
	return formatAggregateNumber(total, target)
}

func calculateMasterDetailAggregate(
	function string,
	numbers []*big.Rat,
) (*big.Rat, error) {
	if len(numbers) == 0 {
		if function == "sum" {
			return new(big.Rat), nil
		}
		if function == "avg" || function == "max" ||
			function == "min" {
			return nil, nil
		}
		return nil, fmt.Errorf(
			"%w：不支持的聚合函数 %s", ErrValidateFailed, function,
		)
	}
	total := new(big.Rat).Set(numbers[0])
	switch function {
	case "sum", "avg":
		for _, number := range numbers[1:] {
			total.Add(total, number)
		}
		if function == "avg" {
			total.Quo(
				total,
				new(big.Rat).SetInt64(int64(len(numbers))),
			)
		}
	case "max":
		for _, number := range numbers[1:] {
			if number.Cmp(total) > 0 {
				total.Set(number)
			}
		}
	case "min":
		for _, number := range numbers[1:] {
			if number.Cmp(total) < 0 {
				total.Set(number)
			}
		}
	default:
		return nil, fmt.Errorf(
			"%w：不支持的聚合函数 %s", ErrValidateFailed, function,
		)
	}
	return total, nil
}

func formatAggregateNumber(
	value *big.Rat,
	target model.EntityField,
) (any, error) {
	_, scale := numberPrecisionScale(target.PropsJSON)
	result, err := formula.RoundDecimal(value, scale)
	if err != nil {
		return nil, fmt.Errorf(
			"%w：字段 %s 聚合结果格式化失败：%v",
			ErrValidateFailed, target.Label, err,
		)
	}
	return result, nil
}
