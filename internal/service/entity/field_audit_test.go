package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestFieldAuditChangesIncludeNestedMetadata(t *testing.T) {
	before := &model.EntityField{
		ID:           5,
		Field:        "amount",
		ValidateJSON: model.JSONObject{"max_value": "10"},
		PropsJSON:    model.JSONObject{"precision": "16", "scale": "2"},
	}
	after := *before
	after.ValidateJSON = model.JSONObject{"max_value": "20"}
	after.PropsJSON = model.JSONObject{"precision": "20", "scale": "4"}
	after.FormulaJSON = model.JSONObject{"expression": "price * qty"}
	changes, err := fieldAuditChanges(model.LogEventUpdate, before, &after)
	if err != nil {
		t.Fatalf("fieldAuditChanges error = %v", err)
	}
	seen := make(map[string]bool, len(changes))
	for _, change := range changes {
		seen[change.name] = true
	}
	for _, name := range []string{"validate_json", "props_json", "formula_json"} {
		if !seen[name] {
			t.Fatalf("missing changed metadata audit %q in %#v", name, changes)
		}
	}
}
