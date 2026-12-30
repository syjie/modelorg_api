package workflow

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func parallelTestNode(key, typ string, targets ...string) FlowNodeDTO {
	return FlowNodeDTO{
		NodeKey:     key,
		Name:        key,
		Type:        typ,
		NodeTypeNum: nodeTypeNumFromString(typ),
		EdgeJSON:    map[string]any{"nodeTo": targets},
	}
}

func TestParallelValidationIncludesExternalFailureRoutes(t *testing.T) {
	nodes := []FlowNodeDTO{
		parallelTestNode("start", model.FlowNodeTypeStart, "fork"),
		{
			NodeKey: "fork", Name: "fork",
			Type:        model.FlowNodeTypeFork,
			NodeTypeNum: FlowNodeTypeNumFork,
			EdgeJSON: map[string]any{
				"nodeTo": []string{"external", "approve"},
			},
			NodePropertyJSON: map[string]any{
				"joinMode": "all", "requiredCount": 2, "joinNodeId": "join",
			},
		},
		{
			NodeKey: "external", Name: "external",
			Type:        model.FlowNodeTypeExternal,
			NodeTypeNum: FlowNodeTypeNumExternal,
			EdgeJSON:    map[string]any{"nodeTo": []string{"join"}},
			NodePropertyJSON: map[string]any{
				"externalRequestConfig": externalRequestTestConfig(
					1, 2, "route", "approve",
				),
			},
		},
		parallelTestNode("approve", model.FlowNodeTypeApproval, "join"),
		{
			NodeKey: "join", Name: "join",
			Type:        model.FlowNodeTypeJoin,
			NodeTypeNum: FlowNodeTypeNumJoin,
			EdgeJSON:    map[string]any{"nodeTo": []string{"end"}},
			NodePropertyJSON: map[string]any{
				"joinMode": "all", "requiredCount": 2, "forkNodeId": "fork",
			},
		},
		parallelTestNode("end", model.FlowNodeTypeEnd),
	}
	if err := validateParallelFlowGraph(nodes); !errors.Is(
		err, ErrParallelStructureInvalid,
	) {
		t.Fatalf("parallel external failure route error = %v", err)
	}
}

func parallelTestNodes() []FlowNodeDTO {
	return []FlowNodeDTO{
		parallelTestNode("start", model.FlowNodeTypeStart, "fork"),
		parallelTestNode("fork", model.FlowNodeTypeFork, "branch_a", "branch_b"),
		parallelTestNode("branch_a", model.FlowNodeTypeApproval, "join"),
		parallelTestNode("branch_b", model.FlowNodeTypeHandle, "join"),
		parallelTestNode("join", model.FlowNodeTypeJoin, "after"),
		parallelTestNode("after", model.FlowNodeTypeApproval, "end"),
		parallelTestNode("end", model.FlowNodeTypeEnd),
	}
}

func TestValidateParallelFlowGraphAcceptsPairedBranches(t *testing.T) {
	regions, err := analyzeParallelRegions(parallelTestNodes())
	if err != nil {
		t.Fatalf("analyzeParallelRegions() error = %v", err)
	}
	if len(regions) != 1 {
		t.Fatalf("regions = %d, want 1", len(regions))
	}
	if regions[0].Fork.NodeKey != "fork" || regions[0].Join.NodeKey != "join" {
		t.Fatalf("region = %+v", regions[0])
	}
	if len(regions[0].BranchNodes) != 2 {
		t.Fatalf("branch count = %d, want 2", len(regions[0].BranchNodes))
	}
}

func TestValidateParallelFlowGraphRejectsUnclosedAndCrossBoundaryBranches(t *testing.T) {
	tests := []struct {
		name   string
		mutate func([]FlowNodeDTO) []FlowNodeDTO
	}{
		{
			name: "branch ends before join",
			mutate: func(nodes []FlowNodeDTO) []FlowNodeDTO {
				nodes[2].EdgeJSON["nodeTo"] = []string{"end"}
				return nodes
			},
		},
		{
			name: "join without fork",
			mutate: func(nodes []FlowNodeDTO) []FlowNodeDTO {
				return []FlowNodeDTO{
					parallelTestNode("start", model.FlowNodeTypeStart, "join"),
					parallelTestNode("join", model.FlowNodeTypeJoin, "end"),
					parallelTestNode("end", model.FlowNodeTypeEnd),
				}
			},
		},
		{
			name: "cross region join",
			mutate: func(nodes []FlowNodeDTO) []FlowNodeDTO {
				nodes[0].EdgeJSON["nodeTo"] = []string{"fork", "elsewhere"}
				return append(nodes,
					parallelTestNode("elsewhere", model.FlowNodeTypeCC, "branch_a"),
				)
			},
		},
		{
			name: "branches merge before join",
			mutate: func(nodes []FlowNodeDTO) []FlowNodeDTO {
				nodes[2].EdgeJSON["nodeTo"] = []string{"shared"}
				nodes[3].EdgeJSON["nodeTo"] = []string{"shared"}
				nodes[4].EdgeJSON["nodeTo"] = []string{"join"}
				return append(nodes,
					parallelTestNode("shared", model.FlowNodeTypeCC, "join"),
				)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateParallelFlowGraph(test.mutate(parallelTestNodes()))
			if !errors.Is(err, ErrParallelStructureInvalid) {
				t.Fatalf("error = %v, want ErrParallelStructureInvalid", err)
			}
		})
	}
}

func TestParallelDesignIssuesBlockConflictingWritesAcrossBranches(t *testing.T) {
	nodes := parallelTestNodes()
	nodes[2].NodePropertyJSON = map[string]any{
		"fieldPrems": []any{
			map[string]any{"fieldId": "amount", "perm": "E"},
		},
	}
	nodes[3].NodePropertyJSON = map[string]any{
		"fieldPrems": []any{
			map[string]any{"fieldId": "amount", "perm": "E"},
		},
	}
	indexByKey := make(map[string]int, len(nodes))
	for index, node := range nodes {
		indexByKey[node.NodeKey] = index
	}
	issues := collectParallelDesignIssues(nodes, 100, indexByKey, nil)
	if len(issues) != 1 ||
		issues[0].Rule != "parallel.field_conflict" ||
		issues[0].Severity != "error" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestParallelDesignIssuesTreatUnconfiguredPermissionsAsAllFieldsWritable(
	t *testing.T,
) {
	nodes := parallelTestNodes()
	indexByKey := make(map[string]int, len(nodes))
	for index, node := range nodes {
		indexByKey[node.NodeKey] = index
	}
	issues := collectParallelDesignIssues(
		nodes,
		100,
		indexByKey,
		[]model.EntityField{
			{Field: "memo", Status: model.FieldStatusEnabled},
			{Field: "amount", Status: model.FieldStatusEnabled},
		},
	)
	if len(issues) != 2 {
		t.Fatalf("issues = %+v, want conflicts for both enabled fields", issues)
	}
	for _, issue := range issues {
		if issue.Rule != "parallel.field_conflict" {
			t.Fatalf("issue = %+v", issue)
		}
	}
}

func TestParallelValidateRejectsNonAllJoinMode(t *testing.T) {
	nodes := parallelTestNodes()
	nodes[1].NodePropertyJSON = map[string]any{"joinMode": "any"}
	err := validateParallelFlowGraph(nodes)
	if !errors.Is(err, ErrParallelJoinModeUnsupported) {
		t.Fatalf("error = %v, want ErrParallelJoinModeUnsupported", err)
	}
}
