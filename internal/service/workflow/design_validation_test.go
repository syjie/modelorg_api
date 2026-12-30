package workflow

import (
	"encoding/json"
	"testing"

	"modelorg-api/internal/design"
	"modelorg-api/internal/rules"
)

func TestCollectFlowIssuesReportsIndependentProblems(t *testing.T) {
	nodes := []map[string]any{
		{
			"nodeId":   "start",
			"nodeType": FlowNodeTypeNumStart,
			"nodeName": "发起",
			"nodeTo":   []any{"condition"},
		},
		{
			"nodeId":   "condition",
			"nodeType": FlowNodeTypeNumCondition,
			"nodeName": "金额判断",
			"nodeTo":   []any{"approval", "end"},
			"nodeProperty": map[string]any{
				"groupConditions": []any{
					map[string]any{
						"conditionList": []any{
							map[string]any{"field": "amount", "op": "gt", "value": 5000},
						},
						"targetNodeId": "approval",
					},
					map[string]any{
						"conditionList": []any{
							map[string]any{"field": "amount", "op": "gte", "value": 4000},
						},
						"targetNodeId": "end",
					},
				},
			},
		},
		{
			"nodeId":       "approval",
			"nodeType":     FlowNodeTypeNumApproval,
			"nodeName":     "复核",
			"nodeTo":       []any{"end"},
			"nodeProperty": map[string]any{"handlerType": 4},
		},
		{
			"nodeId":   "end",
			"nodeType": FlowNodeTypeNumEnd,
			"nodeName": "结束",
			"nodeTo":   []any{},
		},
	}
	issues := collectFlowIssues(nodes, map[string]string{"amount": "number"})
	want := map[string]bool{
		"condition.default_missing":  false,
		"approval.assignee_missing":  false,
		"condition.possibly_overlap": false,
	}
	for _, issue := range issues {
		if _, tracked := want[issue.Rule]; tracked {
			want[issue.Rule] = true
		}
		if issue.Rule == "approval.assignee_missing" &&
			issue.Path != "flow_json[2].nodeProperty.assigneeList" {
			t.Fatalf("approval path is not precise: %+v", issue)
		}
	}
	for rule, found := range want {
		if !found {
			t.Fatalf("missing independent issue %s in %+v", rule, issues)
		}
	}
	result := design.NormalizeResult(issues)
	if result.Valid || result.Counts[design.SeverityError] < 2 ||
		result.Counts[design.SeverityWarning] < 1 {
		t.Fatalf("unexpected result counts: %+v", result)
	}
}

func TestPreviewReadableRulesDropsHiddenSourcesAndTargets(t *testing.T) {
	ruleList := []rules.Rule{
		{
			ID: "visible",
			When: rules.Condition{
				Field: "amount", Op: "gt", Value: 1,
			},
			Then: []rules.Action{{Target: "amount", Action: rules.ActionReadonly}},
		},
		{
			ID: "hidden-source",
			When: rules.Condition{
				Field: "secret", Op: "eq", Value: "vip",
			},
			Then: []rules.Action{{Target: "amount", Action: rules.ActionSet, Value: 9}},
		},
		{
			ID: "hidden-target",
			When: rules.Condition{
				Field: "amount", Op: "gt", Value: 1,
			},
			Then: []rules.Action{{Target: "secret", Action: rules.ActionVisible, Value: true}},
		},
		{
			ID: "hidden-lookup-source",
			When: rules.Condition{
				Field: "amount", Op: "gt", Value: 1,
			},
			Then: []rules.Action{{
				Target: "amount", Action: rules.ActionFillLookup,
				LookupField: "target_id", SourceField: "secret",
			}},
		},
	}
	base := map[string]rules.State{
		"amount":    {Visible: true, Readonly: false},
		"target_id": {Visible: true, Readonly: false},
		"secret":    {Visible: false, Readonly: true},
	}
	lookupPolicies := map[string]map[string]bool{
		"target_id": {"id": true, "secret": false},
	}
	filtered := previewReadableRules(ruleList, base, lookupPolicies)
	if len(filtered) != 1 || filtered[0].ID != "visible" {
		t.Fatalf("filtered rules = %#v, want only visible rule", filtered)
	}
}

func TestFindFlowCycleReturnsFullPath(t *testing.T) {
	nodes := []map[string]any{
		{"nodeId": "a", "nodeTo": []any{"b"}},
		{"nodeId": "b", "nodeTo": []any{"c"}},
		{"nodeId": "c", "nodeTo": []any{"a"}},
	}
	cycle := findFlowCycle(nodes)
	if len(cycle) != 4 || cycle[0] != "a" || cycle[len(cycle)-1] != "a" {
		t.Fatalf("cycle = %v, want a -> b -> c -> a", cycle)
	}
}

func TestConditionOverlapIssuesSupportsEnumsAndNull(t *testing.T) {
	groups := []any{
		map[string]any{"conditionList": []any{
			map[string]any{"field": "category", "op": "in", "value": []any{"a", "b"}},
		}},
		map[string]any{"conditionList": []any{
			map[string]any{"field": "category", "op": "eq", "value": "b"},
		}},
		map[string]any{"conditionList": []any{
			map[string]any{"field": "note", "op": "empty"},
		}},
		map[string]any{"conditionList": []any{
			map[string]any{"field": "note", "op": "empty"},
		}},
	}
	issues := conditionOverlapIssues("condition", groups)
	enumFound := false
	nullFound := false
	for _, issue := range issues {
		if issue.Field == "category" {
			enumFound = true
		}
		if issue.Field == "note" {
			nullFound = true
		}
	}
	if !enumFound || !nullFound {
		t.Fatalf("expected enum and null overlaps, got %+v", issues)
	}
}

func TestConditionOverlapIssuesDoesNotReportDisjointRanges(t *testing.T) {
	groups := []any{
		map[string]any{"conditionList": []any{
			map[string]any{"field": "amount", "op": "gt", "value": 10},
			map[string]any{"field": "amount", "op": "lte", "value": 20},
		}},
		map[string]any{"conditionList": []any{
			map[string]any{"field": "amount", "op": "gt", "value": 20},
		}},
	}
	if issues := conditionOverlapIssues("condition", groups); len(issues) != 0 {
		t.Fatalf("disjoint ranges reported as overlapping: %+v", issues)
	}
}

func TestConditionOverlapIssuesKeepsLargeIntegerRangesExact(t *testing.T) {
	groups := []any{
		map[string]any{"conditionList": []any{
			map[string]any{"field": "amount", "op": "gte", "value": json.Number("9007199254740993")},
		}},
		map[string]any{"conditionList": []any{
			map[string]any{"field": "amount", "op": "lte", "value": json.Number("9007199254740992")},
		}},
	}
	if issues := conditionOverlapIssues("condition", groups); len(issues) != 0 {
		t.Fatalf("exact disjoint ranges reported as overlapping: %+v", issues)
	}
}

func TestCollectFlowIssuesRejectsInvalidNodeMetadataAndUnreachableNode(t *testing.T) {
	nodes := []map[string]any{
		{
			"nodeId":   "start",
			"nodeType": FlowNodeTypeNumStart,
			"nodeTo":   []any{"condition"},
		},
		{
			"nodeId":   "condition",
			"nodeType": FlowNodeTypeNumCondition,
			"nodeTo":   []any{"end"},
			"nodeProperty": map[string]any{
				"defaultTransitionNodeId": "end",
				"fieldPrems":              "invalid",
				"groupConditions": []any{
					map[string]any{
						"conditionList": []any{},
					},
				},
			},
		},
		{
			"nodeId":   "end",
			"nodeType": FlowNodeTypeNumEnd,
			"nodeTo":   []any{},
		},
		{
			"nodeId":   "orphan",
			"nodeType": 999,
		},
	}
	issues := collectFlowIssues(nodes, map[string]string{})
	want := map[string]bool{
		"node.type_invalid":             false,
		"node.field_permission_invalid": false,
		"condition.target_missing":      false,
		"flow.node_unreachable":         false,
	}
	for _, issue := range issues {
		if _, tracked := want[issue.Rule]; tracked {
			want[issue.Rule] = true
			if issue.Rule == "flow.node_unreachable" && issue.Severity != design.SeverityError {
				t.Fatalf("unreachable node must be an error: %+v", issue)
			}
		}
	}
	for rule, found := range want {
		if !found {
			t.Fatalf("missing issue %s in %+v", rule, issues)
		}
	}
}

func TestCollectFlowIssuesSkipsFieldChecksWhenFormStructureIsBroken(t *testing.T) {
	nodes := []map[string]any{
		{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []any{"condition"}},
		{
			"nodeId": "condition", "nodeType": FlowNodeTypeNumCondition,
			"nodeTo": []any{"end"},
			"nodeProperty": map[string]any{"groupConditions": []any{
				map[string]any{
					"conditionList": []any{map[string]any{"field": "amount", "op": "gt", "value": 1}},
					"targetNodeId":  "end",
				},
			}},
		},
		{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
	}
	issues := collectFlowIssues(nodes, nil)
	for _, issue := range issues {
		if issue.Rule == "condition.field_invalid" ||
			issue.Rule == "node.field_permission_field_invalid" {
			t.Fatalf("field-dependent issue leaked after form parse failure: %+v", issue)
		}
	}
}

func TestFlowDataFlowIssuesFindUnassignedRequiredFieldAndUnsafeReads(t *testing.T) {
	nodes := []map[string]any{
		{
			"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []any{"review"},
			"nodeProperty": map[string]any{"fieldPrems": []any{
				map[string]any{"fieldId": "price", "perm": "E"},
			}},
		},
		{
			"nodeId": "review", "nodeType": FlowNodeTypeNumApproval, "nodeTo": []any{"end"},
			"nodeProperty": map[string]any{
				"formMemberFieldIds": []any{"reviewer"},
				"fieldPrems": []any{
					map[string]any{"fieldId": "price", "perm": "R"},
					map[string]any{"fieldId": "note", "perm": "R"},
				},
			},
		},
		{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
	}
	specs := []FormFieldSpec{
		{Field: "price", Validate: map[string]any{"required": true}},
		{Field: "note", Validate: map[string]any{"required": true}},
		{Field: "reviewer", Validate: map[string]any{"required": true}},
	}
	issues := collectFlowDataFlowIssues(nodes, specs)
	rules := map[string]string{}
	for _, issue := range issues {
		rules[issue.Rule+":"+issue.Field] = issue.Severity
	}
	if rules["field.required_without_assignment:note"] != "error" {
		t.Fatalf("missing required assignment error: %+v", issues)
	}
	if rules["approver.depends_on_unfilled_field:reviewer"] != "warning" {
		t.Fatalf("missing approver dependency warning: %+v", issues)
	}
}

func TestFlowDataFlowIssuesTreatUnconfiguredStartPermissionsAsEditable(
	t *testing.T,
) {
	nodes := []map[string]any{
		{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []any{"review"}},
		{
			"nodeId": "review", "nodeType": FlowNodeTypeNumApproval, "nodeTo": []any{"end"},
			"nodeProperty": map[string]any{"fieldPrems": []any{
				map[string]any{"fieldId": "note", "perm": "R"},
			}},
		},
		{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
	}
	specs := []FormFieldSpec{{
		Field: "note", Validate: map[string]any{"required": true},
	}}
	for _, issue := range collectFlowDataFlowIssues(nodes, specs, 9) {
		if issue.Rule == "field.required_without_assignment" {
			t.Fatalf("start node without fieldPrems must remain editable: %+v", issue)
		}
	}
}

func TestFlowDataFlowIssuesRecognizeOnlyCurrentRecordUpdateWrites(t *testing.T) {
	updateNodes := func(targetEntityID int, recordRef string) []map[string]any {
		return []map[string]any{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []any{"update"},
				"nodeProperty": map[string]any{"fieldPrems": []any{
					map[string]any{"fieldId": "note", "perm": "R"},
				}},
			},
			{
				"nodeId": "update", "nodeType": FlowNodeTypeNumUpdate,
				"nodeTo": []any{"end"},
				"nodeProperty": map[string]any{"updateConfig": map[string]any{
					"target_entity_id": targetEntityID,
					"record_ref":       recordRef,
					"mapping": []any{map[string]any{
						"source":  map[string]any{"kind": "constant", "value": "done"},
						"target":  "note",
						"missing": "keep",
					}},
				}},
			},
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		}
	}
	specs := []FormFieldSpec{{
		Field: "note", Validate: map[string]any{"required": true},
	}}
	if issues := collectFlowDataFlowIssues(updateNodes(9, "current"), specs, 9); len(issues) != 0 {
		t.Fatalf("current-record update should satisfy required assignment: %+v", issues)
	}
	for _, nodes := range [][]map[string]any{
		updateNodes(10, "current"),
		updateNodes(9, "field:parent"),
	} {
		found := false
		for _, issue := range collectFlowDataFlowIssues(nodes, specs, 9) {
			if issue.Rule == "field.required_without_assignment" {
				found = true
			}
		}
		if !found {
			t.Fatal("non-current-record update write must not satisfy this form")
		}
	}
}

func TestFlowDataFlowIssuesDoNotCountEmptyFixedDefaultAsAssigned(t *testing.T) {
	nodes := []map[string]any{
		{
			"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []any{"end"},
			"nodeProperty": map[string]any{"fieldPrems": []any{
				map[string]any{"fieldId": "note", "perm": "R"},
			}},
		},
		{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
	}
	specs := []FormFieldSpec{{
		Field:            "note",
		DefaultSource:    "fixed",
		DefaultSourceSet: true,
		Props:            map[string]any{"customDefaultValue": ""},
		Validate:         map[string]any{"required": true},
	}}
	for _, issue := range collectFlowDataFlowIssues(nodes, specs, 9) {
		if issue.Rule == "field.required_without_assignment" {
			return
		}
	}
	t.Fatal("empty fixed default must not satisfy a required field")
}
