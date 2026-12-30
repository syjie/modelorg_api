package entity

import (
	"testing"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
)

func TestRuntimeFieldPolicyOnlyAllowsExplicitGrants(t *testing.T) {
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessHidden,
			"note":   FieldAccessRead,
			"amount": FieldAccessEdit,
		},
	}
	if policy.CanRead("secret") || policy.CanWrite("secret") {
		t.Fatal("hidden field must not be readable or writable")
	}
	if !policy.CanRead("note") || policy.CanWrite("note") {
		t.Fatal("read field must be readable but not writable")
	}
	if !policy.CanRead("amount") || !policy.CanWrite("amount") {
		t.Fatal("edit field must be readable and writable")
	}
	if policy.CanRead("missing") {
		t.Fatal("missing grant must default to hidden")
	}

	fields := []model.EntityField{
		{ID: 1, Field: "secret"},
		{ID: 2, Field: "note"},
	}
	if got := len(policy.ReadableFields(fields)); got != 1 {
		t.Fatalf("readable fields = %d, want 1", got)
	}
	row := map[string]any{"secret": "x", "note": "ok"}
	removeRestrictedFields(policy, fields, row)
	if _, exists := row["secret"]; exists {
		t.Fatal("restricted field remained in response row")
	}
	if row["note"] != "ok" {
		t.Fatal("readable field was removed")
	}
}

func TestIntersectRuntimeFieldPoliciesUsesLeastPrivilege(t *testing.T) {
	identity := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessRead,
			"note":   FieldAccessEdit,
		},
	}
	operator := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessHidden,
			"note":   FieldAccessRead,
		},
	}
	combined := intersectRuntimeFieldPolicies(identity, operator)
	if combined.CanRead("secret") || combined.CanWrite("secret") {
		t.Fatalf("hidden operator field survived intersection: %#v", combined)
	}
	if !combined.CanRead("note") || combined.CanWrite("note") {
		t.Fatalf("intersection did not keep least privilege: %#v", combined)
	}

	unrestricted := RuntimeFieldPolicy{Restricts: false}
	combined = intersectRuntimeFieldPolicies(identity, unrestricted)
	if !combined.CanRead("secret") || !combined.CanWrite("note") {
		t.Fatalf("unrestricted principal reduced the other policy: %#v", combined)
	}
	combined = intersectRuntimeFieldPolicies(unrestricted, unrestricted)
	if combined.Restricts || !combined.CanRead("missing") {
		t.Fatalf("unrestricted policies became restricted: %#v", combined)
	}
}

func TestQueryFieldAccessRejectsRestrictedFilterAndSort(t *testing.T) {
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessHidden,
			"note":   FieldAccessRead,
		},
	}
	fields := []model.EntityField{
		{ID: 1, Field: "secret"},
		{ID: 2, Field: "note"},
	}
	if err := validateQueryFieldAccess(policy, fields, map[string]any{"secret": "x"}, "", nil); err == nil {
		t.Fatal("hidden-field filter must be rejected")
	}
	if err := validateQueryFieldAccess(policy, fields, nil, "-secret", nil); err == nil {
		t.Fatal("hidden-field sort must be rejected")
	}
	if err := validateQueryFieldAccess(policy, fields, map[string]any{"note": "x"}, "-note", nil); err != nil {
		t.Fatalf("readable field query rejected: %v", err)
	}
}

func TestFormulaDerivedValueCannotRevealRestrictedSource(t *testing.T) {
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret":  FieldAccessHidden,
			"leak":    FieldAccessRead,
			"derived": FieldAccessRead,
			"note":    FieldAccessRead,
		},
	}
	fields := []model.EntityField{
		{ID: 1, Field: "secret", Type: "number", Status: model.FieldStatusEnabled},
		numberField("leak", "泄漏值", 0, &formula.Config{
			Expression: "secret + 1", ResultType: "number",
		}),
		numberField("derived", "传递值", 0, &formula.Config{
			Expression: "leak * 2", ResultType: "number",
		}),
		{ID: 4, Field: "note", Type: "input", Status: model.FieldStatusEnabled},
	}
	row := map[string]any{
		"secret": 7, "leak": 8, "derived": 16, "note": "ok",
	}
	removeRestrictedFields(policy, fields, row)
	for _, field := range []string{"secret", "leak", "derived"} {
		if _, exists := row[field]; exists {
			t.Fatalf("sensitive value %s remained in response: %#v", field, row)
		}
	}
	if row["note"] != "ok" {
		t.Fatalf("unrelated readable value removed: %#v", row)
	}
	if err := validateQueryFieldAccess(
		policy, fields, map[string]any{"derived": 16}, "", nil,
	); err == nil {
		t.Fatal("filtering by a hidden-derived formula value must be rejected")
	}
	if FieldValueReadable(policy, fields, "derived") {
		t.Fatal("transitive hidden formula dependency reported as readable")
	}
}

func TestFormulaVisibilityDemotesTransitiveFieldsAndTitles(t *testing.T) {
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret":  FieldAccessHidden,
			"leak":    FieldAccessRead,
			"derived": FieldAccessEdit,
			"note":    FieldAccessRead,
		},
	}
	fields := []model.EntityField{
		{ID: 1, Field: "secret", Type: "input", Status: model.FieldStatusEnabled},
		numberField("leak", "泄漏值", 0, &formula.Config{
			Expression: "secret", ResultType: "number",
		}),
		numberField("derived", "传递值", 0, &formula.Config{
			Expression: "leak + 1", ResultType: "number",
		}),
		{ID: 4, Field: "note", Type: "input", Status: model.FieldStatusEnabled},
	}
	restricted := restrictFormulaFieldAccess(policy, fields)
	if restricted.CanRead("leak") || restricted.CanRead("derived") {
		t.Fatalf("formula-derived access was not demoted: %#v", restricted.Access)
	}
	if !restricted.CanRead("note") {
		t.Fatal("unrelated field was demoted")
	}
	if EntityTitleReadable(restricted, &model.Entity{TitleField: "leak"}, fields) {
		t.Fatal("formula-derived title field was reported as readable")
	}
	if EntityTitleReadable(restricted, &model.Entity{TitleField: "title"}, fields) {
		t.Fatal("automatic system title must be hidden under restricted policies")
	}
	if !EntityTitleReadable(restricted, &model.Entity{TitleField: "note"}, fields) {
		t.Fatal("readable title field was hidden")
	}
	if FieldOrTitleReadable(restricted, fields, "title") {
		t.Fatal("system title column was reported as readable under field restrictions")
	}
}

func TestRuntimeLayoutScrubsHiddenFieldMetadata(t *testing.T) {
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"secret": FieldAccessHidden,
			"note":   FieldAccessRead,
		},
	}
	cleaned := scrubLayoutMetadata(map[string]any{
		"fields": []any{
			map[string]any{"field": "secret", "visible": true},
			map[string]any{"field": "note", "visible": true},
		},
	}, NewFieldVisibility(policy, []model.EntityField{
		{ID: 1, Field: "secret"},
		{ID: 2, Field: "note"},
	}))
	fields, _ := cleaned["fields"].([]any)
	if len(fields) != 1 {
		t.Fatalf("scrubbed fields = %#v, want only note", cleaned["fields"])
	}
}
