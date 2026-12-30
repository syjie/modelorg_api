package workflow

import (
	"errors"
	"reflect"
	"testing"

	"modelorg-api/internal/service/entity"
)

func TestBuildEntityFlowMappingUsesOnlyVisibleValues(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{"field": "amount", "type": "number", "title": "金额"},
			map[string]any{"field": "paid", "type": "switch", "title": "已付款"},
			map[string]any{"field": "private_note", "type": "input", "title": "内部备注"},
			map[string]any{"field": "flow_only", "type": "input", "title": "流程补充"},
			map[string]any{"field": "title", "type": "input", "title": "标题"},
		},
	}
	simulation := &entity.EntitySimulationResult{
		Allowed: true,
		Fields: []entity.SimulationField{
			{Field: "amount", Title: "金额", Visible: true, Final: "5000.01"},
			{Field: "paid", Title: "已付款", Visible: true, Final: false},
			{Field: "private_note", Title: "内部备注", Visible: false, Final: "不应带入"},
			{Field: "code", Title: "编号", Visible: true, HasInput: true, Input: "A-1"},
		},
	}
	data, err := buildEntityFlowMappingData(form, simulation, "amount")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(data.formData, map[string]any{
		"amount": "5000.01", "paid": false,
	}) {
		t.Fatalf("form_data = %#v", data.formData)
	}
	if len(data.mapped) != 2 {
		t.Fatalf("mapped count = %d, want 2", len(data.mapped))
	}
	if len(data.missing) != 2 {
		t.Fatalf("missing count = %d, want 2", len(data.missing))
	}
	reasons := map[string]string{}
	for _, item := range data.missing {
		reasons[item.FlowField] = item.Reason
	}
	if reasons["private_note"] != EntityFlowMissingHidden {
		t.Fatalf("private_note reason = %q", reasons["private_note"])
	}
	if reasons["flow_only"] != EntityFlowMissingEntityField {
		t.Fatalf("flow_only reason = %q", reasons["flow_only"])
	}
	if _, exists := data.formData["private_note"]; exists {
		t.Fatal("hidden entity value leaked into form_data")
	}
	if _, exists := data.formData["code"]; exists {
		t.Fatal("unconfigured entity field was sent to flow simulation")
	}
	if len(data.unmapped) != 1 || data.unmapped[0].EntityField != "code" ||
		data.unmapped[0].Reason != EntityFlowUnmappedNotInForm {
		t.Fatalf("unmapped fields = %#v", data.unmapped)
	}
}

func TestBuildEntityFlowMappingReportsVisibleFieldWithoutSample(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{"field": "required_text", "type": "input", "title": "必填说明"},
		},
	}
	simulation := &entity.EntitySimulationResult{
		Allowed: true,
		Fields: []entity.SimulationField{
			{Field: "required_text", Title: "必填说明", Visible: true},
		},
	}
	data, err := buildEntityFlowMappingData(form, simulation, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(data.missing) != 1 || data.missing[0].Reason != EntityFlowMissingNoValue {
		t.Fatalf("missing mappings = %#v", data.missing)
	}
	if data.formData["required_text"] != nil {
		t.Fatalf("form_data = %#v", data.formData)
	}
}

func TestBuildEntityFlowMappingExplainsDeniedEntitySimulation(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{"field": "amount", "type": "number", "title": "金额"},
		},
	}
	simulation := &entity.EntitySimulationResult{
		Allowed: false,
		Fields: []entity.SimulationField{
			{Field: "amount", Title: "金额", Visible: false},
		},
	}
	data, err := buildEntityFlowMappingData(form, simulation, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(data.missing) != 1 ||
		data.missing[0].Reason != EntityFlowMissingSimulationDenied {
		t.Fatalf("missing mappings = %#v", data.missing)
	}
}

func TestBuildEntityFlowMappingRejectsUnknownFocusField(t *testing.T) {
	_, err := buildEntityFlowMappingData(
		map[string]any{"rule": []any{}},
		&entity.EntitySimulationResult{},
		"missing",
	)
	if !errors.Is(err, entity.ErrFieldNotFound) {
		t.Fatalf("error = %v, want ErrFieldNotFound", err)
	}
}

func TestEntityFlowAffectedPathsLocateConditionsAndPermissions(t *testing.T) {
	flow := []map[string]any{
		{"nodeId": "start", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"approval"}},
		{
			"nodeId": "approval", "nodeType": 4, "nodeName": "初审", "nodeTo": []string{"condition"},
			"nodeProperty": map[string]any{
				"fieldPrems": []any{
					map[string]any{"fieldId": "amount", "perm": "E"},
				},
			},
		},
		{
			"nodeId": "condition", "nodeType": 3, "nodeName": "金额判断",
			"nodeTo": []string{"high", "fallback"},
			"nodeProperty": map[string]any{
				"defaultTransitionNodeId": "fallback",
				"groupConditions": []any{map[string]any{
					"targetNodeId": "high",
					"conditionList": []any{
						map[string]any{"field": "amount", "op": "gt", "value": "5000"},
						map[string]any{"field": "department", "op": "neq", "value": "9"},
					},
				}},
			},
		},
		{"nodeId": "high", "nodeType": 4, "nodeName": "高额复核", "nodeTo": []string{"end"}},
		{"nodeId": "fallback", "nodeType": 4, "nodeName": "普通复核", "nodeTo": []string{"end"}},
		{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
	}
	paths, err := entityFlowAffectedPaths(flow, map[string]bool{"amount": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatalf("affected path count = %d, want 2: %#v", len(paths), paths)
	}
	var condition, permission EntityFlowAffectedPath
	for _, path := range paths {
		switch path.Kind {
		case EntityFlowAffectedCondition:
			condition = path
		case EntityFlowAffectedFieldPermission:
			permission = path
		}
	}
	if condition.NodeID != "condition" ||
		!reflect.DeepEqual(condition.BranchTargets, []string{"high", "fallback"}) ||
		!reflect.DeepEqual(condition.PathNodeIDs, []string{"start", "approval", "condition"}) {
		t.Fatalf("condition path = %#v", condition)
	}
	if permission.NodeID != "approval" ||
		!reflect.DeepEqual(permission.Permissions, []string{"E"}) ||
		!reflect.DeepEqual(permission.PathNodeIDs, []string{"start", "approval"}) {
		t.Fatalf("permission path = %#v", permission)
	}
}
