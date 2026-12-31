package formula

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func evaluateNumber(t *testing.T, expression string, values map[string]any, scale int) float64 {
	t.Helper()
	result, err := EvaluateConfig(Config{
		Expression: expression,
		ResultType: "number",
		Scale:      Int(scale),
	}, Context{Values: values, Now: time.Date(2026, 3, 1, 8, 30, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("EvaluateConfig(%q) error = %v", expression, err)
	}
	text, ok := result.Value.(string)
	if !ok {
		t.Fatalf("EvaluateConfig(%q) value = %T %v, want decimal string", expression, result.Value, result.Value)
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		t.Fatalf("EvaluateConfig(%q) decimal = %q: %v", expression, text, err)
	}
	return number
}

func evaluateString(t *testing.T, expression string, ctx Context) string {
	t.Helper()
	if ctx.Now.IsZero() {
		ctx.Now = time.Date(2026, 3, 1, 8, 30, 0, 0, time.UTC)
	}
	result, err := EvaluateConfig(Config{Expression: expression, ResultType: "string"}, ctx)
	if err != nil {
		t.Fatalf("EvaluateConfig(%q) error = %v", expression, err)
	}
	return result.Value.(string)
}

func formulaErrorCode(t *testing.T, expression string, ctx Context, resultType string) (*Error, string) {
	t.Helper()
	_, err := EvaluateConfig(Config{Expression: expression, ResultType: resultType}, ctx)
	if err == nil {
		t.Fatalf("EvaluateConfig(%q) succeeded, want error", expression)
	}
	var formulaErr *Error
	if !errors.As(err, &formulaErr) {
		t.Fatalf("EvaluateConfig(%q) error = %T %v, want *Error", expression, err, err)
	}
	return formulaErr, formulaErr.Code
}

func TestEvaluateDecimalArithmeticUsesFixedPoint(t *testing.T) {
	if got := evaluateNumber(t, "0.1 + 0.2", nil, 2); got != 0.3 {
		t.Fatalf("0.1 + 0.2 = %v, want 0.3", got)
	}
	if got := evaluateNumber(t, "0.3 - 0.1", nil, 2); got != 0.2 {
		t.Fatalf("0.3 - 0.1 = %v, want 0.2", got)
	}
	if got := evaluateNumber(t, "1.1 * 1.1", nil, 2); got != 1.21 {
		t.Fatalf("1.1 * 1.1 = %v, want 1.21", got)
	}
	if got := evaluateNumber(t, "10 / 4", nil, 2); got != 2.5 {
		t.Fatalf("10 / 4 = %v, want 2.5", got)
	}
}

func TestFormulaNumericResourceLimits(t *testing.T) {
	for _, expression := range []string{"1e1001", strings.Repeat("9", 1001)} {
		issues := ValidateConfig(Config{Expression: expression, ResultType: "string"}, nil)
		if len(issues) == 0 || issues[0].Code != "formula.number_invalid" ||
			issues[0].Position <= 0 || issues[0].End != len([]rune(expression)) {
			t.Fatalf("ValidateConfig(%q) issues = %+v", expression, issues)
		}
		_, code := formulaErrorCode(t, expression, Context{}, "string")
		if code != "formula.number_invalid" {
			t.Fatalf("EvaluateConfig(%q) code = %s", expression, code)
		}
	}
	for _, expression := range []string{
		"ROUND(1.2, 100001)",
		"ROUND(1.2, -1001)",
		"ROUND(1.2, 9007199254740992)",
	} {
		issues := ValidateConfig(Config{Expression: expression, ResultType: "string"}, nil)
		if len(issues) == 0 || issues[0].Code != "formula.argument_invalid" {
			t.Fatalf("ValidateConfig(%q) issues = %+v", expression, issues)
		}
		_, code := formulaErrorCode(t, expression, Context{}, "string")
		if code != "formula.argument_invalid" {
			t.Fatalf("EvaluateConfig(%q) code = %s", expression, code)
		}
	}
	if issues := ValidateConfig(Config{
		Expression: "ROUND(1.2, 9223372036854775808)", ResultType: "string",
	}, nil); len(issues) == 0 || issues[0].Code != "formula.type_invalid" {
		t.Fatalf("out-of-int64 static ROUND issues = %+v", issues)
	}
	var code string
	_, code = formulaErrorCode(t, "ROUND(1.2, 9223372036854775808)", Context{}, "string")
	if code != "formula.type_invalid" {
		t.Fatalf("out-of-int64 ROUND scale code = %s", code)
	}
	if got := evaluateString(t, "ROUND(1.2, 1000)", Context{}); got != "1.2" {
		t.Fatalf("ROUND at upper scale bound = %q", got)
	}
	if got := evaluateString(t, "1e1000 * 1e1000", Context{}); len(got) != 2001 ||
		got[0] != '1' || strings.Trim(got[1:], "0") != "" {
		t.Fatalf("allowed large product length = %d", len(got))
	}
	_, code = formulaErrorCode(t, "1e1000 * 1e1000 * 1e1000", Context{}, "string")
	if code != "formula.overflow" {
		t.Fatalf("oversized product code = %s", code)
	}
	if got := evaluateString(t, "LEFT('abc', 9007199254740992)", Context{}); got != "abc" {
		t.Fatalf("LEFT at int64-safe boundary = %q", got)
	}
	if _, code := formulaErrorCode(
		t, "RIGHT('abc', 9223372036854775808)", Context{}, "string",
	); code != "formula.argument_invalid" {
		t.Fatalf("out-of-int64 RIGHT code = %s", code)
	}
}

func TestValidateConfigRejectsUnsupportedFormulaVersion(t *testing.T) {
	issues := ValidateConfig(Config{
		Expression: "1 + 1", ResultType: "number", FormulaVersion: Version + 1,
	}, map[string]string{})
	found := false
	for _, issue := range issues {
		if issue.Code == "formula.version_unsupported" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want formula.version_unsupported", issues)
	}
	if issues := ValidateConfig(Config{
		Expression: "1 + 1", ResultType: "number", FormulaVersion: Version,
	}, map[string]string{}); len(issues) != 0 {
		t.Fatalf("current version issues = %+v", issues)
	}
}

func TestEvaluateComparisonsAcrossSupportedValueTypes(t *testing.T) {
	cases := []struct {
		expression string
		values     map[string]any
	}{
		{"IF(status == 'active', 1, 0)", map[string]any{"status": "active"}},
		{"IF(flag == true, 1, 0)", map[string]any{"flag": true}},
		{"IF(end_date > '2026-02-28', 1, 0)", map[string]any{"end_date": "2026-03-01"}},
		{"IF(1 == '1', 1, 0)", nil},
	}
	for _, test := range cases {
		if got := evaluateNumber(t, test.expression, test.values, 0); got != 1 {
			t.Errorf("%s = %v, want 1", test.expression, got)
		}
	}
	_, err := EvaluateConfig(Config{
		Expression: "true > 1", ResultType: "boolean",
	}, Context{})
	var formulaErr *Error
	if !errors.As(err, &formulaErr) || formulaErr.Code != "formula.type_invalid" ||
		formulaErr.Position == 0 || formulaErr.End < formulaErr.Position {
		t.Fatalf("incompatible comparison error = %#v", err)
	}
}

func TestFormulaTextFormattingMatchesDecimalNumbers(t *testing.T) {
	cases := map[string]string{
		"CONCAT(1 / 2, 'x')":            "0.5x",
		"ROUND('12.34', 1)":             "12.3",
		"LEFT(1 / 2, 3)":                "0.5",
		"LEN(100.50)":                   "5",
		"'value=' + (1 / 4)":            "value=0.25",
		"CONCAT('a', '-', 'b')":         "a-b",
		"CONCAT('a', '+', '(', 'b')":    "a+(b",
		"CONCAT(9007199254740993, '')":  "9007199254740993",
		"CONCAT(99999999999999.99, '')": "99999999999999.99",
	}
	for expression, want := range cases {
		result, err := EvaluateConfig(Config{
			Expression: expression, ResultType: "string",
		}, Context{})
		if err != nil {
			t.Fatalf("%s error = %v", expression, err)
		}
		if got, ok := result.Value.(string); !ok || got != want {
			t.Errorf("%s = %#v, want %q", expression, result.Value, want)
		}
	}
}

func TestFormulaSystemNamesAndDecimalStringSemantics(t *testing.T) {
	config := Config{
		Expression: "current_user == '张三'", ResultType: "boolean",
	}
	if issues := ValidateConfig(config, map[string]string{}); len(issues) != 0 {
		t.Fatalf("current_user validation issues = %+v", issues)
	}
	result, err := EvaluateConfig(config, Context{
		Variables: map[string]any{"current_user": "张三"},
	})
	if err != nil || result.Value != true {
		t.Fatalf("current_user comparison = %+v, err = %v", result, err)
	}
	if issues := ValidateConfig(Config{
		Expression: "ROUND('1/2', 0)", ResultType: "number",
	}, map[string]string{}); len(issues) == 0 {
		t.Fatal("fraction strings must be rejected consistently")
	}
	exact, err := EvaluateConfig(Config{
		Expression: "99999999999999.99", ResultType: "number", Scale: Int(2),
	}, Context{})
	if err != nil || fmt.Sprint(exact.Value) != "99999999999999.99" {
		t.Fatalf("exact numeric result = %#v, err = %v", exact, err)
	}
}

func TestFormulaErrorsAndStaticTypesIncludeRanges(t *testing.T) {
	for _, expression := range []string{"1 / 0", "UNKNOWN(1)", "ROUND('abc', 2)", "ABS('x')"} {
		_, err := EvaluateConfig(Config{
			Expression: expression, ResultType: "number",
		}, Context{})
		var formulaErr *Error
		if !errors.As(err, &formulaErr) {
			t.Fatalf("%s error = %T %v, want *Error", expression, err, err)
		}
		if formulaErr.Position == 0 || formulaErr.End < formulaErr.Position {
			t.Errorf("%s error range = %d-%d, error=%v", expression, formulaErr.Position, formulaErr.End, err)
		}
	}
	issues := ValidateConfig(Config{
		Expression: "ROUND('abc', 2)", ResultType: "number",
	}, map[string]string{})
	found := false
	for _, issue := range issues {
		if issue.Code == "formula.type_invalid" && issue.Position > 0 && issue.End >= issue.Position {
			found = true
		}
	}
	if !found {
		t.Fatalf("ROUND('abc', 2) issues = %+v, want positioned argument type issue", issues)
	}
	missingIssues := ValidateConfig(Config{
		Expression: "price + missing", ResultType: "number",
	}, map[string]string{"price": "number"})
	foundMissingRange := false
	for _, issue := range missingIssues {
		if issue.Code == "formula.field_missing" &&
			issue.Position == 9 && issue.End == 15 {
			foundMissingRange = true
		}
	}
	if !foundMissingRange {
		t.Fatalf("missing field issues = %+v, want range 9-15", missingIssues)
	}
}

func TestRoundMidpointAwayFromZero(t *testing.T) {
	cases := map[string]float64{
		"ROUND(2.5, 0)":    3,
		"ROUND(-2.5, 0)":   -3,
		"ROUND(1.25, 1)":   1.3,
		"ROUND(-1.25, 1)":  -1.3,
		"ROUND(1234, -2)":  1200,
		"ROUND(-1250, -2)": -1300,
		"ROUND(15, -1)":    20,
		"ROUND(-15, -1)":   -20,
	}
	for expression, want := range cases {
		got := evaluateNumber(t, expression, nil, 2)
		if got != want {
			t.Errorf("%s = %v, want %v", expression, got, want)
		}
	}
}

func TestScaleZeroRoundsToInteger(t *testing.T) {
	if got := evaluateNumber(t, "1.6", nil, 0); got != 2 {
		t.Fatalf("scale 0: got %v, want 2", got)
	}
}

func TestNullAndEmptySemantics(t *testing.T) {
	result, err := EvaluateConfig(Config{Expression: "amount + 1", ResultType: "number"}, Context{
		Values: map[string]any{"amount": nil},
	})
	if err != nil {
		t.Fatalf("null arithmetic error = %v", err)
	}
	if result.Value != nil {
		t.Fatalf("null arithmetic = %v, want nil", result.Value)
	}
	if got := evaluateNumber(t, "SUM(empty)", map[string]any{"empty": []any{}}, 2); got != 0 {
		t.Fatalf("SUM(empty) = %v, want 0", got)
	}
	if got := evaluateNumber(t, "COUNT(empty)", map[string]any{"empty": []any{}}, 0); got != 0 {
		t.Fatalf("COUNT(empty) = %v, want 0", got)
	}
	for _, expression := range []string{"AVG(empty)", "MAX(empty)", "MIN(empty)"} {
		result, err := EvaluateConfig(Config{Expression: expression, ResultType: "number"}, Context{
			Values: map[string]any{"empty": []any{}},
		})
		if err != nil {
			t.Fatalf("%s error = %v", expression, err)
		}
		if result.Value != nil {
			t.Fatalf("%s = %v, want nil", expression, result.Value)
		}
	}
	values := map[string]any{"list": []any{0, nil, "", 3, false}}
	if got := evaluateNumber(t, "COUNT(list)", values, 0); got != 3 {
		t.Fatalf("COUNT = %v, want 3 (0, 3 and false)", got)
	}
	if got := evaluateNumber(t, "SUM(list)", map[string]any{"list": []any{0, nil, 3}}, 2); got != 3 {
		t.Fatalf("SUM with null = %v, want 3", got)
	}
	typedValues := map[string]any{
		"count_list": []string{"甲", "", "乙"},
		"sum_list":   []float64{1, 2},
	}
	if got := evaluateNumber(t, "COUNT(count_list)", typedValues, 0); got != 2 {
		t.Fatalf("COUNT typed list = %v, want 2", got)
	}
	if got := evaluateNumber(t, "SUM(sum_list)", typedValues, 2); got != 3 {
		t.Fatalf("SUM typed list = %v, want 3", got)
	}
}

func TestAggregateRejectsNonNumericArguments(t *testing.T) {
	err, code := formulaErrorCode(t, "SUM(list)", Context{
		Values: map[string]any{"list": []any{1, "abc"}},
	}, "number")
	if code != "formula.type_invalid" {
		t.Fatalf("code = %s (%v), want formula.type_invalid", code, err)
	}
}

func TestErrorsHaveCodesAndPositions(t *testing.T) {
	err, code := formulaErrorCode(t, "1 / 0", Context{}, "number")
	if code != "formula.divide_zero" {
		t.Fatalf("code = %s, want formula.divide_zero", code)
	}
	if err.Position != 0 {
		t.Logf("divide by zero position = %d", err.Position)
	}
	_, code = formulaErrorCode(t, "UNKNOWN(1)", Context{}, "number")
	if code != "formula.function_unknown" {
		t.Fatalf("code = %s, want formula.function_unknown", code)
	}
	err, code = formulaErrorCode(t, "1 + (2", Context{}, "number")
	if code != "formula.syntax_invalid" {
		t.Fatalf("code = %s, want formula.syntax_invalid", code)
	}
	if err.Position <= 0 {
		t.Fatalf("position = %d, want > 0", err.Position)
	}
	_, code = formulaErrorCode(t, "LEN()", Context{}, "number")
	if code != "formula.argument_count" {
		t.Fatalf("code = %s, want formula.argument_count", code)
	}
	_, code = formulaErrorCode(t, "ROUND('abc', 2)", Context{}, "number")
	if code != "formula.type_invalid" {
		t.Fatalf("code = %s, want formula.type_invalid", code)
	}
	_, code = formulaErrorCode(t, "LEFT('abc', -1)", Context{}, "string")
	if code != "formula.argument_invalid" {
		t.Fatalf("code = %s, want formula.argument_invalid", code)
	}
	_, code = formulaErrorCode(t, "1e400", Context{}, "number")
	if code != "formula.overflow" {
		t.Fatalf("code = %s, want formula.overflow", code)
	}
}

func TestIFAndLogicalFunctionsShortCircuit(t *testing.T) {
	if got := evaluateNumber(t, "IF(true, 7, 1 / 0)", nil, 2); got != 7 {
		t.Fatalf("IF true branch = %v, want 7", got)
	}
	if got := evaluateNumber(t, "IF(false, 1 / 0, 8)", nil, 2); got != 8 {
		t.Fatalf("IF false branch = %v, want 8", got)
	}
	result, err := EvaluateConfig(Config{Expression: "AND(false, 1 / 0 > 0)", ResultType: "boolean"}, Context{})
	if err != nil || result.Value != false {
		t.Fatalf("AND short circuit = %v, %v", result, err)
	}
	result, err = EvaluateConfig(Config{Expression: "OR(true, 1 / 0 > 0)", ResultType: "boolean"}, Context{})
	if err != nil || result.Value != true {
		t.Fatalf("OR short circuit = %v, %v", result, err)
	}
}

func TestTextFunctionsUseCharacters(t *testing.T) {
	ctx := Context{Values: map[string]any{"text": "中文ab"}}
	if got := evaluateNumber(t, "LEN(text)", ctx.Values, 0); got != 4 {
		t.Fatalf("LEN = %v, want 4", got)
	}
	if got := evaluateString(t, "LEFT(text, 2)", ctx); got != "中文" {
		t.Fatalf("LEFT = %q, want 中文", got)
	}
	if got := evaluateString(t, "RIGHT(text, 2)", ctx); got != "ab" {
		t.Fatalf("RIGHT = %q, want ab", got)
	}
	if got := evaluateString(t, "CONCAT('名称-', text)", ctx); got != "名称-中文ab" {
		t.Fatalf("CONCAT = %q", got)
	}
}

func TestRangeFunctions(t *testing.T) {
	ctx := Context{Location: time.FixedZone("UTC+8", 8*3600), Values: map[string]any{
		"period": []any{"2026-12-31T22:00:00+08:00", "2027-01-01T02:00:00+08:00"},
		"days":   []any{"2026-12-30", "2027-01-02"},
		"empty":  []any{nil, nil},
	}}
	for expression, want := range map[string]string{
		"RANGE_DURATION(period, 'hour')": "4", "RANGE_DURATION(period, 'minute')": "240",
		"RANGE_DURATION(days, 'day')": "4",
	} {
		result, err := EvaluateConfig(Config{Expression: expression, ResultType: "number", Scale: Int(0)}, ctx)
		if err != nil || result.Value != want {
			t.Fatalf("%s: %v %v", expression, result, err)
		}
	}
	if got := evaluateString(t, "RANGE_START(period)", ctx); got != "2026-12-31T22:00:00+08:00" {
		t.Fatal(got)
	}
	if got := evaluateString(t, "RANGE_END(period)", ctx); got != "2027-01-01T02:00:00+08:00" {
		t.Fatal(got)
	}
	result, err := EvaluateConfig(Config{Expression: "RANGE_DURATION(empty, 'hour')", ResultType: "number"}, ctx)
	if err != nil || result.Value != nil {
		t.Fatalf("empty range: %v %v", result, err)
	}
}

func TestDateFunctionsUseConfiguredTimezone(t *testing.T) {
	location := time.FixedZone("UTC+14", 14*60*60)
	ctx := Context{
		Values:   map[string]any{"date": "2026-03-01"},
		Now:      time.Date(2026, 3, 1, 0, 30, 0, 0, location),
		Location: location,
	}
	if got := evaluateNumber(t, "DATEDIFF('2026-03-01', '2026-01-31')", ctx.Values, 0); got != 29 {
		t.Fatalf("DATEDIFF days = %v, want 29", got)
	}
	if got := evaluateNumber(t, "DATEDIFF('2026-03-01', '2026-01-31', 'month')", ctx.Values, 0); got != 2 {
		t.Fatalf("DATEDIFF months = %v, want 2", got)
	}
	if got := evaluateString(t, "DATEADD(date, 1, 'month')", ctx); got != "2026-04-01" {
		t.Fatalf("DATEADD = %q, want 2026-04-01", got)
	}
	if got := evaluateString(t, "TODAY()", ctx); got != "2026-03-01" {
		t.Fatalf("TODAY = %q", got)
	}
	parsed, err := parseDate("2026-03-01", location)
	if err != nil || parsed.Location() != location || parsed.Hour() != 0 {
		t.Fatalf("parseDate location = %v, hour %d, err %v", parsed.Location(), parsed.Hour(), err)
	}
	for _, unit := range []string{"day", "month", "year"} {
		result, err := EvaluateConfig(Config{
			Expression: fmt.Sprintf("DATEDIFF('2026-01-01T00:30:00+08:00', '2025-12-31T23:30:00+00:00', '%s')", unit),
			ResultType: "number", Scale: Int(0),
		}, Context{Location: time.FixedZone("Asia/Shanghai", 8*3600)})
		if err != nil || result.Value != "0" {
			t.Fatalf("DATEDIFF %s in Shanghai = %v, %v", unit, result, err)
		}
	}
}

func TestDateFunctionsHandleEarlyYearsAndOverflow(t *testing.T) {
	if got := evaluateNumber(t, "DATEDIFF('0050-01-01', '1050-01-01')", nil, 0); got != -365242 {
		t.Fatalf("DATEDIFF early years = %v, want -365242", got)
	}
	ctx := Context{Location: time.UTC}
	if got := evaluateString(t, "DATEADD('0050-02-28', 1, 'day')", ctx); got != "0050-03-01" {
		t.Fatalf("DATEADD early year = %q", got)
	}
	for _, expression := range []string{
		"DATEADD('9999-12-31', 1, 'day')",
		"DATEADD('2026-01-01', 1000000000000, 'year')",
		"DATEADD('2026-01-01', 9007199254740992, 'day')",
	} {
		err, code := formulaErrorCode(t, expression, ctx, "string")
		if code != "formula.overflow" || err.Position <= 0 {
			t.Fatalf("%s error = %+v, code = %s", expression, err, code)
		}
	}
	_, code := formulaErrorCode(t, "DATEADD('2026-01-01', 1, 'week')", ctx, "string")
	if code != "formula.argument_invalid" {
		t.Fatalf("invalid DATEADD unit code = %s", code)
	}
	_, code = formulaErrorCode(t, "DATEADD('2026-01-01', 9223372036854775808, 'day')", ctx, "string")
	if code != "formula.argument_invalid" {
		t.Fatalf("out-of-int64 DATEADD amount code = %s", code)
	}
}

func TestCrossLanguageDecimalAndOffsetDateTimeVectors(t *testing.T) {
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	ctx := Context{Now: time.Date(2026, 3, 1, 16, 30, 0, 123000000, time.UTC), Location: shanghai}
	cases := []struct {
		expression string
		resultType string
		scale      int
		want       string
	}{
		{"CONCAT(2 / 3, '')", "string", 2, "0.6666666666666666"},
		{"DATEADD('2026-03-01T23:30:00-05:00', 1, 'day')", "string", 2, "2026-03-03T12:30:00+08:00"},
		{"NOW()", "string", 2, "2026-03-02T00:30:00.123+08:00"},
	}
	for _, test := range cases {
		result, err := EvaluateConfig(Config{
			Expression: test.expression, ResultType: test.resultType, Scale: Int(test.scale),
		}, ctx)
		if err != nil || result.Value != test.want {
			t.Fatalf("%s = %#v, err=%v, want %q", test.expression, result.Value, err, test.want)
		}
	}
}

func TestDateAddConvertsOffsetTimestampBeforeCalendarMath(t *testing.T) {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	ctx := Context{
		Values:   map[string]any{},
		Now:      time.Date(2026, 3, 1, 0, 0, 0, 0, location),
		Location: location,
	}
	got := evaluateString(
		t,
		"DATEADD('2026-03-01T00:30:00+14:00', 1, 'month')",
		ctx,
	)
	if got != "2026-03-28T18:30:00+08:00" {
		t.Fatalf("DATEADD +14 month = %q, want 2026-03-28T18:30:00+08:00", got)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load DST zone: %v", err)
	}
	dstCtx := Context{
		Values:   map[string]any{},
		Now:      ctx.Now,
		Location: newYork,
	}
	got = evaluateString(
		t,
		"DATEADD('2026-03-07T12:00:00-05:00', 1, 'day')",
		dstCtx,
	)
	if got != "2026-03-08T12:00:00-04:00" {
		t.Fatalf("DATEADD configured zone = %q, want 2026-03-08T12:00:00-04:00", got)
	}
}

func TestStaticValidationAndDependencies(t *testing.T) {
	config := Config{Expression: "ROUND(price * quantity + tax, 2)", ResultType: "number"}
	issues := ValidateConfig(config, map[string]string{"price": "number", "quantity": "number"})
	if len(issues) != 1 || issues[0].Code != "formula.field_missing" {
		t.Fatalf("issues = %+v, want one field_missing", issues)
	}
	_, err := EvaluateConfig(Config{Expression: "a + missing", ResultType: "number"}, Context{
		FieldTypes: map[string]string{"a": "number"},
		Values:     map[string]any{"a": 1},
	})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing field error = %v", err)
	}
	dependencies, err := Dependencies("ROUND(price * quantity + price + today, 2)")
	if err != nil {
		t.Fatalf("Dependencies error = %v", err)
	}
	want := []string{"price", "quantity", "today"}
	if strings.Join(dependencies, ",") != strings.Join(want, ",") {
		t.Fatalf("dependencies = %v, want %v", dependencies, want)
	}
}

func TestParserDepthAndNodeLimits(t *testing.T) {
	deep := strings.Repeat("(", maxDepth+2) + "1" + strings.Repeat(")", maxDepth+2)
	_, code := formulaErrorCode(t, deep, Context{}, "number")
	if code != "formula.depth_exceeded" {
		t.Fatalf("deep code = %s, want formula.depth_exceeded", code)
	}
	wide := strings.Repeat("1 + ", maxNodes) + "1"
	_, code = formulaErrorCode(t, wide, Context{}, "number")
	if code != "formula.nodes_exceeded" {
		t.Fatalf("wide code = %s, want formula.nodes_exceeded", code)
	}
}

func TestEvaluationBudgetLimitsLargeCollections(t *testing.T) {
	items := make([]any, maxEvaluationSteps+1)
	for index := range items {
		items[index] = 1
	}
	_, code := formulaErrorCode(t, "SUM(list)", Context{Values: map[string]any{"list": items}}, "number")
	if code != "formula.cost_exceeded" {
		t.Fatalf("code = %s, want formula.cost_exceeded", code)
	}
}

func TestSystemVariablesAndNullPolicy(t *testing.T) {
	ctx := Context{
		Variables: map[string]any{"current_user_id": int64(42), "current_dept_id": int64(7)},
	}
	if got := evaluateNumber(t, "current_user_id + current_dept_id", ctx.Variables, 0); got != 49 {
		t.Fatalf("system vars = %v, want 49", got)
	}
	result, err := EvaluateConfig(Config{
		Expression: "missing", ResultType: "number", NullPolicy: "zero",
	}, Context{FieldTypes: map[string]string{"missing": "number"}})
	if err != nil {
		t.Fatalf("null_policy zero error = %v", err)
	}
	if got, ok := result.Value.(string); !ok || got != "0" {
		t.Fatalf("null_policy zero = %v (%T), want 0", result.Value, result.Value)
	}
	if math.IsNaN(evaluateNumber(t, "ROUND(0.5, 0)", nil, 0)) {
		t.Fatal("unexpected NaN")
	}
}
