// Package formula 提供公式编辑、静态校验与受限表达式求值。
package formula

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var decimalNumberPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

const (
	// Version 是公式语法与函数语义版本。
	Version            = 1
	maxDepth           = 64
	maxNodes           = 512
	maxEvaluationSteps = 100000
	maxNumberDigits    = 1000
	maxNumberExponent  = 1000
	maxNumericDigits   = 3000
	maxRoundScale      = 1000
)

// Int 返回整数指针，便于构造 Config.Scale。
func Int(value int) *int { return &value }

// NormalizeNumber 返回不经过浮点数的规范十进制文本。
func NormalizeNumber(value any) (string, error) {
	number, ok := numberRat(value)
	if !ok {
		return "", &Error{Code: "formula.type_invalid", Message: "值必须为数值"}
	}
	return formatDecimal(number), nil
}

// RoundDecimal 按小数位返回不经过 float64 的十进制定点数。
func RoundDecimal(value any, scale int) (string, error) {
	number, ok := numberRat(value)
	if !ok {
		return "", &Error{Code: "formula.type_invalid", Message: "舍入值必须为数值"}
	}
	if scale < -maxRoundScale || scale > maxRoundScale {
		return "", &Error{Code: "formula.argument_invalid", Message: "ROUND 小数位超出允许范围"}
	}
	rounded, err := boundedRat(roundRat(number, scale))
	if err != nil {
		return "", err
	}
	return formatDecimal(rounded), nil
}

// Config 是字段或表单公式的持久化元数据。
type Config struct {
	ID             string `json:"id,omitempty"`
	Target         string `json:"target,omitempty"`
	Name           string `json:"name,omitempty"`
	Expression     string `json:"expression"`
	ResultType     string `json:"result_type"`
	Scale          *int   `json:"scale,omitempty"`
	NullPolicy     string `json:"null_policy,omitempty"`
	FormulaVersion int    `json:"formula_version"`
}

// Dependencies 返回配置表达式引用的字段与系统变量。
func (c Config) Dependencies() []string {
	dependencies, err := Dependencies(c.Expression)
	if err != nil {
		return nil
	}
	return dependencies
}

// Issue 是可定位的公式配置问题。
type Issue struct {
	Code     string `json:"code"`
	Path     string `json:"path,omitempty"`
	Position int    `json:"position,omitempty"`
	End      int    `json:"end,omitempty"`
	Message  string `json:"message"`
}

// Context 是公式求值所需的值、系统变量和固定时钟。
type Context struct {
	Values     map[string]any
	Variables  map[string]any
	FieldTypes map[string]string
	Now        time.Time
	Location   *time.Location
}

// Result 是公式求值结果及其依赖。
type Result struct {
	Value        any      `json:"value"`
	Type         string   `json:"type"`
	Dependencies []string `json:"dependencies"`
}

// Error 是带稳定错误码和字符位置的公式错误。
type Error struct {
	Code     string
	Position int
	End      int
	Message  string
}

func (e *Error) Error() string {
	if e.Position > 0 {
		if e.End > e.Position {
			return fmt.Sprintf("%s（位置 %d-%d）", e.Message, e.Position, e.End)
		}
		return fmt.Sprintf("%s（位置 %d）", e.Message, e.Position)
	}
	return e.Message
}

// ValidateConfig 检查表达式、函数、字段依赖和结果类型。
func ValidateConfig(config Config, fieldTypes map[string]string) []Issue {
	issues := make([]Issue, 0)
	if strings.TrimSpace(config.Expression) == "" {
		issues = append(issues, Issue{Code: "formula.expression_required", Message: "公式表达式不能为空"})
		return issues
	}
	if config.Scale != nil && (*config.Scale < 0 || *config.Scale > 12) {
		issues = append(issues, Issue{Code: "formula.scale_invalid", Message: "小数位必须在 0 到 12 之间"})
	}
	if config.FormulaVersion < 0 || config.FormulaVersion > Version {
		issues = append(issues, Issue{
			Code: "formula.version_unsupported",
			Message: fmt.Sprintf(
				"公式版本 %d 不受支持，当前支持版本 %d", config.FormulaVersion, Version,
			),
		})
	}
	if !validResultType(config.ResultType) {
		issues = append(issues, Issue{
			Code:    "formula.result_type_invalid",
			Message: fmt.Sprintf("公式结果类型 %s 不受支持", config.ResultType),
		})
	}
	expression, parseErr := parse(config.Expression)
	if parseErr != nil {
		var formulaErr *Error
		if errors.As(parseErr, &formulaErr) {
			issues = append(issues, Issue{
				Code: formulaErr.Code, Position: formulaErr.Position, End: formulaErr.End,
				Message: formulaErr.Message,
			})
		} else {
			issues = append(issues, Issue{Code: "formula.syntax_invalid", Message: parseErr.Error()})
		}
		return issues
	}
	dependencies := expression.dependencies()
	sortedFields := make([]string, 0, len(fieldTypes))
	for field := range fieldTypes {
		sortedFields = append(sortedFields, field)
	}
	sort.Strings(sortedFields)
	for _, dependency := range dependencies {
		if _, fieldExists := fieldTypes[dependency]; fieldExists || systemVariable(dependency) {
			continue
		}
		start, end := identifierSpan(expression, dependency)
		issues = append(issues, Issue{
			Code: "formula.field_missing", Position: start, End: end,
			Message: fmt.Sprintf("公式引用了不存在字段 %s", dependency),
		})
	}
	issues = append(issues, validateStaticTypes(expression, fieldTypes, config.ResultType)...)
	if config.NullPolicy != "" && config.NullPolicy != "propagate" && config.NullPolicy != "zero" {
		issues = append(issues, Issue{
			Code: "formula.null_policy_invalid", Message: "空值策略只支持 propagate 或 zero",
		})
	}
	return issues
}

func identifierSpan(expression expr, name string) (int, int) {
	start, end := 0, 0
	expression.visit(func(node expr) {
		identifier, ok := node.(identifierExpr)
		if !ok || identifier.name != name || start != 0 {
			return
		}
		start, end = identifier.span()
	})
	return start, end
}

func validateStaticTypes(
	expression expr,
	fieldTypes map[string]string,
	resultType string,
) []Issue {
	issues := make([]Issue, 0)
	inferred := inferExpressionType(expression, fieldTypes, &issues)
	if resultType != "" && !resultTypeCompatible(inferred, resultType) {
		start, end := expression.span()
		issues = append(issues, Issue{
			Code:     "formula.result_type_mismatch",
			Position: start, End: end,
			Message: fmt.Sprintf("公式结果类型 %s 与表达式类型 %s 不兼容", resultType, inferred),
		})
	}
	return issues
}

func issueAtType(node expr, message string) Issue {
	return issueAt(node, "formula.type_invalid", message)
}

func issueAt(node expr, code, message string) Issue {
	start, end := node.span()
	return Issue{
		Code: code, Position: start, End: end, Message: message,
	}
}

func constantNumber(node expr) (*big.Rat, bool) {
	switch typed := node.(type) {
	case literalExpr:
		return numberRat(typed.value)
	case unaryExpr:
		value, ok := constantNumber(typed.value)
		if !ok {
			return nil, false
		}
		result := new(big.Rat).Set(value)
		if typed.operator == "-" {
			result.Neg(result)
		}
		return result, true
	default:
		return nil, false
	}
}

func inferExpressionType(
	node expr,
	fieldTypes map[string]string,
	issues *[]Issue,
) string {
	switch typed := node.(type) {
	case literalExpr:
		switch typed.value.(type) {
		case json.Number, *big.Rat, float64, float32, int, int64, int32:
			return "number"
		case bool:
			return "boolean"
		case string:
			return "string"
		case nil:
			return "unknown"
		default:
			return "unknown"
		}
	case identifierExpr:
		switch typed.name {
		case "today":
			return "date"
		case "now", "submit_time":
			return "string"
		case "current_user", "current_dept":
			return "string"
		case "current_user_id", "current_dept_id":
			return "number"
		}
		switch strings.ToLower(fieldTypes[typed.name]) {
		case "number":
			return "number"
		case "boolean":
			return "boolean"
		case "date":
			return "date"
		case "datetime":
			return "datetime"
		case "string", "input", "textarea", "richtext", "select", "radio", "switch":
			return "string"
		default:
			return "unknown"
		}
	case unaryExpr:
		valueType := inferExpressionType(typed.value, fieldTypes, issues)
		if !numericCompatible(typed.value, valueType) {
			*issues = append(*issues, issueAtType(typed, "一元运算的参数必须为数值"))
			return "unknown"
		}
		return "number"
	case binaryExpr:
		leftType := inferExpressionType(typed.left, fieldTypes, issues)
		rightType := inferExpressionType(typed.right, fieldTypes, issues)
		switch typed.operator {
		case "==", "!=", ">", ">=", "<", "<=":
			if !comparisonTypesCompatible(typed.left, leftType, typed.right, rightType) {
				*issues = append(*issues, issueAtType(typed, "比较操作数类型不兼容"))
			}
			return "boolean"
		case "+":
			if leftType == "string" || rightType == "string" {
				return "string"
			}
			if numericCompatible(typed.left, leftType) &&
				numericCompatible(typed.right, rightType) {
				return "number"
			}
			*issues = append(*issues, issueAtType(typed, "加法操作数类型不兼容"))
			return "unknown"
		default:
			if !numericCompatible(typed.left, leftType) ||
				!numericCompatible(typed.right, rightType) {
				*issues = append(*issues, issueAtType(typed, "算术运算需要数值"))
				return "unknown"
			}
			return "number"
		}
	case callExpr:
		name := strings.ToUpper(typed.name)
		argumentTypes := make([]string, len(typed.arguments))
		for index, argument := range typed.arguments {
			argumentTypes[index] = inferExpressionType(argument, fieldTypes, issues)
		}
		requireNumeric := func(index int, label string) {
			if index >= len(typed.arguments) ||
				numericCompatible(typed.arguments[index], argumentTypes[index]) {
				return
			}
			*issues = append(*issues, issueAtType(
				typed.arguments[index], name+" 的参数 "+label+" 必须为数值",
			))
		}
		switch name {
		case "IF":
			return unionTypes(argumentTypes[1], argumentTypes[2])
		case "AND", "OR", "NOT", "ISEMPTY":
			return "boolean"
		case "SUM", "AVG", "MAX", "MIN":
			for index, argument := range typed.arguments {
				if !numericCompatible(argument, argumentTypes[index]) {
					*issues = append(*issues, issueAtType(
						argument, name+" 的参数必须为数值",
					))
				}
			}
			if name == "MAX" || name == "MIN" {
				return unionTypes(argumentTypes...)
			}
			return "number"
		case "COUNT":
			return "number"
		case "ROUND":
			requireNumeric(0, "1")
			requireNumeric(1, "2")
			if len(typed.arguments) > 1 {
				if scale, ok := constantNumber(typed.arguments[1]); ok {
					if !scale.IsInt() || !scale.Num().IsInt64() {
						*issues = append(*issues, issueAt(
							typed.arguments[1], "formula.type_invalid",
							"ROUND 小数位必须为整数",
						))
					} else if value := scale.Num().Int64(); value < -maxRoundScale || value > maxRoundScale {
						*issues = append(*issues, issueAt(
							typed.arguments[1], "formula.argument_invalid",
							"ROUND 小数位超出允许范围",
						))
					}
				}
			}
			return "number"
		case "ABS":
			requireNumeric(0, "1")
			return "number"
		case "CONCAT":
			return "string"
		case "LEFT", "RIGHT":
			requireNumeric(1, "2")
			return "string"
		case "LEN":
			return "number"
		case "TRIM":
			return "string"
		case "TODAY":
			return "date"
		case "NOW":
			return "string"
		case "RANGE_START", "RANGE_END", "RANGE_DURATION":
			if len(argumentTypes) > 0 && argumentTypes[0] != "string" && argumentTypes[0] != "unknown" {
				*issues = append(*issues, issueAtType(typed.arguments[0], name+" 需要日期时间范围字段"))
			}
			if name == "RANGE_DURATION" {
				return "number"
			}
			return "datetime"
		case "DATEDIFF":
			validateDateArgument(typed, 0, fieldTypes, issues)
			validateDateArgument(typed, 1, fieldTypes, issues)
			return "number"
		case "DATEADD":
			validateDateArgument(typed, 0, fieldTypes, issues)
			requireNumeric(1, "2")
			return "date"
		}
		return "unknown"
	default:
		return "unknown"
	}
}

func validateDateArgument(
	call callExpr,
	index int,
	fieldTypes map[string]string,
	issues *[]Issue,
) {
	if index >= len(call.arguments) {
		return
	}
	argument := call.arguments[index]
	argumentType := inferExpressionType(argument, fieldTypes, issues)
	if argumentType == "date" || argumentType == "datetime" || argumentType == "unknown" ||
		argumentType == "string" {
		return
	}
	*issues = append(*issues, issueAtType(argument, strings.ToUpper(call.name)+" 的日期参数类型不合法"))
}

func numericCompatible(node expr, inferred string) bool {
	if inferred == "number" || inferred == "unknown" {
		return true
	}
	if inferred != "string" {
		return false
	}
	if literal, ok := node.(literalExpr); ok {
		if text, ok := literal.value.(string); ok {
			_, numeric := numberRat(text)
			return numeric
		}
	}
	return true
}

func comparisonTypesCompatible(
	leftNode expr,
	leftType string,
	rightNode expr,
	rightType string,
) bool {
	if leftType == "unknown" || rightType == "unknown" {
		return true
	}
	if leftType == "boolean" || rightType == "boolean" {
		return leftType == rightType
	}
	if leftType == "number" || rightType == "number" {
		return numericCompatible(leftNode, leftType) && numericCompatible(rightNode, rightType)
	}
	if isDateLike(leftType) && isDateLike(rightType) {
		return true
	}
	return leftType == rightType || leftType == "string" || rightType == "string"
}

func isDateLike(valueType string) bool {
	return valueType == "date" || valueType == "datetime"
}

func unionTypes(types ...string) string {
	result := ""
	for _, item := range types {
		if item == "" || item == "unknown" {
			continue
		}
		if result == "" {
			result = item
			continue
		}
		if result != item {
			return "unknown"
		}
	}
	if result == "" {
		return "unknown"
	}
	return result
}

func resultTypeCompatible(inferred, configured string) bool {
	if inferred == "unknown" || configured == "" || configured == "string" || configured == "boolean" {
		return true
	}
	if configured == "number" {
		return inferred == "number"
	}
	if configured == "date" || configured == "datetime" {
		return inferred == "date" || inferred == "datetime" || inferred == "string"
	}
	return true
}

// EvaluateConfig 校验并求值公式，结果按配置类型和精度收敛。
func EvaluateConfig(config Config, ctx Context) (*Result, error) {
	fieldTypes := ctx.FieldTypes
	if fieldTypes == nil {
		fieldTypes = fieldTypesFromValues(ctx.Values)
	}
	for name := range ctx.Variables {
		if _, exists := fieldTypes[name]; !exists {
			fieldTypes[name] = ""
		}
	}
	issues := ValidateConfig(config, fieldTypes)
	for _, issue := range issues {
		return nil, &Error{
			Code: issue.Code, Position: issue.Position, End: issue.End, Message: issue.Message,
		}
	}
	expression, err := parse(config.Expression)
	if err != nil {
		return nil, err
	}
	if ctx.Now.IsZero() {
		ctx.Now = time.Now()
	}
	if ctx.Location == nil {
		ctx.Location = ctx.Now.Location()
	}
	budget := &evalBudget{remaining: maxEvaluationSteps}
	value, err := expression.evaluate(evalContext{
		values: ctx.Values, variables: ctx.Variables, now: ctx.Now,
		location: ctx.Location, budget: budget,
	})
	if err != nil {
		return nil, err
	}
	if value == nil {
		if config.NullPolicy == "zero" && isNumericType(config.ResultType) {
			value = "0"
		}
		return &Result{Value: value, Type: config.ResultType, Dependencies: expression.dependencies()}, nil
	}
	scale := 2
	if config.Scale != nil {
		scale = *config.Scale
	}
	value, err = coerceResult(value, config.ResultType, scale, ctx.Location)
	if err != nil {
		start, end := expression.span()
		return nil, locateFormulaError(err, start, end)
	}
	return &Result{Value: value, Type: config.ResultType, Dependencies: expression.dependencies()}, nil
}

// Dependencies 返回表达式引用的字段和系统变量标识。
func Dependencies(expression string) ([]string, error) {
	parsed, err := parse(expression)
	if err != nil {
		return nil, err
	}
	return parsed.dependencies(), nil
}

func fieldTypesFromValues(values map[string]any) map[string]string {
	result := make(map[string]string, len(values))
	for key := range values {
		result[key] = ""
	}
	return result
}

type expr interface {
	evaluate(evalContext) (any, error)
	dependencies() []string
	visit(func(expr))
	span() (int, int)
}

type evalContext struct {
	values    map[string]any
	variables map[string]any
	now       time.Time
	location  *time.Location
	budget    *evalBudget
}

type evalBudget struct {
	remaining int
}

func (c evalContext) spend(steps int) error {
	if c.budget == nil {
		return nil
	}
	if steps <= 0 {
		steps = 1
	}
	if c.budget.remaining < steps {
		return &Error{Code: "formula.cost_exceeded", Message: "公式计算量超过限制"}
	}
	c.budget.remaining -= steps
	return nil
}

type literalExpr struct {
	value any
	start int
	end   int
}

func (e literalExpr) evaluate(ctx evalContext) (any, error) {
	if err := ctx.spend(1); err != nil {
		return nil, err
	}
	return e.value, nil
}

func (e literalExpr) dependencies() []string   { return nil }
func (e literalExpr) visit(visitor func(expr)) { visitor(e) }
func (e literalExpr) span() (int, int)         { return e.start, e.end }

type identifierExpr struct {
	name  string
	start int
	end   int
}

func (e identifierExpr) evaluate(ctx evalContext) (any, error) {
	if err := ctx.spend(1); err != nil {
		return nil, err
	}
	if value, exists := ctx.values[e.name]; exists {
		return value, nil
	}
	if value, exists := ctx.variables[e.name]; exists {
		return value, nil
	}
	switch e.name {
	case "today":
		return FormatDate(ctx.now, ctx.location), nil
	case "now", "submit_time":
		return FormatDateTime(ctx.now, ctx.location), nil
	case "current_user":
		return ctx.variables["current_user"], nil
	case "current_user_id":
		return ctx.variables["current_user_id"], nil
	case "current_dept":
		return ctx.variables["current_dept"], nil
	case "current_dept_id":
		return ctx.variables["current_dept_id"], nil
	default:
		return nil, nil
	}
}

func (e identifierExpr) dependencies() []string { return []string{e.name} }
func (e identifierExpr) visit(visitor func(expr)) {
	visitor(e)
}
func (e identifierExpr) span() (int, int) { return e.start, e.end }

type unaryExpr struct {
	operator string
	value    expr
	start    int
	end      int
}

func (e unaryExpr) evaluate(ctx evalContext) (value any, err error) {
	start, end := e.span()
	defer func() { err = locateFormulaError(err, start, end) }()
	if err := ctx.spend(1); err != nil {
		return nil, err
	}
	value, err = e.value.evaluate(ctx)
	if err != nil || value == nil {
		return value, err
	}
	number, ok := numberRat(value)
	if !ok {
		return nil, &Error{Code: "formula.type_invalid", Message: "一元负号需要数值"}
	}
	if e.operator == "-" {
		number.Neg(number)
	}
	return boundedRat(number)
}

func (e unaryExpr) dependencies() []string { return e.value.dependencies() }
func (e unaryExpr) visit(visitor func(expr)) {
	visitor(e)
	e.value.visit(visitor)
}
func (e unaryExpr) span() (int, int) { return e.start, e.end }

type binaryExpr struct {
	operator string
	left     expr
	right    expr
	start    int
	end      int
}

func (e binaryExpr) evaluate(ctx evalContext) (value any, err error) {
	start, end := e.span()
	defer func() { err = locateFormulaError(err, start, end) }()
	if err := ctx.spend(1); err != nil {
		return nil, err
	}
	left, err := e.left.evaluate(ctx)
	if err != nil {
		return nil, err
	}
	right, err := e.right.evaluate(ctx)
	if err != nil {
		return nil, err
	}
	if left == nil || right == nil {
		return nil, nil
	}
	switch e.operator {
	case "==", "!=":
		equal, compareErr := compareEqual(left, right, ctx.location)
		if compareErr != nil {
			return nil, compareErr
		}
		if e.operator == "!=" {
			equal = !equal
		}
		return equal, nil
	case ">", ">=", "<", "<=":
		comparison, compareErr := compare(left, right, ctx.location)
		if compareErr != nil {
			return nil, compareErr
		}
		switch e.operator {
		case ">":
			return comparison > 0, nil
		case ">=":
			return comparison >= 0, nil
		case "<":
			return comparison < 0, nil
		default:
			return comparison <= 0, nil
		}
	}
	if e.operator == "+" {
		if leftString, ok := left.(string); ok {
			return leftString + formatFormulaValue(right), nil
		}
		if rightString, ok := right.(string); ok {
			if _, numeric := numberRat(left); numeric {
				return formatFormulaValue(left) + rightString, nil
			}
		}
	}
	leftNumber, leftOK := numberRat(left)
	rightNumber, rightOK := numberRat(right)
	if !leftOK || !rightOK {
		return nil, &Error{Code: "formula.type_invalid", Message: "算术运算需要数值"}
	}
	switch e.operator {
	case "+":
		return boundedRat(new(big.Rat).Add(leftNumber, rightNumber))
	case "-":
		return boundedRat(new(big.Rat).Sub(leftNumber, rightNumber))
	case "*":
		return boundedRat(new(big.Rat).Mul(leftNumber, rightNumber))
	case "/":
		if rightNumber.Sign() == 0 {
			return nil, &Error{Code: "formula.divide_zero", Message: "除数不能为 0"}
		}
		return boundedRat(new(big.Rat).Quo(leftNumber, rightNumber))
	case "%":
		if rightNumber.Sign() == 0 {
			return nil, &Error{Code: "formula.divide_zero", Message: "除数不能为 0"}
		}
		quotient := new(big.Rat).Quo(leftNumber, rightNumber)
		integer := new(big.Int).Quo(quotient.Num(), quotient.Denom())
		return boundedRat(new(big.Rat).Sub(
			leftNumber,
			new(big.Rat).Mul(new(big.Rat).SetInt(integer), rightNumber),
		))
	default:
		return nil, &Error{Code: "formula.operator_invalid", Message: "不支持的运算符 " + e.operator}
	}
}

func (e binaryExpr) dependencies() []string {
	return uniqueStrings(append(e.left.dependencies(), e.right.dependencies()...))
}

func (e binaryExpr) visit(visitor func(expr)) {
	visitor(e)
	e.left.visit(visitor)
	e.right.visit(visitor)
}
func (e binaryExpr) span() (int, int) { return e.start, e.end }

type callExpr struct {
	name      string
	arguments []expr
	start     int
	end       int
}

func (e callExpr) evaluate(ctx evalContext) (value any, err error) {
	start, end := e.span()
	defer func() { err = locateFormulaError(err, start, end) }()
	if err := ctx.spend(1); err != nil {
		return nil, err
	}
	name := strings.ToUpper(e.name)
	switch name {
	case "IF":
		condition, err := e.arguments[0].evaluate(ctx)
		if err != nil {
			return nil, err
		}
		if truth(condition) {
			return e.arguments[1].evaluate(ctx)
		}
		return e.arguments[2].evaluate(ctx)
	case "AND":
		for _, argument := range e.arguments {
			value, err := argument.evaluate(ctx)
			if err != nil {
				return nil, err
			}
			if !truth(value) {
				return false, nil
			}
		}
		return true, nil
	case "OR":
		for _, argument := range e.arguments {
			value, err := argument.evaluate(ctx)
			if err != nil {
				return nil, err
			}
			if truth(value) {
				return true, nil
			}
		}
		return false, nil
	case "NOT":
		value, err := e.arguments[0].evaluate(ctx)
		if err != nil {
			return nil, err
		}
		return !truth(value), nil
	}
	values := make([]any, 0, len(e.arguments))
	for _, argument := range e.arguments {
		value, err := argument.evaluate(ctx)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return callFunction(name, values, ctx)
}

func (e callExpr) dependencies() []string {
	result := make([]string, 0)
	for _, argument := range e.arguments {
		result = append(result, argument.dependencies()...)
	}
	return uniqueStrings(result)
}

func (e callExpr) visit(visitor func(expr)) {
	visitor(e)
	for _, argument := range e.arguments {
		argument.visit(visitor)
	}
}
func (e callExpr) span() (int, int) { return e.start, e.end }

func callFunction(name string, values []any, ctx evalContext) (any, error) {
	switch name {
	case "COUNT":
		count, err := countValues(values, ctx)
		if err != nil {
			return nil, err
		}
		return float64(count), nil
	case "SUM", "AVG", "MAX", "MIN":
		numbers, err := numericArguments(name, values, ctx)
		if err != nil {
			return nil, err
		}
		if len(numbers) == 0 {
			if name == "SUM" {
				return float64(0), nil
			}
			return nil, nil
		}
		accumulator := new(big.Rat).Set(numbers[0])
		if name == "SUM" || name == "AVG" {
			for _, number := range numbers[1:] {
				accumulator.Add(accumulator, number)
				if !ratWithinLimits(accumulator) {
					return nil, &Error{Code: "formula.overflow", Message: "公式数值超出范围"}
				}
			}
			if name == "AVG" {
				accumulator.Quo(accumulator, new(big.Rat).SetInt64(int64(len(numbers))))
			}
			return boundedRat(accumulator)
		}
		for _, number := range numbers[1:] {
			if (name == "MAX" && number.Cmp(accumulator) > 0) ||
				(name == "MIN" && number.Cmp(accumulator) < 0) {
				accumulator.Set(number)
			}
		}
		return accumulator, nil
	case "ROUND":
		if values[0] == nil {
			return nil, nil
		}
		number, ok := numberRat(values[0])
		if !ok {
			return nil, &Error{Code: "formula.type_invalid", Message: "ROUND 第一个参数必须为数值"}
		}
		scale := 0
		if len(values) > 1 {
			if values[1] == nil {
				return nil, &Error{Code: "formula.type_invalid", Message: "ROUND 小数位必须为整数"}
			}
			value, ok := integerValue(values[1])
			if !ok {
				return nil, &Error{Code: "formula.type_invalid", Message: "ROUND 小数位必须为整数"}
			}
			if value < -maxRoundScale || value > maxRoundScale {
				return nil, &Error{Code: "formula.argument_invalid", Message: "ROUND 小数位超出允许范围"}
			}
			scale = int(value)
		}
		return boundedRat(roundRat(number, scale))
	case "ABS":
		if values[0] == nil {
			return nil, nil
		}
		number, ok := numberRat(values[0])
		if !ok {
			return nil, &Error{Code: "formula.type_invalid", Message: "ABS 参数必须为数值"}
		}
		return boundedRat(new(big.Rat).Abs(number))
	case "ISEMPTY":
		return isEmpty(values[0]), nil
	case "CONCAT":
		var builder strings.Builder
		for _, value := range values {
			if value != nil {
				builder.WriteString(formatFormulaValue(value))
			}
		}
		return builder.String(), nil
	case "LEFT", "RIGHT":
		if values[0] == nil {
			return nil, nil
		}
		text := formatFormulaValue(values[0])
		count, ok := integerValue(values[1])
		if !ok || count < 0 {
			return nil, &Error{Code: "formula.argument_invalid", Message: name + " 的字符数必须为非负整数"}
		}
		runes := []rune(text)
		if count > int64(len(runes)) {
			count = int64(len(runes))
		}
		length := int(count)
		if name == "LEFT" {
			return string(runes[:length]), nil
		}
		return string(runes[len(runes)-length:]), nil
	case "LEN":
		if values[0] == nil {
			return nil, nil
		}
		return float64(utf8.RuneCountInString(formatFormulaValue(values[0]))), nil
	case "TRIM":
		if values[0] == nil {
			return nil, nil
		}
		return strings.TrimSpace(formatFormulaValue(values[0])), nil
	case "TODAY":
		return FormatDate(ctx.now, ctx.location), nil
	case "NOW":
		return FormatDateTime(ctx.now, ctx.location), nil
	case "RANGE_START", "RANGE_END", "RANGE_DURATION":
		if values[0] == nil {
			return nil, nil
		}
		items, ok := aggregateValues(values[0])
		if !ok || len(items) != 2 {
			return nil, &Error{Code: "formula.type_invalid", Message: name + " 需要日期时间范围字段"}
		}
		if items[0] == nil && items[1] == nil {
			return nil, nil
		}
		start, err := parseDate(items[0], ctx.location)
		if err != nil {
			return nil, err
		}
		end, err := parseDate(items[1], ctx.location)
		if err != nil {
			return nil, err
		}
		if end.Before(start) {
			return nil, &Error{Code: "formula.argument_invalid", Message: "范围结束早于开始"}
		}
		if name == "RANGE_START" {
			return FormatDateTime(start, ctx.location), nil
		}
		if name == "RANGE_END" {
			return FormatDateTime(end, ctx.location), nil
		}
		switch strings.ToLower(fmt.Sprint(values[1])) {
		case "day":
			start, end = start.In(ctx.location), end.In(ctx.location)
			first := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
			last := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
			return new(big.Rat).SetInt64((last.Unix()-first.Unix())/86400 + 1), nil
		case "hour", "minute":
			seconds := new(big.Rat).SetFrac(big.NewInt(int64(end.Nanosecond()-start.Nanosecond())), big.NewInt(1_000_000_000))
			seconds.Add(seconds, new(big.Rat).SetInt64(end.Unix()-start.Unix()))
			unit := int64(3600)
			if strings.EqualFold(fmt.Sprint(values[1]), "minute") {
				unit = 60
			}
			return boundedRat(seconds.Quo(seconds, new(big.Rat).SetInt64(unit)))
		default:
			return nil, &Error{Code: "formula.argument_invalid", Message: "RANGE_DURATION 单位只支持 day/hour/minute"}
		}
	case "DATEDIFF":
		left, err := parseDate(values[0], ctx.location)
		if err != nil {
			return nil, err
		}
		right, err := parseDate(values[1], ctx.location)
		if err != nil {
			return nil, err
		}
		left, right = left.In(ctx.location), right.In(ctx.location)
		unit := "day"
		if len(values) > 2 {
			unit = strings.ToLower(fmt.Sprint(values[2]))
		}
		switch unit {
		case "day":
			leftDay := time.Date(left.Year(), left.Month(), left.Day(), 0, 0, 0, 0, time.UTC)
			rightDay := time.Date(right.Year(), right.Month(), right.Day(), 0, 0, 0, 0, time.UTC)
			return float64(leftDay.Unix()-rightDay.Unix()) / 86400, nil
		case "month":
			return float64((left.Year()-right.Year())*12 + int(left.Month()-right.Month())), nil
		case "year":
			return float64(left.Year() - right.Year()), nil
		default:
			return nil, &Error{Code: "formula.argument_invalid", Message: "DATEDIFF 单位只支持 day/month/year"}
		}
	case "DATEADD":
		date, err := parseDate(values[0], ctx.location)
		if err != nil {
			return nil, err
		}
		if ctx.location != nil {
			date = date.In(ctx.location)
		}
		amount, ok := integerValue(values[1])
		if !ok {
			return nil, &Error{Code: "formula.argument_invalid", Message: "DATEADD 数量必须为整数"}
		}
		unit := "day"
		if len(values) > 2 {
			unit = strings.ToLower(fmt.Sprint(values[2]))
		}
		switch unit {
		case "day":
			if amount < -4_000_000 || amount > 4_000_000 {
				return nil, dateOverflowError()
			}
			date = date.AddDate(0, 0, int(amount))
		case "month":
			if amount < -120_000 || amount > 120_000 {
				return nil, dateOverflowError()
			}
			date = date.AddDate(0, int(amount), 0)
		case "year":
			if amount < -10_000 || amount > 10_000 {
				return nil, dateOverflowError()
			}
			date = date.AddDate(int(amount), 0, 0)
		default:
			return nil, &Error{Code: "formula.argument_invalid", Message: "DATEADD 单位只支持 day/month/year"}
		}
		if date.Year() < 0 || date.Year() > 9999 {
			return nil, dateOverflowError()
		}
		if _, isTime := values[0].(time.Time); isTime || strings.Contains(fmt.Sprint(values[0]), "T") {
			return FormatDateTime(date, ctx.location), nil
		}
		return FormatDate(date, ctx.location), nil
	default:
		return nil, &Error{Code: "formula.function_unknown", Message: "未知函数 " + name}
	}
}

func dateOverflowError() *Error {
	return &Error{Code: "formula.overflow", Message: "DATEADD 结果超出日期范围"}
}

type token struct {
	kind     string
	value    string
	position int
	end      int
	number   any
}

type parser struct {
	tokens   []token
	position int
	depth    int
	nodes    int
}

func parse(input string) (expr, error) {
	tokens, err := tokenize(input)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	result, err := p.parseExpression(0)
	if err != nil {
		return nil, err
	}
	if p.peek().kind != "eof" {
		return nil, syntaxError(p.peek(), "表达式包含未解析内容")
	}
	return result, nil
}

func (p *parser) parseExpression(minPrecedence int) (expr, error) {
	p.depth++
	if p.depth > maxDepth {
		return nil, &Error{Code: "formula.depth_exceeded", Message: "公式嵌套超过限制"}
	}
	defer func() { p.depth-- }()
	left, err := p.parsePrefix()
	if err != nil {
		return nil, err
	}
	for {
		operator := p.peek()
		precedence := operatorPrecedence(operator.value)
		if precedence < minPrecedence {
			break
		}
		p.next()
		right, err := p.parseExpression(precedence + 1)
		if err != nil {
			return nil, err
		}
		start, _ := left.span()
		_, end := right.span()
		left, err = p.addNode(binaryExpr{
			operator: operator.value, left: left, right: right,
			start: start, end: end,
		})
		if err != nil {
			return nil, err
		}
	}
	return left, nil
}

func (p *parser) parsePrefix() (expr, error) {
	token := p.next()
	if token.kind == "eof" {
		return nil, syntaxError(token, "表达式不完整")
	}
	if token.kind == "number" || token.kind == "string" || token.kind == "literal" {
		return p.addNode(literalExpr{
			value: token.number, start: token.position, end: token.end,
		})
	}
	if token.kind == "operator" && (token.value == "+" || token.value == "-") {
		value, err := p.parseExpression(70)
		if err != nil {
			return nil, err
		}
		_, end := value.span()
		return p.addNode(unaryExpr{
			operator: token.value, value: value, start: token.position, end: end,
		})
	}
	if token.kind == "operator" && token.value == "(" {
		value, err := p.parseExpression(0)
		if err != nil {
			return nil, err
		}
		if closing := p.next(); closing.value != ")" {
			return nil, syntaxError(closing, "缺少右括号")
		}
		return value, nil
	}
	if token.kind == "identifier" {
		if p.peek().value == "(" {
			p.next()
			arguments := make([]expr, 0)
			if p.peek().value != ")" {
				for {
					argument, err := p.parseExpression(0)
					if err != nil {
						return nil, err
					}
					arguments = append(arguments, argument)
					if p.peek().value != "," {
						break
					}
					p.next()
				}
			}
			closing := p.next()
			if closing.value != ")" {
				return nil, syntaxError(closing, "函数调用缺少右括号")
			}
			if err := validateFunctionCall(token.value, len(arguments)); err != nil {
				return nil, locateFormulaError(err, token.position, token.end)
			}
			return p.addNode(callExpr{
				name: token.value, arguments: arguments,
				start: token.position, end: closing.end,
			})
		}
		return p.addNode(identifierExpr{
			name: token.value, start: token.position, end: token.end,
		})
	}
	return nil, syntaxError(token, "无法识别的表达式片段")
}

func (p *parser) addNode(value expr) (expr, error) {
	p.nodes++
	if p.nodes > maxNodes {
		return nil, &Error{Code: "formula.nodes_exceeded", Message: "公式节点超过限制"}
	}
	return value, nil
}

func (p *parser) peek() token {
	if p.position >= len(p.tokens) {
		return token{kind: "eof"}
	}
	return p.tokens[p.position]
}

func (p *parser) next() token {
	value := p.peek()
	if p.position < len(p.tokens) {
		p.position++
	}
	return value
}

func tokenize(input string) ([]token, error) {
	result := make([]token, 0)
	runes := []rune(input)
	for index := 0; index < len(runes); {
		current := runes[index]
		if unicode.IsSpace(current) {
			index++
			continue
		}
		position := index + 1
		if unicode.IsDigit(current) || (current == '.' && index+1 < len(runes) && unicode.IsDigit(runes[index+1])) {
			start := index
			index++
			for index < len(runes) && (unicode.IsDigit(runes[index]) || runes[index] == '.') {
				index++
			}
			if index < len(runes) && (runes[index] == 'e' || runes[index] == 'E') {
				exponent := index + 1
				if exponent < len(runes) && (runes[exponent] == '+' || runes[exponent] == '-') {
					exponent++
				}
				if exponent < len(runes) && unicode.IsDigit(runes[exponent]) {
					index = exponent + 1
					for index < len(runes) && unicode.IsDigit(runes[index]) {
						index++
					}
				}
			}
			raw := string(runes[start:index])
			if !validDecimalToken(raw) {
				return nil, &Error{
					Code: "formula.number_invalid", Position: position, End: index,
					Message: "数字格式不正确",
				}
			}
			parsed, ok := new(big.Rat).SetString(raw)
			if !ok || !ratWithinLimits(parsed) {
				return nil, &Error{
					Code: "formula.number_invalid", Position: position, End: index,
					Message: "数字格式不正确",
				}
			}
			result = append(result, token{
				kind: "number", value: raw, position: position, end: index,
				number: json.Number(raw),
			})
			continue
		}
		if current == '"' || current == '\'' {
			quote := current
			start := index
			index++
			var builder strings.Builder
			for index < len(runes) && runes[index] != quote {
				if runes[index] == '\\' && index+1 < len(runes) {
					index++
				}
				builder.WriteRune(runes[index])
				index++
			}
			if index >= len(runes) {
				return nil, &Error{
					Code: "formula.string_unterminated", Position: position, End: len(runes) + 1,
					Message: "字符串缺少结束引号",
				}
			}
			index++
			_ = start
			result = append(result, token{
				kind: "string", value: builder.String(), position: position, end: index,
				number: builder.String(),
			})
			continue
		}
		if unicode.IsLetter(current) || current == '_' {
			start := index
			index++
			for index < len(runes) && (unicode.IsLetter(runes[index]) || unicode.IsDigit(runes[index]) || runes[index] == '_') {
				index++
			}
			word := string(runes[start:index])
			end := index
			switch strings.ToLower(word) {
			case "true":
				result = append(result, token{kind: "literal", value: word, position: position, end: end, number: true})
			case "false":
				result = append(result, token{kind: "literal", value: word, position: position, end: end, number: false})
			case "null":
				result = append(result, token{kind: "literal", value: word, position: position, end: end, number: nil})
			default:
				result = append(result, token{kind: "identifier", value: word, position: position, end: end})
			}
			continue
		}
		two := ""
		if index+1 < len(runes) {
			two = string(runes[index : index+2])
		}
		if two == "==" || two == "!=" || two == ">=" || two == "<=" {
			result = append(result, token{kind: "operator", value: two, position: position, end: index + 2})
			index += 2
			continue
		}
		if strings.ContainsRune("+-*/%><(),", current) {
			result = append(result, token{kind: "operator", value: string(current), position: position, end: position})
			index++
			continue
		}
		return nil, &Error{
			Code: "formula.character_invalid", Position: position, End: position,
			Message: fmt.Sprintf("不支持的字符 %q", current),
		}
	}
	result = append(result, token{kind: "eof", position: len(runes) + 1, end: len(runes) + 1})
	return result, nil
}

func operatorPrecedence(operator string) int {
	switch operator {
	case "==", "!=", ">", ">=", "<", "<=":
		return 10
	case "+", "-":
		return 20
	case "*", "/", "%":
		return 30
	case "(":
		return 5
	default:
		return -1
	}
}

func validateFunctionCall(name string, argumentCount int) error {
	upper := strings.ToUpper(name)
	minimum, maximum := 0, 0
	switch upper {
	case "IF":
		minimum, maximum = 3, 3
	case "AND", "OR", "SUM", "AVG", "MAX", "MIN", "COUNT", "CONCAT":
		minimum, maximum = 1, 100
	case "NOT", "ABS", "ISEMPTY", "LEN", "TRIM", "RANGE_START", "RANGE_END":
		minimum, maximum = 1, 1
	case "ROUND", "LEFT", "RIGHT", "RANGE_DURATION":
		minimum, maximum = 2, 2
	case "TODAY", "NOW":
		minimum, maximum = 0, 0
	case "DATEDIFF", "DATEADD":
		minimum, maximum = 2, 3
	default:
		return &Error{Code: "formula.function_unknown", Message: "未知函数 " + upper}
	}
	if argumentCount < minimum || argumentCount > maximum {
		return &Error{
			Code:    "formula.argument_count",
			Message: fmt.Sprintf("函数 %s 需要 %d 到 %d 个参数", upper, minimum, maximum),
		}
	}
	return nil
}

func numericArguments(name string, values []any, ctx evalContext) ([]*big.Rat, error) {
	result := make([]*big.Rat, 0, len(values))
	for _, value := range values {
		if items, ok := aggregateValues(value); ok {
			if err := ctx.spend(len(items)); err != nil {
				return nil, err
			}
			numbers, err := numericArguments(name, items, ctx)
			if err != nil {
				return nil, err
			}
			result = append(result, numbers...)
			continue
		}
		if value == nil {
			continue
		}
		number, ok := numberRat(value)
		if !ok {
			return nil, &Error{
				Code:    "formula.type_invalid",
				Message: fmt.Sprintf("%s 的参数必须为数值", name),
			}
		}
		result = append(result, number)
	}
	return result, nil
}

func countValues(values []any, ctx evalContext) (int, error) {
	count := 0
	for _, value := range values {
		if items, ok := aggregateValues(value); ok {
			if err := ctx.spend(len(items)); err != nil {
				return 0, err
			}
			nested, err := countValues(items, ctx)
			if err != nil {
				return 0, err
			}
			count += nested
			continue
		}
		if value == nil {
			continue
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			continue
		}
		count++
	}
	return count, nil
}

func aggregateValues(value any) ([]any, bool) {
	if _, isBytes := value.([]byte); isBytes {
		return nil, false
	}
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() ||
		(reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array) {
		return nil, false
	}
	items := make([]any, reflected.Len())
	for index := range items {
		items[index] = reflected.Index(index).Interface()
	}
	return items, true
}

func numberRat(value any) (*big.Rat, bool) {
	var text string
	switch typed := value.(type) {
	case *big.Rat:
		if !ratWithinLimits(typed) {
			return nil, false
		}
		return new(big.Rat).Set(typed), true
	case json.Number:
		text = typed.String()
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil, false
		}
		text = strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		text = strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case int:
		text = strconv.Itoa(typed)
	case int64:
		text = strconv.FormatInt(typed, 10)
	case int32:
		text = strconv.FormatInt(int64(typed), 10)
	case string:
		text = strings.TrimSpace(typed)
	default:
		return nil, false
	}
	if !validDecimalToken(text) {
		return nil, false
	}
	result, ok := new(big.Rat).SetString(text)
	return result, ok && ratWithinLimits(result)
}

func validDecimalToken(text string) bool {
	if !decimalNumberPattern.MatchString(text) {
		return false
	}
	mantissa := text
	exponentText := ""
	if index := strings.IndexAny(text, "eE"); index >= 0 {
		mantissa = text[:index]
		exponentText = text[index+1:]
	}
	digits := 0
	for _, char := range mantissa {
		if char >= '0' && char <= '9' {
			digits++
		}
	}
	if digits == 0 || digits > maxNumberDigits {
		return false
	}
	if exponentText == "" {
		return true
	}
	exponentText = strings.TrimPrefix(strings.TrimPrefix(exponentText, "+"), "-")
	exponentText = strings.TrimLeft(exponentText, "0")
	if exponentText == "" {
		return true
	}
	if len(exponentText) > 4 {
		return false
	}
	exponent, err := strconv.Atoi(exponentText)
	return err == nil && exponent <= maxNumberExponent
}

func ratWithinLimits(value *big.Rat) bool {
	if value == nil {
		return false
	}
	numerator := new(big.Int).Abs(value.Num()).String()
	denominator := new(big.Int).Abs(value.Denom()).String()
	return len(numerator) <= maxNumericDigits && len(denominator) <= maxNumericDigits
}

func boundedRat(value *big.Rat) (*big.Rat, error) {
	if !ratWithinLimits(value) {
		return nil, &Error{Code: "formula.overflow", Message: "公式数值超出范围"}
	}
	return value, nil
}

func integerValue(value any) (int64, bool) {
	number, ok := numberRat(value)
	if !ok || !number.IsInt() {
		return 0, false
	}
	if !number.Num().IsInt64() {
		return 0, false
	}
	return number.Num().Int64(), true
}

func compare(left, right any, location *time.Location) (int, error) {
	if leftNumber, ok := numberRat(left); ok {
		if rightNumber, ok := numberRat(right); ok {
			return leftNumber.Cmp(rightNumber), nil
		}
	}
	if leftBool, ok := left.(bool); ok {
		rightBool, compatible := right.(bool)
		if !compatible {
			return 0, incompatibleFormulaTypes()
		}
		if leftBool == rightBool {
			return 0, nil
		}
		if !leftBool {
			return -1, nil
		}
		return 1, nil
	}
	if l, err := parseDate(left, location); err == nil {
		if r, err := parseDate(right, location); err == nil {
			if l.Before(r) {
				return -1, nil
			}
			if l.After(r) {
				return 1, nil
			}
			return 0, nil
		}
	}
	leftText, leftTextOK := left.(string)
	rightText, rightTextOK := right.(string)
	if leftTextOK && rightTextOK {
		return strings.Compare(leftText, rightText), nil
	}
	return 0, incompatibleFormulaTypes()
}

func compareEqual(left, right any, location *time.Location) (bool, error) {
	if leftNumber, ok := numberRat(left); ok {
		if rightNumber, ok := numberRat(right); ok {
			return leftNumber.Cmp(rightNumber) == 0, nil
		}
	}
	if leftBool, ok := left.(bool); ok {
		rightBool, compatible := right.(bool)
		if !compatible {
			return false, incompatibleFormulaTypes()
		}
		return leftBool == rightBool, nil
	}
	if _, isBool := right.(bool); isBool {
		return false, incompatibleFormulaTypes()
	}
	if l, err := parseDate(left, location); err == nil {
		if r, err := parseDate(right, location); err == nil {
			return l.Equal(r), nil
		}
	}
	leftText, leftTextOK := left.(string)
	rightText, rightTextOK := right.(string)
	if leftTextOK && rightTextOK {
		return leftText == rightText, nil
	}
	return false, incompatibleFormulaTypes()
}

func incompatibleFormulaTypes() error {
	return &Error{Code: "formula.type_invalid", Message: "比较操作数类型不兼容"}
}

func formatFormulaValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case bool:
		return strconv.FormatBool(typed)
	case *big.Rat:
		return formatDecimal(typed)
	case json.Number:
		if number, ok := numberRat(typed); ok {
			return formatDecimal(number)
		}
		return typed.String()
	case float64:
		return formatFloat(typed)
	case float32:
		return formatFloat(float64(typed))
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	default:
		return fmt.Sprint(value)
	}
}

func formatDecimal(value *big.Rat) string {
	if value == nil {
		return ""
	}
	if value.IsInt() {
		return value.Num().String()
	}
	denominator := new(big.Int).Set(value.Denom())
	twos, fives := 0, 0
	for new(big.Int).Mod(denominator, big.NewInt(2)).Sign() == 0 {
		denominator.Quo(denominator, big.NewInt(2))
		twos++
	}
	for new(big.Int).Mod(denominator, big.NewInt(5)).Sign() == 0 {
		denominator.Quo(denominator, big.NewInt(5))
		fives++
	}
	if denominator.Cmp(big.NewInt(1)) != 0 {
		const precision = 16
		scaled := new(big.Int).Mul(
			new(big.Int).Abs(value.Num()),
			new(big.Int).Exp(big.NewInt(10), big.NewInt(precision), nil),
		)
		scaled.Quo(scaled, value.Denom())
		text := scaled.String()
		if len(text) <= precision {
			text = strings.Repeat("0", precision-len(text)+1) + text
		}
		point := len(text) - precision
		result := text[:point] + "." + text[point:]
		result = strings.TrimRight(strings.TrimRight(result, "0"), ".")
		if result == "0" {
			return result
		}
		if value.Sign() < 0 {
			result = "-" + result
		}
		return result
	}
	digits := twos
	if fives > digits {
		digits = fives
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	absoluteNumerator := new(big.Int).Abs(value.Num())
	scaled := new(big.Int).Mul(absoluteNumerator, scale)
	scaled.Quo(scaled, value.Denom())
	text := scaled.String()
	if len(text) <= digits {
		text = strings.Repeat("0", digits-len(text)+1) + text
	}
	point := len(text) - digits
	result := text[:point] + "." + text[point:]
	if value.Sign() < 0 {
		result = "-" + result
	}
	return result
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Sprint(value)
	}
	absolute := math.Abs(value)
	if absolute != 0 && (absolute >= 1e21 || absolute < 1e-6) {
		text := strconv.FormatFloat(value, 'e', -1, 64)
		parts := strings.SplitN(text, "e", 2)
		exponent := strings.TrimPrefix(parts[1], "+")
		exponent = strings.TrimLeft(exponent, "0")
		if strings.HasPrefix(parts[1], "-") {
			exponent = "-" + strings.TrimLeft(strings.TrimPrefix(parts[1], "-"), "0")
		}
		if exponent == "" || exponent == "-" {
			exponent = "0"
		}
		sign := ""
		if !strings.HasPrefix(exponent, "-") {
			sign = "+"
		}
		return parts[0] + "e" + sign + exponent
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func truth(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	default:
		if number, ok := numberRat(value); ok {
			return number.Sign() != 0
		}
		return true
	}
}

func isEmpty(value any) bool {
	if value == nil {
		return true
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}

func roundRat(value *big.Rat, scale int) *big.Rat {
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(absInt(scale))), nil)
	scaled := new(big.Rat).Set(value)
	if scale >= 0 {
		scaled.Mul(scaled, new(big.Rat).SetInt(factor))
	} else {
		scaled.Quo(scaled, new(big.Rat).SetInt(factor))
	}
	integer := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	remainder := new(big.Int).Rem(scaled.Num(), scaled.Denom())
	doubleRemainder := new(big.Int).Lsh(new(big.Int).Abs(remainder), 1)
	if doubleRemainder.Cmp(scaled.Denom()) >= 0 {
		if scaled.Sign() >= 0 {
			integer.Add(integer, big.NewInt(1))
		} else {
			integer.Sub(integer, big.NewInt(1))
		}
	}
	result := new(big.Rat).SetInt(integer)
	if scale >= 0 {
		result.Quo(result, new(big.Rat).SetInt(factor))
	} else {
		result.Mul(result, new(big.Rat).SetInt(factor))
	}
	return result
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func coerceResult(value any, resultType string, scale int, location *time.Location) (any, error) {
	switch resultType {
	case "number":
		number, ok := numberRat(value)
		if !ok {
			return nil, &Error{Code: "formula.result_type_mismatch", Message: "公式结果无法转换为数值"}
		}
		bounded, err := boundedRat(roundRat(number, scale))
		if err != nil {
			return nil, err
		}
		number = bounded
		exact := formatDecimal(number)
		parsed, err := strconv.ParseFloat(exact, 64)
		if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
			return nil, &Error{Code: "formula.overflow", Message: "公式数值超出范围"}
		}
		return exact, nil
	case "string":
		return formatFormulaValue(value), nil
	case "boolean":
		return truth(value), nil
	case "date", "datetime":
		if _, err := parseDate(value, location); err != nil {
			return nil, err
		}
		return formatFormulaValue(value), nil
	default:
		return value, nil
	}
}

// FormatDate 按指定业务时区输出日期。
func FormatDate(value time.Time, location *time.Location) string {
	if location == nil {
		location = time.Local
	}
	return value.In(location).Format("2006-01-02")
}

// FormatDateTime 按指定业务时区输出到毫秒精度、带时区的日期时间。
func FormatDateTime(value time.Time, location *time.Location) string {
	if location == nil {
		location = time.Local
	}
	local := value.In(location)
	text := local.Format("2006-01-02T15:04:05")
	if millisecond := local.Nanosecond() / int(time.Millisecond); millisecond != 0 {
		text += fmt.Sprintf(".%03d", millisecond)
	}
	return text + local.Format("Z07:00")
}

func parseDate(value any, location *time.Location) (time.Time, error) {
	if typed, ok := value.(time.Time); ok {
		return typed, nil
	}
	if value == nil {
		return time.Time{}, &Error{Code: "formula.date_invalid", Message: "日期不能为空"}
	}
	if location == nil {
		location = time.Local
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	for _, layout := range []string{
		time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02", "2006-01",
	} {
		if parsed, err := time.ParseInLocation(layout, text, location); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, &Error{Code: "formula.date_invalid", Message: "日期格式不正确：" + text}
}

func validResultType(value string) bool {
	switch value {
	case "number", "string", "boolean", "date", "datetime", "":
		return true
	default:
		return false
	}
}

func isNumericType(value string) bool { return value == "number" }

func systemVariable(name string) bool {
	switch name {
	case "today", "now", "submit_time", "current_user", "current_user_id",
		"current_dept", "current_dept_id":
		return true
	default:
		return false
	}
}

func syntaxError(token token, message string) *Error {
	return &Error{
		Code: "formula.syntax_invalid", Position: token.position, End: token.end, Message: message,
	}
}

func locateFormulaError(err error, start, end int) error {
	if err == nil {
		return nil
	}
	var formulaErr *Error
	if errors.As(err, &formulaErr) && formulaErr.Position == 0 {
		formulaErr.Position = start
		formulaErr.End = end
	}
	return err
}

func (e literalExpr) String() string    { return fmt.Sprint(e.value) }
func (e identifierExpr) String() string { return e.name }
func (e unaryExpr) String() string      { return e.operator + e.value.(fmt.Stringer).String() }
func (e binaryExpr) String() string {
	return fmt.Sprintf("(%s %s %s)", e.left, e.operator, e.right)
}
func (e callExpr) String() string {
	parts := make([]string, 0, len(e.arguments))
	for _, argument := range e.arguments {
		parts = append(parts, fmt.Sprint(argument))
	}
	return e.name + "(" + strings.Join(parts, ",") + ")"
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || value == "true" || value == "false" || value == "null" {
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

func (e identifierExpr) StringValue() string { return e.name }
