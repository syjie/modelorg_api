package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestRuntimeNodePermissionsPreserveEditableMetadataAndTrimHiddenFields(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": entity.FieldAccessEdit,
			"secret": entity.FieldAccessHidden,
		},
	}
	input := map[string]any{
		"fieldPrems": []any{
			map[string]any{"fieldId": "amount", "perm": "E"},
			map[string]any{"fieldId": "secret", "perm": "H"},
		},
	}
	filtered, _ := runtimeFilteredValue(input, policy).(map[string]any)
	items, _ := filtered["fieldPrems"].([]any)
	if len(items) != 1 {
		t.Fatalf("fieldPrems = %#v, want only readable amount", filtered["fieldPrems"])
	}
	item, _ := items[0].(map[string]any)
	if item["fieldId"] != "amount" || item["perm"] != "E" {
		t.Fatalf("runtime permission = %#v", item)
	}
}

func TestRestrictedRuntimeOmitsInlineDependencies(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{Restricts: true, Access: map[string]string{
		"amount": entity.FieldAccessRead, "secret": entity.FieldAccessHidden,
	}}
	input := model.JSONObject{
		"visible": map[string]any{"formula": "amount + 2"},
		"hidden":  map[string]any{"formula": "secret + 2"},
		"nested":  map[string]any{"formula": model.JSONObject{"expression": "secret * 2"}},
		"broken":  map[string]any{"expression": "secret + (", "target": "amount"},
		"nodeProperty": map[string]any{
			"requiredFields": []string{"amount", "secret"},
			"updateConfig":   map[string]any{"record_ref": "field:secret"},
		},
	}
	filtered := runtimeFilteredValue(input, policy).(map[string]any)
	encoded, err := json.Marshal(filtered)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret") {
		t.Fatalf("hidden reference exposed: %s", encoded)
	}
	if filtered["visible"].(map[string]any)["formula"] != "amount + 2" {
		t.Fatalf("visible formula lost: %s", encoded)
	}
	required := filtered["nodeProperty"].(map[string]any)["requiredFields"].([]any)
	if len(required) != 1 || required[0] != "amount" {
		t.Fatalf("required fields: %v", required)
	}
	original, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	full, err := json.Marshal(runtimeFilteredValue(input, entity.RuntimeFieldPolicy{}))
	if err != nil || string(original) != string(full) {
		t.Fatalf("unrestricted response changed: %s, %v", full, err)
	}
}

func TestRuntimeFilterDropsHiddenRuleAndRedactsHiddenFormula(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": entity.FieldAccessEdit,
			"secret": entity.FieldAccessHidden,
		},
	}
	input := map[string]any{
		"designer": map[string]any{
			"rules": []any{
				map[string]any{
					"id": "visible", "enabled": true,
					"when": map[string]any{"field": "amount", "op": "gt", "value": 1},
					"then": []any{
						map[string]any{"target": "amount", "action": "readonly"},
					},
				},
				map[string]any{
					"id": "probe", "enabled": true,
					"when": map[string]any{"field": "secret", "op": "eq", "value": "vip"},
					"then": []any{
						map[string]any{"target": "amount", "action": "set", "value": 9},
					},
				},
				map[string]any{
					"id": "right_probe", "enabled": true,
					"when": map[string]any{
						"field": "amount", "op": "eq", "right_field": "secret",
					},
					"then": []any{
						map[string]any{"target": "amount", "action": "set", "value": 8},
					},
				},
				map[string]any{
					"id": "action_probe", "enabled": true,
					"when": map[string]any{"field": "amount", "op": "gt", "value": 1},
					"then": []any{
						map[string]any{"target": "secret", "action": "visible", "value": true},
					},
				},
			},
			"formulas": []any{
				map[string]any{
					"id": "visible_formula", "target": "amount",
					"expression": "amount + 1", "result_type": "number",
					"formula_version": 1,
				},
				map[string]any{
					"id": "system_formula", "target": "amount",
					"expression": "today", "result_type": "date",
					"formula_version": 1,
				},
				map[string]any{
					"id": "secret_formula", "target": "amount",
					"expression": "secret + 1", "result_type": "number",
					"formula_version": 1,
				},
			},
		},
	}
	filtered, _ := runtimeFilteredValue(input, policy).(map[string]any)
	designer, _ := filtered["designer"].(map[string]any)
	rulesList, _ := designer["rules"].([]any)
	if len(rulesList) != 1 {
		t.Fatalf("rules = %#v, want only visible rule", designer["rules"])
	}
	formulas, _ := designer["formulas"].([]any)
	if len(formulas) != 3 {
		t.Fatalf("formulas = %#v, want visible and redacted formula", designer["formulas"])
	}
	systemFormula, _ := formulas[1].(map[string]any)
	if systemFormula["expression"] != "today" {
		t.Fatalf("system formula was redacted: %#v", systemFormula)
	}
	redacted, _ := formulas[2].(map[string]any)
	if redacted["redacted"] != true || redacted["expression"] != "" {
		t.Fatalf("redacted formula = %#v", redacted)
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		t.Fatalf("marshal filtered metadata: %v", err)
	}
	if strings.Contains(string(encoded), "secret") ||
		strings.Contains(string(encoded), "vip") {
		t.Fatalf("runtime metadata leaked hidden field: %s", encoded)
	}
}

func TestRuntimeFilterChecksLookupSourceAgainstTargetPolicy(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{Restricts: false}
	lookupPolicies := map[string]map[string]bool{
		"target_id": {"id": true, "secret": false},
	}
	input := map[string]any{
		"rules": []any{
			map[string]any{
				"id": "hidden_source", "enabled": true,
				"when": map[string]any{"field": "amount", "op": "gt", "value": 1},
				"then": []any{map[string]any{
					"target": "amount", "action": "fill_lookup",
					"lookup_field": "target_id", "source_field": "secret",
				}},
			},
			map[string]any{
				"id": "visible_source", "enabled": true,
				"when": map[string]any{"field": "amount", "op": "gt", "value": 1},
				"then": []any{map[string]any{
					"target": "amount", "action": "fill_lookup",
					"lookup_field": "target_id", "source_field": "id",
				}},
			},
		},
	}
	filtered, _ := runtimeFilteredValueWithLookups(
		input, policy, lookupPolicies,
	).(map[string]any)
	rulesList, _ := filtered["rules"].([]any)
	if len(rulesList) != 1 {
		t.Fatalf("rules = %#v, want only readable lookup source", filtered["rules"])
	}
	rule, _ := rulesList[0].(map[string]any)
	if rule["id"] != "visible_source" {
		t.Fatalf("remaining rule = %#v", rule)
	}
}

func TestRuntimeFilterPrunesHiddenApprovalAndCopyFieldReferences(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount":   entity.FieldAccessEdit,
			"reviewer": entity.FieldAccessRead,
			"secret":   entity.FieldAccessHidden,
		},
	}
	input := map[string]any{
		"nodeProperty": map[string]any{
			"name":                  "保留配置",
			"formDeptFieldId":       "secret",
			"formMemberFieldIds":    []any{"reviewer", "secret"},
			"form_member_field_ids": []any{"reviewer", "secret"},
			"copyerConditionConfig": map[string]any{
				"fields":   []any{"reviewer", "secret"},
				"values":   map[string]any{"reviewer": "visible", "secret": "vip"},
				"operator": "any",
			},
			"displayLogic": map[string]any{
				"targetField": "reviewer", "sourceField": "secret",
			},
			"snakeDisplayLogic": map[string]any{
				"target_field": "reviewer", "source_field": "secret",
			},
			"legacyField": map[string]any{
				"field_id": "secret",
			},
		},
	}
	filtered, _ := runtimeFilteredValue(input, policy).(map[string]any)
	property, _ := filtered["nodeProperty"].(map[string]any)
	if _, exists := property["formDeptFieldId"]; exists {
		t.Fatalf("hidden department field remained: %#v", property)
	}
	members, _ := property["formMemberFieldIds"].([]any)
	if len(members) != 1 || members[0] != "reviewer" {
		t.Fatalf("formMemberFieldIds = %#v, want reviewer only", property["formMemberFieldIds"])
	}
	snakeMembers, _ := property["form_member_field_ids"].([]any)
	if len(snakeMembers) != 1 || snakeMembers[0] != "reviewer" {
		t.Fatalf(
			"form_member_field_ids = %#v, want reviewer only",
			property["form_member_field_ids"],
		)
	}
	copyer, _ := property["copyerConditionConfig"].(map[string]any)
	copyFields, _ := copyer["fields"].([]any)
	if len(copyFields) != 1 || copyFields[0] != "reviewer" ||
		copyer["operator"] != "any" {
		t.Fatalf("copyer config = %#v", copyer)
	}
	copyValues, _ := copyer["values"].(map[string]any)
	if len(copyValues) != 1 || copyValues["reviewer"] != "visible" {
		t.Fatalf("copyer values = %#v, want visible reviewer only", copyValues)
	}
	if property["name"] != "保留配置" {
		t.Fatalf("unrelated property was dropped: %#v", property)
	}
	if _, exists := property["displayLogic"]; exists {
		t.Fatalf("display logic exposing hidden field remained: %#v", property)
	}
	if _, exists := property["snakeDisplayLogic"]; exists {
		t.Fatalf(
			"snake display logic exposing hidden field remained: %#v",
			property["snakeDisplayLogic"],
		)
	}
	if _, exists := property["legacyField"]; exists {
		t.Fatalf("snake_case field reference remained: %#v", property)
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret") {
		t.Fatalf("runtime node metadata leaked hidden field: %s", encoded)
	}
	if strings.Contains(string(encoded), "vip") {
		t.Fatalf("runtime node metadata leaked hidden field value: %s", encoded)
	}
}

func TestRuntimeFilterRedactsTransitiveHiddenFormulaDependencies(t *testing.T) {
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": entity.FieldAccessHidden,
			"middle": entity.FieldAccessRead,
			"result": entity.FieldAccessRead,
		},
	}
	input := map[string]any{
		"designer": map[string]any{
			"formulas": []any{
				map[string]any{
					"target": "middle", "expression": "secret + 1",
					"result_type": "number", "formula_version": 1,
				},
				map[string]any{
					"target": "result", "expression": "middle * 2",
					"result_type": "number", "formula_version": 1,
				},
			},
		},
	}
	filtered, _ := runtimeFilteredValue(input, policy).(map[string]any)
	designer, _ := filtered["designer"].(map[string]any)
	formulas, _ := designer["formulas"].([]any)
	if len(formulas) != 2 {
		t.Fatalf("formulas = %#v, want two redacted entries", designer["formulas"])
	}
	for index, item := range formulas {
		formula, _ := item.(map[string]any)
		if formula["redacted"] != true || formula["expression"] != "" {
			t.Fatalf("formula %d was not redacted: %#v", index, formula)
		}
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret") {
		t.Fatalf("transitive formula metadata leaked hidden source: %s", encoded)
	}
}

func TestRuntimeVisibilityDropsRulesReadingFormulaDerivedField(t *testing.T) {
	fields := []model.EntityField{
		{
			Field: "secret", Type: "input", Status: model.FieldStatusEnabled,
		},
		workflowNumberField("leak", "派生值", 0, &formula.Config{
			Expression: "secret", ResultType: "number",
		}),
		{
			Field: "result", Type: "number", Status: model.FieldStatusEnabled,
		},
	}
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": entity.FieldAccessHidden,
			"leak":   entity.FieldAccessRead,
			"result": entity.FieldAccessEdit,
		},
	}
	visibility := entity.NewFieldVisibility(policy, fields)
	input := map[string]any{
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "derived_probe", "enabled": true, "priority": 1,
				"when": map[string]any{"field": "leak", "op": "gt", "value": 0},
				"then": []any{map[string]any{
					"target": "result", "action": "set", "value": 1,
				}},
			}},
		},
	}
	filtered, _ := runtimeFilteredValueWithVisibility(
		input, visibility, nil,
	).(map[string]any)
	designer, _ := filtered["designer"].(map[string]any)
	if rules, _ := designer["rules"].([]any); len(rules) != 0 {
		t.Fatalf("rule exposing derived hidden value remained: %#v", designer["rules"])
	}
}
