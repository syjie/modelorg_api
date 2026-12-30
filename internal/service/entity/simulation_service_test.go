package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestSimulationPolicyIntersectsOperatorPermission(t *testing.T) {
	target := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"name":   FieldAccessEdit,
			"amount": FieldAccessEdit,
			"note":   FieldAccessRead,
		},
	}
	operator := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"name":   FieldAccessRead,
			"amount": FieldAccessHidden,
			"note":   FieldAccessEdit,
		},
	}
	got := restrictSimulationPolicy(target, operator)
	if got.Access["name"] != FieldAccessRead {
		t.Fatalf("name access = %q, want read", got.Access["name"])
	}
	if got.Access["amount"] != FieldAccessHidden {
		t.Fatalf("amount access = %q, want hidden", got.Access["amount"])
	}
	if got.Access["note"] != FieldAccessRead {
		t.Fatalf("note access = %q, want read", got.Access["note"])
	}
}

func TestSimulationRecordScopeExplainsPrivateOwnership(t *testing.T) {
	entity := &model.Entity{AclMode: model.AclModePrivate}
	user := model.User{ID: 7, DeptID: 9}
	allowed, _ := simulationRecordScope(
		entity, user, "own", map[string]any{"owner": int64(7), "owner_dept": int64(9)}, true,
	)
	if !allowed {
		t.Fatal("owner record must be allowed in private mode")
	}
	allowed, message := simulationRecordScope(
		entity, user, "own", map[string]any{"owner": int64(8), "owner_dept": int64(9)}, true,
	)
	if allowed {
		t.Fatalf("other owner's record allowed: %s", message)
	}
	allowed, _ = simulationRecordScope(entity, user, "dept", map[string]any{}, true)
	if allowed {
		t.Fatal("private mode must not grant department-wide scope")
	}
}

func TestSimulationOperationMapsImportToCreatePermission(t *testing.T) {
	permission, ok := simulationOperationPermission("import")
	if !ok || permission != "can_create" {
		t.Fatalf("import permission = %q, %t", permission, ok)
	}
	if _, ok := simulationOperationPermission("execute"); ok {
		t.Fatal("unknown simulation operation accepted")
	}
}

func TestSimulationRecordScopeRejectsUnsupportedRawScope(t *testing.T) {
	entity := &model.Entity{AclMode: model.AclModeDept}
	user := model.User{ID: 7, DeptID: 9}
	allowed, _ := simulationRecordScope(entity, user, "all", map[string]any{}, true)
	if allowed {
		t.Fatal("dept mode must not silently downgrade an all-scope request")
	}
	allowed, _ = simulationRecordScope(entity, user, "department", map[string]any{}, true)
	if allowed {
		t.Fatal("unsupported scope spelling was accepted")
	}
}

func TestSimulationUniqueConditionMatchesFormalPhysicalColumns(t *testing.T) {
	fields := []model.EntityField{
		{
			Field: "customer", Type: "lookup", Status: model.FieldStatusEnabled,
		},
		{
			Field: "amount", Type: "number", Status: model.FieldStatusEnabled,
		},
		{
			Field: "code", Type: "input", Status: model.FieldStatusEnabled,
		},
	}
	items, err := uniqueRuleFields(fields, []string{"customer", "amount", "code"})
	if err != nil {
		t.Fatal(err)
	}
	lookupCondition, lookupArg, err := simulationUniqueCondition(
		items[0], int64(12), true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if lookupCondition != `"customer_id" = ?` || lookupArg != int64(12) {
		t.Fatalf("lookup condition = %q %#v", lookupCondition, lookupArg)
	}
	numberCondition, _, err := simulationUniqueCondition(items[1], "5000.01", true)
	if err != nil {
		t.Fatal(err)
	}
	if numberCondition != `"amount" = ?` {
		t.Fatalf("ignore_case changed non-text condition: %q", numberCondition)
	}
	textCondition, textArg, err := simulationUniqueCondition(items[2], "AbC", true)
	if err != nil {
		t.Fatal(err)
	}
	if textCondition != `LOWER(CAST("code" AS TEXT)) = LOWER(?)` || textArg != "AbC" {
		t.Fatalf("text condition = %q %#v", textCondition, textArg)
	}
	if simulationUniqueValueEmpty(items[2], "   ") {
		t.Fatal("formal unique rules treat whitespace as a non-empty value")
	}
	emptyCondition, emptyArg, err := simulationUniqueCondition(items[2], "", true)
	if err != nil {
		t.Fatal(err)
	}
	if emptyArg != nil || emptyCondition != `("code" IS NULL OR "code" = '')` {
		t.Fatalf("empty condition = %q %#v", emptyCondition, emptyArg)
	}
}

func TestRecordRuleValuesRestoresLookupPhysicalColumn(t *testing.T) {
	fields := []model.EntityField{
		{ID: 1, Field: "customer", Type: "lookup", Status: model.FieldStatusEnabled},
	}
	values := recordRuleValues(fields, map[string]any{"customer_id": int64(12)})
	if values["customer"] != int64(12) {
		t.Fatalf("lookup value = %#v", values["customer"])
	}
}

func TestSimulationCreateTitleUsesConfiguredTitleFieldFirst(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{TitleField: "name"},
		Fields: []model.EntityField{
			{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
		},
	}
	got := simulationGeneratedTitle(
		detail,
		map[string]any{"title": "T", "name": "N"},
		map[string]any{"title": "T", "name": "N"},
		map[string]any{},
		"create",
	)
	if got != "N" {
		t.Fatalf("generated title = %q, want configured title field value", got)
	}
}
