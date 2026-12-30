package workflow

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func TestFlowInstanceDTOCarriesVersionAndParentLinks(t *testing.T) {
	instance := &model.FlowInstance{
		ID:                11,
		FlowID:            22,
		FlowVersionID:     33,
		ParentInstanceID:  44,
		ParentBranchID:    55,
		ParentExecutionID: 66,
		NestingDepth:      2,
		Status:            model.FlowInstanceStatusRunning,
		Version:           3,
	}
	view := flowInstanceDTOFromModel(instance)
	if view.FlowVersionID != 33 ||
		view.ParentInstanceID != 44 ||
		view.ParentBranchID != 55 ||
		view.ParentExecutionID != 66 ||
		view.NestingDepth != 2 {
		t.Fatalf("instance DTO lost version or parent links: %+v", view)
	}
}

func TestSubflowOutputMissingPolicies(t *testing.T) {
	fields := map[string]model.EntityField{
		"result": {Field: "result", Type: "input"},
	}
	record := map[string]any{}
	cases := []struct {
		name    string
		mapping flowSubflowOutputMapping
		want    map[string]any
		wantErr bool
	}{
		{
			name: "skip",
			mapping: flowSubflowOutputMapping{
				Source: "result", Target: "summary", Missing: "skip",
			},
			want: map[string]any{},
		},
		{
			name: "default",
			mapping: flowSubflowOutputMapping{
				Source: "result", Target: "summary",
				Missing: "default", Default: "未提供",
			},
			want: map[string]any{"summary": "未提供"},
		},
		{
			name: "error",
			mapping: flowSubflowOutputMapping{
				Source: "result", Target: "summary", Missing: "error",
			},
			wantErr: true,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			values, err := resolveSubflowOutputValues(
				record, fields, []flowSubflowOutputMapping{testCase.mapping},
			)
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("missing output with error policy = %+v, want error", values)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve output: %v", err)
			}
			if len(values) != len(testCase.want) {
				t.Fatalf("resolved values = %+v, want %+v", values, testCase.want)
			}
			for key, want := range testCase.want {
				if values[key] != want {
					t.Fatalf("resolved values = %+v, want %+v", values, testCase.want)
				}
			}
		})
	}
}

func TestSubflowFailureRoutesParticipateInCycleValidation(t *testing.T) {
	nodes := []map[string]any{
		{
			"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
			"nodeName": "开始", "nodeTo": []string{"subflow"},
		},
		{
			"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
			"nodeName": "子流程", "nodeTo": []string{"end"},
			"nodeProperty": map[string]any{"subflowConfig": map[string]any{
				"timeoutNextNodeId": "approval",
			}},
		},
		{
			"nodeId": "approval", "nodeType": FlowNodeTypeNumApproval,
			"nodeName": "审批", "nodeTo": []string{"subflow"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{
			"nodeId": "end", "nodeType": FlowNodeTypeNumEnd,
			"nodeName": "结束",
		},
	}
	err := validateFlowJSONForPublish(nodes, map[string]string{})
	var validationErr *FlowValidationError
	if !errors.As(err, &validationErr) ||
		validationErr.ErrorType != "cycle" ||
		!stringsContainsNode(validationErr.Nodes, "subflow") {
		t.Fatalf("subflow failure route cycle validation = %v", err)
	}
}

func stringsContainsNode(nodes []FlowValidationNode, nodeID string) bool {
	for _, node := range nodes {
		if node.NodeID == nodeID {
			return true
		}
	}
	return false
}
