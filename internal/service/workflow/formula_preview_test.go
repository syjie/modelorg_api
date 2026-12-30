package workflow

import (
	"testing"
	"time"

	"modelorg-api/internal/formula"
)

func TestEvaluateFormulaPreviewReturnsLocatedErrorsAndValues(t *testing.T) {
	fields := []FormulaFieldType{
		{Field: "price", Type: "number"},
		{Field: "qty", Type: "number"},
	}
	config := formula.Config{
		Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
	}
	valid := EvaluateFormulaPreview(FormulaEvaluateInput{
		Fields: fields, Config: config,
		Values: map[string]any{"price": 12.5, "qty": 3},
	})
	if !valid.Valid || valid.Result == nil || valid.Result.Value != "37.5" {
		t.Fatalf("valid formula result = %+v", valid)
	}
	invalid := EvaluateFormulaPreview(FormulaEvaluateInput{
		Fields: fields,
		Config: formula.Config{
			Expression: "price / 0", ResultType: "number",
		},
		Values: map[string]any{"price": 12.5},
	})
	if invalid.Valid || len(invalid.Issues) == 0 ||
		invalid.Issues[0].Code != "formula.divide_zero" {
		t.Fatalf("divide-by-zero result = %+v", invalid)
	}
	if invalid.Issues[0].Position == 0 || invalid.Issues[0].End <= invalid.Issues[0].Position {
		t.Fatalf("divide-by-zero range = %+v, want non-empty range", invalid.Issues[0])
	}
}

func TestEvaluateFormulaPreviewUsesBusinessTimezoneByDefault(t *testing.T) {
	now := time.Date(2026, 3, 1, 16, 30, 0, 0, time.UTC)
	result := evaluateFormulaPreviewAt(FormulaEvaluateInput{
		Config: formula.Config{
			Expression: "TODAY()", ResultType: "date",
		},
	}, now)
	if !result.Valid || result.Result == nil || result.Result.Value != "2026-03-02" {
		t.Fatalf("preview timezone result = %+v", result)
	}
	if result.BusinessTime != "2026-03-01T16:30:00Z" ||
		result.Timezone != "Asia/Shanghai" {
		t.Fatalf("preview clock = %q %q", result.BusinessTime, result.Timezone)
	}
}

func TestEvaluateFormulaPreviewUsesRequestedClock(t *testing.T) {
	result := EvaluateFormulaPreview(FormulaEvaluateInput{
		Config: formula.Config{
			Expression: "TODAY()", ResultType: "date",
		},
		Now:      "2026-03-01T16:30:00Z",
		Location: "Asia/Shanghai",
	})
	if !result.Valid || result.Result == nil || result.Result.Value != "2026-03-02" {
		t.Fatalf("requested clock result = %+v", result)
	}
	if result.BusinessTime != "2026-03-01T16:30:00Z" ||
		result.Timezone != "Asia/Shanghai" {
		t.Fatalf("requested clock = %q %q", result.BusinessTime, result.Timezone)
	}
	invalid := EvaluateFormulaPreview(FormulaEvaluateInput{
		Config: formula.Config{
			Expression: "TODAY()", ResultType: "date",
		},
		Now: "not-a-time",
	})
	if invalid.Valid || len(invalid.Issues) != 1 ||
		invalid.Issues[0].Code != "formula.time_invalid" {
		t.Fatalf("invalid clock result = %+v", invalid)
	}
}
