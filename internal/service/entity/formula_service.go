package entity

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

// FieldFormula 解析字段的计算公式元数据；未配置时返回 false。
func FieldFormula(field model.EntityField) (*formula.Config, bool, error) {
	if len(field.FormulaJSON) == 0 {
		return nil, false, nil
	}
	data, err := json.Marshal(field.FormulaJSON)
	if err != nil {
		return nil, true, fmt.Errorf("公式元数据无法编码：%w", err)
	}
	var config formula.Config
	if err := jsoncodec.Unmarshal(data, &config); err != nil {
		return nil, true, fmt.Errorf("公式元数据格式不正确：%w", err)
	}
	if strings.TrimSpace(config.Expression) == "" {
		return nil, false, nil
	}
	if config.FormulaVersion == 0 {
		config.FormulaVersion = formula.Version
	}
	return &config, true, nil
}

// IsComputedFieldByFormula 判断字段是否配置了实体级公式。
func IsComputedFieldByFormula(field model.EntityField) bool {
	config, ok, err := FieldFormula(field)
	return err == nil && ok && config != nil
}

// IsComputedField 判断字段是否由实体公式或完整明细聚合持久化计算。
func IsComputedField(field model.EntityField) bool {
	return IsComputedFieldByFormula(field) || IsMasterDetailAggregateField(field)
}

// FormulaFieldType 返回实体字段对应的公式结果类型。
func FormulaFieldType(field model.EntityField) (string, bool) {
	switch field.Type {
	case "number":
		return "number", true
	case "input", "textarea", "richtext", "select", "radio", "dataSource", "region":
		return "string", true
	case "switch":
		return "boolean", true
	case "date":
		return "date", true
	case "datetime":
		return "datetime", true
	default:
		return "", false
	}
}

// FormulaValueType 返回字段作为公式输入时的统一类型。
func FormulaValueType(field model.EntityField) string {
	if resultType, ok := FormulaFieldType(field); ok {
		return resultType
	}
	switch field.Type {
	case "lookup", "member", "department":
		return "number"
	default:
		return "string"
	}
}

func formulaFieldTypes(fields []model.EntityField) map[string]string {
	return formulaFieldTypesForValidation(fields, false)
}

func formulaFieldTypesForValidation(
	fields []model.EntityField,
	includeDisabled bool,
) map[string]string {
	types := make(map[string]string, len(fields))
	for _, field := range fields {
		if field.Type == "signature" || !includeDisabled && field.Status != model.FieldStatusEnabled {
			continue
		}
		types[field.Field] = FormulaValueType(field)
	}
	return types
}

// ValidateFieldFormula 校验单个计算字段的公式配置。
func ValidateFieldFormula(field *model.EntityField, fields []model.EntityField) []formula.Issue {
	return validateFieldFormula(field, fields, false)
}

func validateFieldFormula(
	field *model.EntityField,
	fields []model.EntityField,
	includeDisabled bool,
) []formula.Issue {
	if field == nil || (!includeDisabled && field.Status != model.FieldStatusEnabled) {
		return nil
	}
	config, ok, err := FieldFormula(*field)
	if err != nil {
		return []formula.Issue{{Code: "formula.config_invalid", Message: err.Error()}}
	}
	if !ok {
		return nil
	}
	expectedType, compatible := FormulaFieldType(*field)
	if !compatible {
		return []formula.Issue{{
			Code:    "formula.target_type_unsupported",
			Message: fmt.Sprintf("字段 %s 的类型 %s 不支持配置持久化公式", field.Field, field.Type),
		}}
	}
	issues := formula.ValidateConfig(
		*config,
		formulaFieldTypesForValidation(fields, includeDisabled),
	)
	if strings.TrimSpace(config.ResultType) == "" {
		config.ResultType = expectedType
	}
	if config.ResultType != expectedType {
		issues = append(issues, formula.Issue{
			Code: "formula.result_type_mismatch",
			Message: fmt.Sprintf(
				"公式结果类型 %s 与字段 %s 的类型 %s 不兼容",
				config.ResultType, field.Field, expectedType,
			),
		})
	}
	if field.Type == "number" {
		_, scale := numberPrecisionScale(field.PropsJSON)
		if config.Scale != nil && *config.Scale != scale {
			issues = append(issues, formula.Issue{
				Code: "formula.scale_mismatch",
				Message: fmt.Sprintf(
					"公式小数位 %d 与字段精度小数位 %d 不一致",
					*config.Scale, scale,
				),
			})
		}
	}
	for _, dependency := range config.Dependencies() {
		if dependency == field.Field {
			issues = append(issues, formula.Issue{
				Code: "formula.self_reference", Message: "公式不能引用目标字段自身",
			})
			break
		}
	}
	return issues
}

// ValidateEntityFormulaSet 检查所有字段公式、规则写入与依赖环路。
func ValidateEntityFormulaSet(detail *EntityDetail, ruleList []rules.Rule) []design.Issue {
	if detail == nil {
		return nil
	}
	issues := make([]design.Issue, 0)
	computed := make(map[string]model.EntityField)
	fieldByName := make(map[string]model.EntityField, len(detail.Fields))
	for i := range detail.Fields {
		field := detail.Fields[i]
		fieldByName[field.Field] = field
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		formulaIssues := ValidateFieldFormula(&field, detail.Fields)
		for _, issue := range formulaIssues {
			issues = append(issues, design.Issue{
				Rule: issue.Code, Severity: design.SeverityError, Step: "fields",
				EntityID: detail.Entity.ID, FieldID: field.ID, Field: field.Field,
				Path:    "fields." + field.Field + ".formula_json",
				Message: issue.Message,
			})
		}
		if IsComputedField(field) {
			computed[field.Field] = field
		}
	}
	writers := make(map[string][]string)
	edges := make(map[string][]string)
	addEdge := func(from, to string) {
		if from == "" || to == "" || from == to {
			return
		}
		for _, existing := range edges[from] {
			if existing == to {
				return
			}
		}
		edges[from] = append(edges[from], to)
	}
	for _, relation := range detail.Relations {
		for targetField, rawSource := range relation.WritebackJSON {
			mapping := parseLookupWritebackMapping(rawSource)
			sourceName := mapping.source
			mappingOK := sourceName != ""
			field, exists := fieldByName[targetField]
			if !exists || field.Status != model.FieldStatusEnabled {
				issues = append(issues, design.Issue{
					Rule:       "relation.writeback_target_disabled",
					Severity:   design.SeverityError,
					Step:       "relations",
					EntityID:   detail.Entity.ID,
					RelationID: relation.ID,
					FieldID:    field.ID,
					Field:      targetField,
					Path: fmt.Sprintf(
						"relations.%d.writeback_json.%s",
						relation.ID,
						targetField,
					),
					Message: fmt.Sprintf(
						"关联带出目标字段 %s 不存在或已停用",
						targetField,
					),
				})
				continue
			}
			validMapping := true
			if relation.Type != "lookup" {
				validMapping = false
				issues = append(issues, design.Issue{
					Rule: "relation.writeback_relation_type", Severity: design.SeverityError,
					Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
					Field: targetField, Path: fmt.Sprintf(
						"relations.%d.writeback_json.%s",
						relation.ID,
						targetField,
					),
					Message: "只有查找关联可以配置带出映射",
				})
			}
			if _, isComputed := computed[targetField]; isComputed {
				issues = append(issues, design.Issue{
					Rule: "relation.writeback_computed_field", Severity: design.SeverityError,
					Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
					Field: targetField, Path: fmt.Sprintf("relations.%d.writeback_json.%s", relation.ID, targetField),
					Message: fmt.Sprintf("关联带出不能写入计算字段 %s", targetField),
				})
				validMapping = false
			} else if !IsLookupRuleSource(field) || !IsRuleWritableField(field) {
				validMapping = false
				issues = append(issues, design.Issue{
					Rule: "relation.writeback_target_readonly", Severity: design.SeverityError,
					Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
					Field: targetField, FieldID: field.ID, Path: fmt.Sprintf(
						"relations.%d.writeback_json.%s",
						relation.ID,
						targetField,
					),
					Message: fmt.Sprintf("关联带出目标字段 %s 不是可写的单值业务列", targetField),
				})
			}
			if !mappingOK {
				issues = append(issues, design.Issue{
					Rule: "relation.writeback_source_missing", Severity: design.SeverityError,
					Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
					Field: targetField, Path: fmt.Sprintf(
						"relations.%d.writeback_json.%s",
						relation.ID,
						targetField,
					),
					Message: "关联带出必须指定来源字段",
				})
				continue
			}
			if !lookupWritebackOperatorValid(mapping.operator) {
				validMapping = false
				issues = append(issues, design.Issue{
					Rule: "relation.writeback_operator_invalid", Severity: design.SeverityError,
					Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
					Field: targetField, Path: fmt.Sprintf(
						"relations.%d.writeback_json.%s",
						relation.ID,
						targetField,
					),
					Message: fmt.Sprintf("关联带出运算符 %s 不受支持", mapping.operator),
				})
			}
			if sourceFields, loaded := detail.writebackTargetFields[relation.TargetEntityID]; loaded {
				sourceByCode := fieldIndex(sourceFields)
				source, sourceExists := sourceByCode[sourceName]
				switch {
				case !sourceExists:
					validMapping = false
					issues = append(issues, design.Issue{
						Rule: "relation.writeback_source_missing", Severity: design.SeverityError,
						Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
						Field: targetField, Path: fmt.Sprintf(
							"relations.%d.writeback_json.%s",
							relation.ID,
							targetField,
						),
						Message: fmt.Sprintf("关联带出来源字段 %s 不存在", sourceName),
					})
				case source.Status != model.FieldStatusEnabled:
					validMapping = false
					issues = append(issues, design.Issue{
						Rule: "relation.writeback_source_disabled", Severity: design.SeverityError,
						Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
						Field: targetField, FieldID: source.ID, Path: fmt.Sprintf(
							"relations.%d.writeback_json.%s",
							relation.ID,
							targetField,
						),
						Message: fmt.Sprintf("关联带出来源字段 %s 已停用", sourceName),
					})
				case !IsLookupRuleSource(source):
					validMapping = false
					issues = append(issues, design.Issue{
						Rule: "relation.writeback_source_invalid", Severity: design.SeverityError,
						Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
						Field: targetField, FieldID: source.ID, Path: fmt.Sprintf(
							"relations.%d.writeback_json.%s",
							relation.ID,
							targetField,
						),
						Message: fmt.Sprintf("关联带出来源字段 %s 不是单值业务列", sourceName),
					})
				case !writebackFieldTypesCompatible(source, field):
					validMapping = false
					issues = append(issues, design.Issue{
						Rule: "relation.writeback_type_incompatible", Severity: design.SeverityError,
						Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
						Field: targetField, FieldID: source.ID, Path: fmt.Sprintf(
							"relations.%d.writeback_json.%s",
							relation.ID,
							targetField,
						),
						Message: fmt.Sprintf(
							"关联带出来源字段 %s 的类型与目标字段 %s 不兼容",
							sourceName,
							targetField,
						),
					})
				case mapping.operator != "replace" &&
					(field.Type != "number" || source.Type != "number"):
					validMapping = false
					issues = append(issues, design.Issue{
						Rule: "relation.writeback_operator_type_incompatible", Severity: design.SeverityError,
						Step: "relations", EntityID: detail.Entity.ID, RelationID: relation.ID,
						Field: targetField, FieldID: source.ID, Path: fmt.Sprintf(
							"relations.%d.writeback_json.%s",
							relation.ID,
							targetField,
						),
						Message: fmt.Sprintf(
							"关联带出运算符 %s 要求来源字段 %s 与目标字段 %s 都为数字",
							mapping.operator,
							sourceName,
							targetField,
						),
					})
				}
			}
			if !validMapping {
				continue
			}
			writers[targetField] = append(
				writers[targetField], fmt.Sprintf("relation:%d", relation.ID),
			)
			for _, field := range detail.Fields {
				if field.ID == relation.FieldID && field.Status == model.FieldStatusEnabled {
					addEdge(field.Field, targetField)
					break
				}
			}
		}
	}
	computedNames := make([]string, 0, len(computed))
	for name := range computed {
		computedNames = append(computedNames, name)
	}
	sort.Strings(computedNames)
	for _, target := range computedNames {
		field := computed[target]
		config, ok, err := FieldFormula(field)
		if err != nil || !ok {
			continue
		}
		for _, dependency := range config.Dependencies() {
			if _, exists := fieldByName[dependency]; exists || systemFormulaVariable(dependency) {
				addEdge(dependency, target)
			}
		}
	}
	for ruleIndex, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		reads := ruleConditionFields(rule.When)
		writes := make([]string, 0)
		ruleWriters := make(map[string]bool)
		for actionIndex, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.Action != rules.ActionSet && action.Action != rules.ActionClear &&
				action.Action != rules.ActionFillLookup {
				continue
			}
			if action.Target == "" {
				continue
			}
			writes = append(writes, action.Target)
			if !ruleWriters[action.Target] {
				writers[action.Target] = append(writers[action.Target], rule.ID)
				ruleWriters[action.Target] = true
			}
			if _, isComputed := computed[action.Target]; isComputed {
				issues = append(issues, design.Issue{
					Rule: "rule.computed_field_write", Severity: design.SeverityError,
					Step: "rules", EntityID: detail.Entity.ID,
					Field: action.Target,
					Path:  fmt.Sprintf("rules[%d].actions[%d].target", ruleIndex, actionIndex),
					Message: fmt.Sprintf(
						"规则 %s 不能写入实体计算字段 %s，计算字段只能由公式写入",
						rule.ID, action.Target,
					),
				})
			}
			if action.LookupField != "" {
				reads = append(reads, action.LookupField)
			}
		}
		for _, read := range uniqueFieldNames(reads) {
			for _, write := range uniqueFieldNames(writes) {
				addEdge(read, write)
			}
		}
	}
	for field, ids := range writers {
		if len(ids) <= 1 {
			continue
		}
		issues = append(issues, design.Issue{
			Rule: "rule.multiple_writers", Severity: design.SeverityError,
			Step: "rules", EntityID: detail.Entity.ID, Field: field,
			Path:    "rules." + field,
			Message: fmt.Sprintf("字段 %s 存在多个赋值者：%s", field, strings.Join(ids, "、")),
		})
	}
	for _, cycle := range findFieldDependencyCycles(edges) {
		issues = append(issues, design.Issue{
			Rule: "formula.dependency_cycle", Severity: design.SeverityError,
			Step: "fields", EntityID: detail.Entity.ID, Field: cycle[0],
			Path:    "fields." + cycle[0] + ".formula_json",
			Message: "公式与规则赋值存在完整环路：" + strings.Join(cycle, " → "),
		})
	}
	return issues
}

func systemFormulaVariable(name string) bool {
	switch name {
	case "today", "now", "submit_time", "current_user", "current_user_id",
		"current_dept", "current_dept_id":
		return true
	default:
		return false
	}
}

// IsSystemFormulaVariable 判断名称是否为公式可用的系统变量。
func IsSystemFormulaVariable(name string) bool {
	return systemFormulaVariable(name)
}

func ruleConditionFields(condition rules.Condition) []string {
	result := make([]string, 0)
	if condition.Field != "" {
		result = append(result, condition.Field)
	}
	if condition.RightField != "" {
		result = append(result, condition.RightField)
	}
	if condition.Left != nil && condition.Left.Field != "" {
		result = append(result, condition.Left.Field)
	}
	if condition.Right != nil && condition.Right.Field != "" {
		result = append(result, condition.Right.Field)
	}
	for _, child := range condition.All {
		result = append(result, ruleConditionFields(child)...)
	}
	for _, child := range condition.Any {
		result = append(result, ruleConditionFields(child)...)
	}
	return result
}

func uniqueFieldNames(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func findFieldDependencyCycles(edges map[string][]string) [][]string {
	nodes := make([]string, 0, len(edges))
	for node := range edges {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for node := range edges {
		for _, target := range edges[node] {
			if _, exists := edges[target]; !exists {
				edges[target] = nil
			}
		}
	}
	seenCycles := make(map[string]struct{})
	cycles := make([][]string, 0)
	var stack []string
	onStack := make(map[string]bool)
	var visit func(string)
	visit = func(node string) {
		stack = append(stack, node)
		onStack[node] = true
		for _, next := range edges[node] {
			if onStack[next] {
				start := 0
				for start < len(stack) && stack[start] != next {
					start++
				}
				cycle := append(append([]string{}, stack[start:]...), next)
				if start < len(cycle)-1 {
					rotated := append([]string{}, stack[start:]...)
					sort.Strings(rotated)
					key := strings.Join(rotated, "\x00")
					if _, exists := seenCycles[key]; !exists {
						seenCycles[key] = struct{}{}
						cycles = append(cycles, cycle)
					}
				}
				continue
			}
			visit(next)
		}
		stack = stack[:len(stack)-1]
		delete(onStack, node)
	}
	for _, node := range nodes {
		if !onStack[node] {
			visit(node)
		}
	}
	return cycles
}

// FindDependencyCycles 返回字段依赖图中的完整环路路径。
func FindDependencyCycles(edges map[string][]string) [][]string {
	return findFieldDependencyCycles(edges)
}

func normalizedFieldFormula(field model.EntityField) (*formula.Config, bool, error) {
	config, ok, err := FieldFormula(field)
	if err != nil || !ok {
		return config, ok, err
	}
	if strings.TrimSpace(config.ResultType) == "" {
		if resultType, compatible := FormulaFieldType(field); compatible {
			config.ResultType = resultType
		}
	}
	if field.Type == "number" {
		_, scale := numberPrecisionScale(field.PropsJSON)
		if config.Scale == nil {
			config.Scale = formula.Int(scale)
		}
	}
	if config.NullPolicy == "" {
		config.NullPolicy = "propagate"
	}
	if config.Target == "" {
		config.Target = field.Field
	}
	return config, true, nil
}

// NormalizedFieldFormula 返回补齐默认结果类型与精度的字段公式配置。
func NormalizedFieldFormula(field model.EntityField) (*formula.Config, bool, error) {
	return normalizedFieldFormula(field)
}

// NumberFieldScale 返回 number 字段配置的小数位，默认 2。
func NumberFieldScale(props map[string]any) int {
	_, scale := numberPrecisionScale(props)
	return scale
}

// LookupReadGuard 在读取关联来源字段前施加额外的只读权限上限。
type LookupReadGuard func(
	target *model.Entity,
	recordID int64,
	sourceField string,
) error

// EvaluateEntityValues 在正式写入事务内统一合并规则、关联带出和公式。
func EvaluateEntityValues(
	tx *gorm.DB,
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	values map[string]any,
	uid, deptID int64,
	isSuper bool,
	changedFields map[string]bool,
) (map[string]any, error) {
	return EvaluateEntityValuesWithLookupGuard(
		tx, detail, policy, values, uid, deptID, isSuper, changedFields, nil,
	)
}

// EvaluateEntityValuesWithLookupGuard 在关联读取前增加调用方提供的权限上限。
func EvaluateEntityValuesWithLookupGuard(
	tx *gorm.DB,
	detail *EntityDetail,
	policy RuntimeFieldPolicy,
	values map[string]any,
	uid, deptID int64,
	isSuper bool,
	changedFields map[string]bool,
	guard LookupReadGuard,
) (map[string]any, error) {
	hasFormula := false
	hasAggregate := false
	for _, field := range detail.Fields {
		if field.Status == model.FieldStatusEnabled &&
			IsComputedFieldByFormula(field) {
			hasFormula = true
		}
		if field.Status == model.FieldStatusEnabled &&
			IsMasterDetailAggregateField(field) {
			hasAggregate = true
		}
	}
	current := cloneMap(values)
	for _, field := range detail.Fields {
		if value, exists := current[field.Field]; exists && managedTemporal(field) {
			normalized, err := normalizeManagedTemporal(field, value)
			if err != nil {
				return nil, err
			}
			current[field.Field] = normalized
		}
		if text, ok := current[field.Field].(string); ok {
			current[field.Field] = normalizeComponentText(&field, text)
		}
	}
	pendingChanges := make(map[string]bool, len(changedFields))
	submittedChanges := make(map[string]bool, len(changedFields))
	if changedFields == nil {
		for _, field := range detail.Fields {
			pendingChanges[field.Field] = true
			if _, provided := values[field.Field]; provided {
				submittedChanges[field.Field] = true
			}
		}
	} else {
		for field, changed := range changedFields {
			pendingChanges[field] = changed
			if changed {
				submittedChanges[field] = true
			}
		}
	}
	now := apptime.FromDB(tx)
	var variables map[string]any
	var err error
	if detail.sampleContext != nil {
		now, variables = detail.sampleContext.now, detail.sampleContext.variables
	} else {
		variables, err = RuleVariablesAt(tx, uid, deptID, now)
		if err != nil {
			return nil, err
		}
	}
	for pass := 0; pass < 4; pass++ {
		if detail.sampleContext != nil && detail.sampleContext.hasLookup {
			if err := applyLookupWritebackForRelations(tx, detail.Relations, detail.Fields, policy, current, pendingChanges, uid, deptID, isSuper, guard); err != nil {
				return nil, err
			}
		} else if detail.sampleContext == nil {
			if err := applyLookupWriteback(
				tx, detail.Entity, detail.Fields, policy, current, pendingChanges,
				uid, deptID, isSuper, guard,
			); err != nil {
				return nil, err
			}
		}
		if hasAggregate {
			beforeAggregate := cloneMap(current)
			current, err = applyMasterDetailAggregates(
				tx, detail, current,
			)
			if err != nil {
				return nil, err
			}
			for _, field := range detail.Fields {
				if !sameJSONValue(
					beforeAggregate[field.Field],
					current[field.Field],
				) {
					pendingChanges[field.Field] = true
				}
			}
		}
		beforeRules := cloneMap(current)
		ruleValues, err := ApplyEntityRulesAt(
			tx, detail, policy, current, uid, deptID, submittedChanges, now, variables,
		)
		if err != nil {
			return nil, err
		}
		next := ruleValues
		if hasFormula {
			next, err = applyEntityFormulasWithVariables(
				detail, ruleValues, uid, deptID, now, variables, &policy,
			)
			if err != nil {
				return nil, err
			}
		}
		if sameJSONValue(current, next) {
			if err := validateTemporalBounds(detail.Fields, next, now); err != nil {
				return nil, err
			}
			return next, nil
		}
		pendingChanges = make(map[string]bool)
		for _, field := range detail.Fields {
			if !sameJSONValue(beforeRules[field.Field], next[field.Field]) {
				pendingChanges[field.Field] = true
			}
		}
		current = next
	}
	return nil, fmt.Errorf("%w：公式与规则在多次迭代后仍不稳定，请检查是否形成依赖循环", ErrValidateFailed)
}

func applyEntityFormulas(
	detail *EntityDetail,
	values map[string]any,
	uid, deptID int64,
	now time.Time,
) (map[string]any, error) {
	return applyEntityFormulasWithVariables(
		detail,
		values,
		uid,
		deptID,
		now,
		map[string]any{
			"current_user_id": uid,
			"current_dept_id": deptID,
		},
		nil,
	)
}

func applyEntityFormulasWithVariables(
	detail *EntityDetail,
	values map[string]any,
	uid, deptID int64,
	now time.Time,
	variables map[string]any,
	policy *RuntimeFieldPolicy,
) (map[string]any, error) {
	result := cloneMap(values)
	fieldByName := make(map[string]model.EntityField, len(detail.Fields))
	configs := make(map[string]*formula.Config)
	fieldTypes := formulaFieldTypes(detail.Fields)
	for _, field := range detail.Fields {
		fieldByName[field.Field] = field
		if field.Status != model.FieldStatusEnabled || !IsComputedField(field) {
			continue
		}
		config, ok, err := normalizedFieldFormula(field)
		if err != nil {
			return nil, fmt.Errorf("%w：字段 %s 公式元数据损坏：%v", ErrValidateFailed, field.Field, err)
		}
		if !ok {
			continue
		}
		configs[field.Field] = config
	}
	if len(configs) == 0 {
		return result, nil
	}
	order := make([]string, 0, len(configs))
	state := make(map[string]int, len(configs))
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("计算字段存在循环依赖：%s", name)
		case 2:
			return nil
		}
		state[name] = 1
		config := configs[name]
		for _, dependency := range config.Dependencies() {
			if _, isFormula := configs[dependency]; isFormula {
				if err := visit(dependency); err != nil {
					return err
				}
			}
		}
		state[name] = 2
		order = append(order, name)
		return nil
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, fmt.Errorf("%w：%v", ErrValidateFailed, err)
		}
	}
	_ = uid
	_ = deptID
	for _, name := range order {
		config := configs[name]
		evaluated, err := formula.EvaluateConfig(*config, formula.Context{
			Values:     result,
			Variables:  variables,
			FieldTypes: fieldTypes,
			Now:        now,
			Location:   now.Location(),
		})
		if err != nil {
			return nil, fmt.Errorf(
				"%w：字段 %s 公式计算失败：%v",
				ErrValidateFailed, fieldByName[name].Label, err,
			)
		}
		result[name] = evaluated.Value
	}
	return result, nil
}

func rejectComputedFieldPatch(fields []model.EntityField, patch map[string]any) error {
	for _, field := range fields {
		_, provided := patch[field.Field]
		if !provided {
			continue
		}
		if IsComputedField(field) {
			return fmt.Errorf("%w：%s", ErrComputedFieldReadonly, field.Label)
		}
		if field.Type != "signature" && !IsRuleWritableField(field) {
			return fmt.Errorf("%w：%s", ErrValidateFailed, field.Label)
		}
	}
	return nil
}

func validateFieldFormulaCandidate(
	db *gorm.DB,
	entityID int64,
	candidate model.EntityField,
	candidateRelation *model.EntityRelation,
) error {
	if applyingCompleteDesign(db, entityID) {
		return nil
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return err
	}
	detail = entityDetailWithFieldCandidate(detail, candidate, candidateRelation)
	if err := populateWritebackTargetFields(db, detail); err != nil {
		return err
	}
	fields := detail.Fields
	issues := ValidateFieldFormula(&candidate, fields)
	if len(issues) > 0 {
		return fmt.Errorf("%w：%s", ErrValidateFailed, issues[0].Message)
	}
	if err := validateFieldAggregateCandidate(
		db, detail, candidate,
	); err != nil {
		return err
	}
	ruleList, err := loadEntityRules(db, entityID)
	if err != nil {
		return err
	}
	definitions, err := loadEntityFlowDefinitions(db, entityID)
	if err != nil {
		return err
	}
	for _, issue := range ValidateEntityDependencySet(detail, ruleList, definitions) {
		return fmt.Errorf("%w：%s", ErrValidateFailed, issue.Message)
	}
	return nil
}

func entityDetailWithFieldCandidate(
	detail *EntityDetail,
	candidate model.EntityField,
	candidateRelation *model.EntityRelation,
) *EntityDetail {
	if candidate.ID == 0 && candidateRelation != nil &&
		candidateRelation.FieldID == 0 && candidateRelation.Type == candidate.Type {
		candidate.ID = -1
		relationCopy := *candidateRelation
		relationCopy.FieldID = candidate.ID
		candidateRelation = &relationCopy
	}
	fields := detail.Fields
	replaced := false
	for index := range fields {
		if fields[index].ID == candidate.ID && candidate.ID > 0 ||
			fields[index].Field == candidate.Field {
			fields[index] = candidate
			replaced = true
			break
		}
	}
	if !replaced {
		fields = append(fields, candidate)
	}
	relations := detail.Relations
	if candidateRelation != nil {
		relation := *candidateRelation
		relation.EntityID = detail.Entity.ID
		replacedRelation := false
		for index := range relations {
			if relation.ID > 0 && relations[index].ID == relation.ID ||
				relation.FieldID > 0 && relations[index].FieldID == relation.FieldID {
				if relation.ID == 0 {
					relation.ID = relations[index].ID
				}
				relation.FieldID = relations[index].FieldID
				relations[index] = relation
				replacedRelation = true
				break
			}
		}
		if !replacedRelation {
			relations = append(relations, relation)
		}
	}
	result := *detail
	result.Fields = fields
	result.Relations = relations
	return &result
}

func formulaFlowWriterIDs(
	target string,
	flowWriters map[string][]string,
) []string {
	ids := uniqueFieldNames(flowWriters[target])
	sort.Strings(ids)
	return ids
}
