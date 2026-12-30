package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func asFlowValidationError(t *testing.T, err error) *FlowValidationError {
	t.Helper()
	var validationErr *FlowValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v (%T), want *FlowValidationError", err, err)
	}
	return validationErr
}

func validationNodeIDs(nodes []FlowValidationNode) []string {
	out := make([]string, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, node.NodeID)
	}
	return out
}

func TestNormalizeFlowJSON(t *testing.T) {
	raw := `[
		{"nodeId":"start","nodeType":"start","nodeName":"发起人","nodeTo":["approval_1"]},
		{"nodeId":"approval_1","nodeType":4,"nodeName":"审批","nodeTo":["end"],"nodeX":120,"nodeY":80,
		 "nodeProperty":{
			"handlerType":4,
			"assigneeList":[{"type":1,"targetId":"5","name":"张三"}],
			"fieldPrems":[{"fieldId":"amount","hidden":true},{"fieldId":"note","editable":true}],
			"customField":"keep-me"
		 }},
		{"nodeId":"end","nodeType":"end","nodeName":"结束"}
	]`
	nodes, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("nodes len = %d, want 3", len(nodes))
	}
	if nodes[0]["nodeType"] != FlowNodeTypeNumStart || nodes[1]["nodeType"] != FlowNodeTypeNumApproval ||
		nodes[2]["nodeType"] != FlowNodeTypeNumEnd {
		t.Fatalf("node types = %v/%v/%v", nodes[0]["nodeType"], nodes[1]["nodeType"], nodes[2]["nodeType"])
	}
	if nodes[1]["nodeX"] != json.Number("120") || nodes[1]["nodeY"] != json.Number("80") {
		t.Fatalf("node layout lost: %+v", nodes[1])
	}
	prop, _ := asMap(nodes[1]["nodeProperty"])
	if prop["customField"] != "keep-me" {
		t.Fatalf("unknown property lost: %+v", prop)
	}
	assignees, _ := asSlice(prop["assigneeList"])
	if len(assignees) != 1 {
		t.Fatalf("assignees = %+v", prop["assigneeList"])
	}
	assignee, _ := asMap(assignees[0])
	if assignee["targetId"] != int64(5) || assignee["type"] != 1 || assignee["name"] != "张三" {
		t.Fatalf("assignee = %+v", assignee)
	}
	perms, _ := asSlice(prop["fieldPrems"])
	if len(perms) != 2 {
		t.Fatalf("fieldPrems = %+v", prop["fieldPrems"])
	}
	perm0, _ := asMap(perms[0])
	perm1, _ := asMap(perms[1])
	if perm0["perm"] != "H" || perm0["hidden"] != true || perm0["editable"] != false {
		t.Fatalf("hidden perm = %+v", perm0)
	}
	if perm1["perm"] != "E" || perm1["hidden"] != false || perm1["editable"] != true {
		t.Fatalf("editable perm = %+v", perm1)
	}
}

func TestNormalizeFlowJSONFieldPermissionAllowCreate(t *testing.T) {
	raw := []map[string]any{{
		"nodeId": "approval", "nodeType": FlowNodeTypeNumApproval,
		"nodeName": "审批", "nodeTo": []string{"end"},
		"nodeProperty": map[string]any{
			"fieldPrems": []any{
				map[string]any{"fieldId": "amount", "perm": "E", "allowCreate": true},
				map[string]any{"fieldId": "reason", "perm": "R", "allow_create": false},
				map[string]any{"fieldId": "memo", "perm": "H"},
			},
		},
	}}
	nodes, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	prop, ok := asMap(nodes[0]["nodeProperty"])
	if !ok {
		t.Fatalf("nodeProperty = %+v", nodes[0]["nodeProperty"])
	}
	perms, _ := asSlice(prop["fieldPrems"])
	if len(perms) != 3 {
		t.Fatalf("fieldPrems = %+v", perms)
	}
	for index, expected := range []map[string]any{
		{"fieldId": "amount", "perm": "E", "allowCreate": true},
		{"fieldId": "reason", "perm": "R", "allowCreate": false},
		{"fieldId": "memo", "perm": "H"},
	} {
		item, _ := asMap(perms[index])
		for key, value := range expected {
			if item[key] != value {
				t.Fatalf("permission[%d].%s = %#v, want %#v: %+v", index, key, item[key], value, item)
			}
		}
		if _, exists := item["allow_create"]; exists {
			t.Fatalf("legacy allow_create survived normalization: %+v", item)
		}
	}
}

func TestNormalizeFlowJSONSanitizesExternalRequestConfig(t *testing.T) {
	raw := []map[string]any{{
		"nodeId":   "external",
		"nodeType": FlowNodeTypeNumExternal,
		"nodeTo":   []string{"end"},
		"nodeProperty": map[string]any{
			"credential":  "Bearer top-secret",
			"requestBody": map[string]any{"raw": "top-body"},
			"external_request_config": map[string]any{
				"connection_id":        int64(3),
				"operation_id":         int64(31),
				"timeout_seconds":      9,
				"failure_mode":         "route",
				"failure_next_node_id": "end",
				"credential":           "Bearer nested-secret",
				"requestBody":          map[string]any{"raw": "nested-body"},
				"responseBody":         map[string]any{"raw": "nested-response"},
				"request_mapping": []any{map[string]any{
					"target":     "payload",
					"type":       "string",
					"missing":    "default",
					"default":    "x",
					"credential": "Bearer mapping-secret",
					"source": map[string]any{
						"kind":       "field",
						"field":      "memo",
						"credential": "Bearer source-secret",
						"extra":      "drop",
					},
				}},
				"response_mapping": []any{map[string]any{
					"source":       "result.invoice_no",
					"target":       "invoice_no",
					"missing":      "skip",
					"responseBody": "drop-me",
				}},
			},
		},
	}}
	nodes, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	prop, ok := asMap(nodes[0]["nodeProperty"])
	if !ok {
		t.Fatalf("node property = %+v", nodes[0]["nodeProperty"])
	}
	for _, key := range []string{"credential", "requestBody", "responseBody"} {
		if _, exists := prop[key]; exists {
			t.Fatalf("top-level sensitive key %s survived: %+v", key, prop)
		}
	}
	config, ok := asMap(prop["externalRequestConfig"])
	if !ok {
		t.Fatalf("normalized externalRequestConfig = %+v", prop)
	}
	if id, parsed := int64Of(config["connectionId"]); !parsed || id != 3 {
		t.Fatalf("connectionId = %+v", config["connectionId"])
	}
	if mode := firstString(config, "failureMode"); mode != "route" {
		t.Fatalf("failureMode = %q", mode)
	}
	encoded, err := json.Marshal(prop)
	if err != nil {
		t.Fatalf("marshal property: %v", err)
	}
	text := string(encoded)
	for _, banned := range []string{
		"credential", "requestBody", "responseBody",
		"top-secret", "nested-secret", "nested-body", "nested-response",
		"mapping-secret", "source-secret", "drop-me", "external_request_config",
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("property retained %q: %s", banned, text)
		}
	}
	for _, required := range []string{
		`"externalRequestConfig"`, `"connectionId"`, `"operationId"`,
		`"requestMapping"`, `"responseMapping"`, `"failureNextNodeId"`,
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("property missing %s: %s", required, text)
		}
	}
}

func TestFlowNodeSanitizationCoversNestedFieldsEdgesAndEmptyProperties(t *testing.T) {
	raw := []map[string]any{{
		"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
		"nodeTo":     []string{"end"},
		"credential": "top-node-secret",
		"nodeProperty": map[string]any{
			"credential": "property-secret",
			"fieldPrems": []any{map[string]any{
				"fieldId": "memo", "perm": "E",
				"credential": "permission-secret",
			}},
			"externalRequestConfig": map[string]any{
				"connectionId": 1,
				"operationId":  2,
				"requestMapping": []any{map[string]any{
					"target": "payload",
					"source": map[string]any{
						"kind": "literal",
						"value": map[string]any{
							"credential": "literal-secret",
						},
					},
					"missing": "default",
					"default": map[string]any{
						"requestBody": "default-secret",
					},
				}},
			},
		},
	}}
	nodes, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	encoded, err := json.Marshal(nodes)
	if err != nil {
		t.Fatalf("marshal flow: %v", err)
	}
	for _, secret := range []string{
		"top-node-secret", "property-secret", "permission-secret",
		"literal-secret", "default-secret", "credential", "requestBody",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("flow retained %q: %s", secret, encoded)
		}
	}

	onlySensitive, err := normalizeFlowJSON([]map[string]any{{
		"nodeId": "approval", "nodeType": FlowNodeTypeNumApproval,
		"nodeTo": []string{"end"}, "credential": "top-only-secret",
		"nodeProperty": map[string]any{
			"requestBody": map[string]any{"raw": "only-body-secret"},
		},
	}})
	if err != nil {
		t.Fatalf("normalize only sensitive: %v", err)
	}
	encoded, err = json.Marshal(onlySensitive)
	if err != nil {
		t.Fatalf("marshal only sensitive nodes: %v", err)
	}
	for _, secret := range []string{
		"top-only-secret", "only-body-secret", "requestBody",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("empty cleaned property retained %q: %s", secret, encoded)
		}
	}
	prop, _ := asMap(onlySensitive[0]["nodeProperty"])
	if len(prop) != 0 {
		t.Fatalf("only sensitive nodeProperty = %+v", onlySensitive[0]["nodeProperty"])
	}

	normalizedDTOs, err := normalizeNodes([]FlowNodeDTO{{
		NodeKey: "external", Name: "外部请求",
		Type:        model.FlowNodeTypeExternal,
		NodeTypeNum: FlowNodeTypeNumExternal,
		NodePropertyJSON: map[string]any{
			"fieldPrems": []any{map[string]any{
				"fieldId": "memo", "perm": "E",
				"responseBody": "field-response-secret",
			}},
			"credential": "dto-credential-secret",
		},
		EdgeJSON: map[string]any{
			"nodeTo":      []string{"end"},
			"credential":  "edge-credential-secret",
			"requestBody": "edge-request-secret",
		},
	}})
	if err != nil {
		t.Fatalf("normalizeNodes error = %v", err)
	}
	encoded, err = json.Marshal(normalizedDTOs)
	if err != nil {
		t.Fatalf("marshal normalized DTOs: %v", err)
	}
	for _, secret := range []string{
		"field-response-secret", "dto-credential-secret",
		"edge-credential-secret", "edge-request-secret",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("normalized DTO retained %q: %s", secret, encoded)
		}
	}
}

func TestNormalizeFlowJSONAutoEndAndConditionDefault(t *testing.T) {
	raw := []map[string]any{
		{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"c"}},
		{
			"nodeId": "c", "nodeType": 3, "nodeName": "判断",
			"nodeProperty": map[string]any{
				"groupConditions": []any{
					map[string]any{
						"groupId": "g1", "weight": 1, "condRelation": true, "targetNodeId": "a",
						"conditionList": []any{
							map[string]any{"field": "amount", "op": ">", "value": float64(100)},
						},
					},
				},
			},
		},
		{"nodeId": "a", "nodeType": 4, "nodeName": "审批", "nodeProperty": map[string]any{"handlerType": 1}},
	}
	nodes, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	if len(nodes) != 4 || nodes[3]["nodeId"] != "end" || nodes[3]["nodeType"] != FlowNodeTypeNumEnd {
		t.Fatalf("auto end node mismatch: %+v", nodes)
	}
	if got := normalizeNodeToValue(nodes[0]["nodeTo"]); len(got) != 1 || got[0] != "c" {
		t.Fatalf("start nodeTo = %v, want [c]", got)
	}
	cProp, _ := asMap(nodes[1]["nodeProperty"])
	if cProp["defaultTransitionNodeId"] != "end" {
		t.Fatalf("condition default = %+v", cProp)
	}
	if got := normalizeNodeToValue(nodes[1]["nodeTo"]); len(got) != 2 || got[0] != "a" || got[1] != "end" {
		t.Fatalf("condition nodeTo = %v, want [a end]", got)
	}
	groups, _ := asSlice(cProp["groupConditions"])
	group, _ := asMap(groups[0])
	conditions, _ := asSlice(group["conditionList"])
	cond, _ := asMap(conditions[0])
	if cond["op"] != "gt" || cond["field"] != "amount" {
		t.Fatalf("condition normalized = %+v", cond)
	}
	if got := normalizeNodeToValue(nodes[2]["nodeTo"]); len(got) != 1 || got[0] != "end" {
		t.Fatalf("approval nodeTo = %v, want [end]", got)
	}
	fieldTypes := map[string]string{"amount": "number"}
	if err := validateFlowJSONForPublish(nodes, fieldTypes); err != nil {
		t.Fatalf("normalized auto-end flow should publish: %v", err)
	}
}

func TestNormalizeFlowJSONErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  any
		want error
	}{
		{name: "not array", raw: map[string]any{"x": 1}, want: ErrFlowJSONInvalid},
		{name: "bad json string", raw: "{", want: ErrFlowJSONInvalid},
		{name: "item not object", raw: []any{"x"}, want: ErrFlowJSONInvalid},
		{name: "missing nodeId", raw: []any{map[string]any{"nodeType": 1}}, want: ErrFlowJSONInvalid},
		{
			name: "duplicate nodeId",
			raw: []any{
				map[string]any{"nodeId": "dup", "nodeType": 1},
				map[string]any{"nodeId": "dup", "nodeType": 99},
			},
			want: ErrNodeKeyDuplicate,
		},
		{name: "unsupported gateway", raw: []any{map[string]any{"nodeId": "n", "nodeType": 2}}, want: ErrNodeTypeUnsupported},
		{name: "unsupported parallel", raw: []any{map[string]any{"nodeId": "n", "nodeType": 5}}, want: ErrNodeTypeUnsupported},
		{name: "invalid node type", raw: []any{map[string]any{"nodeId": "n", "nodeType": 15}}, want: ErrNodeTypeInvalid},
		{
			name: "long node name",
			raw:  []any{map[string]any{"nodeId": "n", "nodeType": 1, "nodeName": strings.Repeat("长", 129)}},
			want: ErrNodeNameTooLong,
		},
		{
			name: "bad nodeProperty",
			raw:  []any{map[string]any{"nodeId": "n", "nodeType": 4, "nodeProperty": "{"}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad handlerType",
			raw:  []any{map[string]any{"nodeId": "n", "nodeType": 4, "nodeProperty": map[string]any{"handlerType": 9}}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad deptSourceType",
			raw:  []any{map[string]any{"nodeId": "n", "nodeType": 4, "nodeProperty": map[string]any{"deptSourceType": 5}}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad assignee type",
			raw: []any{map[string]any{
				"nodeId": "n", "nodeType": 4,
				"nodeProperty": map[string]any{"assigneeList": []any{map[string]any{"type": 9, "targetId": 1}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad assignee target",
			raw: []any{map[string]any{
				"nodeId": "n", "nodeType": 4,
				"nodeProperty": map[string]any{"assigneeList": []any{map[string]any{"type": 1, "targetId": 0}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad customDepts",
			raw: []any{map[string]any{
				"nodeId": "n", "nodeType": 4,
				"nodeProperty": map[string]any{"customDepts": []any{map[string]any{"deptId": -1}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "duplicate fieldPrems",
			raw: []any{map[string]any{
				"nodeId": "n", "nodeType": 4,
				"nodeProperty": map[string]any{"fieldPrems": []any{
					map[string]any{"fieldId": "amount", "perm": "R"},
					map[string]any{"fieldId": "amount", "perm": "E"},
				}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad field perm",
			raw: []any{map[string]any{
				"nodeId": "n", "nodeType": 4,
				"nodeProperty": map[string]any{"fieldPrems": []any{map[string]any{"fieldId": "amount", "perm": "X"}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "negative group weight",
			raw: []any{map[string]any{
				"nodeId": "c", "nodeType": 3,
				"nodeProperty": map[string]any{"groupConditions": []any{map[string]any{"weight": -1}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad group condRelation",
			raw: []any{map[string]any{
				"nodeId": "c", "nodeType": 3,
				"nodeProperty": map[string]any{"groupConditions": []any{map[string]any{"condRelation": "xor"}}},
			}},
			want: ErrFlowJSONInvalid,
		},
		{
			name: "bad condition op",
			raw: []any{map[string]any{
				"nodeId": "c", "nodeType": 3,
				"nodeProperty": map[string]any{"groupConditions": []any{map[string]any{
					"conditionList": []any{map[string]any{"field": "amount", "op": "between", "value": 1}},
				}}},
			}},
			want: ErrFlowJSONInvalid,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := normalizeFlowJSON(tt.raw); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestValidateFlowJSONDraft(t *testing.T) {
	fields := map[string]string{"amount": "number", "approver_member": "member"}
	draftFlow := []map[string]any{
		{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"c"}},
		{
			"nodeId": "c", "nodeType": 3, "nodeName": "条件",
			"nodeTo": []string{"a"},
			"nodeProperty": map[string]any{
				"groupConditions": []any{},
			},
		},
		{
			"nodeId": "a", "nodeType": 4, "nodeName": "审批", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{
				"handlerType":        6,
				"formMemberFieldIds": []any{"approver_member"},
				"fieldPrems":         []any{map[string]any{"fieldId": "amount", "perm": "R"}},
			},
		},
		{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
	}
	if err := validateFlowJSON(draftFlow, fields); err != nil {
		t.Fatalf("valid draft flow error = %v", err)
	}

	t.Run("unknown condition field", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		prop := flowNodePropertyOf(flow[1])
		prop["groupConditions"] = []any{map[string]any{
			"groupId": "g1", "weight": 0, "condRelation": true, "targetNodeId": "a",
			"conditionList": []any{map[string]any{"field": "missing", "op": "eq", "value": "x"}},
		}}
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "condition_config" || len(validationErr.Nodes) != 1 ||
			validationErr.Nodes[0].NodeID != "c" || validationErr.Nodes[0].NodeName != "条件" {
			t.Fatalf("validation error = %+v data=%+v", validationErr, validationErr.Data())
		}
	})

	t.Run("unknown field permission", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		prop := flowNodePropertyOf(flow[2])
		prop["fieldPrems"] = []any{map[string]any{"fieldId": "ghost", "perm": "E"}}
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "field_permission" || len(validationErr.Nodes) != 1 ||
			validationErr.Nodes[0].NodeID != "a" {
			t.Fatalf("validation error = %+v", validationErr)
		}
	})

	t.Run("dangling edge", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		flow[0]["nodeTo"] = []string{"missing"}
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		ids := validationNodeIDs(validationErr.Nodes)
		if validationErr.ErrorType != "invalid_edge" || len(ids) != 2 || ids[0] != "s" || ids[1] != "missing" {
			t.Fatalf("validation error = %+v ids=%v", validationErr, ids)
		}
	})

	t.Run("duplicate node", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		flow = append(flow, map[string]any{"nodeId": "a", "nodeType": 4, "nodeName": "重复"})
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "duplicate_node" || len(validationErr.Nodes) == 0 {
			t.Fatalf("validation error = %+v", validationErr)
		}
	})

	t.Run("missing node type", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		flow[0] = map[string]any{"nodeId": "s", "nodeName": "开始"}
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "node_type_invalid" || validationErr.Nodes[0].NodeID != "s" {
			t.Fatalf("validation error = %+v", validationErr)
		}
	})

	t.Run("approval config invalid", func(t *testing.T) {
		flow := cloneFlowNodes(draftFlow)
		prop := flowNodePropertyOf(flow[2])
		prop["handlerType"] = 2
		prop["deptSourceType"] = 3
		prop["formDeptFieldId"] = "amount"
		err := validateFlowJSON(flow, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "a" {
			t.Fatalf("validation error = %+v", validationErr)
		}
	})
}

func cloneFlowNodes(nodes []map[string]any) []map[string]any {
	out := make([]map[string]any, len(nodes))
	for i := range nodes {
		out[i] = cloneJSONValue(nodes[i]).(map[string]any)
	}
	return out
}

func publishFlowFixture() []map[string]any {
	return []map[string]any{
		{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"c"}},
		{
			"nodeId": "c", "nodeType": 3, "nodeName": "判断", "nodeTo": []string{"a", "alt"},
			"nodeProperty": map[string]any{
				"defaultTransitionNodeId": "alt",
				"groupConditions": []any{
					map[string]any{
						"groupId": "g1", "groupName": "大额", "weight": 0, "condRelation": true, "targetNodeId": "a",
						"conditionList": []any{
							map[string]any{"field": "amount", "op": "gt", "value": float64(100)},
						},
					},
				},
			},
		},
		{
			"nodeId": "a", "nodeType": 4, "nodeName": "财务审批", "nodeTo": []string{"cc"},
			"nodeProperty": map[string]any{
				"handlerType": 1,
				"fieldPrems":  []any{map[string]any{"fieldId": "amount", "perm": "R"}},
			},
		},
		{
			"nodeId": "alt", "nodeType": 4, "nodeName": "指定人员审批", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{
				"handlerType":        6,
				"formMemberFieldIds": []any{"approver_member"},
			},
		},
		{
			"nodeId": "cc", "nodeType": 6, "nodeName": "抄送", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{
				"assigneeList": []any{map[string]any{"type": 1, "targetId": float64(7)}},
			},
		},
		{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
	}
}

func TestValidateFlowJSONForPublish(t *testing.T) {
	fields := map[string]string{"amount": "number", "approver_member": "member"}
	flow := publishFlowFixture()
	if err := validateFlowJSONForPublish(flow, fields); err != nil {
		t.Fatalf("valid publish flow error = %v", err)
	}

	t.Run("unreachable node", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		f = append(f, map[string]any{
			"nodeId": "orphan", "nodeType": 4, "nodeName": "孤立审批", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{"handlerType": 1},
		})
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		ids := validationNodeIDs(validationErr.Nodes)
		if validationErr.ErrorType != "unreachable" || !containsString(ids, "orphan") {
			t.Fatalf("unreachable error = %+v ids=%v", validationErr, ids)
		}
	})

	t.Run("cycle", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		f[2]["nodeTo"] = []string{"cc", "a"}
		f[4]["nodeTo"] = []string{"a"}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		ids := validationNodeIDs(validationErr.Nodes)
		if validationErr.ErrorType != "cycle" || !containsString(ids, "a") {
			t.Fatalf("cycle error = %+v ids=%v", validationErr, ids)
		}
	})

	t.Run("condition missing default", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[1])
		delete(prop, "defaultTransitionNodeId")
		f[1]["nodeTo"] = []string{"a"}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "condition_config" || validationErr.Nodes[0].NodeID != "c" {
			t.Fatalf("condition default error = %+v", validationErr)
		}
	})

	t.Run("condition group missing target", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[1])
		groups, _ := asSlice(prop["groupConditions"])
		group, _ := asMap(groups[0])
		group["targetNodeId"] = ""
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "condition_config" || validationErr.Nodes[0].NodeID != "c" {
			t.Fatalf("condition target error = %+v", validationErr)
		}
	})

	t.Run("condition empty group", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[1])
		groups, _ := asSlice(prop["groupConditions"])
		group, _ := asMap(groups[0])
		group["conditionList"] = []any{}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "condition_config" || validationErr.Nodes[0].NodeID != "c" {
			t.Fatalf("empty condition group error = %+v", validationErr)
		}
	})

	t.Run("condition missing value", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[1])
		groups, _ := asSlice(prop["groupConditions"])
		group, _ := asMap(groups[0])
		conditions, _ := asSlice(group["conditionList"])
		cond, _ := asMap(conditions[0])
		delete(cond, "value")
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "condition_config" || validationErr.Nodes[0].NodeID != "c" {
			t.Fatalf("condition value error = %+v", validationErr)
		}
	})

	t.Run("approval dynamic field type invalid", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[3])
		prop["formMemberFieldIds"] = []any{"amount"}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "alt" {
			t.Fatalf("dynamic approver error = %+v", validationErr)
		}
	})

	t.Run("approval dept field missing", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[2])
		prop["handlerType"] = 2
		prop["deptSourceType"] = 3
		delete(prop, "formDeptFieldId")
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "a" {
			t.Fatalf("dept approver error = %+v", validationErr)
		}
	})

	t.Run("approval dept field wrong type", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[2])
		prop["handlerType"] = 2
		prop["deptSourceType"] = 3
		prop["formDeptFieldId"] = "amount"
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "a" {
			t.Fatalf("dept field type error = %+v", validationErr)
		}
	})

	t.Run("approval direct assignee missing", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[2])
		prop["handlerType"] = 4
		prop["assigneeList"] = []any{}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "a" {
			t.Fatalf("direct assignee error = %+v", validationErr)
		}
	})

	t.Run("cc assignee missing", func(t *testing.T) {
		f := cloneFlowNodes(flow)
		prop := flowNodePropertyOf(f[4])
		prop["assigneeList"] = []any{}
		err := validateFlowJSONForPublish(f, fields)
		validationErr := asFlowValidationError(t, err)
		if validationErr.ErrorType != "approval_config" || validationErr.Nodes[0].NodeID != "cc" {
			t.Fatalf("cc assignee error = %+v", validationErr)
		}
	})

	t.Run("missing approval node", func(t *testing.T) {
		f := []map[string]any{
			{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"e"}},
			{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
		}
		if err := validateFlowJSONForPublish(f, fields); !errors.Is(err, ErrFlowMissingApproval) {
			t.Fatalf("missing approval error = %v, want ErrFlowMissingApproval", err)
		}
	})

	t.Run("missing end node", func(t *testing.T) {
		f := []map[string]any{
			{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"a"}},
			{"nodeId": "a", "nodeType": 4, "nodeName": "审批", "nodeTo": []string{"a"}, "nodeProperty": map[string]any{"handlerType": 1}},
		}
		if err := validateFlowJSONForPublish(f, fields); !errors.Is(err, ErrFlowMissingEnd) {
			t.Fatalf("missing end error = %v, want ErrFlowMissingEnd", err)
		}
	})
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func TestFlowJSONFromNodesRoundTrip(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{
			NodeKey: "a1", Name: "一审", Type: model.FlowNodeTypeApproval, Sort: 1,
			ApproverType: model.ApproverTypeUser, ApproverIDsJSON: []int64{5},
			SettingsJSON: &NodeSettings{NextNodeKey: "cond", TimeoutHours: 24, AllowReject: boolPtr(true)},
		},
		{
			NodeKey: "cond", Name: "判断", Type: model.FlowNodeTypeCondition, Sort: 2,
			ConditionJSON: &NodeCondition{Field: "amount", Op: "gt", Value: float64(100)},
			SettingsJSON:  &NodeSettings{NextNodeKey: "a2", ElseNodeKey: "e"},
		},
		{
			NodeKey: "a2", Name: "二审", Type: model.FlowNodeTypeApproval, Sort: 3,
			ApproverType: model.ApproverTypeRole, ApproverIDsJSON: []int64{9},
			SettingsJSON: &NodeSettings{NextNodeKey: "e"},
		},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 4},
	}
	flow := flowJSONFromNodes(nodes)
	if len(flow) != 5 {
		t.Fatalf("flow len = %d, want 5: %+v", len(flow), flow)
	}
	cond := flow[2]
	prop, _ := asMap(cond["nodeProperty"])
	if prop["defaultTransitionNodeId"] != "e" {
		t.Fatalf("condition default = %+v", prop)
	}
	groups, _ := asSlice(prop["groupConditions"])
	group, _ := asMap(groups[0])
	if group["targetNodeId"] != "a2" {
		t.Fatalf("condition group = %+v", group)
	}
	if got := normalizeNodeToValue(cond["nodeTo"]); len(got) != 2 || got[0] != "a2" || got[1] != "e" {
		t.Fatalf("condition nodeTo = %v", got)
	}

	normalized, err := normalizeFlowJSON(flow)
	if err != nil {
		t.Fatalf("normalize generated flow error = %v", err)
	}
	dtos, err := flowNodeDTOsFromFlowJSON(normalized)
	if err != nil {
		t.Fatalf("flowNodeDTOsFromFlowJSON error = %v", err)
	}
	if len(dtos) != 5 || dtos[0].Type != model.FlowNodeTypeStart ||
		dtos[1].ApproverType != model.ApproverTypeUser || len(dtos[1].ApproverIDsJSON) != 1 ||
		dtos[1].ApproverIDsJSON[0] != 5 {
		t.Fatalf("round-trip approval = %+v", dtos)
	}
	if dtos[1].SettingsJSON == nil || dtos[1].SettingsJSON.TimeoutHours != 24 ||
		dtos[1].SettingsJSON.AllowReject == nil || !*dtos[1].SettingsJSON.AllowReject {
		t.Fatalf("round-trip settings = %+v", dtos[1].SettingsJSON)
	}
	if dtos[2].ConditionJSON == nil || dtos[2].ConditionJSON.Field != "amount" ||
		dtos[2].ConditionJSON.Op != "gt" || dtos[2].SettingsJSON == nil ||
		dtos[2].SettingsJSON.NextNodeKey != "a2" || dtos[2].SettingsJSON.ElseNodeKey != "e" {
		t.Fatalf("round-trip condition = %+v settings=%+v", dtos[2].ConditionJSON, dtos[2].SettingsJSON)
	}
	if dtos[3].ApproverType != model.ApproverTypeRole || len(dtos[3].ApproverIDsJSON) != 1 || dtos[3].ApproverIDsJSON[0] != 9 {
		t.Fatalf("round-trip second approval = %+v", dtos[3])
	}
}

func TestFlowJSONNonAdjacentNextTargetSyncsAndPlans(t *testing.T) {
	raw := []map[string]any{
		{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"cond"}},
		{
			"nodeId": "cond", "nodeType": 3, "nodeName": "判断", "nodeTo": []string{"a", "b"},
			"nodeProperty": map[string]any{
				"defaultTransitionNodeId": "b",
				"groupConditions": []any{
					map[string]any{
						"groupId": "g1", "weight": 0, "condRelation": true, "targetNodeId": "a",
						"conditionList": []any{
							map[string]any{"field": "amount", "op": "gt", "value": float64(50)},
						},
					},
				},
			},
		},
		{
			"nodeId": "a", "nodeType": 4, "nodeName": "审批 A", "nodeTo": []string{"c"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{
			"nodeId": "b", "nodeType": 4, "nodeName": "审批 B", "nodeTo": []string{"c"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{
			"nodeId": "c", "nodeType": 4, "nodeName": "审批 C", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
	}
	normalized, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	fields := map[string]string{"amount": "number"}
	if err := validateFlowJSONForPublish(normalized, fields); err != nil {
		t.Fatalf("validateFlowJSONForPublish error = %v", err)
	}
	if got := normalizeNodeToValue(normalized[2]["nodeTo"]); len(got) != 1 || got[0] != "c" {
		t.Fatalf("approval A nodeTo = %v, want [c]", got)
	}

	dtos, err := flowNodeDTOsFromFlowJSON(normalized)
	if err != nil {
		t.Fatalf("flowNodeDTOsFromFlowJSON error = %v", err)
	}
	if err := ValidateForPublish(dtos); err != nil {
		t.Fatalf("ValidateForPublish error = %v", err)
	}

	saved := make([]FlowNodeDTO, 0, len(dtos))
	for i := range dtos {
		row, err := nodeModelFromDTO(dtos[i], 99)
		if err != nil {
			t.Fatalf("nodeModelFromDTO(%s) error = %v", dtos[i].NodeKey, err)
		}
		roundTrip, err := nodeDTOFromModel(&row)
		if err != nil {
			t.Fatalf("nodeDTOFromModel(%s) error = %v", dtos[i].NodeKey, err)
		}
		saved = append(saved, roundTrip)
	}

	var approvalA *FlowNodeDTO
	for i := range saved {
		if saved[i].NodeKey == "a" {
			approvalA = &saved[i]
			break
		}
	}
	if approvalA == nil || approvalA.SettingsJSON == nil || approvalA.SettingsJSON.NextNodeKey != "c" {
		t.Fatalf("synced approval A settings = %+v, want next_node_key=c", approvalA)
	}
	if got := nodeEdgeTargets(*approvalA); len(got) != 1 || got[0] != "c" {
		t.Fatalf("synced approval A edge nodeTo = %v, want [c]", got)
	}

	plan, err := PlanAfterNode(saved, "a", map[string]any{"amount": float64(100)})
	if err != nil {
		t.Fatalf("PlanAfterNode(a) error = %v", err)
	}
	if plan.Approval == nil || plan.Approval.NodeKey != "c" {
		t.Fatalf("approval after A = %+v, want c (skip B)", plan.Approval)
	}

	derived := normalizeFlowJSONForOutput(flowJSONFromNodes(saved))
	var derivedA map[string]any
	for _, node := range derived {
		if firstString(node, "nodeId") == "a" {
			derivedA = node
			break
		}
	}
	if derivedA == nil || len(normalizeNodeToValue(derivedA["nodeTo"])) != 1 ||
		normalizeNodeToValue(derivedA["nodeTo"])[0] != "c" {
		t.Fatalf("derived flow_json approval A = %+v, want nodeTo [c]", derivedA)
	}
}

func TestEffectiveFlowJSON(t *testing.T) {
	normalDef := &model.FlowDefinition{Type: model.FlowKindNormal}
	if got := effectiveFlowJSON(normalDef, nil); len(got) != 0 {
		t.Fatalf("normal flow without flow_json = %+v, want empty", got)
	}
	stored := []map[string]any{{"nodeId": "custom", "nodeType": 99, "nodeName": "结束"}}
	normalWithStored := &model.FlowDefinition{Type: model.FlowKindNormal, FlowJSON: stored}
	if got := effectiveFlowJSON(normalWithStored, nil); len(got) != 1 || got[0]["nodeId"] != "custom" {
		t.Fatalf("normal flow stored flow_json = %+v", got)
	}
	approvalDef := &model.FlowDefinition{Type: model.FlowKindApproval}
	nodes := []FlowNodeDTO{
		{NodeKey: "s", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{NodeKey: "a", Name: "审批", Type: model.FlowNodeTypeApproval, Sort: 1, ApproverType: model.ApproverTypeInitiator},
		{NodeKey: "e", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 2},
	}
	derived := effectiveFlowJSON(approvalDef, nodes)
	if len(derived) != 3 || derived[1]["nodeId"] != "a" {
		t.Fatalf("derived flow = %+v", derived)
	}
}

func TestFlowValidationErrorData(t *testing.T) {
	flow := publishFlowFixture()
	flow = append(flow, map[string]any{
		"nodeId": "orphan", "nodeType": 4, "nodeName": "孤立", "nodeTo": []string{"e"},
		"nodeProperty": map[string]any{"handlerType": 1},
	})
	err := validateFlowJSONForPublish(flow, map[string]string{"amount": "number", "approver_member": "member"})
	validationErr := asFlowValidationError(t, err)
	if !errors.Is(err, ErrFlowJSONInvalid) {
		t.Fatalf("errors.Is(ErrFlowJSONInvalid) = false for %v", err)
	}
	data := validationErr.Data()
	if data["error_type"] != "unreachable" {
		t.Fatalf("data error_type = %v", data["error_type"])
	}
	errNodes, ok := data["error_nodes"].([]FlowValidationNode)
	if !ok || len(errNodes) != 1 || errNodes[0].NodeID != "orphan" || errNodes[0].NodeType != 4 {
		t.Fatalf("data error_nodes = %+v", data["error_nodes"])
	}
}

func TestFlowJSONLineShapeNormalization(t *testing.T) {
	raw := []map[string]any{
		{
			"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"cond"},
			"nodeProperty": map[string]any{"transitionLineShape": "straight"},
		},
		{
			"nodeId": "cond", "nodeType": 3, "nodeName": "判断", "nodeTo": []string{"a", "e"},
			"nodeProperty": map[string]any{
				"defaultTransitionNodeId":    "e",
				"defaultTransitionLineShape": "straight",
				"groupConditions": []any{
					map[string]any{
						"groupId": "g1", "weight": 0, "condRelation": true,
						"targetNodeId": "a", "lineShape": "curve",
						"conditionList": []any{
							map[string]any{"field": "amount", "op": "gt", "value": 0},
						},
					},
				},
			},
		},
		{
			"nodeId": "a", "nodeType": 4, "nodeName": "审批", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{"handlerType": 1, "transitionLineShape": "straight"},
		},
		{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
	}
	normalized, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	startProp, _ := asMap(normalized[0]["nodeProperty"])
	if startProp["transitionLineShape"] != "straight" {
		t.Fatalf("start transitionLineShape = %v", startProp["transitionLineShape"])
	}
	condProp, _ := asMap(normalized[1]["nodeProperty"])
	if condProp["defaultTransitionLineShape"] != "straight" {
		t.Fatalf("defaultTransitionLineShape = %v", condProp["defaultTransitionLineShape"])
	}
	groups, _ := asSlice(condProp["groupConditions"])
	group, _ := asMap(groups[0])
	if group["lineShape"] != "curve" {
		t.Fatalf("condition group lineShape = %v", group["lineShape"])
	}

	for name, bad := range map[string][]map[string]any{
		"node": {
			{"nodeId": "s", "nodeType": 1, "nodeProperty": map[string]any{"transitionLineShape": "dashed"}},
		},
		"condition group": {
			{
				"nodeId": "cond", "nodeType": 3,
				"nodeProperty": map[string]any{
					"groupConditions": []any{
						map[string]any{"groupId": "g1", "lineShape": "dashed", "conditionList": []any{}},
					},
				},
			},
		},
	} {
		if _, err := normalizeFlowJSON(bad); !errors.Is(err, ErrFlowJSONInvalid) {
			t.Fatalf("%s invalid line shape error = %v", name, err)
		}
	}
}
