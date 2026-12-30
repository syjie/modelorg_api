package entity

import (
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

func TestDependencyFlowWritersAccumulatesAcrossDefinitions(t *testing.T) {
	definition := func(id int64) model.FlowDefinition {
		return model.FlowDefinition{
			ID: id, Name: "流程",
			FormJSON: model.JSONObject{
				"designer": map[string]any{
					"formulas": []any{
						map[string]any{"target": "amount", "expression": "price"},
					},
				},
			},
		}
	}
	writers := dependencyFlowWriters(
		map[string][]string{"amount": {"rule:entity_rule"}},
		[]model.FlowDefinition{definition(11), definition(22)},
	)
	joined := strings.Join(writers["amount"], ",")
	for _, want := range []string{
		"rule:entity_rule", "form_formula:11:amount", "form_formula:22:amount",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("writers = %v, missing %s", writers["amount"], want)
		}
	}
}

func TestDependencyFlowUpdateNodeCountsAsWriterAndDependency(t *testing.T) {
	definition := model.FlowDefinition{
		ID: 33, EntityID: 1, Name: "自动更新",
		FlowJSON: model.JSONArray{{
			"nodeId": "set_total",
			"nodeProperty": map[string]any{
				"updateConfig": map[string]any{
					"target_entity_id": 1,
					"record_ref":       "current",
					"mapping": []any{map[string]any{
						"target": "total",
						"source": map[string]any{
							"kind": "field", "field": "subtotal",
						},
						"missing": "error",
					}},
				},
			},
		}},
	}
	writers := dependencyFlowWriters(
		map[string][]string{"total": {"rule:entity_rule"}},
		[]model.FlowDefinition{definition},
	)
	if joined := strings.Join(writers["total"], ","); !strings.Contains(
		joined, "flow_update:33:set_total",
	) {
		t.Fatalf("update writer missing: %v", writers["total"])
	}
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{
				ID: 1, EntityID: 1, Field: "subtotal", Type: "number",
				Label: "小计", Status: model.FieldStatusEnabled,
			},
			{
				ID: 2, EntityID: 1, Field: "total", Type: "number",
				Label: "合计", Status: model.FieldStatusEnabled,
			},
		},
	}
	analysis := analyzeEntityDependencies(
		detail, nil, []model.FlowDefinition{definition},
	)
	if !strings.Contains(
		strings.Join(analysis.writers["total"], ","),
		"flow_update:33:set_total",
	) || !strings.Contains(
		strings.Join(analysis.edges["subtotal"], ","), "total",
	) {
		t.Fatalf("update dependency analysis = %+v", analysis)
	}
	ruleList := []rules.Rule{{
		ID: "base_total", Enabled: true,
		Then: []rules.Action{{
			Target: "total", Action: rules.ActionSet, Value: 1,
		}},
	}}
	issues := ValidateEntityDependencySet(
		detail, ruleList, []model.FlowDefinition{definition},
	)
	for _, issue := range issues {
		if issue.Rule == "rule.multiple_writers" &&
			issue.Field == "total" &&
			strings.Contains(issue.Message, "flow_update:33:set_total") {
			return
		}
	}
	t.Fatalf("missing update writer conflict: %+v", issues)
}

func TestValidateEntityDependencySetBlocksFlowWriterForCandidateRelation(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{
				ID: 1, EntityID: 1, Field: "total", Type: "number",
				Label: "合计", Status: model.FieldStatusEnabled,
			},
		},
	}
	candidate := model.EntityField{
		EntityID: 1, Field: "customer", Type: "lookup",
		Label: "客户", Status: model.FieldStatusEnabled,
	}
	candidateRelation := &model.EntityRelation{
		EntityID: 1, Type: "lookup", TargetEntityID: 2,
		WritebackJSON: map[string]any{
			"total": map[string]any{
				"source_field": "customer_total",
				"overwrite":    true,
			},
		},
	}
	merged := entityDetailWithFieldCandidate(
		detail, candidate, candidateRelation,
	)
	definition := model.FlowDefinition{
		ID: 9, Name: "写入合计",
		FormJSON: model.JSONObject{
			"designer": map[string]any{
				"rules": []any{map[string]any{
					"id": "set_total", "enabled": true, "priority": 1,
					"when": map[string]any{
						"field": "customer", "op": "not_empty",
					},
					"then": []any{map[string]any{
						"target": "total", "action": "set", "value": 10,
					}},
				}},
			},
		},
	}
	issues := ValidateEntityDependencySet(
		merged, nil, []model.FlowDefinition{definition},
	)
	for _, issue := range issues {
		if issue.Rule == "rule.multiple_writers" &&
			issue.Field == "total" &&
			strings.Contains(issue.Message, "relation_field:customer") &&
			strings.Contains(issue.Message, "form_rule:9:set_total") {
			return
		}
	}
	t.Fatalf("missing candidate relation and flow writer conflict: %+v", issues)
}

func TestValidateEntityDependencySetDetectsCrossLayerCycle(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			{
				Field: "customer", Type: "number", Label: "客户",
				Status: model.FieldStatusEnabled,
			},
			{
				Field: "total", Type: "number", Label: "合计",
				Status: model.FieldStatusEnabled,
			},
		},
	}
	ruleList := []rules.Rule{{
		ID: "total_from_customer", Enabled: true, Priority: 1,
		When: rules.Condition{
			Field: "customer", Op: "gt", Value: 0,
		},
		Then: []rules.Action{{
			Target: "total", Action: rules.ActionSet, Value: 1,
		}},
	}}
	definition := model.FlowDefinition{
		ID: 10, Name: "客户公式",
		FormJSON: model.JSONObject{
			"designer": map[string]any{
				"formulas": []any{map[string]any{
					"target": "customer", "expression": "total + 1",
					"result_type": "number",
				}},
			},
		},
	}
	issues := ValidateEntityDependencySet(
		detail,
		ruleList,
		[]model.FlowDefinition{definition},
	)
	for _, issue := range issues {
		if issue.Rule == "formula.dependency_cycle" &&
			strings.Contains(issue.Message, "customer") &&
			strings.Contains(issue.Message, "total") {
			return
		}
	}
	t.Fatalf("missing entity/flow dependency cycle: %+v", issues)
}

func TestAnalyzeEntityDependenciesIncludesFormulaWriter(t *testing.T) {
	field := numberField("total", "合计", 2, &formula.Config{
		Expression: "1", ResultType: "number", Scale: formula.Int(2),
	})
	analysis := analyzeEntityDependencies(
		&EntityDetail{
			Entity: &model.Entity{ID: 1},
			Fields: []model.EntityField{field},
		},
		nil,
		nil,
	)
	if ids := analysis.writers["total"]; len(ids) != 1 ||
		ids[0] != "entity_formula:total" {
		t.Fatalf("formula writers = %#v", ids)
	}
}

func TestUniqueConstraintConflictAlwaysMapsToBusinessConflict(t *testing.T) {
	for _, constraint := range []string{"idx_customers_code", ""} {
		err := uniqueConstraintConflict(constraint)
		if !errors.Is(err, ErrUniqueConflict) {
			t.Fatalf("uniqueConstraintConflict(%q) = %v, want ErrUniqueConflict", constraint, err)
		}
	}
}
