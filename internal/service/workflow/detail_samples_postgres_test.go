package workflow

import (
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestDesignerDetailSamplesAgainstPostgres(t *testing.T) {
	runDetailSamples(t, false)
}

func runDetailSamples(t *testing.T, scale bool) {
	tx := openAdvancedFlowTestDB(t).Begin()
	defer tx.Rollback()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	suffix := time.Now().UnixNano()
	user := model.User{Username: fmt.Sprintf("sample_%d", suffix), Nickname: "试填", Status: model.UserStatusEnabled, DeptID: 1, IsSuper: true}
	check(tx.Create(&user).Error)
	actor := Actor{UID: user.ID, DeptID: 1, IsSuper: true}
	create := func(name string) *model.Entity {
		item, err := entity.CreateEntity(tx, user.ID, entity.CreateInput{Name: name, APIName: fmt.Sprintf("%s_%d", name, suffix), AclMode: model.AclModeAll})
		check(err)
		return item
	}
	parent, child := create("sample_parent"), create("sample_child")
	_, err := entity.AddField(tx, nil, user.ID, child.ID, entity.FieldInput{Field: "amount", Type: "number", Label: "金额", PropsJSON: map[string]any{"precision": 16, "scale": 2}})
	check(err)
	f, err := entity.AddField(tx, nil, user.ID, parent.ID, entity.FieldInput{Field: "items", Type: "masterDetail", Label: "明细", Relation: &entity.RelationInput{TargetEntityID: child.ID, RelationName: "明细", InverseRelationName: "主单"}})
	check(err)
	var rel model.EntityRelation
	check(tx.Where("entity_id = ? AND field_id = ?", parent.ID, f.ID).Take(&rel).Error)
	_, err = entity.PublishEntity(tx, tx, user.ID, child.ID, false)
	check(err)
	props := map[string]any{"precision": 16, "scale": 2, "aggregate": map[string]any{"relation_field": "items", "source_field": "amount", "function": "sum"}}
	_, err = entity.AddField(tx, nil, user.ID, parent.ID, entity.FieldInput{Field: "total", Type: "number", Label: "合计", PropsJSON: props})
	check(err)
	if scale {
		for i := 0; i < 98; i++ {
			name := fmt.Sprintf("sample_%d", i)
			_, err = entity.AddField(tx, nil, user.ID, parent.ID, entity.FieldInput{Field: name, Type: "input", Label: name})
			check(err)
		}
	}
	_, err = entity.PublishEntity(tx, tx, user.ID, parent.ID, false)
	check(err)
	flow, err := CreateDefinition(tx, actor, CreateDefinitionInput{Name: "明细验收", APIName: fmt.Sprintf("sample_flow_%d", suffix), FormMode: model.FlowFormModeReference, EntityID: parent.ID, Type: model.FlowKindApproval})
	check(err)
	id := flow.Definition.ID
	design := SaveDefinitionDesignInput{FillJSON: JSONMap{}, FormJSON: JSONMap{"rule": []any{map[string]any{"type": "subform", "field": "items", "title": "明细", "props": map[string]any{"related_entity_id": child.ID}}, map[string]any{"type": "number", "field": "total", "title": "合计", "props": props}}}, FlowJSON: JSONList{
		{"nodeId": "start", "nodeType": 1, "nodeName": "发起", "nodeTo": []string{"amount"}},
		{"nodeId": "amount", "nodeType": 3, "nodeName": "金额", "nodeTo": []string{"review", "end"}, "nodeProperty": map[string]any{"defaultTransitionNodeId": "end", "groupConditions": []any{map[string]any{"groupId": "high", "weight": 0, "condRelation": true, "targetNodeId": "review", "conditionList": []any{map[string]any{"field": "total", "op": "gt", "value": "5000"}}}}}},
		{"nodeId": "review", "nodeType": 4, "nodeName": "复核", "nodeTo": []string{"end"}, "nodeProperty": map[string]any{"handlerType": 3, "assigneeList": []any{map[string]any{"type": 1, "targetId": user.ID}}}},
		{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
	}}
	rows := make([]entity.MasterDetailRow, 100)
	for i := range rows {
		rows[i] = entity.MasterDetailRow{Operation: "create", ClientRowID: fmt.Sprint(i), Fields: map[string]any{"amount": "50"}}
	}
	input := FlowSimulationInput{DesignCheckInput: DesignCheckInput{SaveDefinitionDesignInput: design}, IdentityUID: user.ID, Details: []entity.MasterDetailChange{{RelationID: rel.ID, Rows: rows}}}
	if scale {
		measureDesignerScale(t, tx, actor, id, input)
		return
	}
	for _, test := range []struct{ amount, total, stop string }{{"50", "5000", "completed"}, {"50.01", "5000.01", "awaiting_action"}} {
		rows[99].Fields["amount"] = test.amount
		result, err := SimulateFlow(tx, actor, id, input)
		check(err)
		if result.StopReason != test.stop {
			t.Fatalf("stop %s issues %+v required %+v", result.StopReason, result.Validation.Issues, result.RequiredInputs)
		}
		preview, err := PreviewFlowDesign(tx, actor, id, PreviewInput{DesignCheckInput: input.DesignCheckInput, IdentityUID: user.ID, NodeID: "start", Details: input.Details})
		check(err)
		if len(preview.Fields) != 2 || fmt.Sprint(preview.Fields[1].Value) != test.total {
			t.Fatalf("preview %+v", preview.Fields)
		}
	}
	for _, key := range []string{"master_id", "unknown"} {
		rows[0].Fields[key] = 42
		result, err := SimulateFlow(tx, actor, id, input)
		check(err)
		if result.StopReason != "permission_denied" && result.StopReason != "validation_failed" {
			t.Fatal(result.StopReason)
		}
		delete(rows[0].Fields, key)
	}
	for _, item := range []*model.Entity{parent, child} {
		var count int64
		check(tx.Table(entity.EntityTableName(item.APIName)).Count(&count).Error)
		if count != 0 {
			t.Fatalf("wrote %d records", count)
		}
	}
	design.FlowJSON[0]["nodeProperty"] = map[string]any{"fieldPrems": []any{map[string]any{"fieldId": "total", "perm": "R"}}}
	denied, err := SimulateFlow(tx, actor, id, input)
	check(err)
	if denied.StopReason != FlowSimulationStopPermissionDenied {
		t.Fatalf("missing detail grant: %s %+v", denied.StopReason, denied.Validation.Issues)
	}
	delete(design.FlowJSON[0], "nodeProperty")
	_, err = SaveDefinitionDesign(tx, actor, id, design)
	check(err)
	_, err = PublishDefinition(tx, actor, id)
	check(err)
	for _, amount := range []string{"50", "50.01"} {
		rows[99].Fields["amount"] = amount
		created, err := CreateInstance(tx, actor, id, CreateInstanceInput{RequestID: fmt.Sprintf("sample-%d-%s", suffix, amount), Details: MasterDetailChanges{Present: true, Items: input.Details}})
		check(err)
		if amount == "50" && created.Instance.Status != model.FlowInstanceStatusApproved || amount == "50.01" && created.Instance.CurrentNodeKey != "review" {
			t.Fatalf("unexpected real route %s: %+v", amount, created.Instance)
		}
	}
}
