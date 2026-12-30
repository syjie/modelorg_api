package rules

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestCompareRejectsFractionSyntaxAndKeepsLargeIntegersExact(t *testing.T) {
	matched, err := Compare("1/2", "eq", "0.5")
	if err != nil {
		t.Fatalf("Compare fraction string error = %v", err)
	}
	if matched {
		t.Fatal(`"1/2" must remain text instead of the fraction 0.5`)
	}
	matched, err = Compare("9007199254740993", "gt", "9007199254740992")
	if err != nil || !matched {
		t.Fatalf("large integer compare = (%v, %v), want (true, nil)", matched, err)
	}
}

func TestCompareTreatsRuntimeAndSampleDatesConsistently(t *testing.T) {
	instant := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, operation := range []string{"eq", "gte", "lte"} {
		matched, err := Compare(instant, operation, "2026-01-01T00:00:00Z")
		if err != nil || !matched {
			t.Fatalf("runtime date %s sample string = (%v, %v), want true", operation, matched, err)
		}
		matched, err = Compare("2026-01-01T00:00:00Z", operation, instant)
		if err != nil || !matched {
			t.Fatalf("sample string %s runtime date = (%v, %v), want true", operation, matched, err)
		}
	}
	matched, err := Compare(instant.Add(time.Hour), "gt", "2026-01-01T00:00:00Z")
	if err != nil || !matched {
		t.Fatalf("runtime date gt sample string = (%v, %v), want true", matched, err)
	}
	matched, err = Compare(
		"2026-01-01T08:00:00+08:00", "eq", "2026-01-01T00:00:00Z",
	)
	if err != nil || !matched {
		t.Fatalf("equivalent timezone dates = (%v, %v), want true", matched, err)
	}
}

func TestDecodePreservesLargeRuleNumbers(t *testing.T) {
	decoded, err := Decode([]any{map[string]any{
		"id": "large",
		"when": map[string]any{
			"field": "amount", "op": "gt", "value": json.Number("9007199254740993"),
		},
		"then": []any{map[string]any{
			"target": "copy", "action": "set", "value": json.Number("99999999999999.99"),
		}},
	}})
	if err != nil {
		t.Fatalf("Decode error = %v", err)
	}
	number, ok := decoded[0].When.Value.(json.Number)
	if !ok || number.String() != "9007199254740993" {
		t.Fatalf("condition value = %#v, want exact json.Number", decoded[0].When.Value)
	}
	actionNumber, ok := decoded[0].Then[0].Value.(json.Number)
	if !ok || actionNumber.String() != "99999999999999.99" {
		t.Fatalf("action value = %#v, want exact json.Number", decoded[0].Then[0].Value)
	}
}

func TestEvaluateNestedConditionsAndFalseZero(t *testing.T) {
	ruleList := []Rule{
		{
			ID: "special", Enabled: true, Priority: 10,
			When: Condition{All: []Condition{
				{Field: "kind", Op: "eq", Value: "special"},
				{Any: []Condition{
					{Field: "enabled", Op: "not_empty"},
					{Field: "amount", Op: "gt", Value: 0},
				}},
			}},
			Then: []Action{
				{Target: "note", Action: ActionVisible, Value: true},
				{Target: "note", Action: ActionRequired, Value: true},
				{Target: "amount", Action: ActionSet, Value: 5},
			},
			Else: []Action{{Target: "note", Action: ActionVisible, Value: false}},
		},
	}
	base := map[string]State{
		"note":   {Visible: true},
		"amount": {Visible: true},
	}
	result, err := Evaluate(map[string]any{
		"kind": "special", "enabled": false, "amount": 0,
	}, base, ruleList)
	if err != nil {
		t.Fatal(err)
	}
	if !result.States["note"].Visible || !result.States["note"].Required {
		t.Fatalf("false and zero must count as present values: %+v", result.States["note"])
	}
	if result.Values["amount"] != 5 {
		t.Fatalf("set action did not apply: %#v", result.Values["amount"])
	}
}

func TestFilterOptionsAcceptsLegacyCommaString(t *testing.T) {
	evaluation, err := Evaluate(
		map[string]any{"kind": "special"},
		nil,
		[]Rule{{
			ID: "legacy", Enabled: true, Priority: 10,
			When: Condition{Field: "kind", Op: "eq", Value: "special"},
			Then: []Action{{
				Target: "choice", Action: ActionFilterOptions,
				Value: "A, B, ",
			}},
		}},
	)
	if err != nil {
		t.Fatalf("Evaluate error = %v", err)
	}
	got := evaluation.States["choice"].Options
	if len(got) != 2 || got[0] != "A" || got[1] != "B" {
		t.Fatalf("allowed options = %#v, want [A B]", got)
	}
}

func TestValidationReportsConflictAndCycle(t *testing.T) {
	fields := map[string]FieldSpec{
		"a": {Field: "a", Writable: true},
		"b": {Field: "b", Writable: true},
	}
	ruleList := []Rule{
		{
			ID: "write_a", Enabled: true, Priority: 10,
			When: Condition{Field: "b", Op: "eq", Value: 1},
			Then: []Action{{Target: "a", Action: ActionSet, Value: 2}},
		},
		{
			ID: "write_b", Enabled: true, Priority: 10,
			When: Condition{Field: "a", Op: "eq", Value: 2},
			Then: []Action{{Target: "b", Action: ActionSet, Value: 1}},
		},
	}
	issues := Validate(ValidateInput{Rules: ruleList, Fields: fields, Mode: "form"})
	foundCycle := false
	for _, issue := range issues {
		if issue.Code == "rule.dependency_cycle" {
			foundCycle = true
		}
	}
	if !foundCycle {
		t.Fatalf("missing dependency cycle issue: %+v", issues)
	}
}

func TestValidationRejectsDuplicatePriorityWriterAndReadonlyTarget(t *testing.T) {
	fields := map[string]FieldSpec{
		"locked": {Field: "locked", Writable: false},
		"target": {Field: "target", Writable: true},
	}
	ruleList := []Rule{
		{ID: "one", Enabled: true, Priority: 1, Then: []Action{{Target: "target", Action: ActionSet, Value: 1}}},
		{ID: "two", Enabled: true, Priority: 1, Then: []Action{{Target: "target", Action: ActionSet, Value: 2}}},
		{ID: "locked", Enabled: true, Priority: 2, Then: []Action{{Target: "locked", Action: ActionSet, Value: 1}}},
	}
	issues := Validate(ValidateInput{Rules: ruleList, Fields: fields, Mode: "entity"})
	want := map[string]bool{
		"rule.write_conflict":         false,
		"rule.action_target_readonly": false,
	}
	for _, issue := range issues {
		if _, ok := want[issue.Code]; ok {
			want[issue.Code] = true
		}
	}
	for code, found := range want {
		if !found {
			t.Fatalf("missing %s in %+v", code, issues)
		}
	}
}

func TestValidationRejectsUnavailableLookupSource(t *testing.T) {
	fields := map[string]FieldSpec{
		"lookup": {
			Field: "lookup", Type: "lookup", Writable: true,
			LookupSources: map[string]LookupSourceSpec{
				"name":    {Type: "input", Supported: true},
				"amount":  {Type: "number", Supported: true},
				"hidden":  {Type: "input", Supported: false},
				"created": {Type: "datetime", Supported: false},
			},
		},
		"label": {Field: "label", Type: "input", Writable: true},
	}
	for _, source := range []string{"", "missing", "hidden", "amount"} {
		action := Action{
			Target: "label", Action: ActionFillLookup,
			LookupField: "lookup", SourceField: source,
		}
		issues := Validate(ValidateInput{
			Rules: []Rule{{
				ID: "copy", Enabled: true, Priority: 1,
				Then: []Action{action},
			}},
			Fields: fields,
			Mode:   "form",
		})
		found := false
		for _, issue := range issues {
			if source == "amount" && issue.Code == "rule.lookup_source_type_invalid" {
				found = true
			}
			if source != "amount" && issue.Code == "rule.lookup_source_invalid" ||
				source == "" && issue.Code == "rule.lookup_mapping_missing" {
				found = true
			}
		}
		if !found {
			t.Fatalf("source %q did not report unavailable lookup source: %+v", source, issues)
		}
	}
}

func TestCompareBetweenAndContains(t *testing.T) {
	if matched, err := Compare(5, "between", []any{1, 5}); err != nil || !matched {
		t.Fatalf("between 1..5 did not match 5: %v, %v", matched, err)
	}
	if matched, err := Compare("验收说明", "contains", "说明"); err != nil || !matched {
		t.Fatalf("contains did not match: %v, %v", matched, err)
	}
	if IsEmpty(false) || IsEmpty(0) || !IsEmpty(nil) || !IsEmpty("  ") {
		t.Fatal("empty semantics must distinguish false and zero from missing values")
	}
}

func TestEvaluateUsesTopologyAndLowerPriorityWinner(t *testing.T) {
	ruleList := []Rule{
		{
			ID: "consumer", Enabled: true, Priority: 1,
			When: Condition{Field: "b", Op: "eq", Value: 1},
			Then: []Action{{Target: "c", Action: ActionSet, Value: "reached"}},
		},
		{
			ID: "writer", Enabled: true, Priority: 20,
			When: Condition{Field: "a", Op: "eq", Value: 1},
			Then: []Action{{Target: "b", Action: ActionSet, Value: 1}},
		},
		{
			ID: "loser", Enabled: true, Priority: 30,
			When: Condition{Field: "a", Op: "eq", Value: 1},
			Then: []Action{{Target: "b", Action: ActionSet, Value: 2}},
		},
		{
			ID: "winner", Enabled: true, Priority: 10,
			When: Condition{Field: "a", Op: "eq", Value: 1},
			Then: []Action{{Target: "b", Action: ActionSet, Value: 1}},
		},
	}
	result, err := Evaluate(
		map[string]any{"a": 1},
		map[string]State{"a": {Visible: true}, "b": {Visible: true}, "c": {Visible: true}},
		ruleList,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Values["b"] != 1 || result.Values["c"] != "reached" {
		t.Fatalf("topology/priority result = %#v", result.Values)
	}
}

func TestFillLookupReadsLookupFieldInTopologyAndCycleValidation(t *testing.T) {
	ruleList := []Rule{
		{
			ID: "fill", Enabled: true, Priority: 1,
			When: Condition{Field: "go", Op: "eq", Value: 1},
			Then: []Action{{
				Target: "name", Action: ActionFillLookup,
				LookupField: "lookup", SourceField: "name", Overwrite: true,
			}},
		},
		{
			ID: "change-lookup", Enabled: true, Priority: 20,
			When: Condition{Field: "go", Op: "eq", Value: 1},
			Then: []Action{{Target: "lookup", Action: ActionSet, Value: 2}},
		},
	}
	result, err := EvaluateWithResolver(
		map[string]any{"go": 1, "lookup": 1},
		map[string]State{
			"go": {Visible: true}, "lookup": {Visible: true},
			"name": {Visible: true},
		},
		ruleList,
		func(action Action, values map[string]any) (any, bool, error) {
			records := map[string]string{"1": "A", "2": "B"}
			value, exists := records[fmt.Sprint(values[action.LookupField])]
			return value, exists, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Values["name"] != "B" {
		t.Fatalf("fill_lookup topology result = %#v, want B", result.Values)
	}
	cycleRules := []Rule{
		ruleList[0],
		{
			ID: "cycle", Enabled: true, Priority: 2,
			When: Condition{Field: "name", Op: "eq", Value: "B"},
			Then: []Action{{Target: "lookup", Action: ActionSet, Value: 2}},
		},
	}
	issues := Validate(ValidateInput{
		Rules: cycleRules,
		Fields: map[string]FieldSpec{
			"go":     {Field: "go", Writable: true},
			"lookup": {Field: "lookup", Type: "lookup", Writable: true},
			"name":   {Field: "name", Writable: true},
		},
		Mode: "form",
	})
	for _, issue := range issues {
		if issue.Code == "rule.dependency_cycle" {
			return
		}
	}
	t.Fatalf("fill_lookup cycle was not reported: %+v", issues)
}

func TestEvaluateKeepsPermissionCeilingAndBaseRequired(t *testing.T) {
	ruleList := []Rule{{
		ID: "switch", Enabled: true, Priority: 1,
		When: Condition{Field: "kind", Op: "eq", Value: "show"},
		Then: []Action{
			{Target: "secret", Action: ActionVisible, Value: true},
			{Target: "secret", Action: ActionRequired, Value: true},
			{Target: "locked", Action: ActionReadonly, Value: false},
			{Target: "note", Action: ActionVisible, Value: false},
		},
		Else: []Action{{Target: "note", Action: ActionVisible, Value: true}},
	}}
	base := map[string]State{
		"secret": {Visible: false},
		"locked": {Visible: true, Readonly: true},
		"note":   {Visible: true, Required: true},
	}
	hidden, err := Evaluate(map[string]any{"kind": "show"}, base, ruleList)
	if err != nil {
		t.Fatal(err)
	}
	if hidden.States["secret"].Visible || hidden.States["secret"].Required {
		t.Fatalf("base hidden field was exposed: %+v", hidden.States["secret"])
	}
	if !hidden.States["locked"].Readonly {
		t.Fatalf("base readonly was relaxed: %+v", hidden.States["locked"])
	}
	shown, err := Evaluate(map[string]any{"kind": "other"}, base, ruleList)
	if err != nil {
		t.Fatal(err)
	}
	if !shown.States["note"].Visible || !shown.States["note"].Required {
		t.Fatalf("base required was lost after hide/show: %+v", shown.States["note"])
	}
}

func TestEvaluateFiltersTriggersAndResolvesSystemVariables(t *testing.T) {
	ruleList := []Rule{
		{
			ID: "load", Enabled: true, Priority: 1, Trigger: TriggerPageLoad,
			Then: []Action{{Target: "result", Action: ActionSet, Value: "loaded"}},
		},
		{
			ID: "click", Enabled: true, Priority: 1, Trigger: TriggerButtonClick,
			Then: []Action{{Target: "result", Action: ActionSet, Value: "clicked"}},
		},
		{
			ID: "variable", Enabled: true, Priority: 1, Trigger: TriggerSubmit,
			When: Condition{Left: &Operand{Kind: "variable", Variable: "current_user_id"},
				Op: "eq", Right: &Operand{Kind: "constant", Value: 7}},
			Then: []Action{{Target: "result", Action: ActionSet, Value: "matched"}},
		},
	}
	result, err := EvaluateForTriggersWithContext(
		map[string]any{},
		map[string]State{"result": {Visible: true}},
		ruleList,
		[]string{TriggerSubmit},
		map[string]any{"current_user_id": 7},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Values["result"] != "matched" {
		t.Fatalf("trigger/system variable result = %#v", result.Values["result"])
	}
	issues := Validate(ValidateInput{
		Rules:  []Rule{{ID: "entity_click", Enabled: true, Trigger: TriggerButtonClick}},
		Fields: map[string]FieldSpec{},
		Mode:   "entity",
	})
	for _, issue := range issues {
		if issue.Code == "rule.trigger_invalid" {
			t.Fatalf("entity button trigger should be supported: %+v", issues)
		}
	}
}

func TestJumpActionIsValidatedAndEvaluatedWithoutWritingFields(t *testing.T) {
	fields := map[string]FieldSpec{
		"go":   {Field: "go", Type: "input", Writable: true},
		"note": {Field: "note", Type: "input", Writable: true},
	}
	valid := []Rule{{
		ID: "jump_tasks", Enabled: true, Priority: 1, Trigger: TriggerFieldChange,
		When: Condition{Field: "go", Op: "eq", Value: "yes"},
		Then: []Action{
			{Action: ActionJump, Value: " /app/tasks "},
			{Action: ActionJump, Value: "https://evil.example/ignored"},
		},
	}}
	for _, issue := range Validate(ValidateInput{
		Rules: []Rule{{
			ID: "valid_jump", Enabled: true, Trigger: TriggerButtonClick,
			When: Condition{Field: "go", Op: "not_empty"},
			Then: []Action{{Action: ActionJump, Value: "/app/tasks"}},
		}},
		Fields: fields,
		Mode:   "entity",
	}) {
		if issue.Code == "rule.jump_target_invalid" ||
			issue.Code == "rule.action_target_invalid" ||
			issue.Code == "rule.action_invalid" {
			t.Fatalf("valid jump action was rejected: %+v", issue)
		}
	}
	result, err := EvaluateForTriggersWithContext(
		map[string]any{"go": "yes", "note": "keep"},
		map[string]State{
			"go":   {Visible: true},
			"note": {Visible: true},
		},
		valid,
		[]string{TriggerFieldChange},
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("EvaluateForTriggersWithContext error = %v", err)
	}
	if result.Jump != "/app/tasks" {
		t.Fatalf("jump = %q, want /app/tasks", result.Jump)
	}
	if result.Values["note"] != "keep" {
		t.Fatalf("jump action changed field values: %#v", result.Values)
	}
	if !result.States["note"].Visible {
		t.Fatalf("jump action changed field states: %#v", result.States)
	}

	for _, target := range []string{
		"", "https://evil.example", "//evil.example", `/app\evil`,
		"/app/tasks\nnext", "javascript:alert(1)", "/" + string(make([]byte, 2048)),
	} {
		issues := Validate(ValidateInput{
			Rules: []Rule{{
				ID: "invalid_jump", Enabled: true, Trigger: TriggerPageLoad,
				When: Condition{Field: "go", Op: "not_empty"},
				Then: []Action{{Action: ActionJump, Value: target}},
			}},
			Fields: fields,
			Mode:   "form",
		})
		found := false
		for _, issue := range issues {
			if issue.Code == "rule.jump_target_invalid" {
				found = true
			}
		}
		if !found {
			t.Fatalf("invalid jump target %q was not rejected: %+v", target, issues)
		}
	}
}
