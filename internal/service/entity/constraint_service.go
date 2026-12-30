package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConstraintCandidate 是收紧字段约束前的候选配置。
type ConstraintCandidate struct {
	ValidateJSON map[string]any   `json:"validate_json"`
	OptionsJSON  []map[string]any `json:"options_json"`
	PropsJSON    map[string]any   `json:"props_json"`
}

// ConstraintTighteningCheck 是约束收紧预检报告。
type ConstraintTighteningCheck struct {
	FieldID                    int64            `json:"field_id"`
	Field                      string           `json:"field"`
	Label                      string           `json:"label"`
	Total                      int64            `json:"total"`
	NullCount                  int64            `json:"null_count"`
	OverLengthCount            int64            `json:"over_length_count"`
	InvalidOptionCount         int64            `json:"invalid_option_count"`
	PrecisionIncompatibleCount int64            `json:"precision_incompatible_count"`
	Samples                    []map[string]any `json:"samples"`
}

func textFieldColumn(field model.EntityField) string {
	columns, err := ColumnSpecs(&field)
	if err == nil && len(columns) > 0 {
		return columns[0].Name
	}
	return field.Field
}

func emptyFieldPredicate(field model.EntityField) string {
	columns, err := ColumnSpecs(&field)
	if err != nil || len(columns) == 0 {
		return "FALSE"
	}
	predicates := make([]string, 0, len(columns))
	multiple := propsBool(field.PropsJSON, "multiple")
	for _, column := range columns {
		if strings.Contains(column.DDL, "[]") {
			predicates = append(predicates, fmt.Sprintf(
				`("%s" IS NULL OR cardinality("%s") = 0)`,
				column.Name, column.Name,
			))
			continue
		}
		switch field.Type {
		case "input", "textarea", "richtext", "select", "radio", "serial":
			predicates = append(predicates, fmt.Sprintf(
				`("%s" IS NULL OR "%s" = '')`, column.Name, column.Name,
			))
		case "dataSource", "region":
			if multiple {
				predicates = append(predicates, fmt.Sprintf(
					`("%s" IS NULL OR cardinality("%s") = 0)`,
					column.Name, column.Name,
				))
			} else {
				predicates = append(predicates, fmt.Sprintf(
					`("%s" IS NULL OR "%s" = '')`, column.Name, column.Name,
				))
			}
		case "lookup", "member", "department":
			if multiple {
				predicates = append(predicates, fmt.Sprintf(
					`("%s" IS NULL OR cardinality("%s") = 0)`,
					column.Name, column.Name,
				))
			} else {
				predicates = append(predicates, fmt.Sprintf(
					`("%s" IS NULL OR "%s" = 0)`, column.Name, column.Name,
				))
			}
		default:
			predicates = append(predicates, fmt.Sprintf(`"%s" IS NULL`, column.Name))
		}
	}
	return "(" + strings.Join(predicates, " AND ") + ")"
}

func optionValues(options []map[string]any) []string {
	values := make([]string, 0, len(options))
	for _, option := range options {
		for _, key := range []string{"value", "label"} {
			if text, ok := option[key].(string); ok && strings.TrimSpace(text) != "" {
				values = append(values, strings.TrimSpace(text))
				break
			}
		}
	}
	return values
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]int, len(left))
	for _, item := range left {
		seen[item]++
	}
	for _, item := range right {
		seen[item]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

// CheckFieldConstraintTightening 统计收紧约束会影响的历史记录，不修改数据。
func CheckFieldConstraintTightening(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	fieldID int64,
	candidate ConstraintCandidate,
) (*ConstraintTighteningCheck, error) {
	var field *model.EntityField
	for index := range fields {
		if fields[index].ID == fieldID {
			field = &fields[index]
			break
		}
	}
	if field == nil {
		return nil, ErrFieldNotFound
	}
	result := &ConstraintTighteningCheck{
		FieldID: field.ID, Field: field.Field, Label: field.Label,
		Samples: []map[string]any{},
	}
	if e.Status == model.EntityStatusDraft {
		return result, nil
	}
	table := EntityTableName(e.APIName)
	column := textFieldColumn(*field)
	var total int64
	if err := db.Table(table).Where(`"is_deleted" = 0`).Count(&total).Error; err != nil {
		return nil, err
	}
	result.Total = total
	if err := db.Table(table).Where(`"is_deleted" = 0`).
		Where(emptyFieldPredicate(*field)).Count(&result.NullCount).Error; err != nil {
		return nil, err
	}
	if maxLength, ok := ruleInt(candidate.ValidateJSON, "max_length"); ok && maxLength > 0 {
		switch field.Type {
		case "input", "textarea", "richtext":
			if err := db.Table(table).Where(`"is_deleted" = 0`).
				Where(fmt.Sprintf(`char_length("%s") > ?`, column), maxLength).
				Count(&result.OverLengthCount).Error; err != nil {
				return nil, err
			}
		}
	}
	if field.Type == "select" || field.Type == "radio" {
		options := optionValues(candidate.OptionsJSON)
		if len(options) > 0 {
			query := db.Table(table).Where(`"is_deleted" = 0`).
				Where(fmt.Sprintf(`"%s" IS NOT NULL AND "%s" <> ''`, column, column))
			if err := query.Where(fmt.Sprintf(`"%s" NOT IN ?`, column), options).
				Count(&result.InvalidOptionCount).Error; err != nil {
				return nil, err
			}
		}
	}
	if field.Type == "checkbox" {
		options := optionValues(candidate.OptionsJSON)
		if len(options) > 0 {
			if err := db.Table(table).Where(`"is_deleted" = 0`).
				Where(fmt.Sprintf(
					`EXISTS (SELECT 1 FROM unnest("%s") AS opt WHERE opt NOT IN ?)`,
					column,
				), options).Count(&result.InvalidOptionCount).Error; err != nil {
				return nil, err
			}
		}
	}
	precisionPredicates := make([]string, 0, 2)
	precisionArgs := make([]any, 0, 2)
	if field.Type == "number" {
		oldPrecision, oldScale := numberPrecisionScale(field.PropsJSON)
		newPrecision, newScale := numberPrecisionScale(candidate.PropsJSON)
		if newScale < oldScale {
			precisionPredicates = append(precisionPredicates, fmt.Sprintf(
				`"%s" <> round("%s", ?)`, column, column,
			))
			precisionArgs = append(precisionArgs, newScale)
		}
		if newPrecision-newScale < oldPrecision-oldScale {
			precisionPredicates = append(precisionPredicates, fmt.Sprintf(
				`abs("%s") >= power(10::numeric, ?)`, column,
			))
			precisionArgs = append(precisionArgs, newPrecision-newScale)
		}
		if len(precisionPredicates) > 0 {
			if err := db.Table(table).Where(`"is_deleted" = 0`).
				Where(
					`"`+column+`" IS NOT NULL AND (`+
						strings.Join(precisionPredicates, " OR ")+`)`,
					precisionArgs...,
				).Count(&result.PrecisionIncompatibleCount).Error; err != nil {
				return nil, err
			}
		}
	}
	predicates := make([]string, 0, 4)
	args := make([]any, 0, 4)
	if result.NullCount > 0 {
		predicates = append(predicates, emptyFieldPredicate(*field))
	}
	if result.OverLengthCount > 0 {
		if maxLength, ok := ruleInt(candidate.ValidateJSON, "max_length"); ok && maxLength > 0 {
			predicates = append(
				predicates,
				fmt.Sprintf(`char_length("%s") > ?`, column),
			)
			args = append(args, maxLength)
		}
	}
	if result.InvalidOptionCount > 0 {
		options := optionValues(candidate.OptionsJSON)
		switch field.Type {
		case "select", "radio":
			if len(options) > 0 {
				predicates = append(predicates, fmt.Sprintf(
					`"%s" IS NOT NULL AND "%s" <> '' AND "%s" NOT IN ?`,
					column, column, column,
				))
				args = append(args, options)
			}
		case "checkbox":
			if len(options) > 0 {
				predicates = append(predicates, fmt.Sprintf(
					`EXISTS (SELECT 1 FROM unnest("%s") AS opt WHERE opt NOT IN ?)`,
					column,
				))
				args = append(args, options)
			}
		}
	}
	if result.PrecisionIncompatibleCount > 0 {
		predicates = append(
			predicates,
			`"`+column+`" IS NOT NULL AND (`+
				strings.Join(precisionPredicates, " OR ")+`)`,
		)
		args = append(args, precisionArgs...)
	}
	if len(predicates) > 0 {
		rows := make([]map[string]any, 0)
		if err := db.Table(table).Where(`"is_deleted" = 0`).
			Where("("+strings.Join(predicates, " OR ")+")", args...).
			Order("id asc").Limit(5).Find(&rows).Error; err != nil {
			return nil, err
		}
		samples := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			values := recordRuleValues(fields, row)
			samples = append(samples, map[string]any{
				"id": row["id"], "title": row["title"], "value": values[field.Field],
			})
		}
		result.Samples = samples
	}
	return result, nil
}

// MaintenanceTaskInput 是创建分批回填任务的入参。
type MaintenanceTaskInput struct {
	FieldID    int64          `json:"field_id"`
	TaskType   string         `json:"task_type"`
	ConfigJSON map[string]any `json:"config_json"`
}

// MaintenanceTaskPreview 是回填任务执行前的只读预览。
type MaintenanceTaskPreview struct {
	Mismatched int64            `json:"mismatched"`
	FieldID    int64            `json:"field_id"`
	TaskType   string           `json:"task_type"`
	Total      int64            `json:"total"`
	Samples    []map[string]any `json:"samples"`
}

func maintenanceField(
	fields []model.EntityField,
	fieldID int64,
) (*model.EntityField, error) {
	for index := range fields {
		if fields[index].ID == fieldID {
			return &fields[index], nil
		}
	}
	return nil, ErrFieldNotFound
}

func validateMaintenanceTaskField(
	field model.EntityField,
	taskType string,
) error {
	if field.Status != model.FieldStatusEnabled {
		return fmt.Errorf("%w：维护任务字段已停用", ErrValidateFailed)
	}
	if taskType == "recalculate_formula" {
		if !IsComputedField(field) {
			return fmt.Errorf("%w：只有计算字段可以重算公式", ErrValidateFailed)
		}
		return nil
	}
	columns, err := ColumnSpecs(&field)
	if err != nil {
		return fmt.Errorf("%w：字段物理列配置不合法", ErrValidateFailed)
	}
	if len(columns) == 0 {
		return fmt.Errorf("%w：该字段没有可回填的物理列", ErrValidateFailed)
	}
	if IsComputedField(field) {
		return fmt.Errorf(
			"%w：计算字段只能使用公式重算任务，不能直接回填",
			ErrValidateFailed,
		)
	}
	switch taskType {
	case "truncate_text":
		switch field.Type {
		case "input", "textarea", "richtext":
		default:
			return fmt.Errorf("%w：只有文本字段可以截断超长文本", ErrValidateFailed)
		}
	case "fix_precision":
		if field.Type != "number" {
			return fmt.Errorf("%w：只有数值字段可以修正小数精度", ErrValidateFailed)
		}
	case "fill_empty", "map_column":
	default:
		return fmt.Errorf("%w：不支持的回填任务类型 %s", ErrValidateFailed, taskType)
	}
	return nil
}

func formulaActivatedAt(field model.EntityField) string {
	if activated, _ := field.FormulaJSON["activated_at"].(string); activated != "" {
		return activated
	}
	if !field.UpdateTime.IsZero() {
		return field.UpdateTime.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	}
	return ""
}

func mappingSource(fields []model.EntityField, target model.EntityField, config map[string]any) (*model.EntityField, error) {
	code, _ := config["source_field"].(string)
	for _, source := range fields {
		if source.Field != code || source.ID == target.ID || source.EntityID != target.EntityID ||
			source.Status != model.FieldStatusEnabled || source.IsSystem || target.IsSystem ||
			IsComputedField(source) || IsComputedField(target) || propsBool(source.PropsJSON, "multiple") || propsBool(target.PropsJSON, "multiple") {
			continue
		}
		text := func(t string) bool { return t == "input" || t == "textarea" }
		sp, ss := numberPrecisionScale(source.PropsJSON)
		tp, ts := numberPrecisionScale(target.PropsJSON)
		if text(source.Type) && text(target.Type) || source.Type == "number" && target.Type == "number" && sp == tp && ss == ts {
			return &source, nil
		}
	}
	return nil, fmt.Errorf("%w：请选择不同的启用字段，仅支持单行与多行文本互转或精度相同的数字列", ErrValidateFailed)
}

func maintenancePredicate(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	field model.EntityField,
	taskType string,
	config map[string]any,
) (*gorm.DB, error) {
	table := EntityTableName(e.APIName)
	column := textFieldColumn(field)
	query := db.Table(table).Where(`"is_deleted" = 0`)
	switch taskType {
	case "map_column":
		source, err := mappingSource(fields, field, config)
		if err != nil {
			return nil, err
		}
		return query.Where(emptyFieldPredicate(field)).Not(emptyFieldPredicate(*source)), nil
	case "fill_empty":
		value, exists := config["value"]
		if !exists || isEmpty(value) {
			return nil, fmt.Errorf("%w：fill_empty 需要提供回填值", ErrValidateFailed)
		}
		copyField := field
		if err := validateFieldValue(&copyField, value); err != nil {
			return nil, err
		}
		return query.Where(emptyFieldPredicate(field)), nil
	case "truncate_text":
		maxLength, ok := ruleInt(config, "max_length")
		if !ok {
			maxLength, ok = ruleInt(field.ValidateJSON, "max_length")
		}
		if !ok || maxLength <= 0 {
			return nil, fmt.Errorf("%w：truncate_text 需要正数 max_length", ErrValidateFailed)
		}
		return query.Where(fmt.Sprintf(`char_length("%s") > ?`, column), maxLength), nil
	case "fix_precision":
		_, scale := numberPrecisionScale(field.PropsJSON)
		if value, ok := ruleInt(config, "scale"); ok {
			scale = value
		}
		return query.Where(fmt.Sprintf(`"%s" IS NOT NULL AND "%s" <> round("%s", ?)`, column, column, column), scale), nil
	case "recalculate_formula":
		activated, _ := config["_activated_at"].(string)
		activatedAt, err := time.Parse(time.RFC3339Nano, activated)
		if err != nil {
			return nil, fmt.Errorf(
				"%w：计算字段缺少公式启用时间，无法确定待计算范围",
				ErrValidateFailed,
			)
		}
		return query.Where(`"update_time" < ?`, activatedAt), nil
	default:
		return nil, fmt.Errorf("%w：不支持的回填任务类型 %s", ErrValidateFailed, taskType)
	}
}

// PreviewMaintenanceTask 只读预览回填范围与样例。
func PreviewMaintenanceTask(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	input MaintenanceTaskInput,
) (*MaintenanceTaskPreview, error) {
	field, err := maintenanceField(fields, input.FieldID)
	if err != nil {
		return nil, err
	}
	if err := validateMaintenanceTaskField(*field, input.TaskType); err != nil {
		return nil, err
	}
	config := cloneMap(input.ConfigJSON)
	if input.TaskType == "recalculate_formula" {
		config["_activated_at"] = formulaActivatedAt(*field)
	}
	if e.Status == model.EntityStatusDraft {
		return &MaintenanceTaskPreview{FieldID: field.ID, TaskType: input.TaskType, Samples: []map[string]any{}}, nil
	}
	query, err := maintenancePredicate(db, e, fields, *field, input.TaskType, config)
	if err != nil {
		return nil, err
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	samples := make([]map[string]any, 0)
	if total > 0 {
		sampleQuery, sampleErr := maintenancePredicate(db, e, fields, *field, input.TaskType, config)
		if sampleErr != nil {
			return nil, sampleErr
		}
		rows := make([]map[string]any, 0, 5)
		if err := sampleQuery.Order("id asc").Limit(5).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			values := recordRuleValues(fields, row)
			samples = append(samples, map[string]any{
				"id": row["id"], "title": row["title"], "value": values[field.Field],
			})
		}
	}
	var mismatched int64
	if input.TaskType == "map_column" {
		source, err := mappingSource(fields, *field, config)
		if err != nil {
			return nil, err
		}
		if err := db.Table(EntityTableName(e.APIName)).Where("is_deleted = 0").
			Not(emptyFieldPredicate(*field)).Not(emptyFieldPredicate(*source)).
			Where(clause.Neq{Column: clause.Column{Name: textFieldColumn(*field)}, Value: clause.Column{Name: textFieldColumn(*source)}}).Count(&mismatched).Error; err != nil {
			return nil, err
		}
	}
	return &MaintenanceTaskPreview{
		FieldID: field.ID, TaskType: input.TaskType, Total: total, Samples: samples, Mismatched: mismatched,
	}, nil
}

// CreateMaintenanceTask 创建可预览、可断点续跑的分批回填任务。
func CreateMaintenanceTask(
	db *gorm.DB,
	uid, entityID int64,
	input MaintenanceTaskInput,
) (*model.EntityMaintenanceTask, error) {
	task := &model.EntityMaintenanceTask{}
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		var e model.Entity
		if err := tx.First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if e.Status == model.EntityStatusDraft {
			return ErrEntityNotPublished
		}
		var fields []model.EntityField
		if err := tx.Where("entity_id = ?", entityID).Find(&fields).Error; err != nil {
			return err
		}
		field, err := maintenanceField(fields, input.FieldID)
		if err != nil {
			return err
		}
		if err := validateMaintenanceTaskField(*field, input.TaskType); err != nil {
			return err
		}
		config := cloneMap(input.ConfigJSON)
		if input.TaskType == "recalculate_formula" {
			config["_activated_at"] = formulaActivatedAt(*field)
		}
		query, err := maintenancePredicate(tx, &e, fields, *field, input.TaskType, config)
		if err != nil {
			return err
		}
		var total int64
		if err := query.Count(&total).Error; err != nil {
			return err
		}
		*task = model.EntityMaintenanceTask{
			EntityID: entityID, FieldID: field.ID, TaskType: input.TaskType,
			Status: "pending", ConfigJSON: cloneMap(input.ConfigJSON), Total: total,
			CreateUID: uid, UpdateUID: uid,
		}
		if err := tx.Create(task).Error; err != nil {
			return err
		}
		return audit.Record(
			tx, model.EntityMaintenanceTask{}.TableName(), task.ID,
			model.LogEventAdd, "maintenance_task", "",
			fmt.Sprintf("%s:%s:%d", input.TaskType, field.Field, total), uid,
		)
	})
	if err != nil {
		return nil, err
	}
	return task, nil
}

// ListMaintenanceTasks 返回实体的回填任务列表。
func ListMaintenanceTasks(db *gorm.DB, entityID int64) ([]model.EntityMaintenanceTask, error) {
	tasks := make([]model.EntityMaintenanceTask, 0)
	err := db.Where("entity_id = ?", entityID).Order("id desc").Limit(100).Find(&tasks).Error
	return tasks, err
}

// RunMaintenanceTask 分批推进回填任务；每批提交后记录断点，可重复调用续跑。
func RunMaintenanceTask(
	db *gorm.DB,
	uid, deptID, entityID, taskID int64,
	maxBatches int,
) (*model.EntityMaintenanceTask, error) {
	if maxBatches <= 0 || maxBatches > 20 {
		maxBatches = 5
	}
	const batchSize = 200
	for batch := 0; batch < maxBatches; batch++ {
		completed := false
		err := db.Transaction(func(tx *gorm.DB) error {
			tx = apptime.WithDB(tx, apptime.FromDB(tx))
			var task model.EntityMaintenanceTask
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND entity_id = ?", taskID, entityID).First(&task).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrMaintenanceTaskNotFound
				}
				return err
			}
			if task.Status == "completed" {
				completed = true
				return nil
			}
			var e model.Entity
			if err := tx.First(&e, entityID).Error; err != nil {
				return err
			}
			var fields []model.EntityField
			if err := tx.Where("entity_id = ?", entityID).Find(&fields).Error; err != nil {
				return err
			}
			field, err := maintenanceField(fields, task.FieldID)
			if err != nil {
				return err
			}
			if err := validateMaintenanceTaskField(*field, task.TaskType); err != nil {
				return err
			}
			config := cloneMap(task.ConfigJSON)
			if task.TaskType == "recalculate_formula" {
				config["_activated_at"] = formulaActivatedAt(*field)
			}
			query, err := maintenancePredicate(tx, &e, fields, *field, task.TaskType, config)
			if err != nil {
				return err
			}
			rows := make([]map[string]any, 0, batchSize)
			if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id > ?", task.CursorID).
				Order("id asc").Limit(batchSize).Find(&rows).Error; err != nil {
				return err
			}
			table := EntityTableName(e.APIName)
			processed := int64(0)
			for _, row := range rows {
				id, _ := toInt64Safe(row["id"])
				if id <= 0 {
					continue
				}
				rowValues := recordRuleValues(fields, row)
				oldValue := rowValues[field.Field]
				var newValue any
				switch task.TaskType {
				case "map_column":
					source, err := mappingSource(fields, *field, config)
					if err != nil {
						return err
					}
					newValue = rowValues[source.Field]
				case "fill_empty":
					newValue = task.ConfigJSON["value"]
				case "truncate_text":
					maxLength, _ := ruleInt(task.ConfigJSON, "max_length")
					if maxLength <= 0 {
						maxLength, _ = ruleInt(field.ValidateJSON, "max_length")
					}
					newValue = truncateRunes(toStr(oldValue), maxLength)
				case "fix_precision":
					scale, ok := ruleInt(task.ConfigJSON, "scale")
					if !ok {
						_, scale = numberPrecisionScale(field.PropsJSON)
					}
					rounded, err := formula.RoundDecimal(oldValue, scale)
					if err != nil {
						return err
					}
					newValue = rounded
				}
				// 更新时间是整行的回填水位。维护任意列时同时持久化本行的计算结果。
				next := cloneMap(rowValues)
				next["id"] = id
				detail := &EntityDetail{Entity: &e, Fields: fields}
				next, err = applyMasterDetailAggregates(tx, detail, next)
				if err != nil {
					return err
				}
				if task.TaskType != "recalculate_formula" {
					next[field.Field] = newValue
				}
				now := apptime.FromDB(tx)
				variables, err := RuleVariablesAt(tx, uid, deptID, now)
				if err != nil {
					return err
				}
				evaluated, err := applyEntityFormulasWithVariables(
					detail, next, uid, deptID, now, variables, nil,
				)
				if err != nil {
					return err
				}
				updates := make(map[string]any)
				var changedFields []string
				for _, candidate := range fields {
					if candidate.ID != field.ID && (candidate.Status != model.FieldStatusEnabled || !IsComputedField(candidate)) {
						continue
					}
					name := candidate.Field
					columns, err := maintenanceFieldColumns(&candidate, evaluated[name])
					if err != nil {
						return err
					}
					for key, value := range columns {
						updates[key] = columnUpdateValue(value)
					}
					if !sameJSONValue(rowValues[name], evaluated[name]) {
						changedFields = append(changedFields, name)
					}
				}
				updateTime := apptime.FromDB(tx)
				if current, ok := parseTime(row["update_time"]); ok && !updateTime.After(current) {
					updateTime = current.Add(time.Microsecond)
				}
				updates["update_uid"] = uid
				updates["update_time"] = updateTime
				if err := tx.Transaction(func(write *gorm.DB) error {
					return write.Table(table).Where("id = ?", id).Updates(updates).Error
				}); err != nil {
					return mapUniqueRuleViolation(tx, &e, err)
				}
				for _, name := range changedFields {
					if err := audit.Record(tx, table, id, model.LogEventUpdate, name,
						fmt.Sprint(rowValues[name]), fmt.Sprint(evaluated[name]), uid); err != nil {
						return err
					}
				}
				if len(changedFields) > 0 {
					if err := cancelDateAutomationRuns(
						tx, &e, id, changedFields,
						"日期已调整，原计划已取消", updateTime,
					); err != nil {
						return err
					}
					changeKey := fmt.Sprintf("update-%d", updateTime.UnixNano())
					if err := enqueueRecordAutomationRuns(
						tx, &e, id, "update", changedFields, changeKey, uid,
					); err != nil {
						return err
					}
					if err := enqueueDateAutomationRuns(
						tx, &e, id, evaluated,
						changedFields, changeKey, uid,
					); err != nil {
						return err
					}
				}
				task.CursorID = id
				processed++
			}
			task.Processed += processed
			task.UpdateUID = uid
			if int64(len(rows)) < batchSize {
				task.Status = "completed"
				completed = true
			} else {
				task.Status = "running"
			}
			if err := tx.Model(&model.EntityMaintenanceTask{}).Where("id = ?", task.ID).Updates(map[string]any{
				"status": task.Status, "cursor_id": task.CursorID,
				"processed": task.Processed, "update_uid": uid,
				"update_time": apptime.FromDB(tx),
			}).Error; err != nil {
				return err
			}
			return audit.Record(
				tx, model.EntityMaintenanceTask{}.TableName(), task.ID,
				model.LogEventUpdate, "task_progress", "",
				fmt.Sprintf(
					"status=%s;cursor=%d;processed=%d",
					task.Status, task.CursorID, task.Processed,
				), uid,
			)
		})
		if err != nil {
			statusErr := db.Transaction(func(tx *gorm.DB) error {
				tx = apptime.WithDB(tx, apptime.FromDB(tx))
				var task model.EntityMaintenanceTask
				if findErr := tx.Where("id = ? AND entity_id = ?", taskID, entityID).
					First(&task).Error; findErr != nil {
					return findErr
				}
				message := truncateRunes(err.Error(), 500)
				if updateErr := tx.Model(&model.EntityMaintenanceTask{}).
					Where("id = ?", taskID).Updates(map[string]any{
					"status": "failed", "message": message,
					"update_uid": uid, "update_time": apptime.FromDB(tx),
				}).Error; updateErr != nil {
					return updateErr
				}
				return audit.Record(
					tx, model.EntityMaintenanceTask{}.TableName(), taskID,
					model.LogEventUpdate, "status", task.Status,
					"failed:"+message, uid,
				)
			})
			if statusErr != nil {
				return nil, errors.Join(err, statusErr)
			}
			return nil, err
		}
		if completed {
			break
		}
	}
	var task model.EntityMaintenanceTask
	if err := db.Where("id = ? AND entity_id = ?", taskID, entityID).First(&task).Error; err != nil {
		return nil, err
	}
	return &task, nil
}

func maintenanceFieldColumns(
	field *model.EntityField,
	value any,
) (map[string]any, error) {
	if err := validateFieldValue(field, value); err != nil {
		return nil, err
	}
	if isEmpty(value) {
		return emptyColumnValues(field)
	}
	return convertForInsert(field, value)
}

func truncateRunes(value string, maxLength int) string {
	if maxLength <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= maxLength {
		return value
	}
	return string(runes[:maxLength])
}
