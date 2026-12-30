package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/pkg/apptime"
)

// FormulaFieldType 是公式试算接口的字段类型声明。
type FormulaFieldType struct {
	Field string `json:"field"`
	Type  string `json:"type"`
}

// FormulaEvaluateInput 是未保存公式的试算请求。
type FormulaEvaluateInput struct {
	Fields    []FormulaFieldType `json:"fields"`
	Config    formula.Config     `json:"config"`
	Values    map[string]any     `json:"values"`
	Variables map[string]any     `json:"variables"`
	Now       string             `json:"now"`
	Location  string             `json:"location"`
}

// FormulaEvaluateResult 是可定位的公式试算结果。
type FormulaEvaluateResult struct {
	Valid        bool            `json:"valid"`
	Issues       []formula.Issue `json:"issues"`
	Result       *formula.Result `json:"result,omitempty"`
	BusinessTime string          `json:"business_time,omitempty"`
	Timezone     string          `json:"timezone,omitempty"`
}

// EvaluateFormulaPreview 使用受限公式引擎试算，不执行脚本或写入业务数据。
func EvaluateFormulaPreview(input FormulaEvaluateInput) FormulaEvaluateResult {
	now := apptime.Now()
	if raw := strings.TrimSpace(input.Now); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return FormulaEvaluateResult{
				Valid: false,
				Issues: []formula.Issue{{
					Code: "formula.time_invalid", Message: "试算时间格式不合法：" + raw,
				}},
			}
		}
		now = parsed
	}
	return evaluateFormulaPreviewAt(input, now)
}

func evaluateFormulaPreviewAt(input FormulaEvaluateInput, now time.Time) FormulaEvaluateResult {
	fieldTypes := make(map[string]string, len(input.Fields))
	for _, field := range input.Fields {
		if field.Field != "" {
			fieldTypes[field.Field] = field.Type
		}
	}
	issues := formula.ValidateConfig(input.Config, fieldTypes)
	if len(issues) > 0 {
		return FormulaEvaluateResult{Valid: false, Issues: issues}
	}
	location := apptime.Location
	if input.Location != "" {
		loaded, err := time.LoadLocation(input.Location)
		if err != nil {
			return FormulaEvaluateResult{
				Valid: false,
				Issues: []formula.Issue{{
					Code: "formula.timezone_invalid", Message: "时区标识不合法：" + input.Location,
				}},
			}
		}
		location = loaded
		now = now.In(loaded)
	}
	variables := make(map[string]any, len(input.Variables)+3)
	for key, value := range input.Variables {
		variables[key] = value
	}
	variables["today"] = formula.FormatDate(now, location)
	variables["now"] = formula.FormatDateTime(now, location)
	variables["submit_time"] = formula.FormatDateTime(now, location)
	values := input.Values
	if values == nil {
		values = map[string]any{}
	}
	result, err := formula.EvaluateConfig(input.Config, formula.Context{
		Values: values, Variables: variables, FieldTypes: fieldTypes,
		Now: now, Location: location,
	})
	if err != nil {
		var formulaErr *formula.Error
		if errors.As(err, &formulaErr) {
			return FormulaEvaluateResult{
				Valid: false,
				Issues: []formula.Issue{{
					Code: formulaErr.Code, Position: formulaErr.Position,
					End: formulaErr.End, Message: formulaErr.Message,
				}},
			}
		}
		return FormulaEvaluateResult{
			Valid: false,
			Issues: []formula.Issue{{
				Code:    "formula.evaluation_failed",
				Message: fmt.Sprintf("公式求值失败：%v", err),
			}},
		}
	}
	return FormulaEvaluateResult{
		Valid:        true,
		Issues:       []formula.Issue{},
		Result:       result,
		BusinessTime: now.UTC().Format(time.RFC3339Nano),
		Timezone:     location.String(),
	}
}
