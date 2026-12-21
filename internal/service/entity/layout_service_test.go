package entity

import (
	"errors"
	"testing"
)

func TestNormalizeLayoutSchema(t *testing.T) {
	allowed := map[string]struct{}{
		"title": {},
		"name":  {},
	}
	schema := map[string]any{
		"fields": []any{
			map[string]any{"field": "title", "visible": true},
			map[string]any{"field": "name", "visible": false, "width": "half"},
		},
		"gap": 12,
	}

	got, err := normalizeLayoutSchema(schema, allowed)
	if err != nil {
		t.Fatalf("normalizeLayoutSchema() error = %v", err)
	}
	fields, ok := got["fields"].([]map[string]any)
	if !ok || len(fields) != 2 {
		t.Fatalf("fields = %#v, want two normalized fields", got["fields"])
	}
	if fields[0]["width"] != "full" || fields[0]["visible"] != true {
		t.Fatalf("first field = %#v, want default width and visible", fields[0])
	}
	if fields[1]["width"] != "half" || fields[1]["visible"] != false {
		t.Fatalf("second field = %#v, want preserved config", fields[1])
	}
	if got["gap"] != 12 {
		t.Fatalf("unknown top-level metadata was not preserved: %#v", got)
	}
}

func TestNormalizeLayoutSchemaRejectsInvalidFields(t *testing.T) {
	allowed := map[string]struct{}{"title": {}, "name": {}}
	tests := []struct {
		name   string
		fields any
	}{
		{name: "not array", fields: "title"},
		{name: "unknown field", fields: []any{map[string]any{"field": "missing"}}},
		{
			name: "duplicate field",
			fields: []any{
				map[string]any{"field": "title"},
				map[string]any{"field": "title"},
			},
		},
		{
			name:   "invalid width",
			fields: []any{map[string]any{"field": "title", "width": "quarter"}},
		},
		{
			name:   "invalid visible",
			fields: []any{map[string]any{"field": "title", "visible": "yes"}},
		},
		{
			name:   "invalid width type",
			fields: []any{map[string]any{"field": "title", "width": 1}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizeLayoutSchema(map[string]any{"fields": tt.fields}, allowed)
			if !errors.Is(err, ErrLayoutFieldInvalid) {
				t.Fatalf("error = %v, want ErrLayoutFieldInvalid", err)
			}
		})
	}
}

func TestValidateLayoutType(t *testing.T) {
	for _, layoutType := range []string{"new", "detail", "list", "mobile"} {
		if err := validateLayoutType(layoutType); err != nil {
			t.Fatalf("validateLayoutType(%q) error = %v", layoutType, err)
		}
	}
	if err := validateLayoutType("print"); !errors.Is(err, ErrLayoutTypeInvalid) {
		t.Fatalf("validateLayoutType(print) error = %v, want ErrLayoutTypeInvalid", err)
	}
}
