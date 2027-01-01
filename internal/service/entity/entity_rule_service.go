package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrDesignRevisionConflict 表示实体设计修订号已被其他管理员更新。
var ErrDesignRevisionConflict = errors.New("实体设计已更新，请刷新后重试")

// EntityRules 是实体规则配置、设计修订和当前校验结果。
type EntityRules struct {
	EntityID       int64         `json:"entity_id"`
	DesignRevision int64         `json:"design_revision"`
	Rules          []rules.Rule  `json:"rules"`
	Validation     design.Result `json:"validation"`
}

// SaveEntityRulesInput 是替换实体规则的乐观锁入参。
type SaveEntityRulesInput struct {
	ExpectedRevision int64        `json:"expected_revision"`
	Rules            []rules.Rule `json:"rules"`
}

// GetEntityRules 读取实体规则并返回当前静态检查结果。
func GetEntityRules(db *gorm.DB, entityID int64) (*EntityRules, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	ruleList, err := loadEntityRules(db, entityID)
	if err != nil {
		return nil, err
	}
	validation, err := ValidateEntityRuleSetWithFlows(db, detail, ruleList)
	if err != nil {
		return nil, err
	}
	return &EntityRules{
		EntityID:       entityID,
		DesignRevision: detail.Entity.DesignRevision,
		Rules:          ruleList,
		Validation:     validation,
	}, nil
}

// SaveEntityRules 在同一事务中替换规则、递增设计修订并记录字段级审计。
func SaveEntityRules(
	db *gorm.DB,
	uid, entityID int64,
	input SaveEntityRulesInput,
) (*EntityRules, error) {
	input.Rules = normalizeEntityRuleConstants(input.Rules)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var entity model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&entity, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if entity.DesignRevision != input.ExpectedRevision {
			return ErrDesignRevisionConflict
		}
		detail, err := GetEntity(tx, entityID)
		if err != nil {
			return err
		}
		validation, err := ValidateEntityRuleSetWithFlows(
			tx, detail, input.Rules,
		)
		if err != nil {
			return err
		}
		if !validation.Valid {
			return fmt.Errorf(
				"%w：实体规则检查未通过（%d 个错误）",
				ErrValidateFailed,
				validation.Counts[design.SeverityError],
			)
		}
		previous, err := loadEntityRules(tx, entityID)
		if err != nil {
			return err
		}
		if sameRuleList(previous, input.Rules) {
			return nil
		}
		if ruleBehaviorChanged(previous, input.Rules) {
			if err := guardLiveWriterChange(tx, entityID); err != nil {
				return err
			}
		}
		if err := tx.Where("entity_id = ?", entityID).Delete(&model.EntityRule{}).Error; err != nil {
			return err
		}
		for _, rule := range input.Rules {
			definition, marshalErr := ruleDefinitionMap(rule)
			if marshalErr != nil {
				return marshalErr
			}
			record := &model.EntityRule{
				EntityID:       entityID,
				RuleKey:        strings.TrimSpace(rule.ID),
				Name:           strings.TrimSpace(rule.Name),
				Enabled:        rule.Enabled,
				Priority:       rule.Priority,
				TriggerCode:    rule.Trigger,
				DefinitionJSON: model.JSONObject(definition),
				CreateUID:      uid,
				UpdateUID:      uid,
			}
			if record.TriggerCode == "" {
				record.TriggerCode = rules.TriggerSubmit
			}
			if err := tx.Create(record).Error; err != nil {
				return err
			}
		}
		update := tx.Model(&model.Entity{}).Where(
			"id = ? AND design_revision = ?", entityID, input.ExpectedRevision,
		).Updates(map[string]any{
			"design_revision": input.ExpectedRevision + 1,
			"update_uid":      uid,
			"update_time":     time.Now(),
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected == 0 {
			return ErrDesignRevisionConflict
		}
		before, _ := json.Marshal(previous)
		after, _ := json.Marshal(input.Rules)
		return audit.Record(
			tx,
			model.EntityRule{}.TableName(),
			entityID,
			model.LogEventUpdate,
			"rules",
			string(before),
			string(after),
			uid,
		)
	})
	if err != nil {
		return nil, err
	}
	return GetEntityRules(db, entityID)
}

// ValidateEntityRuleSet 将共享规则检查转换为统一设计问题。
func ValidateEntityRuleSet(detail *EntityDetail, ruleList []rules.Rule) design.Result {
	fields := make(map[string]rules.FieldSpec, len(detail.Fields))
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		fields[field.Field] = rules.FieldSpec{
			Field: field.Field, Type: field.Type,
			Writable: IsRuleWritableField(field),
		}
	}
	issues := rules.Validate(rules.ValidateInput{
		Rules: ruleList, Fields: fields, Mode: "entity", Step: "rules",
	})
	converted := make([]design.Issue, 0, len(issues))
	for _, issue := range issues {
		converted = append(converted, design.Issue{
			Rule: issue.Code, Severity: issue.Severity, Step: "rules",
			EntityID: detail.Entity.ID, Field: issue.Field, Path: issue.Path,
			Message: issue.Message,
		})
	}
	converted = append(converted, ValidateEntityFormulaSet(detail, ruleList)...)
	return design.NormalizeResult(converted)
}

// ValidateEntityRuleSetWithFlows 在实体规则检查中合并同实体流程的规则与公式写入者。
func ValidateEntityRuleSetWithFlows(
	db *gorm.DB,
	detail *EntityDetail,
	ruleList []rules.Rule,
) (design.Result, error) {
	definitions, err := loadEntityFlowDefinitions(db, detail.Entity.ID)
	if err != nil {
		return design.Result{}, err
	}
	issues := append(
		[]design.Issue{},
		ValidateEntityRuleSet(detail, ruleList).Issues...,
	)
	issues = append(
		issues,
		validateEntityCrossFlowDependencies(
			detail, ruleList, definitions,
		)...,
	)
	return design.NormalizeResult(issues), nil
}

func validateEntityRuleSetWithFlowWriters(
	detail *EntityDetail,
	ruleList []rules.Rule,
	flowWriters map[string][]string,
) design.Result {
	issues := append([]design.Issue{}, ValidateEntityRuleSet(detail, ruleList).Issues...)
	candidateWriters := make(map[string][]string)
	for _, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		writerID := "entity_rule:" + strings.TrimSpace(rule.ID)
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.Target == "" || action.Action != rules.ActionSet &&
				action.Action != rules.ActionClear &&
				action.Action != rules.ActionFillLookup {
				continue
			}
			candidateWriters[action.Target] = append(
				candidateWriters[action.Target], writerID,
			)
		}
	}
	for target, candidateIDs := range candidateWriters {
		flowIDs := flowWriters[target]
		if len(flowIDs) == 0 {
			continue
		}
		alreadyBlocked := false
		for _, issue := range issues {
			if issue.Field == target && issue.Severity == design.SeverityError &&
				(issue.Rule == "rule.multiple_writers" ||
					issue.Rule == "rule.computed_field_write") {
				alreadyBlocked = true
				break
			}
		}
		if alreadyBlocked {
			continue
		}
		ids := append([]string{}, candidateIDs...)
		ids = append(ids, flowIDs...)
		ids = uniqueFieldNames(ids)
		sort.Strings(ids)
		issues = append(issues, design.Issue{
			Rule: "rule.multiple_writers", Severity: design.SeverityError,
			Step: "rules", EntityID: detail.Entity.ID, Field: target,
			Path: "rules." + target,
			Message: fmt.Sprintf(
				"字段 %s 存在多个赋值者：%s", target, strings.Join(ids, "、"),
			),
		})
	}
	return design.NormalizeResult(issues)
}

// IsRuleWritableField 判断字段是否允许由实体规则赋值或清空。
func IsRuleWritableField(field model.EntityField) bool {
	if field.IsSystem || field.Type == "signature" || IsComputedField(field) {
		return false
	}
	fieldType := field.Type
	if formType, ok := field.PropsJSON["formFieldType"].(string); ok && formType != "" {
		fieldType = formType
	}
	switch fieldType {
	case "masterDetail", "subform", "stat", "calculate", "serial":
		return false
	default:
		return true
	}
}

// ApplyEntityRules 在正式新增/更新事务内执行提交类规则并复核动态必填。
func ApplyEntityRules(
	tx *gorm.DB,
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	values map[string]any,
	uid, deptID int64,
	submittedChanges map[string]bool,
) (map[string]any, error) {
	now := apptime.FromDB(tx)
	variables, err := RuleVariablesAt(tx, uid, deptID, now)
	if err != nil {
		return nil, err
	}
	return applyEntityRulesWithVariables(
		tx, detail, policy, values, submittedChanges, variables,
	)
}

// ApplyEntityRulesAt 使用与公式共用的固定时间上下文执行实体联动规则。
func ApplyEntityRulesAt(
	tx *gorm.DB,
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	values map[string]any,
	uid, deptID int64,
	submittedChanges map[string]bool,
	now time.Time,
	variables map[string]any,
) (map[string]any, error) {
	_ = uid
	_ = deptID
	_ = now
	return applyEntityRulesWithVariables(
		tx, detail, policy, values, submittedChanges, variables,
	)
}

func applyEntityRulesWithVariables(
	tx *gorm.DB,
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	values map[string]any,
	submittedChanges map[string]bool,
	variables map[string]any,
) (map[string]any, error) {
	var ruleList []rules.Rule
	if detail.sampleContext != nil {
		ruleList = detail.sampleContext.rules
	} else {
		var err error
		ruleList, err = loadEntityRules(tx, detail.Entity.ID)
		if err != nil {
			return nil, err
		}
	}
	if len(ruleList) == 0 {
		return values, nil
	}
	enabled := runtimeEntityRules(detail, policy, ruleList)
	if len(enabled) == 0 {
		return values, nil
	}
	base := make(map[string]rules.State, len(detail.Fields))
	byField := fieldIndex(detail.Fields)
	contextValues := make(map[string]any, len(detail.Fields))
	visibility := NewFieldVisibility(policy, detail.Fields)
	for _, field := range detail.Fields {
		visible := true
		readonly := !visibility.CanWrite(field.Field)
		if policy.Restricts {
			visible = visibility.CanRead(field.Field)
		}
		if readonly || (field.Type != "signature" && !IsRuleWritableField(field)) {
			readonly = true
		}
		required := ruleBool(field.ValidateJSON, "required") ||
			ruleBool(field.ValidateJSON, "require")
		base[field.Field] = rules.State{Visible: visible, Required: required, Readonly: readonly}
		contextValues[field.Field] = values[field.Field]
	}
	result, err := rules.EvaluateForTriggersWithContext(
		contextValues,
		base,
		enabled,
		[]string{rules.TriggerSubmit},
		variables,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrValidateFailed, err)
	}
	for field, state := range result.States {
		meta, exists := byField[field]
		if !exists || meta.Status != model.FieldStatusEnabled {
			continue
		}
		changed := !sameJSONValue(values[field], result.Values[field])
		if changed && (!visibility.CanRead(field) || !visibility.CanWrite(field) ||
			!IsRuleWritableField(meta)) {
			return nil, fmt.Errorf("%w：规则尝试写入当前用户无权修改的字段 %s", ErrNoPermission, field)
		}
		if changed && IsComputedField(meta) {
			return nil, fmt.Errorf("%w：规则不能写入计算字段 %s", ErrValidateFailed, meta.Label)
		}
		if !visibility.CanRead(field) {
			continue
		}
		if submittedChanges[field] && !IsComputedField(meta) &&
			(!state.Visible || state.Readonly && !isWorkflowCalculatedField(tx, meta)) {
			return nil, fmt.Errorf(
				"%w：不能提交联动隐藏或只读字段 %s",
				ErrNoPermission,
				field,
			)
		}
		if !state.Visible {
			continue
		}
		if state.Required && !IsComputedField(meta) {
			metaCopy := meta
			metaCopy.ValidateJSON = cloneMap(meta.ValidateJSON)
			metaCopy.ValidateJSON["required"] = true
			if err := validateFieldValue(&metaCopy, result.Values[field]); err != nil {
				return nil, err
			}
		}
	}
	merged := cloneMap(values)
	for _, field := range detail.Fields {
		merged[field.Field] = result.Values[field.Field]
	}
	return merged, nil
}

func runtimeEntityRules(
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	ruleList []rules.Rule,
) []rules.Rule {
	byField := fieldIndex(detail.Fields)
	visibility := NewFieldVisibility(policy, detail.Fields)
	enabled := make([]rules.Rule, 0, len(ruleList))
	for _, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		if rule.Trigger == "" || rule.Trigger == rules.TriggerPageLoad ||
			rule.Trigger == rules.TriggerFieldChange || rule.Trigger == rules.TriggerSubmit {
			if !runtimeEntityRuleWritable(rule, byField, visibility) {
				continue
			}
			readsHidden := false
			for _, field := range rules.ReadFields(rule) {
				if !visibility.CanRead(field) {
					readsHidden = true
					break
				}
			}
			if !readsHidden {
				enabled = append(enabled, rule)
			}
		}
	}
	return enabled
}

func runtimeEntityRuleWritable(
	rule rules.Rule,
	byField map[string]model.EntityField,
	visibility FieldVisibility,
) bool {
	for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
		if action.Target != "" && !visibility.CanRead(action.Target) {
			return false
		}
		if action.Action != rules.ActionSet &&
			action.Action != rules.ActionClear &&
			action.Action != rules.ActionFillLookup {
			continue
		}
		field, exists := byField[action.Target]
		if !exists || field.Status != model.FieldStatusEnabled ||
			!visibility.CanWrite(action.Target) || !IsRuleWritableField(field) {
			return false
		}
	}
	return true
}

func loadEntityRules(db *gorm.DB, entityID int64) ([]rules.Rule, error) {
	var records []model.EntityRule
	if err := db.Where("entity_id = ?", entityID).
		Order("priority ASC, rule_key ASC").Find(&records).Error; err != nil {
		return nil, err
	}
	result := make([]rules.Rule, 0, len(records))
	for _, record := range records {
		var rule rules.Rule
		data, err := json.Marshal(record.DefinitionJSON)
		if err != nil {
			return nil, err
		}
		if err := jsoncodec.Unmarshal(data, &rule); err != nil {
			return nil, fmt.Errorf("实体规则 %s 元数据损坏：%w", record.RuleKey, err)
		}
		rule.ID = record.RuleKey
		rule.Name = record.Name
		rule.Enabled = record.Enabled
		rule.Priority = record.Priority
		rule.Trigger = record.TriggerCode
		rule = normalizeEntityRuleConstants([]rules.Rule{rule})[0]
		result = append(result, rule)
	}
	return result, nil
}

// LoadEntityRulesForValidation 读取实体规则供跨层依赖与发布前校验使用。
func LoadEntityRulesForValidation(db *gorm.DB, entityID int64) ([]rules.Rule, error) {
	return loadEntityRules(db, entityID)
}

func ruleDefinitionMap(rule rules.Rule) (map[string]any, error) {
	data, err := json.Marshal(rule)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := jsoncodec.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func ruleBehaviorChanged(before, after []rules.Rule) bool {
	writes := func(actions []rules.Action) []rules.Action {
		var out []rules.Action
		for _, action := range actions {
			if action.Action != rules.ActionHint {
				out = append(out, action)
			}
		}
		return out
	}
	active := func(list []rules.Rule) []rules.Rule {
		var out []rules.Rule
		for _, rule := range list {
			rule.Name = ""
			rule.Then, rule.Else = writes(rule.Then), writes(rule.Else)
			if rule.Enabled && len(rule.Then)+len(rule.Else) != 0 {
				out = append(out, rule)
			}
		}
		return out
	}
	return !sameRuleList(active(before), active(after))
}

func sameRuleList(left, right []rules.Rule) bool {
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return string(leftJSON) == string(rightJSON)
}

func sameJSONValue(left, right any) bool {
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return string(leftJSON) == string(rightJSON)
}

func normalizeEntityRuleConstants(input []rules.Rule) []rules.Rule {
	result := make([]rules.Rule, len(input))
	for index := range input {
		result[index] = input[index]
		result[index].When = normalizeRuleCondition(result[index].When)
		result[index].Then = normalizeRuleActions(result[index].Then)
		result[index].Else = normalizeRuleActions(result[index].Else)
	}
	return result
}

func normalizeRuleCondition(condition rules.Condition) rules.Condition {
	condition.Value = decimal.NormalizeValue(condition.Value)
	condition.All = make([]rules.Condition, len(condition.All))
	for index, child := range condition.All {
		condition.All[index] = normalizeRuleCondition(child)
	}
	condition.Any = make([]rules.Condition, len(condition.Any))
	for index, child := range condition.Any {
		condition.Any[index] = normalizeRuleCondition(child)
	}
	if condition.Left != nil {
		left := *condition.Left
		left.Value = decimal.NormalizeValue(left.Value)
		condition.Left = &left
	}
	if condition.Right != nil {
		right := *condition.Right
		right.Value = decimal.NormalizeValue(right.Value)
		condition.Right = &right
	}
	return condition
}

func normalizeRuleActions(actions []rules.Action) []rules.Action {
	result := make([]rules.Action, len(actions))
	for index, action := range actions {
		result[index] = action
		result[index].Value = decimal.NormalizeValue(action.Value)
	}
	return result
}

func cloneMap(input map[string]any) map[string]any {
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}
