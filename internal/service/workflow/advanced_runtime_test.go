package workflow

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestHandleRequiredFieldsUsePhysicalFieldSemantics(t *testing.T) {
	field := func(name, fieldType string) model.EntityField {
		return model.EntityField{Field: name, Type: fieldType}
	}
	cases := []struct {
		name    string
		field   model.EntityField
		record  map[string]any
		isEmpty bool
	}{
		{
			name: "selected lookup", field: field("owner", "lookup"),
			record: map[string]any{"owner_id": int64(8)},
		},
		{
			name: "empty lookup", field: field("owner", "lookup"),
			record: map[string]any{"owner_id": int64(0)}, isEmpty: true,
		},
		{
			name: "single member zero", field: field("owner", "member"),
			record: map[string]any{"owner": int64(0)}, isEmpty: true,
		},
		{
			name: "selected member", field: field("owner", "member"),
			record: map[string]any{"owner": int64(3)},
		},
		{
			name: "empty datetime range", field: field("period", "datetimerange"),
			record: map[string]any{"period": []any{nil, nil}}, isEmpty: true,
		},
		{
			name: "selected datetime range", field: field("period", "datetimerange"),
			record: map[string]any{"period": []any{"2026-01-01", nil}},
		},
		{
			name: "empty location", field: field("place", "location"),
			record: map[string]any{
				"place": map[string]any{"lng": float64(0), "lat": float64(0)},
			},
			isEmpty: true,
		},
		{
			name: "selected location", field: field("place", "location"),
			record: map[string]any{
				"place": map[string]any{"lng": 120.1, "lat": 30.2},
			},
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			node := FlowNodeDTO{
				NodeKey: "handle", Name: "办理", Type: model.FlowNodeTypeHandle,
				NodePropertyJSON: map[string]any{
					"requiredFields": []any{item.field.Field},
				},
			}
			err := validateHandleRequiredFields(
				node, item.record, []model.EntityField{item.field},
			)
			if item.isEmpty && err == nil {
				t.Fatal("empty required field was accepted")
			}
			if !item.isEmpty && err != nil {
				t.Fatalf("non-empty required field was rejected: %v", err)
			}
		})
	}
}
