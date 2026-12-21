package workflow

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestCanonicalFlowNodeContentIgnoresRuntimeIDs(t *testing.T) {
	first := []FlowNodeDTO{
		{ID: 1, FlowID: 11, NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{ID: 2, FlowID: 11, NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1},
	}
	second := []FlowNodeDTO{
		{ID: 101, FlowID: 99, NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{ID: 102, FlowID: 99, NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1},
	}
	firstText, err := canonicalFlowNodeContentText(first)
	if err != nil {
		t.Fatalf("canonical first error = %v", err)
	}
	secondText, err := canonicalFlowNodeContentText(second)
	if err != nil {
		t.Fatalf("canonical second error = %v", err)
	}
	if firstText != secondText {
		t.Fatalf("runtime IDs should not affect node content: %s != %s", firstText, secondText)
	}

	second[1].Name = "审批-变更"
	changedText, err := canonicalFlowNodeContentText(second)
	if err != nil {
		t.Fatalf("canonical changed error = %v", err)
	}
	if changedText == firstText {
		t.Fatal("business field change must affect node content signature")
	}
}

func TestCanonicalDesignFlowTextStripsRuntimeFields(t *testing.T) {
	definition := &model.FlowDefinition{
		FlowJSON: []map[string]any{
			{
				"nodeId": "start", "nodeType": 1, "nodeName": "开始",
				"id": 7, "flow_id": 3, "create_time": "2026-12-17T00:00:00Z",
			},
		},
	}
	got, err := canonicalDesignFlowText(definition, nil)
	if err != nil {
		t.Fatalf("canonical design flow error = %v", err)
	}
	normalized, err := normalizeFlowJSON([]map[string]any{{
		"nodeId": "start", "nodeType": 1, "nodeName": "开始",
	}})
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	want, err := jsonText(normalized)
	if err != nil {
		t.Fatalf("jsonText normalized error = %v", err)
	}
	if got != want {
		t.Fatalf("canonical design flow = %s, want %s", got, want)
	}
}
