package workflow

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestPreviewUnsavedSelfFormFormulaAgainstPostgres(t *testing.T) {
	tx := openAdvancedFlowTestDB(t).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	user := model.User{Username: fmt.Sprintf("unsaved_formula_%d", time.Now().UnixNano()), Status: model.UserStatusEnabled, IsSuper: true}
	if err := tx.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	actor := Actor{UID: user.ID, IsSuper: true}
	flow, err := CreateDefinition(tx, actor, CreateDefinitionInput{
		Name: "未保存计算式", FormMode: model.FlowFormModeSelf, Type: model.FlowKindNormal,
		Fields: []entity.FieldInput{
			{Field: "qty", Label: "数量", Type: "number"},
			{Field: "price", Label: "单价", Type: "number", PropsJSON: map[string]any{"precision": 16, "scale": 2}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := flow.Definition.ID
	table := entity.EntityTableName(flow.Entity.APIName)
	var design SaveDefinitionDesignInput
	for _, typ := range []string{"number", "calculate"} {
		design = SaveDefinitionDesignInput{
			FormJSON: JSONMap{
				"rule": []any{
					map[string]any{"field": "qty", "title": "数量", "type": "number"},
					map[string]any{"field": "price", "title": "单价", "type": "number", "props": map[string]any{"precision": 16, "scale": 2}},
					map[string]any{"field": "total", "title": "合计", "type": "number", "props": map[string]any{"formFieldType": typ, "precision": 16, "scale": 2}},
				},
				"designer": map[string]any{"formulas": []any{map[string]any{"target": "total", "expression": "ROUND(qty * price, 2)", "result_type": "number", "scale": 2}}},
			},
		}
		check, err := ValidateFlowDesign(tx, actor, id, DesignCheckInput{SaveDefinitionDesignInput: design})
		if err != nil || !check.Valid {
			t.Fatalf("check %s: %+v %v", typ, check, err)
		}
		preview, err := PreviewFlowDesign(tx, actor, id, PreviewInput{
			DesignCheckInput: DesignCheckInput{SaveDefinitionDesignInput: design, ClientRevision: 9},
			IdentityUID:      user.ID, Operation: "can_create", TestData: map[string]any{"qty": 2, "price": "2500.01", "total": 1},
		})
		if err != nil || !preview.Validation.Valid {
			t.Fatalf("preview %s: %+v %v", typ, preview, err)
		}
		var total PreviewField
		for _, field := range preview.Fields {
			if field.Field == "total" {
				total = field
			}
		}
		if total.Field != "total" || total.Editable || !total.Visible || total.State != FieldStateRead || fmt.Sprint(total.Value) != "5000.02" {
			t.Fatalf("preview %s total = %+v", typ, total)
		}
		if tx.Migrator().HasColumn(table, "total") {
			t.Fatal("preview created physical column")
		}
		var count int64
		if err := tx.Model(&model.EntityField{}).Where("entity_id = ? AND field = ?", flow.Entity.ID, "total").Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("preview persisted field: count=%d err=%v", count, err)
		}
	}
	// The calculation control must also persist a server-derived value after
	// publication. A direct generic entity mutation must remain prohibited.
	if _, err := SaveDefinitionDesign(tx, actor, id, design); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishDefinition(tx, actor, id); err != nil {
		t.Fatal(err)
	}
	ed, err := entity.GetEntity(tx, flow.Entity.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entity.CreateRecord(tx, ed.Entity, ed.Fields, actor.UID, 0, true, map[string]any{"total": 1}); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("direct entity write bypassed readonly calculate: %v", err)
	}
	if _, err := CreateInstance(tx, actor, id, CreateInstanceInput{Data: map[string]any{"qty": 2, "price": "2500.01", "total": 1}}); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("forged calculation accepted: %v", err)
	}
	for _, requestID := range []string{"", "calc-managed-request"} {
		created, err := CreateInstance(tx, actor, id, CreateInstanceInput{
			Data: map[string]any{"qty": 2, "price": "2500.01"}, RequestID: requestID,
		})
		if err != nil {
			t.Fatalf("submit requestID=%q: %v", requestID, err)
		}
		row, err := entity.GetRecordForAutomation(tx, ed.Entity, ed.Fields, created.Instance.RecordID, actor.UID, 0, true)
		if err != nil || fmt.Sprint(row["total"]) != "5000.02" {
			t.Fatalf("persisted row=%+v err=%v", row, err)
		}
	}

}

func TestCalculatedControlServerWriteAndRejectUserInput(t *testing.T) {
	total := workflowNumberField("total", "合计", 2, nil)
	total.PropsJSON["formFieldType"] = "calculate"
	detail := &entity.EntityDetail{Entity: &model.Entity{ID: 1}, Fields: []model.EntityField{
		workflowNumberField("qty", "数量", 0, nil), workflowNumberField("price", "单价", 2, nil), total,
	}}
	form := map[string]any{
		"rule": []any{
			map[string]any{"field": "qty", "type": "number"},
			map[string]any{"field": "price", "type": "number"},
			map[string]any{"field": "total", "type": "number", "props": map[string]any{"formFieldType": "calculate"}},
		},
		"designer": map[string]any{"formulas": []any{map[string]any{"target": "total", "expression": "qty * price", "result_type": "number", "scale": 2}}},
	}
	values := map[string]any{"qty": 2, "price": "2500.01"}
	policy := entity.RuntimeFieldPolicy{}
	if err := validateSubmittedFormCreate(form, detail, policy, nil, map[string]any{"total": 1}); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("forged total accepted: %v", err)
	}
	if err := validateSubmittedFormUpdate(form, detail, policy, nil, map[string]any{"total": "5000.02"}, map[string]any{"total": 1}); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("forged update accepted: %v", err)
	}
	result, err := applyFormRules(nil, form, detail, policy, values, nil, nil, 1, 2, true)
	if err != nil || fmt.Sprint(result["total"]) != "5000.02" {
		t.Fatalf("server calculated result=%+v err=%v", result, err)
	}
	_, err = applyFormRules(nil, form, detail, policy, values, nil, map[string]string{"qty": "E", "price": "E", "total": "R"}, 1, 2, true)
	if !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("unauthorized formula write accepted: %v", err)
	}
}
