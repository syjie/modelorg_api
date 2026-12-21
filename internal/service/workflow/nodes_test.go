package workflow

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func TestDefaultNodes(t *testing.T) {
	nodes := DefaultNodes(7)
	if len(nodes) != 3 {
		t.Fatalf("len(nodes) = %d, want 3", len(nodes))
	}
	if nodes[0].Type != model.FlowNodeTypeStart || nodes[1].Type != model.FlowNodeTypeApproval || nodes[2].Type != model.FlowNodeTypeEnd {
		t.Fatalf("default node types = %s/%s/%s", nodes[0].Type, nodes[1].Type, nodes[2].Type)
	}
	if nodes[1].ApproverType != model.ApproverTypeUser || len(nodes[1].ApproverIDsJSON) != 1 || nodes[1].ApproverIDsJSON[0] != 7 {
		t.Fatalf("default approval approver = %+v", nodes[1])
	}
	if err := ValidateForPublish(nodes); err != nil {
		t.Fatalf("default nodes should publish: %v", err)
	}
}

func TestValidateNodes(t *testing.T) {
	cases := []struct {
		name string
		node FlowNodeDTO
		want error
	}{
		{name: "empty key", node: FlowNodeDTO{Name: "n", Type: model.FlowNodeTypeStart}, want: ErrNodeKeyRequired},
		{name: "empty name", node: FlowNodeDTO{NodeKey: "k", Type: model.FlowNodeTypeStart}, want: ErrNodeNameRequired},
		{name: "bad type", node: FlowNodeDTO{NodeKey: "k", Name: "n", Type: "fork"}, want: ErrNodeTypeInvalid},
		{
			name: "bad approver type",
			node: FlowNodeDTO{NodeKey: "k", Name: "n", Type: model.FlowNodeTypeApproval, ApproverType: "boss"},
			want: ErrNodeApproverTypeInvalid,
		},
		{
			name: "non-positive approver id",
			node: FlowNodeDTO{NodeKey: "k", Name: "n", Type: model.FlowNodeTypeApproval, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{0}},
			want: ErrNodeApproverRequired,
		},
		{
			name: "invalid condition",
			node: FlowNodeDTO{NodeKey: "k", Name: "n", Type: model.FlowNodeTypeCondition, ConditionJSON: &NodeCondition{Field: "amount", Op: "between", Value: 1}},
			want: ErrNodeConditionInvalid,
		},
		{
			name: "negative timeout",
			node: FlowNodeDTO{NodeKey: "k", Name: "n", Type: model.FlowNodeTypeApproval, SettingsJSON: &NodeSettings{TimeoutHours: -1}},
			want: ErrNodeTimeoutInvalid,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateNodes([]FlowNodeDTO{tt.node})
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}

	dup := []FlowNodeDTO{
		{NodeKey: "dup", Name: "a", Type: model.FlowNodeTypeStart},
		{NodeKey: "dup", Name: "b", Type: model.FlowNodeTypeEnd},
	}
	if err := ValidateNodes(dup); !errors.Is(err, ErrNodeKeyDuplicate) {
		t.Fatalf("duplicate key error = %v, want ErrNodeKeyDuplicate", err)
	}
}

func TestValidateForPublish(t *testing.T) {
	start := FlowNodeDTO{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart}
	end := FlowNodeDTO{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd}
	approval := FlowNodeDTO{NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1}}

	if err := ValidateForPublish(nil); !errors.Is(err, ErrFlowMissingStart) {
		t.Fatalf("empty nodes error = %v, want ErrFlowMissingStart", err)
	}
	if err := ValidateForPublish([]FlowNodeDTO{start, end}); !errors.Is(err, ErrFlowMissingApproval) {
		t.Fatalf("missing approval error = %v", err)
	}
	if err := ValidateForPublish([]FlowNodeDTO{start, approval}); !errors.Is(err, ErrFlowMissingEnd) {
		t.Fatalf("missing end error = %v", err)
	}
	start2 := FlowNodeDTO{NodeKey: "s2", Name: "开始2", Type: model.FlowNodeTypeStart}
	if err := ValidateForPublish([]FlowNodeDTO{start, start2, approval, end}); !errors.Is(err, ErrFlowMultipleStarts) {
		t.Fatalf("multiple starts error = %v", err)
	}

	noApprover := approval
	noApprover.ApproverIDsJSON = nil
	if err := ValidateForPublish([]FlowNodeDTO{start, noApprover, end}); !errors.Is(err, ErrNodeApproverRequired) {
		t.Fatalf("user approver empty error = %v", err)
	}
	noType := approval
	noType.ApproverType = ""
	if err := ValidateForPublish([]FlowNodeDTO{start, noType, end}); !errors.Is(err, ErrNodeApproverRequired) {
		t.Fatalf("approver type empty error = %v", err)
	}
	condNoCfg := FlowNodeDTO{NodeKey: "c", Name: "条件", Type: model.FlowNodeTypeCondition}
	if err := ValidateForPublish([]FlowNodeDTO{start, condNoCfg, approval, end}); !errors.Is(err, ErrNodeConditionInvalid) {
		t.Fatalf("condition missing config error = %v", err)
	}

	cond := FlowNodeDTO{
		NodeKey: "c", Name: "条件", Type: model.FlowNodeTypeCondition,
		ConditionJSON: &NodeCondition{Field: "amount", Op: "gt", Value: 100},
		SettingsJSON:  &NodeSettings{NextNodeKey: "missing"},
	}
	if err := ValidateForPublish([]FlowNodeDTO{start, cond, approval, end}); !errors.Is(err, ErrNodeReferenceInvalid) {
		t.Fatalf("dangling reference error = %v", err)
	}
	cond.SettingsJSON.NextNodeKey = "a"
	cond.SettingsJSON.ElseNodeKey = "e"
	if err := ValidateForPublish([]FlowNodeDTO{start, cond, approval, end}); err != nil {
		t.Fatalf("valid publish flow error = %v", err)
	}
}

func TestValidateForPublishRejectsInvalidNodeTargets(t *testing.T) {
	start := FlowNodeDTO{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart}
	end := FlowNodeDTO{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd}
	nextApproval := FlowNodeDTO{
		NodeKey: "b", Name: "审批 B", Type: model.FlowNodeTypeApproval,
		ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2},
	}
	newApproval := func() FlowNodeDTO {
		return FlowNodeDTO{
			NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
		}
	}
	cases := []struct {
		name   string
		mutate func(*FlowNodeDTO)
		want   error
	}{
		{
			name: "settings self target",
			mutate: func(node *FlowNodeDTO) {
				node.SettingsJSON = &NodeSettings{NextNodeKey: "a"}
			},
			want: ErrFlowLoop,
		},
		{
			name: "settings start target",
			mutate: func(node *FlowNodeDTO) {
				node.SettingsJSON = &NodeSettings{NextNodeKey: "s"}
			},
			want: ErrFlowLoop,
		},
		{
			name: "edge missing target",
			mutate: func(node *FlowNodeDTO) {
				node.EdgeJSON = map[string]any{"nodeTo": []any{"missing"}}
			},
			want: ErrNodeReferenceInvalid,
		},
		{
			name: "edge self target",
			mutate: func(node *FlowNodeDTO) {
				node.EdgeJSON = map[string]any{"nodeTo": []any{"a"}}
			},
			want: ErrFlowLoop,
		},
		{
			name: "edge start target",
			mutate: func(node *FlowNodeDTO) {
				node.EdgeJSON = map[string]any{"nodeTo": []any{"s"}}
			},
			want: ErrFlowLoop,
		},
		{
			name: "multiple successors on approval",
			mutate: func(node *FlowNodeDTO) {
				node.EdgeJSON = map[string]any{"nodeTo": []any{"e", "s"}}
			},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "settings and edge disagree",
			mutate: func(node *FlowNodeDTO) {
				node.SettingsJSON = &NodeSettings{NextNodeKey: "e"}
				node.EdgeJSON = map[string]any{"nodeTo": []any{"b"}}
			},
			want: ErrFlowJSONInvalid,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			approval := newApproval()
			tt.mutate(&approval)
			err := ValidateForPublish([]FlowNodeDTO{start, approval, nextApproval, end})
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestValidateCondition(t *testing.T) {
	cases := []struct {
		name string
		cond *NodeCondition
		ok   bool
	}{
		{name: "nil", cond: nil, ok: false},
		{name: "empty field", cond: &NodeCondition{Field: " ", Op: "eq", Value: 1}, ok: false},
		{name: "bad op", cond: &NodeCondition{Field: "a", Op: "like", Value: 1}, ok: false},
		{name: "nil value", cond: &NodeCondition{Field: "a", Op: "eq", Value: nil}, ok: false},
		{name: "in non-slice", cond: &NodeCondition{Field: "a", Op: "in", Value: "x"}, ok: false},
		{name: "in slice", cond: &NodeCondition{Field: "a", Op: "in", Value: []any{1, 2}}, ok: true},
		{name: "gt", cond: &NodeCondition{Field: "a", Op: "gt", Value: 3}, ok: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateCondition(tt.cond)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrNodeConditionInvalid) {
				t.Fatalf("error = %v, want ErrNodeConditionInvalid", err)
			}
		})
	}
}

func TestEvaluateCondition(t *testing.T) {
	record := map[string]any{
		"amount":   float64(150),
		"status":   "open",
		"enabled":  true,
		"tags":     []string{"a", "b"},
		"owner_id": int64(7),
		"date":     "2026-12-16",
		"code":     "01",
	}
	cases := []struct {
		name string
		cond NodeCondition
		want bool
	}{
		{name: "eq number", cond: NodeCondition{Field: "amount", Op: "eq", Value: float64(150)}, want: true},
		{name: "eq numeric string", cond: NodeCondition{Field: "amount", Op: "eq", Value: "150"}, want: true},
		{name: "ne number", cond: NodeCondition{Field: "amount", Op: "ne", Value: float64(100)}, want: true},
		{name: "gt true", cond: NodeCondition{Field: "amount", Op: "gt", Value: float64(100)}, want: true},
		{name: "gt false", cond: NodeCondition{Field: "amount", Op: "gte", Value: float64(200)}, want: false},
		{name: "lt", cond: NodeCondition{Field: "amount", Op: "lt", Value: float64(200)}, want: true},
		{name: "lte", cond: NodeCondition{Field: "amount", Op: "lte", Value: float64(150)}, want: true},
		{name: "string eq", cond: NodeCondition{Field: "status", Op: "eq", Value: "open"}, want: true},
		{name: "bool eq", cond: NodeCondition{Field: "enabled", Op: "eq", Value: true}, want: true},
		{name: "in strings", cond: NodeCondition{Field: "status", Op: "in", Value: []any{"closed", "open"}}, want: true},
		{name: "in numbers", cond: NodeCondition{Field: "amount", Op: "in", Value: []any{float64(1), float64(150)}}, want: true},
		{name: "in miss", cond: NodeCondition{Field: "status", Op: "in", Value: []any{"closed"}}, want: false},
		{name: "contains string", cond: NodeCondition{Field: "status", Op: "contains", Value: "pe"}, want: true},
		{name: "contains slice", cond: NodeCondition{Field: "tags", Op: "contains", Value: "b"}, want: true},
		{name: "lookup fallback id", cond: NodeCondition{Field: "owner", Op: "eq", Value: int64(7)}, want: true},
		{name: "date compare", cond: NodeCondition{Field: "date", Op: "gte", Value: "2026-12-01"}, want: true},
		{name: "missing field eq", cond: NodeCondition{Field: "missing", Op: "eq", Value: "x"}, want: false},
		{name: "missing field ne", cond: NodeCondition{Field: "missing", Op: "ne", Value: "x"}, want: true},
		{name: "numeric-like strings stay strings", cond: NodeCondition{Field: "code", Op: "eq", Value: "1"}, want: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EvaluateCondition(&tt.cond, record)
			if err != nil {
				t.Fatalf("EvaluateCondition error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}

	if _, err := EvaluateCondition(&NodeCondition{Field: "amount", Op: "bad", Value: 1}, record); !errors.Is(err, ErrNodeConditionInvalid) {
		t.Fatalf("invalid op error = %v", err)
	}
	if _, err := EvaluateCondition(&NodeCondition{Field: "status", Op: "in", Value: "open"}, record); !errors.Is(err, ErrNodeConditionInvalid) {
		t.Fatalf("invalid in value error = %v", err)
	}
}

func planFixture() []FlowNodeDTO {
	return []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{NodeKey: "cc1", Name: "抄送", Type: model.FlowNodeTypeCC, Sort: 1, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{9}},
		{
			NodeKey: "cond", Name: "判断", Type: model.FlowNodeTypeCondition, Sort: 2,
			ConditionJSON: &NodeCondition{Field: "amount", Op: "gt", Value: float64(100)},
			SettingsJSON:  &NodeSettings{NextNodeKey: "high", ElseNodeKey: "low"},
		},
		{
			NodeKey: "high", Name: "高额审批", Type: model.FlowNodeTypeApproval, Sort: 3,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
		},
		{
			NodeKey: "low", Name: "低额审批", Type: model.FlowNodeTypeApproval, Sort: 4,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2},
		},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 5},
	}
}

func TestPlanFromStartConditionBranches(t *testing.T) {
	nodes := planFixture()

	high, err := PlanFromStart(nodes, map[string]any{"amount": float64(200)})
	if err != nil {
		t.Fatalf("PlanFromStart high error = %v", err)
	}
	if len(high.CCs) != 1 || high.CCs[0].NodeKey != "cc1" {
		t.Fatalf("CCs = %+v, want cc1", high.CCs)
	}
	if high.Approval == nil || high.Approval.NodeKey != "high" {
		t.Fatalf("approval = %+v, want high", high.Approval)
	}

	low, err := PlanFromStart(nodes, map[string]any{"amount": float64(50)})
	if err != nil {
		t.Fatalf("PlanFromStart low error = %v", err)
	}
	if low.Approval == nil || low.Approval.NodeKey != "low" {
		t.Fatalf("approval = %+v, want low", low.Approval)
	}
}

func TestPlanConditionFallbackToSortNext(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{
			NodeKey: "c", Name: "条件", Type: model.FlowNodeTypeCondition, Sort: 1,
			ConditionJSON: &NodeCondition{Field: "ok", Op: "eq", Value: true},
		},
		{NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 2, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1}},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 3},
	}
	for _, ok := range []bool{true, false} {
		plan, err := PlanFromStart(nodes, map[string]any{"ok": ok})
		if err != nil {
			t.Fatalf("PlanFromStart(ok=%v) error = %v", ok, err)
		}
		if plan.Approval == nil || plan.Approval.NodeKey != "a" {
			t.Fatalf("PlanFromStart(ok=%v) approval = %+v", ok, plan.Approval)
		}
	}
}

func TestPlanAfterNodeAdvancesAndReachesEnd(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{NodeKey: "a1", Name: "一审", Type: model.FlowNodeTypeApproval, Sort: 1, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1}},
		{NodeKey: "a2", Name: "二审", Type: model.FlowNodeTypeApproval, Sort: 2, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2}},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 3},
	}
	plan, err := PlanAfterNode(nodes, "a1", nil)
	if err != nil {
		t.Fatalf("PlanAfterNode a1 error = %v", err)
	}
	if plan.Approval == nil || plan.Approval.NodeKey != "a2" {
		t.Fatalf("approval = %+v, want a2", plan.Approval)
	}
	plan, err = PlanAfterNode(nodes, "a2", nil)
	if err != nil {
		t.Fatalf("PlanAfterNode a2 error = %v", err)
	}
	if plan.End == nil || plan.End.NodeKey != "e" {
		t.Fatalf("end = %+v, want e", plan.End)
	}
}

func TestPlanApprovalNextOverride(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{
			NodeKey: "a1", Name: "一审", Type: model.FlowNodeTypeApproval, Sort: 1,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
			SettingsJSON: &NodeSettings{NextNodeKey: "e"},
		},
		{NodeKey: "a2", Name: "二审", Type: model.FlowNodeTypeApproval, Sort: 2, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2}},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 3},
	}
	plan, err := PlanAfterNode(nodes, "a1", nil)
	if err != nil {
		t.Fatalf("PlanAfterNode error = %v", err)
	}
	if plan.End == nil || plan.End.NodeKey != "e" {
		t.Fatalf("end = %+v, want e", plan.End)
	}
}

func TestPlanAfterNodeCCEdgeSkipsSortedNext(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{
			NodeKey: "a", Name: "审批 A", Type: model.FlowNodeTypeApproval, Sort: 1,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
			SettingsJSON: &NodeSettings{NextNodeKey: "cc"},
		},
		{
			NodeKey: "cc", Name: "抄送", Type: model.FlowNodeTypeCC, Sort: 2,
			EdgeJSON: map[string]any{"nodeTo": []any{"c"}},
		},
		{
			NodeKey: "b", Name: "审批 B", Type: model.FlowNodeTypeApproval, Sort: 3,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2},
		},
		{
			NodeKey: "c", Name: "审批 C", Type: model.FlowNodeTypeApproval, Sort: 4,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{3},
			SettingsJSON: &NodeSettings{NextNodeKey: "e"},
		},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 5},
	}
	plan, err := PlanAfterNode(nodes, "a", nil)
	if err != nil {
		t.Fatalf("PlanAfterNode error = %v", err)
	}
	if len(plan.CCs) != 1 || plan.CCs[0].NodeKey != "cc" {
		t.Fatalf("CCs = %+v, want cc", plan.CCs)
	}
	if plan.Approval == nil || plan.Approval.NodeKey != "c" {
		t.Fatalf("approval = %+v, want c (edge target), not sorted next b", plan.Approval)
	}
}

func TestPlanErrors(t *testing.T) {
	t.Run("loop", func(t *testing.T) {
		nodes := []FlowNodeDTO{
			{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
			{
				NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1,
				ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
			},
			{
				NodeKey: "c", Name: "条件", Type: model.FlowNodeTypeCondition, Sort: 2,
				ConditionJSON: &NodeCondition{Field: "x", Op: "eq", Value: 1},
				SettingsJSON:  &NodeSettings{NextNodeKey: "a"},
			},
			{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 3},
		}
		_, err := PlanAfterNode(nodes, "a", map[string]any{"x": 1})
		if !errors.Is(err, ErrFlowLoop) {
			t.Fatalf("error = %v, want ErrFlowLoop", err)
		}
	})
	t.Run("dangling reference", func(t *testing.T) {
		nodes := []FlowNodeDTO{
			{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
			{
				NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1,
				ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
				SettingsJSON: &NodeSettings{NextNodeKey: "missing"},
			},
		}
		_, err := PlanAfterNode(nodes, "a", nil)
		if !errors.Is(err, ErrNodeReferenceInvalid) {
			t.Fatalf("error = %v, want ErrNodeReferenceInvalid", err)
		}
	})
	t.Run("no next node", func(t *testing.T) {
		nodes := []FlowNodeDTO{
			{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
			{
				NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1,
				ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1},
			},
		}
		_, err := PlanAfterNode(nodes, "a", nil)
		if !errors.Is(err, ErrFlowNoNextNode) {
			t.Fatalf("error = %v, want ErrFlowNoNextNode", err)
		}
	})
	t.Run("find start", func(t *testing.T) {
		if _, err := FindStartNode([]FlowNodeDTO{{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd}}); !errors.Is(err, ErrFlowMissingStart) {
			t.Fatalf("missing start error = %v", err)
		}
		_, err := FindStartNode([]FlowNodeDTO{
			{NodeKey: "s1", Name: "s1", Type: model.FlowNodeTypeStart},
			{NodeKey: "s2", Name: "s2", Type: model.FlowNodeTypeStart},
		})
		if !errors.Is(err, ErrFlowMultipleStarts) {
			t.Fatalf("multiple start error = %v", err)
		}
	})
}

type fakeApproverResolver struct {
	roleUsers map[int64][]int64
	leaders   map[int64]int64
	err       error
}

func (f fakeApproverResolver) UsersByRoleIDs(roleIDs []int64) ([]int64, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []int64
	for _, rid := range roleIDs {
		out = append(out, f.roleUsers[rid]...)
	}
	return out, nil
}

func (f fakeApproverResolver) DeptLeader(deptID int64) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	return f.leaders[deptID], nil
}

func TestResolveApprovers(t *testing.T) {
	resolver := fakeApproverResolver{
		roleUsers: map[int64][]int64{10: {5, 2, 5}},
		leaders:   map[int64]int64{7: 11, 8: 12},
	}

	ids, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{3, 1, 3}}, 0, resolver)
	if err != nil || len(ids) != 2 || ids[0] != 1 || ids[1] != 3 {
		t.Fatalf("user ids = %v err = %v", ids, err)
	}

	ids, err = ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeRole, ApproverIDsJSON: []int64{10}}, 0, resolver)
	if err != nil || len(ids) != 2 || ids[0] != 2 || ids[1] != 5 {
		t.Fatalf("role ids = %v err = %v", ids, err)
	}

	ids, err = ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeDeptLeader, ApproverIDsJSON: []int64{7}}, 0, resolver)
	if err != nil || len(ids) != 1 || ids[0] != 11 {
		t.Fatalf("dept leader ids = %v err = %v", ids, err)
	}

	ids, err = ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeInitiatorDeptLeader}, 8, resolver)
	if err != nil || len(ids) != 1 || ids[0] != 12 {
		t.Fatalf("initiator dept leader ids = %v err = %v", ids, err)
	}

	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeUser}, 0, resolver); !errors.Is(err, ErrNoApproverResolved) {
		t.Fatalf("empty user error = %v", err)
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeRole}, 0, resolver); !errors.Is(err, ErrNoApproverResolved) {
		t.Fatalf("empty role error = %v", err)
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeDeptLeader}, 0, resolver); !errors.Is(err, ErrDeptLeaderNotFound) {
		t.Fatalf("missing dept error = %v", err)
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeDeptLeader, ApproverIDsJSON: []int64{99}}, 0, resolver); !errors.Is(err, ErrDeptLeaderNotFound) {
		t.Fatalf("missing leader error = %v", err)
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeInitiatorDeptLeader}, 0, resolver); !errors.Is(err, ErrDeptLeaderNotFound) {
		t.Fatalf("initiator missing dept error = %v", err)
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: model.ApproverTypeInitiatorDeptLeader}, 8, fakeApproverResolver{err: errors.New("db down")}); err == nil {
		t.Fatal("resolver error should propagate")
	}
	if _, err := ResolveApprovers(&FlowNodeDTO{NodeKey: "a", ApproverType: "unknown"}, 0, resolver); !errors.Is(err, ErrNodeApproverTypeInvalid) {
		t.Fatalf("unknown approver type error = %v", err)
	}
}

func TestNodeDTOConversionRoundTrip(t *testing.T) {
	dto := FlowNodeDTO{
		NodeKey:         "cond",
		Name:            "条件",
		Type:            model.FlowNodeTypeCondition,
		Sort:            2,
		ApproverType:    model.ApproverTypeUser,
		ApproverIDsJSON: []int64{1, 2},
		ConditionJSON:   &NodeCondition{Field: "amount", Op: "gte", Value: float64(10)},
		SettingsJSON:    &NodeSettings{TimeoutHours: 24, NextNodeKey: "a", ElseNodeKey: "e"},
	}
	m, err := nodeModelFromDTO(dto, 5)
	if err != nil {
		t.Fatalf("nodeModelFromDTO error = %v", err)
	}
	got, err := nodeDTOFromModel(&m)
	if err != nil {
		t.Fatalf("nodeDTOFromModel error = %v", err)
	}
	if got.NodeKey != dto.NodeKey || got.ConditionJSON == nil || got.ConditionJSON.Op != "gte" {
		t.Fatalf("round trip condition mismatch: %+v", got)
	}
	if got.SettingsJSON == nil || got.SettingsJSON.TimeoutHours != 24 || got.SettingsJSON.NextNodeKey != "a" {
		t.Fatalf("round trip settings mismatch: %+v", got.SettingsJSON)
	}
}

func TestPlanConditionFallbackNotNodeToFirst(t *testing.T) {
	makeNodes := func(defaultTarget string) []FlowNodeDTO {
		condProp := map[string]any{
			"groupConditions": []any{
				map[string]any{
					"groupId": "g1", "weight": 0, "condRelation": true, "targetNodeId": "high",
					"conditionList": []any{
						map[string]any{"field": "amount", "op": "gt", "value": float64(100)},
					},
				},
			},
		}
		if defaultTarget != "" {
			condProp["defaultTransitionNodeId"] = defaultTarget
		}
		return []FlowNodeDTO{
			{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
			{
				NodeKey: "cond", Name: "判断", Type: model.FlowNodeTypeCondition, Sort: 1,
				NodePropertyJSON: condProp,
				EdgeJSON:         map[string]any{"nodeTo": []any{"high", "low"}},
			},
			{NodeKey: "low", Name: "低额", Type: model.FlowNodeTypeApproval, Sort: 2, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{2}},
			{NodeKey: "high", Name: "高额", Type: model.FlowNodeTypeApproval, Sort: 3, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{1}},
			{NodeKey: "alt", Name: "默认分支", Type: model.FlowNodeTypeApproval, Sort: 4, ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{3}},
			{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 5},
		}
	}

	t.Run("no default falls back to sorted next not nodeTo first", func(t *testing.T) {
		plan, err := PlanFromStart(makeNodes(""), map[string]any{"amount": float64(50)})
		if err != nil {
			t.Fatalf("PlanFromStart error = %v", err)
		}
		if plan.Approval == nil || plan.Approval.NodeKey != "low" {
			t.Fatalf("approval = %+v, want low (sorted next), not nodeTo[0]=high", plan.Approval)
		}
	})

	t.Run("default branch wins when no group matches", func(t *testing.T) {
		plan, err := PlanFromStart(makeNodes("alt"), map[string]any{"amount": float64(50)})
		if err != nil {
			t.Fatalf("PlanFromStart error = %v", err)
		}
		if plan.Approval == nil || plan.Approval.NodeKey != "alt" {
			t.Fatalf("approval = %+v, want alt default branch", plan.Approval)
		}
	})

	t.Run("matched group wins over default", func(t *testing.T) {
		plan, err := PlanFromStart(makeNodes("alt"), map[string]any{"amount": float64(200)})
		if err != nil {
			t.Fatalf("PlanFromStart error = %v", err)
		}
		if plan.Approval == nil || plan.Approval.NodeKey != "high" {
			t.Fatalf("approval = %+v, want high", plan.Approval)
		}
	})
}

func TestResolveNodeApproversFormMembers(t *testing.T) {
	node := &FlowNodeDTO{
		NodeKey: "a", Name: "表单人员审批", Type: model.FlowNodeTypeApproval,
		NodePropertyJSON: map[string]any{
			"handlerType":        6,
			"formMemberFieldIds": []any{"members", "approver", "single"},
		},
	}
	record := map[string]any{
		"members": []any{
			map[string]any{"type": float64(1), "targetId": float64(7)},
			map[string]any{"type": float64(4), "targetId": float64(8)},
			float64(3),
			"9",
			map[string]any{"type": float64(1), "targetId": float64(7)},
		},
		"approver": `[{"id":11,"type":1},{"type":4,"id":12}]`,
		"single":   map[string]any{"type": float64(1), "value": "13"},
	}
	ids, err := resolveNodeApprovers(node, 100, 200, record, fakeApproverResolver{})
	if err != nil {
		t.Fatalf("resolveNodeApprovers error = %v", err)
	}
	want := []int64{3, 7, 9, 11, 13}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}

	if _, err := resolveNodeApprovers(node, 100, 200, map[string]any{}, fakeApproverResolver{}); !errors.Is(err, ErrNoApproverResolved) {
		t.Fatalf("empty form member error = %v, want ErrNoApproverResolved", err)
	}
	noFields := &FlowNodeDTO{
		NodeKey: "a", Type: model.FlowNodeTypeApproval,
		NodePropertyJSON: map[string]any{"handlerType": 6},
	}
	if _, err := resolveNodeApprovers(noFields, 100, 200, record, fakeApproverResolver{}); !errors.Is(err, ErrNodeApproverRequired) {
		t.Fatalf("missing form member field error = %v, want ErrNodeApproverRequired", err)
	}
}

func TestResolveNodeApproversDeptLeaderSources(t *testing.T) {
	resolver := fakeApproverResolver{
		leaders: map[int64]int64{7: 11, 8: 12, 9: 13},
	}
	nodeFor := func(sourceType int, extra map[string]any) *FlowNodeDTO {
		prop := map[string]any{"handlerType": 2, "deptSourceType": sourceType}
		for k, v := range extra {
			prop[k] = v
		}
		return &FlowNodeDTO{
			NodeKey: "a", Type: model.FlowNodeTypeApproval, ApproverType: model.ApproverTypeInitiatorDeptLeader,
			NodePropertyJSON: prop,
		}
	}

	t.Run("source 1 applicant dept", func(t *testing.T) {
		ids, err := resolveNodeApprovers(nodeFor(1, nil), 100, 9, nil, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 13 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 2 custom departments", func(t *testing.T) {
		node := nodeFor(2, map[string]any{"customDepts": []any{map[string]any{"deptId": float64(8)}}})
		ids, err := resolveNodeApprovers(node, 100, 7, nil, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 12 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 2 assignee dept fallback", func(t *testing.T) {
		node := nodeFor(2, map[string]any{
			"assigneeList": []any{map[string]any{"type": float64(4), "targetId": float64(9)}},
		})
		ids, err := resolveNodeApprovers(node, 100, 7, nil, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 13 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 3 form department field", func(t *testing.T) {
		node := nodeFor(3, map[string]any{"formDeptFieldId": "dept_field"})
		record := map[string]any{
			"dept_field": []any{map[string]any{"deptId": float64(8)}, float64(9)},
		}
		ids, err := resolveNodeApprovers(node, 100, 7, record, resolver)
		if err != nil || len(ids) != 2 || ids[0] != 12 || ids[1] != 13 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 3 form field suffix id", func(t *testing.T) {
		node := nodeFor(3, map[string]any{"formDeptFieldId": "dept_field"})
		ids, err := resolveNodeApprovers(node, 100, 7, map[string]any{"dept_field_id": float64(9)}, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 13 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 3 empty form field falls back applicant dept", func(t *testing.T) {
		node := nodeFor(3, map[string]any{"formDeptFieldId": "dept_field"})
		ids, err := resolveNodeApprovers(node, 100, 7, map[string]any{"dept_field": ""}, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 11 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("source 4 currently falls back applicant dept", func(t *testing.T) {
		ids, err := resolveNodeApprovers(nodeFor(4, nil), 100, 7, nil, resolver)
		if err != nil || len(ids) != 1 || ids[0] != 11 {
			t.Fatalf("ids = %v err = %v", ids, err)
		}
	})
	t.Run("missing dept leader", func(t *testing.T) {
		node := nodeFor(2, map[string]any{"customDepts": []any{map[string]any{"deptId": float64(99)}}})
		if _, err := resolveNodeApprovers(node, 100, 7, nil, resolver); !errors.Is(err, ErrDeptLeaderNotFound) {
			t.Fatalf("error = %v, want ErrDeptLeaderNotFound", err)
		}
	})
	t.Run("resolver error propagates", func(t *testing.T) {
		if _, err := resolveNodeApprovers(nodeFor(1, nil), 100, 7, nil, fakeApproverResolver{err: errors.New("db down")}); err == nil {
			t.Fatal("resolver error should propagate")
		}
	})
}

func TestResolveNodeApproversInitiator(t *testing.T) {
	node := &FlowNodeDTO{
		NodeKey: "a", Type: model.FlowNodeTypeApproval,
		NodePropertyJSON: map[string]any{"handlerType": 1},
	}
	ids, err := resolveNodeApprovers(node, 42, 7, nil, nil)
	if err != nil || len(ids) != 1 || ids[0] != 42 {
		t.Fatalf("ids = %v err = %v", ids, err)
	}
	if _, err := resolveNodeApprovers(node, 0, 7, nil, nil); !errors.Is(err, ErrNoApproverResolved) {
		t.Fatalf("missing applicant error = %v, want ErrNoApproverResolved", err)
	}
}

func TestValidateForPublishDynamicFormApprover(t *testing.T) {
	start := FlowNodeDTO{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart}
	end := FlowNodeDTO{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd}
	approval := FlowNodeDTO{
		NodeKey: "a", Name: "表单人员审批", Type: model.FlowNodeTypeApproval,
		ApproverType: model.ApproverTypeUser,
		NodePropertyJSON: map[string]any{
			"handlerType":        6,
			"formMemberFieldIds": []any{"approver_member"},
		},
	}
	if err := ValidateForPublish([]FlowNodeDTO{start, approval, end}); err != nil {
		t.Fatalf("dynamic form approver should publish: %v", err)
	}
	approval.NodePropertyJSON = map[string]any{"handlerType": 6}
	if err := ValidateForPublish([]FlowNodeDTO{start, approval, end}); !errors.Is(err, ErrNodeApproverRequired) {
		t.Fatalf("missing dynamic field error = %v, want ErrNodeApproverRequired", err)
	}
}
