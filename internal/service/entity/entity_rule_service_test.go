package entity

import (
	"encoding/json"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

func TestNormalizeEntityRuleConstantsProducesBrowserSafeDecimalText(t *testing.T) {
	normalized := normalizeEntityRuleConstants([]rules.Rule{{
		ID: "large",
		When: rules.Condition{
			Field: "amount",
			Op:    "gt",
			Value: json.Number("9007199254740993"),
		},
		Then: []rules.Action{{
			Target: "other",
			Action: rules.ActionSet,
			Value:  json.Number("99999999999999.99"),
		}},
	}})
	if normalized[0].When.Value != "9007199254740993" {
		t.Fatalf("condition value = %#v, want exact text", normalized[0].When.Value)
	}
	if normalized[0].Then[0].Value != "99999999999999.99" {
		t.Fatalf("action value = %#v, want exact text", normalized[0].Then[0].Value)
	}
}

func TestEntityRuleCannotLeakHiddenSourceValue(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1, FieldAclEnabled: true},
		Fields: []model.EntityField{
			{Field: "secret", Type: "input", Label: "隐藏值", Status: model.FieldStatusEnabled},
			{Field: "result", Type: "number", Label: "可见结果", Status: model.FieldStatusEnabled},
		},
	}
	ruleList := []rules.Rule{{
		ID: "probe", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "secret", Op: "eq", Value: "vip"},
		Then: []rules.Action{{Target: "result", Action: rules.ActionSet, Value: 9}},
	}}
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessHidden,
			"result": FieldAccessEdit,
		},
	}
	// 规则依赖隐藏字段时应跳过，不能把隐藏值编码到可见字段结果。
	filtered := runtimeEntityRules(detail, policy, ruleList)
	if len(filtered) != 0 {
		t.Fatalf("hidden-source rule was kept at runtime: %#v", filtered)
	}
}

func TestEntityRuleCannotWriteHiddenOrReadonlyTarget(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1, FieldAclEnabled: true},
		Fields: []model.EntityField{
			{Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled},
			{Field: "secret", Type: "number", Label: "隐藏目标", Status: model.FieldStatusEnabled},
			{Field: "locked", Type: "number", Label: "只读目标", Status: model.FieldStatusEnabled},
			{Field: "visible", Type: "number", Label: "可见目标", Status: model.FieldStatusEnabled},
		},
	}
	ruleList := []rules.Rule{{
		ID: "write_restricted", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "amount", Op: "gt", Value: 0},
		Then: []rules.Action{
			{Target: "secret", Action: rules.ActionSet, Value: 1},
			{Target: "locked", Action: rules.ActionSet, Value: 2},
			{Target: "visible", Action: rules.ActionSet, Value: 3},
		},
	}}
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount":  FieldAccessEdit,
			"secret":  FieldAccessHidden,
			"locked":  FieldAccessRead,
			"visible": FieldAccessEdit,
		},
	}
	if filtered := runtimeEntityRules(detail, policy, ruleList); len(filtered) != 0 {
		t.Fatalf("rule touching hidden or readonly target was kept: %#v", filtered)
	}

	detail.sampleContext = &detailSampleContext{
		variables: map[string]any{},
		rules:     ruleList,
	}
	input := map[string]any{"amount": 10, "secret": 7, "locked": 8, "visible": 9}
	got, err := applyEntityRulesWithVariables(
		nil, detail, policy, input, map[string]bool{"amount": true}, map[string]any{},
	)
	if err != nil {
		t.Fatalf("apply filtered rule: %v", err)
	}
	if got["secret"] != 7 || got["locked"] != 8 || got["visible"] != 9 {
		t.Fatalf("filtered rule changed protected or visible values: %#v", got)
	}
}

func TestApplyEntityRulesRunsOnlySubmitEntry(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{{
			Field: "amount", Type: "number", Status: model.FieldStatusEnabled,
		}},
	}
	ruleList := []rules.Rule{{
		ID: "page_only", Enabled: true, Priority: 1,
		Trigger: rules.TriggerPageLoad,
		When:    rules.Condition{Field: "amount", Op: "eq", Value: 1},
		Then: []rules.Action{{
			Target: "amount", Action: rules.ActionSet, Value: 2,
		}},
	}, {
		ID: "submit_only", Enabled: true, Priority: 2,
		Trigger: rules.TriggerSubmit,
		When:    rules.Condition{Field: "amount", Op: "eq", Value: 1},
		Then: []rules.Action{{
			Target: "amount", Action: rules.ActionSet, Value: 3,
		}},
	}}
	detail.sampleContext = &detailSampleContext{
		variables: map[string]any{},
		rules:     ruleList,
	}
	got, err := applyEntityRulesWithVariables(
		nil, detail, RuntimeFieldPolicy{},
		map[string]any{"amount": 1},
		map[string]bool{"amount": true},
		map[string]any{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got["amount"] != 3 {
		t.Fatalf("formal write result = %#v, want submit rule result 3", got)
	}
}

func TestGeneratedAndComputedFieldsAreNotRuleWritable(t *testing.T) {
	for _, fieldType := range []string{"serial", "stat", "calculate", "masterDetail"} {
		field := model.EntityField{Type: fieldType, Status: model.FieldStatusEnabled}
		if IsRuleWritableField(field) {
			t.Fatalf("field type %s should not be rule writable", fieldType)
		}
	}
	computed := model.EntityField{
		Type: "number", Status: model.FieldStatusEnabled,
		FormulaJSON: map[string]any{
			"expression": "1 + 1", "result_type": "number",
		},
	}
	if IsRuleWritableField(computed) {
		t.Fatal("computed field should not be rule writable")
	}
}

func TestValidateEntityRuleSetWithFlowsBlocksCandidateAndFlowWriters(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 18},
		Fields: []model.EntityField{
			{
				Field: "amount", Type: "number",
				Status: model.FieldStatusEnabled,
			},
			{
				Field: "limit", Type: "number",
				Status: model.FieldStatusEnabled,
			},
		},
	}
	ruleList := []rules.Rule{{
		ID: "set_amount", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "limit", Op: "gt", Value: 0},
		Then: []rules.Action{{
			Target: "amount", Action: rules.ActionSet, Value: 10,
		}},
	}}
	result := validateEntityRuleSetWithFlowWriters(
		detail,
		ruleList,
		map[string][]string{
			"amount": {"form_formula:9:amount"},
		},
	)
	for _, issue := range result.Issues {
		if issue.Rule == "rule.multiple_writers" &&
			issue.Field == "amount" &&
			issue.Severity == "error" {
			return
		}
	}
	t.Fatalf("missing cross-flow writer conflict: %+v", result.Issues)
}
