package workflow

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func cloneFlowNodeForTest(node FlowNodeDTO) FlowNodeDTO {
	out := node
	if node.ApproverIDsJSON != nil {
		out.ApproverIDsJSON = append([]int64{}, node.ApproverIDsJSON...)
	}
	if node.ConditionJSON != nil {
		condition := *node.ConditionJSON
		condition.Value = cloneJSONValue(condition.Value)
		out.ConditionJSON = &condition
	}
	if node.SettingsJSON != nil {
		settings := copyNodeSettings(*node.SettingsJSON)
		out.SettingsJSON = &settings
	}
	if node.NodePropertyJSON != nil {
		out.NodePropertyJSON = cloneNodeMap(node.NodePropertyJSON)
	}
	if node.EdgeJSON != nil {
		out.EdgeJSON = cloneNodeMap(node.EdgeJSON)
	}
	return out
}

func canonicalNodeTextForTest(t *testing.T, nodes []FlowNodeDTO) string {
	t.Helper()
	text, err := canonicalFlowNodeContentText(nodes)
	if err != nil {
		t.Fatalf("canonicalFlowNodeContentText error = %v", err)
	}
	return text
}

func TestReconcileFlowNodeApprovalSettings(t *testing.T) {
	base := FlowNodeDTO{
		NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
		NodeTypeNum: FlowNodeTypeNumApproval, Sort: 1,
		SettingsJSON: &NodeSettings{AllowReject: boolPtr(true)},
		NodePropertyJSON: map[string]any{
			"handlerType":         1,
			"allowReject":         true,
			"fieldPrems":          []any{map[string]any{"fieldId": "reason", "perm": "E"}},
			"transitionLineShape": "straight",
		},
		EdgeJSON: map[string]any{
			"nodeTo":        []any{"end"},
			"nodeEdgeTypes": []any{"curve"},
			"nodeFrom":      "start",
		},
	}

	t.Run("settings allow_reject wins and syncs prop", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		next.SettingsJSON.AllowReject = boolPtr(false)
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile error = %v", err)
		}
		if got[0].SettingsJSON == nil || got[0].SettingsJSON.AllowReject == nil || *got[0].SettingsJSON.AllowReject {
			t.Fatalf("settings allow_reject = %+v, want false", got[0].SettingsJSON)
		}
		if allow, ok := boolOf(got[0].NodePropertyJSON["allowReject"]); !ok || allow {
			t.Fatalf("prop allowReject = %v, want false", got[0].NodePropertyJSON["allowReject"])
		}
		if _, exists := got[0].NodePropertyJSON["fieldPrems"]; !exists {
			t.Fatalf("fieldPrems lost: %+v", got[0].NodePropertyJSON)
		}
		if got[0].NodePropertyJSON["transitionLineShape"] != "straight" {
			t.Fatalf("transitionLineShape lost: %+v", got[0].NodePropertyJSON)
		}
		if _, exists := got[0].EdgeJSON["nodeEdgeTypes"]; !exists {
			t.Fatalf("edge metadata lost: %+v", got[0].EdgeJSON)
		}
	})

	t.Run("prop allowReject wins and syncs settings", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		next.NodePropertyJSON["allowReject"] = false
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile error = %v", err)
		}
		if got[0].SettingsJSON.AllowReject == nil || *got[0].SettingsJSON.AllowReject {
			t.Fatalf("settings allow_reject = %+v, want false", got[0].SettingsJSON)
		}
		if allow, _ := boolOf(got[0].NodePropertyJSON["allowReject"]); allow {
			t.Fatalf("prop allowReject = %v, want false", got[0].NodePropertyJSON["allowReject"])
		}
	})

	t.Run("settings timeout wins and prop timeout wins", func(t *testing.T) {
		old := cloneFlowNodeForTest(base)
		old.SettingsJSON.TimeoutHours = 12
		old.NodePropertyJSON["timeoutHours"] = 12

		fromSettings := cloneFlowNodeForTest(old)
		fromSettings.SettingsJSON.TimeoutHours = 18
		got, err := reconcileFlowNodes([]FlowNodeDTO{old}, []FlowNodeDTO{fromSettings})
		if err != nil {
			t.Fatalf("reconcile settings timeout error = %v", err)
		}
		if got[0].SettingsJSON.TimeoutHours != 18 || got[0].NodePropertyJSON["timeoutHours"] != 18 {
			t.Fatalf("settings timeout sync = settings:%+v prop:%v", got[0].SettingsJSON, got[0].NodePropertyJSON["timeoutHours"])
		}

		fromProp := cloneFlowNodeForTest(got[0])
		fromProp.NodePropertyJSON["timeoutHours"] = 24
		got, err = reconcileFlowNodes([]FlowNodeDTO{got[0]}, []FlowNodeDTO{fromProp})
		if err != nil {
			t.Fatalf("reconcile prop timeout error = %v", err)
		}
		if got[0].SettingsJSON.TimeoutHours != 24 || got[0].NodePropertyJSON["timeoutHours"] != 24 {
			t.Fatalf("prop timeout sync = settings:%+v prop:%v", got[0].SettingsJSON, got[0].NodePropertyJSON["timeoutHours"])
		}
	})

	t.Run("changed both sides conflict", func(t *testing.T) {
		old := cloneFlowNodeForTest(base)
		old.SettingsJSON.TimeoutHours = 12
		old.NodePropertyJSON["timeoutHours"] = 12
		next := cloneFlowNodeForTest(old)
		next.SettingsJSON.TimeoutHours = 6
		next.NodePropertyJSON["timeoutHours"] = 8
		if _, err := reconcileFlowNodes([]FlowNodeDTO{old}, []FlowNodeDTO{next}); !errors.Is(err, ErrNodeConfigConflict) {
			t.Fatalf("conflict error = %v, want ErrNodeConfigConflict", err)
		}
	})

	t.Run("unchanged node remains canonical", func(t *testing.T) {
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{cloneFlowNodeForTest(base)})
		if err != nil {
			t.Fatalf("reconcile unchanged error = %v", err)
		}
		if canonicalNodeTextForTest(t, got) != canonicalNodeTextForTest(t, []FlowNodeDTO{base}) {
			t.Fatalf("unchanged reconcile changed content:\n got=%s\nwant=%s", canonicalNodeTextForTest(t, got), canonicalNodeTextForTest(t, []FlowNodeDTO{base}))
		}
	})
}

func TestReconcileFlowNodeApproverConfig(t *testing.T) {
	old := FlowNodeDTO{
		NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
		NodeTypeNum: FlowNodeTypeNumApproval, Sort: 1,
		ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{5},
		NodePropertyJSON: map[string]any{
			"handlerType": 4,
			"assigneeList": []any{
				map[string]any{"type": float64(1), "targetId": float64(5), "name": "张三"},
			},
			"fieldPrems": []any{map[string]any{"fieldId": "reason", "perm": "R"}},
		},
	}

	t.Run("dto approver change syncs prop", func(t *testing.T) {
		next := cloneFlowNodeForTest(old)
		next.ApproverType = model.ApproverTypeRole
		next.ApproverIDsJSON = []int64{9}
		got, err := reconcileFlowNodes([]FlowNodeDTO{old}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile error = %v", err)
		}
		if got[0].ApproverType != model.ApproverTypeRole || len(got[0].ApproverIDsJSON) != 1 || got[0].ApproverIDsJSON[0] != 9 {
			t.Fatalf("dto approver = %s/%v", got[0].ApproverType, got[0].ApproverIDsJSON)
		}
		if ht, _ := intOf(got[0].NodePropertyJSON["handlerType"]); ht != 4 {
			t.Fatalf("handlerType = %v, want 4", got[0].NodePropertyJSON["handlerType"])
		}
		assignees := normalizeAssigneeSafe(got[0].NodePropertyJSON["assigneeList"])
		if len(assignees) != 1 || assignees[0]["type"] != 2 || assignees[0]["targetId"] != int64(9) {
			t.Fatalf("assigneeList = %+v, want role 9", got[0].NodePropertyJSON["assigneeList"])
		}
		if _, exists := got[0].NodePropertyJSON["fieldPrems"]; !exists {
			t.Fatalf("fieldPrems lost: %+v", got[0].NodePropertyJSON)
		}
	})

	t.Run("prop dynamic approver change syncs dto", func(t *testing.T) {
		dynamic := cloneFlowNodeForTest(old)
		dynamic.ApproverType = model.ApproverTypeUser
		dynamic.ApproverIDsJSON = nil
		dynamic.NodePropertyJSON = map[string]any{
			"handlerType":        6,
			"formMemberFieldIds": []any{"members"},
			"fieldPrems":         []any{},
		}
		next := cloneFlowNodeForTest(dynamic)
		next.NodePropertyJSON["formMemberFieldIds"] = []any{"members", "approver"}
		got, err := reconcileFlowNodes([]FlowNodeDTO{dynamic}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile dynamic error = %v", err)
		}
		if got[0].ApproverType != model.ApproverTypeUser || len(got[0].ApproverIDsJSON) != 0 {
			t.Fatalf("dynamic dto = %s/%v, want user/empty", got[0].ApproverType, got[0].ApproverIDsJSON)
		}
		if ht, _ := intOf(got[0].NodePropertyJSON["handlerType"]); ht != 6 {
			t.Fatalf("dynamic handlerType = %v, want 6", got[0].NodePropertyJSON["handlerType"])
		}
	})

	t.Run("both sides changed conflict", func(t *testing.T) {
		next := cloneFlowNodeForTest(old)
		next.ApproverType = model.ApproverTypeRole
		next.ApproverIDsJSON = []int64{9}
		next.NodePropertyJSON["assigneeList"] = []any{
			map[string]any{"type": float64(1), "targetId": float64(7)},
		}
		if _, err := reconcileFlowNodes([]FlowNodeDTO{old}, []FlowNodeDTO{next}); !errors.Is(err, ErrNodeConfigConflict) {
			t.Fatalf("conflict error = %v, want ErrNodeConfigConflict", err)
		}
	})
}

func TestReconcileFlowNodeConditionBranches(t *testing.T) {
	base := FlowNodeDTO{
		NodeKey: "cond", Name: "判断", Type: model.FlowNodeTypeCondition,
		NodeTypeNum: FlowNodeTypeNumCondition, Sort: 2,
		ConditionJSON: &NodeCondition{Field: "amount", Op: "gt", Value: float64(100)},
		SettingsJSON:  &NodeSettings{NextNodeKey: "high", ElseNodeKey: "alt"},
		NodePropertyJSON: map[string]any{
			"defaultTransitionNodeId":    "alt",
			"defaultTransitionLineShape": "straight",
			"fieldPrems":                 []any{map[string]any{"fieldId": "amount", "perm": "H"}},
			"groupConditions": []any{
				map[string]any{
					"groupId": "g1", "weight": 0, "condRelation": true, "targetNodeId": "high", "lineShape": "curve",
					"conditionList": []any{
						map[string]any{"field": "amount", "op": "gt", "value": float64(100)},
						map[string]any{"field": "level", "op": "eq", "value": "A"},
					},
				},
				map[string]any{
					"groupId": "g2", "weight": 1, "condRelation": true, "targetNodeId": "low",
					"conditionList": []any{
						map[string]any{"field": "amount", "op": "lte", "value": float64(100)},
					},
				},
			},
		},
		EdgeJSON: map[string]any{
			"nodeTo":          []any{"high", "low", "alt"},
			"nodeEdgeConfigs": []any{map[string]any{"color": "#1677ff"}},
		},
	}

	t.Run("settings next and else win and preserve branches", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		next.SettingsJSON.NextNodeKey = "high2"
		next.SettingsJSON.ElseNodeKey = "alt2"
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile condition settings error = %v", err)
		}
		groups := sortedConditionGroups(got[0].NodePropertyJSON)
		if len(groups) != 2 || firstString(groups[0], "targetNodeId") != "high2" ||
			firstString(groups[1], "targetNodeId") != "low" {
			t.Fatalf("groups = %+v, want targets high2/low", groups)
		}
		if groups[0]["lineShape"] != "curve" {
			t.Fatalf("group lineShape lost: %+v", groups[0])
		}
		if firstString(got[0].NodePropertyJSON, "defaultTransitionNodeId") != "alt2" {
			t.Fatalf("defaultTransitionNodeId = %v, want alt2", got[0].NodePropertyJSON["defaultTransitionNodeId"])
		}
		if got[0].SettingsJSON.NextNodeKey != "high2" || got[0].SettingsJSON.ElseNodeKey != "alt2" {
			t.Fatalf("settings = %+v", got[0].SettingsJSON)
		}
		wantTo := []string{"high2", "low", "alt2"}
		if gotTo := normalizeNodeToValue(got[0].EdgeJSON["nodeTo"]); !equalStringSlices(gotTo, wantTo) {
			t.Fatalf("edge nodeTo = %v, want %v", gotTo, wantTo)
		}
		if _, exists := got[0].EdgeJSON["nodeEdgeConfigs"]; !exists {
			t.Fatalf("edge configs lost: %+v", got[0].EdgeJSON)
		}
		if _, exists := got[0].NodePropertyJSON["fieldPrems"]; !exists {
			t.Fatalf("fieldPrems lost: %+v", got[0].NodePropertyJSON)
		}
	})

	t.Run("prop target and edge target sync settings", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		groups := normalizeGroupsSafe(next.NodePropertyJSON["groupConditions"])
		groups[0]["targetNodeId"] = "high3"
		next.NodePropertyJSON["groupConditions"] = groups
		next.EdgeJSON["nodeTo"] = []any{"high3", "low", "alt"}
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile condition prop error = %v", err)
		}
		if got[0].SettingsJSON.NextNodeKey != "high3" {
			t.Fatalf("settings next = %q, want high3", got[0].SettingsJSON.NextNodeKey)
		}
		if gotTo := normalizeNodeToValue(got[0].EdgeJSON["nodeTo"]); !equalStringSlices(gotTo, []string{"high3", "low", "alt"}) {
			t.Fatalf("edge nodeTo = %v", gotTo)
		}
	})

	t.Run("condition json change updates first condition only", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		next.ConditionJSON = &NodeCondition{Field: "count", Op: "gte", Value: float64(5)}
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile condition json error = %v", err)
		}
		groups := sortedConditionGroups(got[0].NodePropertyJSON)
		conditions := normalizeGroupsSafe(groups[0]["conditionList"])
		if len(conditions) != 2 {
			t.Fatalf("conditionList len = %d, want 2", len(conditions))
		}
		first := conditionFromMap(conditions[0])
		second := conditionFromMap(conditions[1])
		if first.Field != "count" || first.Op != "gte" || second.Field != "level" || second.Op != "eq" {
			t.Fatalf("conditions = %+v / %+v", first, second)
		}
		if got[0].ConditionJSON == nil || got[0].ConditionJSON.Field != "count" {
			t.Fatalf("dto condition = %+v", got[0].ConditionJSON)
		}
	})

	t.Run("condition conflict rejects save", func(t *testing.T) {
		next := cloneFlowNodeForTest(base)
		next.SettingsJSON.NextNodeKey = "high-settings"
		groups := normalizeGroupsSafe(next.NodePropertyJSON["groupConditions"])
		groups[0]["targetNodeId"] = "high-prop"
		next.NodePropertyJSON["groupConditions"] = groups
		if _, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{next}); !errors.Is(err, ErrNodeConfigConflict) {
			t.Fatalf("conflict error = %v, want ErrNodeConfigConflict", err)
		}
	})

	t.Run("unchanged condition remains canonical", func(t *testing.T) {
		got, err := reconcileFlowNodes([]FlowNodeDTO{base}, []FlowNodeDTO{cloneFlowNodeForTest(base)})
		if err != nil {
			t.Fatalf("reconcile unchanged condition error = %v", err)
		}
		if canonicalNodeTextForTest(t, got) != canonicalNodeTextForTest(t, []FlowNodeDTO{base}) {
			t.Fatalf("unchanged condition changed:\n got=%s\nwant=%s", canonicalNodeTextForTest(t, got), canonicalNodeTextForTest(t, []FlowNodeDTO{base}))
		}
	})

	t.Run("legacy prop condition_json reconciles with dto condition", func(t *testing.T) {
		legacy := FlowNodeDTO{
			NodeKey: "cond", Name: "判断", Type: model.FlowNodeTypeCondition,
			NodeTypeNum:   FlowNodeTypeNumCondition,
			Sort:          2,
			ConditionJSON: &NodeCondition{Field: "amount", Op: "gt", Value: float64(100)},
			SettingsJSON:  &NodeSettings{NextNodeKey: "high", ElseNodeKey: "low"},
			NodePropertyJSON: map[string]any{
				"condition_json": map[string]any{"field": "amount", "op": "gt", "value": float64(100)},
			},
			EdgeJSON: map[string]any{"nodeTo": []any{"high"}},
		}
		unchanged, err := reconcileFlowNodes([]FlowNodeDTO{legacy}, []FlowNodeDTO{cloneFlowNodeForTest(legacy)})
		if err != nil {
			t.Fatalf("reconcile unchanged legacy condition error = %v", err)
		}
		if _, exists := unchanged[0].NodePropertyJSON["groupConditions"]; exists {
			t.Fatalf("unchanged legacy condition added groupConditions: %+v", unchanged[0].NodePropertyJSON)
		}
		if canonicalNodeTextForTest(t, unchanged) != canonicalNodeTextForTest(t, []FlowNodeDTO{legacy}) {
			t.Fatalf("unchanged legacy condition changed:\n got=%s\nwant=%s", canonicalNodeTextForTest(t, unchanged), canonicalNodeTextForTest(t, []FlowNodeDTO{legacy}))
		}

		next := cloneFlowNodeForTest(legacy)
		next.NodePropertyJSON["condition_json"] = map[string]any{"field": "amount", "op": "gt", "value": float64(500)}
		got, err := reconcileFlowNodes([]FlowNodeDTO{legacy}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile legacy condition prop error = %v", err)
		}
		if got[0].ConditionJSON == nil || got[0].ConditionJSON.Value != float64(500) {
			t.Fatalf("dto condition = %+v, want value 500", got[0].ConditionJSON)
		}
		if propCond, ok := asMap(got[0].NodePropertyJSON["condition_json"]); !ok || conditionFromMap(propCond).Value != float64(500) {
			t.Fatalf("prop condition_json = %+v, want value 500", got[0].NodePropertyJSON["condition_json"])
		}

		next = cloneFlowNodeForTest(legacy)
		next.ConditionJSON = &NodeCondition{Field: "amount", Op: "gt", Value: float64(900)}
		got, err = reconcileFlowNodes([]FlowNodeDTO{legacy}, []FlowNodeDTO{next})
		if err != nil {
			t.Fatalf("reconcile legacy condition dto error = %v", err)
		}
		if propCond, ok := asMap(got[0].NodePropertyJSON["condition_json"]); !ok || conditionFromMap(propCond).Value != float64(900) {
			t.Fatalf("prop condition_json = %+v, want value 900", got[0].NodePropertyJSON["condition_json"])
		}

		conflict := cloneFlowNodeForTest(legacy)
		conflict.ConditionJSON = &NodeCondition{Field: "amount", Op: "gt", Value: float64(900)}
		conflict.NodePropertyJSON["condition_json"] = map[string]any{"field": "amount", "op": "gt", "value": float64(300)}
		if _, err := reconcileFlowNodes([]FlowNodeDTO{legacy}, []FlowNodeDTO{conflict}); !errors.Is(err, ErrNodeConfigConflict) {
			t.Fatalf("legacy conflict error = %v, want ErrNodeConfigConflict", err)
		}
	})
}

func TestReconcileFlowNodeCCAssigneeAliases(t *testing.T) {
	old := FlowNodeDTO{
		NodeKey: "cc", Name: "抄送", Type: model.FlowNodeTypeCC,
		NodeTypeNum: FlowNodeTypeNumCC, Sort: 2,
		ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{5},
		NodePropertyJSON: map[string]any{
			"copyerAssigneeList": []any{map[string]any{"type": float64(1), "targetId": float64(5)}},
		},
	}
	next := cloneFlowNodeForTest(old)
	next.ApproverType = model.ApproverTypeRole
	next.ApproverIDsJSON = []int64{9}
	got, err := reconcileFlowNodes([]FlowNodeDTO{old}, []FlowNodeDTO{next})
	if err != nil {
		t.Fatalf("reconcile cc error = %v", err)
	}
	for _, key := range []string{"assigneeList", "copyerAssigneeList"} {
		list := normalizeAssigneeSafe(got[0].NodePropertyJSON[key])
		if len(list) != 1 || list[0]["type"] != 2 || list[0]["targetId"] != int64(9) {
			t.Fatalf("%s = %+v, want role 9", key, got[0].NodePropertyJSON[key])
		}
	}
}

func TestFlowJSONFromNodesUsesSettingsWithoutDroppingRichConfig(t *testing.T) {
	allow := false
	nodes := []FlowNodeDTO{
		{NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0, SettingsJSON: &NodeSettings{NextNodeKey: "approval"}},
		{
			NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1,
			ApproverType: model.ApproverTypeUser,
			SettingsJSON: &NodeSettings{AllowReject: &allow, TimeoutHours: 12, NextNodeKey: "end"},
			NodePropertyJSON: map[string]any{
				"handlerType":        6,
				"formMemberFieldIds": []any{"members"},
				"allowReject":        true,
				"timeoutHours":       24,
				"fieldPrems":         []any{map[string]any{"fieldId": "reason", "perm": "R"}},
			},
			EdgeJSON: map[string]any{"nodeTo": []any{"end"}},
		},
		{NodeKey: "end", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 2},
	}
	flow := normalizeFlowJSONForOutput(flowJSONFromNodes(nodes))
	var approval map[string]any
	for _, node := range flow {
		if firstString(node, "nodeId") == "approval" {
			approval = node
		}
	}
	if approval == nil {
		t.Fatalf("approval node missing: %+v", flow)
	}
	prop := flowNodePropertyOf(approval)
	if allow, ok := boolOf(prop["allowReject"]); !ok || allow {
		t.Fatalf("allowReject = %v, want false", prop["allowReject"])
	}
	if timeout, _ := intOf(prop["timeoutHours"]); timeout != 12 {
		t.Fatalf("timeoutHours = %v, want 12", prop["timeoutHours"])
	}
	if ht, _ := intOf(prop["handlerType"]); ht != 6 {
		t.Fatalf("handlerType = %v, want 6", prop["handlerType"])
	}
	if _, exists := prop["fieldPrems"]; !exists {
		t.Fatalf("fieldPrems lost: %+v", prop)
	}
}

func TestMergeFlowJSONMetadata(t *testing.T) {
	derived := []map[string]any{{
		"nodeId": "approval", "nodeType": 4, "nodeName": "审批-新",
		"nodeProperty": map[string]any{"allowReject": false},
	}}
	old := []map[string]any{{
		"nodeId": "approval", "nodeType": 4, "nodeName": "审批-旧",
		"nodeDisplayName": "审批-旧", "nodeX": float64(56), "nodeY": float64(196),
		"nodeFrom": "start",
	}}
	merged := mergeFlowJSONMetadata(derived, old)
	if len(merged) != 1 {
		t.Fatalf("merged len = %d, want 1", len(merged))
	}
	if firstString(merged[0], "nodeName") != "审批-新" {
		t.Fatalf("nodeName = %v, want 审批-新", merged[0]["nodeName"])
	}
	if firstString(merged[0], "nodeDisplayName") != "审批-旧" ||
		merged[0]["nodeX"] != float64(56) || merged[0]["nodeY"] != float64(196) {
		t.Fatalf("canvas metadata lost: %+v", merged[0])
	}
}
