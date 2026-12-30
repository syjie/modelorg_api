package workflow

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"
)

func TestFormFieldFormulaTypeMatchesEntityValueSemantics(t *testing.T) {
	for _, fieldType := range []string{"lookup", "member", "department"} {
		if got := formFieldFormulaType(FormFieldSpec{EntityType: fieldType}); got != "number" {
			t.Errorf("%s formula type = %q, want number", fieldType, got)
		}
	}
}

func TestEvaluateFormFormulaTreatsLookupAsNumber(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{Field: "customer", Type: "lookup", Status: model.FieldStatusEnabled},
			{Field: "total", Type: "number", Status: model.FieldStatusEnabled},
		},
	}
	result, err := evaluateFormAndEntityFormulas(
		detail,
		[]formula.Config{{
			Target: "total", Expression: "customer * 2", ResultType: "number",
		}},
		map[string]any{"customer": int64(3)},
		map[string]rules.State{"total": {Visible: true}},
		nil,
		1,
		1,
		time.Date(2026, 3, 1, 8, 30, 0, 0, time.UTC),
		map[string]any{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if result["total"] != "6" {
		t.Fatalf("lookup formula result = %#v, want 6", result["total"])
	}
}

func TestEvaluateConvergentFormRulesRunsRuleAfterFormulaOutput(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{Field: "price", Type: "number", Status: model.FieldStatusEnabled},
			{Field: "qty", Type: "number", Status: model.FieldStatusEnabled},
			{Field: "total", Type: "number", Status: model.FieldStatusEnabled},
			{Field: "tax", Type: "number", Status: model.FieldStatusEnabled},
		},
	}
	formulas := []formula.Config{{
		Target: "total", Expression: "price * qty", ResultType: "number",
	}}
	ruleList := []rules.Rule{{
		ID: "tax_rule", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "total", Op: "gt", Value: 100},
		Then: []rules.Action{{
			Target: "tax", Action: rules.ActionSet, Value: 10,
		}},
	}}
	base := map[string]rules.State{
		"price": {Visible: true}, "qty": {Visible: true},
		"total": {Visible: true}, "tax": {Visible: true},
	}
	_, result, err := evaluateConvergentFormRules(
		detail,
		ruleList,
		[]string{rules.TriggerSubmit},
		formulas,
		base,
		map[string]any{"price": 60, "qty": 2, "tax": 0},
		7,
		12,
		time.Now(),
		map[string]any{},
		func(string) bool { return true },
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(result["total"]) != "120" ||
		fmt.Sprint(result["tax"]) != "10" {
		t.Fatalf("converged values = %#v, want total=120 tax=10", result)
	}
}

func TestEvaluateConvergentFormRulesRejectsUnstableResult(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{{
			Field: "toggle", Type: "number", Status: model.FieldStatusEnabled,
		}},
	}
	ruleList := []rules.Rule{{
		ID: "off_to_on", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "toggle", Op: "eq", Value: 0},
		Then: []rules.Action{{
			Target: "toggle", Action: rules.ActionSet, Value: 1,
		}},
	}, {
		ID: "on_to_off", Enabled: true, Priority: 2,
		When: rules.Condition{Field: "toggle", Op: "eq", Value: 1},
		Then: []rules.Action{{
			Target: "toggle", Action: rules.ActionSet, Value: 0,
		}},
	}}
	base := map[string]rules.State{"toggle": {Visible: true}}
	_, _, err := evaluateConvergentFormRules(
		detail,
		ruleList,
		[]string{rules.TriggerSubmit},
		nil,
		base,
		map[string]any{"toggle": 0},
		7,
		12,
		time.Now(),
		map[string]any{},
		func(string) bool { return true },
		nil,
	)
	var failure *formConvergenceError
	if !errors.As(err, &failure) ||
		failure.stage != formConvergenceStabilityStage {
		t.Fatalf("error = %v, want stability convergence error", err)
	}
}

func TestEvaluateConvergentFormRulesRunsOnlySubmitEntry(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{{
			Field: "status", Type: "input", Status: model.FieldStatusEnabled,
		}},
	}
	rulesList := []rules.Rule{{
		ID: "page_only", Enabled: true, Priority: 1,
		Trigger: rules.TriggerPageLoad,
		When:    rules.Condition{Field: "status", Op: "eq", Value: "draft"},
		Then: []rules.Action{{
			Target: "status", Action: rules.ActionSet, Value: "page",
		}},
	}, {
		ID: "submit_only", Enabled: true, Priority: 2,
		Trigger: rules.TriggerSubmit,
		When:    rules.Condition{Field: "status", Op: "eq", Value: "draft"},
		Then: []rules.Action{{
			Target: "status", Action: rules.ActionSet, Value: "submitted",
		}},
	}}
	base := map[string]rules.State{"status": {Visible: true}}
	_, result, err := evaluateConvergentFormRules(
		detail,
		rulesList,
		[]string{rules.TriggerSubmit},
		nil,
		base,
		map[string]any{"status": "draft"},
		7,
		12,
		time.Now(),
		map[string]any{},
		func(string) bool { return true },
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result["status"] != "submitted" {
		t.Fatalf("submit result = %#v", result)
	}
}

func TestFormRulesValidationRejectsInvalidLookupSourceBeforeSave(t *testing.T) {
	specs := []FormFieldSpec{{
		Field: "category", EntityType: "lookup",
		LookupFields: []model.EntityField{
			{Field: "name", Type: "input", Status: model.FieldStatusEnabled},
			{Field: "amount", Type: "number", Status: model.FieldStatusEnabled},
			{Field: "disabled", Type: "input", Status: model.FieldStatusDisabled},
			{Field: "attachments", Type: "attachment", Status: model.FieldStatusEnabled},
		},
	}, {
		Field: "note", EntityType: "input",
	}}
	form := func(source string) map[string]any {
		return map[string]any{"designer": map[string]any{"rules": []any{map[string]any{
			"id": "copy", "enabled": true, "priority": 1,
			"when": map[string]any{"field": "category", "op": "not_empty"},
			"then": []any{map[string]any{
				"target": "note", "action": "fill_lookup",
				"lookup_field": "category", "source_field": source,
			}},
		}}}}
	}
	for source, want := range map[string]string{
		"missing":     "rule.lookup_source_invalid",
		"disabled":    "rule.lookup_source_invalid",
		"attachments": "rule.lookup_source_invalid",
		"amount":      "rule.lookup_source_type_invalid",
	} {
		issues := formRulesValidationIssues(form(source), specs)
		found := false
		for _, issue := range issues {
			if issue.Rule == want && issue.Field == source {
				found = true
			}
		}
		if !found {
			t.Fatalf("source %s did not report %s: %+v", source, want, issues)
		}
	}
}

func TestFormRulesUpdateEvaluationRequiresSubmittedFields(t *testing.T) {
	form := map[string]any{
		"designer": map[string]any{
			"formulas": []any{
				map[string]any{"target": "total", "expression": "price * qty"},
			},
		},
	}
	if shouldEvaluateFormRulesForUpdate(form, nil, map[string]any{"price": 10}) {
		t.Fatal("blank approval patch should not evaluate form rules")
	}
	if !shouldEvaluateFormRulesForUpdate(
		form, map[string]any{"price": 11}, map[string]any{"price": 10},
	) {
		t.Fatal("field update should evaluate form rules")
	}
	if shouldEvaluateFormRulesForUpdate(
		form, map[string]any{"price": 10}, map[string]any{"price": 10},
	) {
		t.Fatal("unchanged full row should not evaluate form rules")
	}
}

func TestFormRulesValidationReportsDependencyCycle(t *testing.T) {
	specs := []FormFieldSpec{
		{Field: "a", Title: "A", EntityType: "input"},
		{Field: "b", Title: "B", EntityType: "input"},
	}
	form := map[string]any{
		"designer": map[string]any{
			"rules": []any{
				map[string]any{
					"id": "a_to_b", "enabled": true, "priority": 10,
					"when": map[string]any{"field": "a", "op": "eq", "value": 1},
					"then": []any{map[string]any{"target": "b", "action": "set", "value": 1}},
				},
				map[string]any{
					"id": "b_to_a", "enabled": true, "priority": 10,
					"when": map[string]any{"field": "b", "op": "eq", "value": 1},
					"then": []any{map[string]any{"target": "a", "action": "set", "value": 1}},
				},
			},
		},
	}
	issues := formRulesValidationIssues(form, specs)
	for _, issue := range issues {
		if issue.Rule == "rule.dependency_cycle" && issue.Severity == "error" {
			return
		}
	}
	t.Fatalf("missing dependency cycle issue: %+v", issues)
}

func TestEmptyOptionIntersectionRejectsSubmittedValue(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{Field: "kind", Type: "input", Status: 1},
			{Field: "choice", Type: "input", Label: "选项", Status: 1},
		},
	}
	var list []any
	for index, option := range []string{"a", "b", "a"} {
		list = append(list, map[string]any{
			"id": fmt.Sprintf("filter_%d", index), "enabled": true, "priority": index + 1,
			"when": map[string]any{"field": "kind", "op": "eq", "value": "special"},
			"then": []any{map[string]any{"target": "choice", "action": "filter_options", "value": []any{option}}},
		})
		form := map[string]any{"designer": map[string]any{"rules": list}}
		values := map[string]any{"kind": "special", "choice": "a"}
		_, err := applyFormRules(nil, form, detail, entity.RuntimeFieldPolicy{}, values, nil, nil, 7, 12, true)
		if index == 0 && err != nil || index > 0 && !errors.Is(err, entity.ErrValidateFailed) {
			t.Errorf("filters=%d: %v", index+1, err)
		}
	}
}

func TestApplyFormRulesEnforcesDynamicRequiredAndPermissionCeiling(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1, FieldAclEnabled: true},
		Fields: []model.EntityField{
			{Field: "kind", Type: "input", Label: "类型", Status: model.FieldStatusEnabled},
			{Field: "note", Type: "textarea", Label: "说明", Status: model.FieldStatusEnabled},
			{Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled},
		},
	}
	form := map[string]any{
		"designer": map[string]any{
			"rules": []any{
				map[string]any{
					"id": "special_note", "enabled": true, "priority": 1,
					"when": map[string]any{"all": []any{
						map[string]any{"field": "kind", "op": "eq", "value": "special"},
						map[string]any{"field": "amount", "op": "not_empty"},
					}},
					"then": []any{
						map[string]any{"target": "note", "action": "visible", "value": true},
						map[string]any{"target": "note", "action": "required", "value": true},
					},
				},
			},
		},
	}
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"kind": entity.FieldAccessRead, "note": entity.FieldAccessEdit,
			"amount": entity.FieldAccessRead,
		},
	}
	values := map[string]any{"kind": "special", "amount": 0}
	original := map[string]any{"kind": "special", "amount": 0}
	_, err := applyFormRules(nil, form, detail, policy, values, original, nil, 7, 12, true)
	if !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("dynamic required error = %v, want ErrValidateFailed", err)
	}
	values["note"] = "补充"
	result, err := applyFormRules(nil, form, detail, policy, values, original, nil, 7, 12, true)
	if err != nil {
		t.Fatal(err)
	}
	if result["note"] != "补充" {
		t.Fatalf("note = %#v", result["note"])
	}

	readonlyRule := []rules.Rule{{
		ID: "write_hidden", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "amount", Op: "eq", Value: 0},
		Then: []rules.Action{{Target: "amount", Action: rules.ActionSet, Value: 99}},
	}}
	form["designer"] = map[string]any{"rules": readonlyRule}
	readonlyValues := map[string]any{"amount": 0}
	if _, err := applyFormRules(nil, form, detail, policy, readonlyValues, map[string]any{"amount": 0}, nil, 7, 12, true); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("readonly write error = %v, want ErrNoPermission", err)
	}

	hiddenRule := []rules.Rule{{
		ID: "write_hidden_field", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "kind", Op: "eq", Value: "special"},
		Then: []rules.Action{{Target: "secret", Action: rules.ActionSet, Value: "leaked"}},
	}}
	detail.Fields = append(detail.Fields, model.EntityField{
		Field: "secret", Type: "input", Label: "隐藏字段", Status: model.FieldStatusEnabled,
	})
	policy.Access["secret"] = entity.FieldAccessHidden
	form["designer"] = map[string]any{"rules": hiddenRule}
	if _, err := applyFormRules(
		nil, form, detail, policy, map[string]any{"kind": "special"},
		map[string]any{"kind": "special"}, nil, 7, 12, true,
	); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("hidden write error = %v, want ErrNoPermission", err)
	}

	buttonRule := []rules.Rule{{
		ID: "button_only", Enabled: true, Priority: 1, Trigger: rules.TriggerButtonClick,
		When: rules.Condition{Field: "kind", Op: "eq", Value: "special"},
		Then: []rules.Action{{Target: "amount", Action: rules.ActionSet, Value: 99}},
	}}
	form["designer"] = map[string]any{"rules": buttonRule}
	result, err = applyFormRules(
		nil, form, detail, policy, map[string]any{"kind": "special", "amount": 1},
		map[string]any{"kind": "special", "amount": 1}, nil, 7, 12, true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result["amount"] != 1 {
		t.Fatalf("button click rule executed during submit: %#v", result["amount"])
	}
}

func TestApplyFormRulesDoesNotLeakHiddenSourceValue(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1, FieldAclEnabled: true},
		Fields: []model.EntityField{
			{Field: "secret", Type: "input", Label: "隐藏值", Status: model.FieldStatusEnabled},
			{Field: "result", Type: "number", Label: "可见结果", Status: model.FieldStatusEnabled},
		},
	}
	form := map[string]any{
		"rule": []any{
			map[string]any{"type": "input", "field": "secret"},
			map[string]any{"type": "number", "field": "result"},
		},
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "probe", "enabled": true, "priority": 1,
				"when": map[string]any{"field": "secret", "op": "eq", "value": "vip"},
				"then": []any{map[string]any{
					"target": "result", "action": "set", "value": 9,
				}},
			}},
		},
	}
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": entity.FieldAccessHidden,
			"result": entity.FieldAccessEdit,
		},
	}
	values := map[string]any{"secret": "vip", "result": 1}
	result, err := applyFormRules(
		nil, form, detail, policy, values, map[string]any{"secret": "vip", "result": 1},
		nil, 7, 12, true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result["result"] != 1 {
		t.Fatalf("hidden source leaked into visible rule result: %#v", result["result"])
	}
}

func TestSubmittedValuesRejectNodeReadonlyAndGeneratedFields(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled},
			{Field: "stat_value", Type: "number", Label: "统计", Status: model.FieldStatusEnabled},
		},
	}
	form := map[string]any{"rule": []any{
		map[string]any{"type": "number", "field": "amount"},
		map[string]any{"type": "stat", "field": "stat_value"},
	}}
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount":     entity.FieldAccessEdit,
			"stat_value": entity.FieldAccessEdit,
		},
	}
	if err := validateSubmittedFormCreate(
		form, detail, policy, map[string]string{"amount": "R"},
		map[string]any{"amount": 12},
	); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("readonly node field error = %v", err)
	}
	if err := validateSubmittedFormCreate(
		form, detail, policy, map[string]string{"amount": "E"},
		map[string]any{"stat_value": 12},
	); !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("generated field error = %v", err)
	}
}
