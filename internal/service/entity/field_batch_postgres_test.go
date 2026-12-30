package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
)

func TestFieldBatchPreflightAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	e, err := CreateEntity(tx, 1, CreateInput{Name: "字段预检", APIName: fmt.Sprintf("preflight_%d", time.Now().UnixNano()), AclMode: model.AclModeAll})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []FieldInput{
		{Field: "period", Label: "期间", Type: "datetimerange"},
		{Field: "period_start", Label: "开始", Type: "date"},
		{Field: "cost", Label: "费用", Type: "number", FormulaJSON: map[string]any{"expression": "missing_price * 2", "result_type": "number", "formula_version": 1}},
		{Field: "period", Label: "重复", Type: "input"},
		{Field: "owner", Label: "保留列", Type: "input"},
	}
	result, err := PreviewFields(tx, e.ID, inputs)
	if err != nil {
		t.Fatal(err)
	}
	byRow := map[int]bool{}
	for _, issue := range result.Issues {
		byRow[issue.Row] = true
	}
	for _, row := range []int{2, 3, 4, 5} {
		if !byRow[row] {
			t.Fatalf("missing issue at %d: %+v", row, result.Issues)
		}
	}
	var invalid *FieldBatchError
	if _, err := BatchAddFields(tx, 1, e.ID, inputs[:2]); !errors.As(err, &invalid) {
		t.Fatalf("committed invalid batch: %v", err)
	}
	var count int64
	if err := tx.Model(&model.EntityField{}).Where("entity_id = ?", e.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("partial batch %d: %v", count, err)
	}
	if _, err := BatchAddFields(tx, 1, e.ID, inputs[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := AddField(tx, nil, 1, e.ID, inputs[1]); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("direct add bypassed physical conflict: %v", err)
	}
	if _, err := PublishEntity(tx, tx, 1, e.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := BatchAddFields(tx, 1, e.ID, []FieldInput{{Field: "valid_name", Label: "名称", Type: "input"}}); err == nil {
		t.Fatal("batch allowed on published entity")
	}
}

func TestDefinitionPreflightDetectsPhysicalColumnOverlap(t *testing.T) {
	err := validateDefinitionPlanBasics(&definitionImportPlan{EntityName: "期间", EntityAPIName: "period_table", Fields: []definitionImportField{
		{Row: 5, Input: FieldInput{Field: "period", Label: "期间", Type: "datetimerange"}},
		{Row: 6, Input: FieldInput{Field: "period_end", Label: "结束", Type: "datetime"}},
	}})
	if err == nil || !strings.Contains(err.Error(), "第 6 行") {
		t.Fatalf("missing conflict: %v", err)
	}
}
