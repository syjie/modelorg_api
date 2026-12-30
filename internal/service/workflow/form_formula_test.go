package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"
)

func workflowNumberField(code, label string, scale int, config *formula.Config) model.EntityField {
	field := model.EntityField{
		ID: int64(len(code) + scale + 1), EntityID: 1, Field: code, Type: "number",
		Label: label, Status: model.FieldStatusEnabled,
		PropsJSON: map[string]any{"precision": 16, "scale": scale},
	}
	if config != nil {
		data, _ := json.Marshal(config)
		_ = json.Unmarshal(data, &field.FormulaJSON)
	}
	return field
}

func TestFormFormulasValidateConflictsAndCycles(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	specs := []FormFieldSpec{
		{Field: "price", EntityType: "number", Props: map[string]any{"scale": float64(2)}},
		{Field: "qty", EntityType: "number", Props: map[string]any{"scale": float64(0)}},
		{Field: "total", EntityType: "number", Props: map[string]any{"scale": float64(2)}},
		{Field: "tax", EntityType: "number", Props: map[string]any{"scale": float64(2)}},
	}
	conflictForm := map[string]any{
		"designer": map[string]any{
			"formulas": []any{map[string]any{
				"target": "total", "expression": "price * qty",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	issues := formFormulasValidationIssues(conflictForm, specs, detail)
	foundConflict := false
	for _, issue := range issues {
		if issue.Rule == "form.formula_conflicts_entity" {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("issues = %+v, want form.formula_conflicts_entity", issues)
	}
	validForm := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"formulas": []any{map[string]any{
				"target": "tax", "expression": "price * qty * 0.1",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	if issues := formFormulasValidationIssues(validForm, specs, detail); len(issues) != 0 {
		t.Fatalf("valid form formula issues = %+v", issues)
	}
	cycleForm := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "r1", "name": "按税额调价", "enabled": true, "priority": 1, "trigger": "submit",
				"when": map[string]any{"field": "tax", "op": "gt", "value": 100},
				"then": []any{map[string]any{"target": "price", "action": "set", "value": 1}},
			}},
			"formulas": []any{map[string]any{
				"target": "tax", "expression": "price * qty * 0.1",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	cycleIssues := formFormulasValidationIssues(cycleForm, specs, detail)
	foundCycle := false
	for _, issue := range cycleIssues {
		if issue.Rule == "form.formula_dependency_cycle" &&
			strings.Contains(issue.Message, "price") && strings.Contains(issue.Message, "tax") {
			foundCycle = true
		}
	}
	if !foundCycle {
		t.Fatalf("cycle issues = %+v, want formula dependency cycle", cycleIssues)
	}
}

func TestFormValidationIncludesEntityWritersAndCycles(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	specs := []FormFieldSpec{
		{Field: "price", EntityType: "number"},
		{Field: "qty", EntityType: "number"},
		{Field: "total", EntityType: "number"},
		{Field: "tax", EntityType: "number"},
	}
	form := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"formulas": []any{map[string]any{
				"target": "tax", "expression": "price * qty * 0.1",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	entityRules := []rules.Rule{{
		ID: "entity_tax", Name: "实体税率", Enabled: true, Priority: 1,
		Trigger: rules.TriggerSubmit,
		When:    rules.Condition{Field: "qty", Op: "gt", Value: 0},
		Then: []rules.Action{{
			Target: "tax", Action: rules.ActionSet, Value: 0.13,
		}},
	}}
	issues := formFormulasValidationIssuesWithContext(form, specs, detail, entityRules)
	if !hasDesignIssue(issues, "form.multiple_writers", "entity_rule:entity_tax", "form_formula:tax") {
		t.Fatalf("issues = %+v, want entity/form writer conflict", issues)
	}

	cycleForm := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "price_from_total", "name": "按合计调价", "enabled": true,
				"priority": 1, "trigger": "submit",
				"when": map[string]any{"field": "total", "op": "gt", "value": 100},
				"then": []any{map[string]any{"target": "price", "action": "set", "value": 1}},
			}},
		},
	}
	cycleIssues := formFormulasValidationIssuesWithContext(cycleForm, specs, detail, nil)
	if !hasDesignIssue(cycleIssues, "form.formula_dependency_cycle", "price", "total") {
		t.Fatalf("cycle issues = %+v, want entity formula and form rule cycle", cycleIssues)
	}
}

func TestFormValidationIncludesWritersFromOtherFlows(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	specs := []FormFieldSpec{
		{Field: "price", EntityType: "number"},
		{Field: "tax", EntityType: "number"},
	}
	form := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "current_tax", "name": "当前流程税额", "enabled": true,
				"priority": 1, "trigger": "submit",
				"when": map[string]any{"field": "price", "op": "gt", "value": 0},
				"then": []any{map[string]any{
					"target": "tax", "action": "set", "value": 0.1,
				}},
			}},
		},
	}
	related := model.FlowDefinition{
		ID:   2,
		Name: "另一个流程",
		FormJSON: model.JSONObject{
			"rule": []any{},
			"designer": map[string]any{
				"formulas": []any{map[string]any{
					"target": "tax", "expression": "price * 0.2",
					"result_type": "number", "scale": 2,
				}},
			},
		},
	}
	issues := formFormulasValidationIssuesWithContext(
		form, specs, detail, nil, related,
	)
	if !hasDesignIssue(
		issues,
		"form.multiple_writers",
		"flow:2:form_formula:tax",
		"form_rule:0:current_tax",
	) {
		t.Fatalf("issues = %+v, want cross-flow writer conflict", issues)
	}
}

func hasDesignIssue(issues []design.Issue, rule string, fragments ...string) bool {
	for _, issue := range issues {
		if issue.Rule != rule {
			continue
		}
		matched := true
		for _, fragment := range fragments {
			if !strings.Contains(issue.Message, fragment) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func TestApplyFormRulesComputesEntityAndFormFormulas(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1, Status: model.EntityStatusPublished},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	form := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"formulas": []any{map[string]any{
				"target": "tax", "expression": "total * 0.2",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	values := map[string]any{"price": 10, "qty": 2}
	result, err := applyFormRules(
		nil, form, detail, entity.RuntimeFieldPolicy{}, values, nil, nil, 1, 2, true,
	)
	if err != nil {
		t.Fatalf("applyFormRules error = %v", err)
	}
	if result["total"] != "20" || result["tax"] != "4" {
		t.Fatalf("result total=%v tax=%v, want 20 and 4", result["total"], result["tax"])
	}
}

func TestFlowWritePatchExcludesEntityComputedFields(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1, Status: model.EntityStatusPublished},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
		},
	}
	patch := map[string]any{
		"price": 12.5, "qty": 2, "total": 25,
	}
	removeEntityComputedFields(detail, patch)
	if _, exists := patch["total"]; exists {
		t.Fatalf("patch still contains computed field total: %+v", patch)
	}
	if patch["price"] != 12.5 || patch["qty"] != 2 {
		t.Fatalf("normal fields changed unexpectedly: %+v", patch)
	}
}

func TestFormFormulaCannotWriteReadonlyField(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1, Status: model.EntityStatusPublished},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	form := map[string]any{
		"rule": []any{},
		"designer": map[string]any{
			"formulas": []any{map[string]any{
				"target": "tax", "expression": "price * 0.2",
				"result_type": "number", "scale": 2,
			}},
		},
	}
	_, err := applyFormRules(
		nil, form, detail, entity.RuntimeFieldPolicy{}, map[string]any{"price": 10},
		nil, map[string]string{"price": "E", "tax": "R"}, 1, 2, true,
	)
	if !errors.Is(err, entity.ErrNoPermission) {
		t.Fatalf("error = %v, want ErrNoPermission", err)
	}
}

func TestEvaluateFormAndEntityFormulasDependencyOrder(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	base := map[string]rules.State{
		"price": {Visible: true}, "qty": {Visible: true},
		"total": {Visible: true, Readonly: true}, "tax": {Visible: true},
	}
	formConfigs := []formula.Config{{
		Target: "tax", Expression: "total * 0.1", ResultType: "number", Scale: formula.Int(2),
	}}
	result, err := evaluateFormAndEntityFormulas(
		detail, formConfigs, map[string]any{"price": 12.5, "qty": 3},
		base, base, 1, 2, time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC),
		map[string]any{"current_user_id": 1, "current_dept_id": 2},
	)
	if err != nil {
		t.Fatalf("evaluate error = %v", err)
	}
	if result["total"] != "37.5" || result["tax"] != "3.75" {
		t.Fatalf("total=%v tax=%v, want 37.5 and 3.75", result["total"], result["tax"])
	}
}

func TestEvaluateFormAndEntityFormulasComputesHiddenDependencies(t *testing.T) {
	detail := &entity.EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			workflowNumberField("price", "单价", 2, nil),
			workflowNumberField("qty", "数量", 0, nil),
			workflowNumberField("total", "合计", 2, &formula.Config{
				Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
			}),
			workflowNumberField("tax", "税额", 2, nil),
		},
	}
	base := map[string]rules.State{
		"price": {Visible: false}, "qty": {Visible: true},
		"total": {Visible: false, Readonly: true}, "tax": {Visible: true},
	}
	formConfigs := []formula.Config{{
		Target: "tax", Expression: "total * 0.1", ResultType: "number", Scale: formula.Int(2),
	}}
	result, err := evaluateFormAndEntityFormulas(
		detail, formConfigs, map[string]any{"price": 12.5, "qty": 3},
		base, base, 1, 2, time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC),
		map[string]any{"current_user_id": 1, "current_dept_id": 2},
	)
	if err != nil {
		t.Fatalf("evaluate error = %v", err)
	}
	if result["total"] != "37.5" || result["tax"] != "3.75" {
		t.Fatalf("hidden formula total=%v tax=%v, want 37.5 and 3.75", result["total"], result["tax"])
	}
}
