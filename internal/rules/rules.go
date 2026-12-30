// Package rules 提供实体规则与表单联动共用的受限条件求值和静态校验。
package rules

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/pkg/jsoncodec"
)

const (
	// ActionVisible 控制字段显示或隐藏。
	ActionVisible = "visible"
	// ActionRequired 控制字段动态必填。
	ActionRequired = "required"
	// ActionReadonly 控制字段只读。
	ActionReadonly = "readonly"
	// ActionHint 设置字段提示。
	ActionHint = "hint"
	// ActionJump 在页面执行站内跳转，不写入业务字段。
	ActionJump = "jump"
	// ActionSet 设置字段值。
	ActionSet = "set"
	// ActionClear 清空字段值。
	ActionClear = "clear"
	// ActionFilterOptions 限制字段可选值。
	ActionFilterOptions = "filter_options"
	// ActionFillLookup 从关联记录带出字段值。
	ActionFillLookup = "fill_lookup"
	// TriggerPageLoad 页面加载入口。
	TriggerPageLoad = "page_load"
	// TriggerFieldChange 字段变更入口。
	TriggerFieldChange = "field_change"
	// TriggerSubmit 提交校验入口。
	TriggerSubmit = "submit"
	// TriggerButtonClick 按钮点击入口。
	TriggerButtonClick = "button_click"
)

// Condition 是支持嵌套全部/任一组及字段比较的条件树。
type Condition struct {
	All        []Condition `json:"all,omitempty"`
	Any        []Condition `json:"any,omitempty"`
	Field      string      `json:"field,omitempty"`
	Op         string      `json:"op,omitempty"`
	Value      any         `json:"value,omitempty"`
	RightField string      `json:"right_field,omitempty"`
	Left       *Operand    `json:"left,omitempty"`
	Right      *Operand    `json:"right,omitempty"`
}

// Operand 是字段、常量或系统变量操作数。
type Operand struct {
	Kind     string `json:"kind"`
	Field    string `json:"field,omitempty"`
	Value    any    `json:"value,omitempty"`
	Variable string `json:"variable,omitempty"`
}

// Action 是规则命中后的一项受限动作。
type Action struct {
	Target      string `json:"target"`
	Action      string `json:"action"`
	Value       any    `json:"value,omitempty"`
	Overwrite   bool   `json:"overwrite,omitempty"`
	LookupField string `json:"lookup_field,omitempty"`
	SourceField string `json:"source_field,omitempty"`
}

// Rule 是一条按优先级执行的元数据规则。
type Rule struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Enabled  bool      `json:"enabled"`
	Priority int       `json:"priority"`
	Trigger  string    `json:"trigger,omitempty"`
	When     Condition `json:"when"`
	Then     []Action  `json:"then"`
	Else     []Action  `json:"else,omitempty"`
}

// State 是字段在基础权限之上的最终交互状态。
type State struct {
	Visible  bool     `json:"visible"`
	Required bool     `json:"required"`
	Readonly bool     `json:"readonly"`
	Hint     string   `json:"hint,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// Trace 记录一次规则判定及动作，供试填解释使用。
type Trace struct {
	RuleID    string   `json:"rule_id"`
	RuleName  string   `json:"rule_name,omitempty"`
	Triggered bool     `json:"triggered"`
	Actions   []string `json:"actions"`
}

// Evaluation 是一次规则执行后的值、状态和轨迹。
type Evaluation struct {
	Values map[string]any   `json:"values"`
	States map[string]State `json:"states"`
	Trace  []Trace          `json:"trace"`
	Jump   string           `json:"jump,omitempty"`
}

// LookupResolver 在服务端按授权关联记录解析 fill_lookup 来源值。
type LookupResolver func(Action, map[string]any) (any, bool, error)

// FieldSpec 是规则校验所需的字段约束。
type FieldSpec struct {
	Field         string
	Type          string
	Writable      bool
	LookupSources map[string]LookupSourceSpec
}

// LookupSourceSpec 描述查找目标实体中可供关联带出的字段能力。
type LookupSourceSpec struct {
	Type      string
	Supported bool
}

// ValidateInput 是规则静态校验输入。
type ValidateInput struct {
	Rules  []Rule
	Fields map[string]FieldSpec
	Mode   string
	Step   string
}

// Issue 是规则元数据问题，由调用方转换为统一 DesignIssue。
type Issue struct {
	Code     string
	RuleID   string
	Field    string
	Path     string
	Severity string
	Message  string
}

type ruleWriteWinner struct {
	priority int
	id       string
}

// ReadFields 返回规则条件及关联带出读取的本实体字段，按稳定顺序去重。
func ReadFields(rule Rule) []string {
	seen := make(map[string]struct{})
	fields := make([]string, 0)
	add := func(field string) {
		if field == "" {
			return
		}
		if _, exists := seen[field]; exists {
			return
		}
		seen[field] = struct{}{}
		fields = append(fields, field)
	}
	var collect func(Condition)
	collect = func(condition Condition) {
		add(condition.Field)
		add(condition.RightField)
		if condition.Left != nil {
			add(condition.Left.Field)
		}
		if condition.Right != nil {
			add(condition.Right.Field)
		}
		for _, child := range condition.All {
			collect(child)
		}
		for _, child := range condition.Any {
			collect(child)
		}
	}
	collect(rule.When)
	for _, action := range append(append([]Action{}, rule.Then...), rule.Else...) {
		add(action.LookupField)
	}
	sort.Strings(fields)
	return fields
}

// WriteFields 返回规则在满足和不满足分支中可能写入的字段。
func WriteFields(rule Rule) []string {
	seen := make(map[string]struct{})
	fields := make([]string, 0)
	for _, action := range append(append([]Action{}, rule.Then...), rule.Else...) {
		switch action.Action {
		case ActionSet, ActionClear, ActionFillLookup:
			if action.Target == "" {
				continue
			}
			if _, exists := seen[action.Target]; exists {
				continue
			}
			seen[action.Target] = struct{}{}
			fields = append(fields, action.Target)
		}
	}
	sort.Strings(fields)
	return fields
}

// Decode 将 JSON 元数据解码为规则数组。
func Decode(raw any) ([]Rule, error) {
	if raw == nil {
		return []Rule{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("规则元数据无法编码：%w", err)
	}
	var result []Rule
	if err := jsoncodec.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("规则元数据格式不正确：%w", err)
	}
	if result == nil {
		result = []Rule{}
	}
	return result, nil
}

// Validate 检查规则引用、动作范围、重复赋值冲突和完整依赖环路。
func Validate(input ValidateInput) []Issue {
	issues := make([]Issue, 0)
	step := input.Step
	if step == "" {
		step = "rules"
	}
	seenIDs := make(map[string]struct{}, len(input.Rules))
	allowedActions := allowedActionsForMode(input.Mode)
	writers := make(map[string][]Rule)
	for index, rule := range input.Rules {
		prefix := fmt.Sprintf("%s[%d]", step, index)
		id := strings.TrimSpace(rule.ID)
		if id == "" {
			issues = append(issues, Issue{
				Code: "rule.id_missing", Path: prefix + ".id", Severity: "error", Message: "规则缺少稳定标识",
			})
		} else if _, exists := seenIDs[id]; exists {
			issues = append(issues, Issue{
				Code: "rule.id_duplicate", RuleID: id, Path: prefix + ".id", Severity: "error",
				Message: fmt.Sprintf("规则标识 %s 重复", id),
			})
		}
		seenIDs[id] = struct{}{}
		switch rule.Trigger {
		case "", TriggerPageLoad, TriggerFieldChange, TriggerSubmit, TriggerButtonClick:
		default:
			issues = append(issues, Issue{
				Code: "rule.trigger_invalid", RuleID: id, Path: prefix + ".trigger", Severity: "error",
				Message: fmt.Sprintf("规则入口 %s 不受支持", rule.Trigger),
			})
		}
		validateCondition(
			rule.When,
			input.Fields,
			id,
			prefix+".when",
			step,
			0,
			&issues,
		)
		validateActions(
			rule.Then,
			input.Fields,
			allowedActions,
			id,
			prefix+".then",
			step,
			&issues,
		)
		validateActions(
			rule.Else,
			input.Fields,
			allowedActions,
			id,
			prefix+".else",
			step,
			&issues,
		)
		if rule.Enabled {
			written := make(map[string]struct{})
			for _, action := range append(append([]Action{}, rule.Then...), rule.Else...) {
				if action.Action == ActionSet || action.Action == ActionClear ||
					action.Action == ActionFillLookup {
					written[action.Target] = struct{}{}
				}
			}
			for field := range written {
				duplicate := false
				for _, existing := range writers[field] {
					if existing.ID == rule.ID {
						duplicate = true
						break
					}
				}
				if !duplicate {
					writers[field] = append(writers[field], rule)
				}
			}
		}
	}
	for field, fieldWriters := range writers {
		byPriority := make(map[int][]string)
		for _, rule := range fieldWriters {
			byPriority[rule.Priority] = append(byPriority[rule.Priority], rule.ID)
		}
		for priority, ids := range byPriority {
			if len(ids) < 2 {
				continue
			}
			sort.Strings(ids)
			issues = append(issues, Issue{
				Code: "rule.write_conflict", Field: field, RuleID: ids[0], Path: step + "." + field,
				Severity: "error",
				Message:  fmt.Sprintf("字段 %s 的写入优先级 %d 冲突：%s", field, priority, strings.Join(ids, "、")),
			})
		}
	}
	if cycle := findRuleDependencyCycle(input.Rules); len(cycle) > 0 {
		issues = append(issues, Issue{
			Code: "rule.dependency_cycle", RuleID: cycle[0], Path: step + "." + cycle[0],
			Severity: "error",
			Message:  "规则赋值存在完整环路：" + strings.Join(cycle, " → "),
		})
	}
	return issues
}

// Evaluate 按优先级执行启用规则；基础不可见和只读状态作为权限上限保留。
func Evaluate(values map[string]any, base map[string]State, ruleList []Rule) (Evaluation, error) {
	return EvaluateWithResolver(values, base, ruleList, nil)
}

// EvaluateWithResolver 执行规则，并为关联带出动作提供受限服务端取值。
func EvaluateWithResolver(
	values map[string]any,
	base map[string]State,
	ruleList []Rule,
	resolveLookup LookupResolver,
) (Evaluation, error) {
	return EvaluateForTriggersWithContext(values, base, ruleList, nil, nil, resolveLookup)
}

// EvaluateForTriggersWithContext 按入口、依赖拓扑、优先级和系统变量执行规则。
func EvaluateForTriggersWithContext(
	values map[string]any,
	base map[string]State,
	ruleList []Rule,
	triggers []string,
	variables map[string]any,
	resolveLookup LookupResolver,
) (Evaluation, error) {
	nextValues := cloneValues(values)
	states := cloneStates(base)
	sorted := orderRulesForEvaluation(ruleList, triggers)
	trace := make([]Trace, 0, len(sorted))
	jump := ""
	dynamicRequired := make(map[string]bool)
	writers := make(map[string]ruleWriteWinner)
	for _, rule := range sorted {
		triggered, err := MatchWithContext(rule.When, nextValues, variables)
		if err != nil {
			return Evaluation{}, fmt.Errorf("规则 %s 条件求值失败：%w", rule.ID, err)
		}
		actions := rule.Else
		if triggered {
			actions = rule.Then
		}
		traceItem := Trace{
			RuleID: rule.ID, RuleName: rule.Name, Triggered: triggered,
			Actions: make([]string, 0, len(actions)),
		}
		for _, action := range actions {
			if action.Action == ActionJump {
				if jump == "" {
					if target, ok := validJumpTarget(action.Value); ok {
						jump = target
					}
				}
				traceItem.Actions = append(traceItem.Actions, action.Action)
				continue
			}
			baseState, hasBase := base[action.Target]
			state, exists := states[action.Target]
			if !exists {
				state = State{Visible: true}
			}
			switch action.Action {
			case ActionVisible:
				state.Visible = (!hasBase || baseState.Visible) && boolValue(action.Value)
			case ActionRequired:
				if boolValue(action.Value) {
					dynamicRequired[action.Target] = true
				}
			case ActionReadonly:
				if boolValue(action.Value) {
					state.Readonly = true
				}
			case ActionHint:
				state.Hint = fmt.Sprint(action.Value)
			case ActionSet:
				if !winsWrite(writers, action.Target, rule) {
					break
				}
				nextValues[action.Target] = action.Value
			case ActionClear:
				if !winsWrite(writers, action.Target, rule) {
					break
				}
				nextValues[action.Target] = nil
			case ActionFilterOptions:
				state.Options = intersectOptions(state.Options, stringValues(action.Value))
			case ActionFillLookup:
				if !winsWrite(writers, action.Target, rule) {
					break
				}
				if !action.Overwrite && !IsEmpty(nextValues[action.Target]) {
					break
				}
				if resolveLookup != nil && (action.LookupField != "" || action.SourceField != "") {
					value, resolved, resolveErr := resolveLookup(action, nextValues)
					if resolveErr != nil {
						return Evaluation{}, fmt.Errorf("规则 %s 关联带出失败：%w", rule.ID, resolveErr)
					}
					if resolved {
						nextValues[action.Target] = value
					}
				} else if mapped, ok := action.Value.(map[string]any); ok {
					if value, exists := mapped["value"]; exists {
						nextValues[action.Target] = value
					}
				} else {
					nextValues[action.Target] = action.Value
				}
			default:
				return Evaluation{}, fmt.Errorf("规则 %s 使用了运行时不支持的动作 %s", rule.ID, action.Action)
			}
			if hasBase && baseState.Readonly {
				state.Readonly = true
			}
			if !state.Visible {
				state.Required = false
			} else {
				state.Required = (hasBase && baseState.Required) || dynamicRequired[action.Target]
			}
			states[action.Target] = state
			traceItem.Actions = append(traceItem.Actions, action.Action+":"+action.Target)
		}
		trace = append(trace, traceItem)
	}
	return Evaluation{Values: nextValues, States: states, Trace: trace, Jump: jump}, nil
}

// Match 计算条件树，false、数字 0 与空集合不属于空值。
func Match(condition Condition, values map[string]any) (bool, error) {
	return MatchWithContext(condition, values, nil)
}

// MatchWithContext 使用字段值和系统变量计算条件树。
func MatchWithContext(condition Condition, values, variables map[string]any) (bool, error) {
	if len(condition.All) > 0 {
		for _, child := range condition.All {
			ok, err := MatchWithContext(child, values, variables)
			if err != nil || !ok {
				return ok, err
			}
		}
		return true, nil
	}
	if len(condition.Any) > 0 {
		for _, child := range condition.Any {
			ok, err := MatchWithContext(child, values, variables)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	leftOperand := condition.Left
	if leftOperand == nil && condition.Field != "" {
		leftOperand = &Operand{Kind: "field", Field: condition.Field}
	}
	if leftOperand == nil {
		return false, nil
	}
	left, err := operandValue(leftOperand, values, variables)
	if err != nil {
		return false, err
	}
	rightOperand := condition.Right
	if rightOperand == nil {
		if condition.RightField != "" {
			rightOperand = &Operand{Kind: "field", Field: condition.RightField}
		} else {
			rightOperand = &Operand{Kind: "constant", Value: condition.Value}
		}
	}
	right, err := operandValue(rightOperand, values, variables)
	if err != nil {
		return false, err
	}
	return Compare(left, condition.Op, right)
}

func winsWrite(writers map[string]ruleWriteWinner, field string, rule Rule) bool {
	current, exists := writers[field]
	if exists && (current.priority < rule.Priority ||
		(current.priority == rule.Priority && current.id < rule.ID)) {
		return false
	}
	writers[field] = ruleWriteWinner{priority: rule.Priority, id: rule.ID}
	return true
}

func orderRulesForEvaluation(ruleList []Rule, triggers []string) []Rule {
	selected := make([]Rule, 0, len(ruleList))
	for _, rule := range ruleList {
		if rule.Enabled && triggerAllowed(rule.Trigger, triggers) {
			selected = append(selected, rule)
		}
	}
	writers := make(map[string][]string)
	for _, rule := range selected {
		for _, action := range append(append([]Action{}, rule.Then...), rule.Else...) {
			if action.Action == ActionSet || action.Action == ActionClear || action.Action == ActionFillLookup {
				writers[action.Target] = append(writers[action.Target], rule.ID)
			}
		}
	}
	edges := make(map[string][]string, len(selected))
	indegree := make(map[string]int, len(selected))
	for _, rule := range selected {
		indegree[rule.ID] = 0
	}
	for _, reader := range selected {
		readFields := make(map[string]struct{})
		for _, field := range ReadFields(reader) {
			readFields[field] = struct{}{}
		}
		for field := range readFields {
			for _, writerID := range writers[field] {
				if writerID == reader.ID || containsString(edges[writerID], reader.ID) {
					continue
				}
				edges[writerID] = append(edges[writerID], reader.ID)
				indegree[reader.ID]++
			}
		}
	}
	result := make([]Rule, 0, len(selected))
	used := make(map[string]bool, len(selected))
	for len(result) < len(selected) {
		next := -1
		for index, rule := range selected {
			if used[rule.ID] || indegree[rule.ID] != 0 {
				continue
			}
			if next < 0 || rule.Priority < selected[next].Priority ||
				(rule.Priority == selected[next].Priority && rule.ID < selected[next].ID) {
				next = index
			}
		}
		if next < 0 {
			for index, rule := range selected {
				if !used[rule.ID] && (next < 0 || rule.Priority < selected[next].Priority) {
					next = index
				}
			}
		}
		rule := selected[next]
		used[rule.ID] = true
		result = append(result, rule)
		for _, consumer := range edges[rule.ID] {
			indegree[consumer]--
		}
	}
	return result
}

func triggerAllowed(trigger string, triggers []string) bool {
	if len(triggers) == 0 || trigger == "" {
		return true
	}
	for _, allowed := range triggers {
		if trigger == allowed {
			return true
		}
	}
	return false
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func operandValue(operand *Operand, values, variables map[string]any) (any, error) {
	switch operand.Kind {
	case "", "field":
		return values[operand.Field], nil
	case "constant":
		return operand.Value, nil
	case "variable":
		value, exists := variables[operand.Variable]
		if !exists {
			return nil, nil
		}
		return value, nil
	default:
		return nil, fmt.Errorf("不支持的操作数类型 %s", operand.Kind)
	}
}

// Compare 按受限操作符比较两个值时返回结果。
func Compare(left any, op string, right any) (bool, error) {
	switch op {
	case "empty":
		return IsEmpty(left), nil
	case "not_empty", "notEmpty":
		return !IsEmpty(left), nil
	case "eq":
		return valuesEqual(left, right), nil
	case "ne", "neq":
		return !valuesEqual(left, right), nil
	case "gt", "gte", "lt", "lte":
		cmp, ok := compareOrdered(left, right)
		if !ok {
			return false, nil
		}
		switch op {
		case "gt":
			return cmp > 0, nil
		case "gte":
			return cmp >= 0, nil
		case "lt":
			return cmp < 0, nil
		default:
			return cmp <= 0, nil
		}
	case "in":
		for _, candidate := range anySlice(right) {
			if valuesEqual(left, candidate) {
				return true, nil
			}
		}
		return false, nil
	case "not_in":
		for _, candidate := range anySlice(right) {
			if valuesEqual(left, candidate) {
				return false, nil
			}
		}
		return true, nil
	case "contains":
		switch value := left.(type) {
		case string:
			return strings.Contains(value, fmt.Sprint(right)), nil
		case []string:
			for _, item := range value {
				if valuesEqual(item, right) {
					return true, nil
				}
			}
			return false, nil
		default:
			for _, item := range anySlice(left) {
				if valuesEqual(item, right) {
					return true, nil
				}
			}
			return false, nil
		}
	case "between":
		parts := anySlice(right)
		if len(parts) != 2 {
			return false, fmt.Errorf("between 需要两个边界值")
		}
		low, lowOK := compareOrdered(left, parts[0])
		high, highOK := compareOrdered(left, parts[1])
		return lowOK && highOK && low >= 0 && high <= 0, nil
	default:
		return false, fmt.Errorf("不支持的操作符 %s", op)
	}
}

// IsEmpty 判断空值；布尔 false 和数字 0 明确不是空值。
func IsEmpty(value any) bool {
	if value == nil {
		return true
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	default:
		return false
	}
}

func validateCondition(
	condition Condition,
	fields map[string]FieldSpec,
	ruleID, path, step string,
	depth int,
	issues *[]Issue,
) {
	if depth > 10 {
		*issues = append(*issues, Issue{
			Code: "rule.condition_depth", RuleID: ruleID, Path: path, Severity: "error",
			Message: "条件嵌套超过 10 层",
		})
		return
	}
	children := condition.All
	if len(children) == 0 {
		children = condition.Any
	}
	if len(children) > 0 {
		for index, child := range children {
			validateCondition(child, fields, ruleID, fmt.Sprintf("%s[%d]", path, index), step, depth+1, issues)
		}
		return
	}
	left := condition.Left
	if left == nil && condition.Field != "" {
		left = &Operand{Kind: "field", Field: condition.Field}
	}
	if left == nil {
		*issues = append(*issues, Issue{
			Code: "rule.condition_invalid", RuleID: ruleID, Path: path, Severity: "error",
			Message: "条件缺少字段或条件组",
		})
		return
	}
	leftType := validateOperand(left, fields, ruleID, path+".left", issues)
	right := condition.Right
	if right == nil {
		if condition.RightField != "" {
			right = &Operand{Kind: "field", Field: condition.RightField}
		} else {
			right = &Operand{Kind: "constant", Value: condition.Value}
		}
	}
	rightType := validateOperand(right, fields, ruleID, path+".right", issues)
	if !validOperator(condition.Op) {
		*issues = append(*issues, Issue{
			Code: "rule.operator_invalid", RuleID: ruleID, Field: left.Field,
			Path: path + ".op", Severity: "error",
			Message: fmt.Sprintf("条件操作符 %s 不受支持", condition.Op),
		})
	}
	if !operatorAllowedForType(condition.Op, leftType, rightType) {
		*issues = append(*issues, Issue{
			Code: "rule.operator_type_invalid", RuleID: ruleID, Field: left.Field,
			Path: path + ".op", Severity: "error",
			Message: fmt.Sprintf("操作符 %s 不适用于字段类型 %s", condition.Op, leftType),
		})
	}
}

func validateOperand(
	operand *Operand,
	fields map[string]FieldSpec,
	ruleID, path string,
	issues *[]Issue,
) string {
	switch operand.Kind {
	case "", "field":
		if operand.Field == "" {
			*issues = append(*issues, Issue{
				Code: "rule.operand_invalid", RuleID: ruleID, Path: path, Severity: "error",
				Message: "字段操作数缺少字段标识",
			})
			return ""
		}
		spec, exists := fields[operand.Field]
		if !exists {
			*issues = append(*issues, Issue{
				Code: "rule.condition_field_invalid", RuleID: ruleID, Field: operand.Field,
				Path: path, Severity: "error",
				Message: fmt.Sprintf("条件引用了不存在字段 %s", operand.Field),
			})
			return ""
		}
		return spec.Type
	case "constant":
		return ""
	case "variable":
		if !validSystemVariable(operand.Variable) {
			*issues = append(*issues, Issue{
				Code: "rule.variable_invalid", RuleID: ruleID, Path: path, Severity: "error",
				Message: fmt.Sprintf("系统变量 %s 不受支持", operand.Variable),
			})
		}
		return systemVariableType(operand.Variable)
	default:
		*issues = append(*issues, Issue{
			Code: "rule.operand_invalid", RuleID: ruleID, Path: path, Severity: "error",
			Message: fmt.Sprintf("操作数类型 %s 不受支持", operand.Kind),
		})
		return ""
	}
}

func validSystemVariable(name string) bool {
	switch name {
	case "current_user", "current_user_id", "current_dept", "current_dept_id",
		"today", "now", "submit_time":
		return true
	default:
		return false
	}
}

func systemVariableType(name string) string {
	switch name {
	case "current_user_id", "current_dept_id":
		return "number"
	case "today", "now", "submit_time":
		return "datetime"
	default:
		return "input"
	}
}

func operatorAllowedForType(op, leftType, rightType string) bool {
	switch op {
	case "empty", "not_empty", "notEmpty":
		return true
	case "in", "not_in":
		return true
	case "contains":
		switch leftType {
		case "input", "textarea", "richtext", "select", "radio", "checkbox",
			"cascader", "member", "department", "lookup", "":
			return true
		default:
			return false
		}
	case "between":
		return isOrderedRuleType(leftType)
	case "gt", "gte", "lt", "lte":
		return isOrderedRuleType(leftType) &&
			(rightType == "" || isOrderedRuleType(rightType))
	default:
		return true
	}
}

func isOrderedRuleType(fieldType string) bool {
	switch fieldType {
	case "number", "stat", "calculate", "rate", "date", "datetime", "time",
		"datetimerange", "input", "textarea", "":
		return true
	default:
		return false
	}
}

func validateActions(
	actions []Action,
	fields map[string]FieldSpec,
	allowed map[string]bool,
	ruleID, path, step string,
	issues *[]Issue,
) {
	for index, action := range actions {
		actionPath := fmt.Sprintf("%s[%d]", path, index)
		if !allowed[action.Action] {
			*issues = append(*issues, Issue{
				Code: "rule.action_invalid", RuleID: ruleID, Field: action.Target,
				Path: actionPath + ".action", Severity: "error",
				Message: fmt.Sprintf("动作 %s 不受当前入口支持", action.Action),
			})
		}
		if action.Action == ActionJump {
			if _, ok := validJumpTarget(action.Value); !ok {
				*issues = append(*issues, Issue{
					Code: "rule.jump_target_invalid", RuleID: ruleID,
					Path: actionPath + ".value", Severity: "error",
					Message: "页面跳转地址必须是以 / 开头的站内路径",
				})
			}
			continue
		}
		spec, exists := fields[action.Target]
		if !exists {
			*issues = append(*issues, Issue{
				Code: "rule.action_target_invalid", RuleID: ruleID, Field: action.Target,
				Path: actionPath + ".target", Severity: "error",
				Message: fmt.Sprintf("规则动作引用了不存在字段 %s", action.Target),
			})
			continue
		}
		if (action.Action == ActionSet || action.Action == ActionClear || action.Action == ActionFillLookup) &&
			!spec.Writable {
			*issues = append(*issues, Issue{
				Code: "rule.action_target_readonly", RuleID: ruleID, Field: action.Target,
				Path: actionPath + ".target", Severity: "error",
				Message: fmt.Sprintf("字段 %s 不允许由规则写入", action.Target),
			})
		}
		if action.Action == ActionFillLookup {
			if action.LookupField == "" || action.SourceField == "" {
				*issues = append(*issues, Issue{
					Code: "rule.lookup_mapping_missing", RuleID: ruleID, Field: action.Target,
					Path: actionPath, Severity: "error",
					Message: "关联带出必须选择本表单的关联字段和目标实体的来源字段",
				})
			} else {
				lookupField, exists := fields[action.LookupField]
				if !exists {
					*issues = append(*issues, Issue{
						Code: "rule.lookup_field_invalid", RuleID: ruleID, Field: action.LookupField,
						Path: actionPath + ".lookup_field", Severity: "error",
						Message: fmt.Sprintf("关联带出引用不存在字段 %s", action.LookupField),
					})
				} else if lookupField.Type != "" && lookupField.Type != "lookup" {
					*issues = append(*issues, Issue{
						Code: "rule.lookup_field_invalid", RuleID: ruleID, Field: action.LookupField,
						Path: actionPath + ".lookup_field", Severity: "error",
						Message: fmt.Sprintf("字段 %s 不是查找关联字段", action.LookupField),
					})
				} else if lookupField.LookupSources != nil {
					source, sourceExists := lookupField.LookupSources[action.SourceField]
					switch {
					case !sourceExists:
						*issues = append(*issues, Issue{
							Code: "rule.lookup_source_invalid", RuleID: ruleID, Field: action.SourceField,
							Path: actionPath + ".source_field", Severity: "error",
							Message: fmt.Sprintf("关联带出来源字段 %s 不存在", action.SourceField),
						})
					case !source.Supported:
						*issues = append(*issues, Issue{
							Code: "rule.lookup_source_invalid", RuleID: ruleID, Field: action.SourceField,
							Path: actionPath + ".source_field", Severity: "error",
							Message: fmt.Sprintf("关联带出来源字段 %s 已停用、不可读或不是可带出的单值业务列", action.SourceField),
						})
					case !lookupValueTypesCompatible(source.Type, spec.Type):
						*issues = append(*issues, Issue{
							Code: "rule.lookup_source_type_invalid", RuleID: ruleID, Field: action.SourceField,
							Path: actionPath + ".source_field", Severity: "error",
							Message: fmt.Sprintf("关联带出来源字段 %s 的类型与目标字段 %s 不兼容", action.SourceField, action.Target),
						})
					}
				}
			}
		}
	}
}

func lookupValueTypesCompatible(source, target string) bool {
	if source == target {
		return true
	}
	return (target == "input" || target == "textarea") &&
		(source == "input" || source == "textarea" || source == "serial")
}

func allowedActionsForMode(mode string) map[string]bool {
	allowed := map[string]bool{
		ActionVisible: true, ActionRequired: true, ActionReadonly: true, ActionHint: true,
		ActionJump: true, ActionSet: true, ActionClear: true, ActionFilterOptions: true,
		ActionFillLookup: true,
	}
	if mode == "entity" {
		delete(allowed, ActionVisible)
		delete(allowed, ActionReadonly)
		delete(allowed, ActionFilterOptions)
		delete(allowed, ActionFillLookup)
	}
	return allowed
}

func validJumpTarget(value any) (string, bool) {
	target, ok := value.(string)
	if !ok {
		return "", false
	}
	target = strings.TrimSpace(target)
	if target == "" || len(target) > 2048 ||
		!strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") ||
		strings.ContainsRune(target, '\\') {
		return "", false
	}
	for _, char := range target {
		if char < 0x20 || char == 0x7f {
			return "", false
		}
	}
	return target, true
}

func validOperator(op string) bool {
	switch op {
	case "eq", "ne", "neq", "gt", "gte", "lt", "lte", "in", "not_in",
		"contains", "between", "empty", "not_empty", "notEmpty":
		return true
	default:
		return false
	}
}

func findRuleDependencyCycle(ruleList []Rule) []string {
	reads := make(map[string]map[string]struct{})
	writers := make(map[string][]Rule)
	for _, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		for _, field := range ReadFields(rule) {
			reads[rule.ID] = ensureStringSet(reads[rule.ID])
			reads[rule.ID][field] = struct{}{}
		}
		for _, field := range WriteFields(rule) {
			writers[field] = append(writers[field], rule)
		}
	}
	edges := make(map[string][]string)
	for readerID, fields := range reads {
		for field := range fields {
			for _, writer := range writers[field] {
				if writer.ID != readerID {
					edges[readerID] = appendUnique(edges[readerID], writer.ID)
				}
			}
		}
	}
	sortedRules := append([]Rule{}, ruleList...)
	sort.SliceStable(sortedRules, func(i, j int) bool { return sortedRules[i].ID < sortedRules[j].ID })
	state := make(map[string]int)
	stack := make([]string, 0)
	var cycle []string
	var visit func(string) bool
	visit = func(id string) bool {
		state[id] = 1
		stack = append(stack, id)
		neighbors := edges[id]
		sort.Strings(neighbors)
		for _, neighbor := range neighbors {
			if state[neighbor] == 0 {
				if visit(neighbor) {
					return true
				}
			} else if state[neighbor] == 1 {
				start := 0
				for index, item := range stack {
					if item == neighbor {
						start = index
						break
					}
				}
				cycle = append(append([]string{}, stack[start:]...), neighbor)
				return true
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		return false
	}
	for _, rule := range sortedRules {
		if state[rule.ID] == 0 && visit(rule.ID) {
			return cycle
		}
	}
	return nil
}

func collectReadFields(condition Condition, fields map[string]struct{}) {
	for _, operand := range []*Operand{condition.Left, condition.Right} {
		if operand != nil && (operand.Kind == "" || operand.Kind == "field") && operand.Field != "" {
			fields[operand.Field] = struct{}{}
		}
	}
	if condition.Left == nil && condition.Field != "" {
		fields[condition.Field] = struct{}{}
	}
	if condition.Right == nil && condition.RightField != "" {
		fields[condition.RightField] = struct{}{}
	}
	for _, child := range condition.All {
		collectReadFields(child, fields)
	}
	for _, child := range condition.Any {
		collectReadFields(child, fields)
	}
}

func compareOrdered(left, right any) (int, bool) {
	if left == nil || right == nil {
		return 0, false
	}
	if comparison, ok := decimal.Compare(left, right); ok {
		return comparison, true
	}
	if comparison, ok := compareTimes(left, right); ok {
		return comparison, true
	}
	if lc, ok := orderedString(left); ok {
		if rc, ok := orderedString(right); ok {
			return strings.Compare(lc, rc), true
		}
	}
	return 0, false
}

func orderedString(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	default:
		return "", false
	}
}

func valuesEqual(left, right any) bool {
	if comparison, ok := decimal.Compare(left, right); ok {
		return comparison == 0
	}
	if leftBool, ok := left.(bool); ok {
		if rightBool, ok := right.(bool); ok {
			return leftBool == rightBool
		}
	}
	if leftTime, ok := ruleTime(left); ok {
		if rightTime, ok := ruleTime(right); ok {
			return leftTime.Equal(rightTime)
		}
	}
	leftString, leftIsString := left.(string)
	rightString, rightIsString := right.(string)
	if leftIsString && rightIsString {
		return leftString == rightString
	}
	return reflect.DeepEqual(left, right)
}

func compareTimes(left, right any) (int, bool) {
	leftTime, leftOK := ruleTime(left)
	if !leftOK {
		return 0, false
	}
	rightTime, rightOK := ruleTime(right)
	if !rightOK {
		return 0, false
	}
	if leftTime.Before(rightTime) {
		return -1, true
	}
	if leftTime.After(rightTime) {
		return 1, true
	}
	return 0, true
}

func ruleTime(value any) (time.Time, bool) {
	switch typed := value.(type) {
	case time.Time:
		return typed, true
	case *time.Time:
		if typed == nil || typed.IsZero() {
			return time.Time{}, false
		}
		return *typed, true
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
				return parsed, true
			}
		}
		if parsed, err := time.Parse("2006-01-02", text); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func cloneValues(values map[string]any) map[string]any {
	result := make(map[string]any, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func cloneStates(states map[string]State) map[string]State {
	result := make(map[string]State, len(states))
	for key, value := range states {
		result[key] = value
	}
	return result
}

func boolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, _ := strconv.ParseBool(typed)
		return parsed
	case float64:
		return typed != 0
	case int:
		return typed != 0
	default:
		return false
	}
}

func stringValues(value any) []string {
	if text, ok := value.(string); ok {
		parts := strings.Split(text, ",")
		result := make([]string, 0, len(parts))
		for _, part := range parts {
			if item := strings.TrimSpace(part); item != "" {
				result = append(result, item)
			}
		}
		return result
	}
	result := make([]string, 0)
	for _, item := range anySlice(value) {
		if text := strings.TrimSpace(fmt.Sprint(item)); text != "" {
			result = append(result, text)
		}
	}
	return result
}

func anySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []string:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = item
		}
		return result
	default:
		return nil
	}
}

func intersectOptions(base, restricted []string) []string {
	if base == nil {
		return append([]string{}, restricted...)
	}
	allowed := make(map[string]struct{}, len(restricted))
	for _, item := range restricted {
		allowed[item] = struct{}{}
	}
	result := make([]string, 0, len(base))
	for _, item := range base {
		if _, ok := allowed[item]; ok {
			result = append(result, item)
		}
	}
	return result
}

func ensureStringSet(value map[string]struct{}) map[string]struct{} {
	if value == nil {
		return make(map[string]struct{})
	}
	return value
}

func appendUnique(values []string, value string) []string {
	for _, item := range values {
		if item == value {
			return values
		}
	}
	return append(values, value)
}

// RuneLength 按 Unicode 字符计数，供字符串规则和测试共用。
func RuneLength(value string) int {
	return utf8.RuneCountInString(value)
}
