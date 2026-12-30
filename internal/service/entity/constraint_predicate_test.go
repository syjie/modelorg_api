package entity

import (
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
)

func TestEmptyFieldPredicateUsesPhysicalColumnsAndArraySemantics(t *testing.T) {
	cases := []struct {
		field    model.EntityField
		contains []string
	}{
		{
			field:    model.EntityField{Field: "window", Type: "datetimerange"},
			contains: []string{`"window_start" IS NULL`, `"window_end" IS NULL`},
		},
		{
			field:    model.EntityField{Field: "geo", Type: "location"},
			contains: []string{`"geo_lng" IS NULL`, `"geo_lat" IS NULL`},
		},
		{
			field: model.EntityField{
				Field: "owners", Type: "member", PropsJSON: map[string]any{"multiple": true},
			},
			contains: []string{`cardinality("owners") = 0`},
		},
		{
			field:    model.EntityField{Field: "tags", Type: "checkbox"},
			contains: []string{`cardinality("tags") = 0`},
		},
		{
			field:    model.EntityField{Field: "cover", Type: "attachment"},
			contains: []string{`cardinality("cover") = 0`},
		},
	}
	for _, test := range cases {
		got := emptyFieldPredicate(test.field)
		for _, fragment := range test.contains {
			if !strings.Contains(got, fragment) {
				t.Fatalf("%s predicate %q does not contain %q", test.field.Type, got, fragment)
			}
		}
		if strings.Contains(got, `"owners" = 0`) || strings.Contains(got, `"tags" = ''`) {
			t.Fatalf("%s predicate used scalar array comparison: %q", test.field.Type, got)
		}
	}
}

func TestFormulaActivationPreservesDatabasePrecision(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 123600000, time.UTC)
	stored := stampFormulaActivation(nil, map[string]any{"expression": "a + b"}, now)
	activated, _ := stored["activated_at"].(string)
	field := model.EntityField{FormulaJSON: stored}
	got := formulaActivatedAt(field)
	parsed, err := time.Parse(time.RFC3339Nano, got)
	if err != nil {
		t.Fatalf("parse activation %q: %v", got, err)
	}
	if !parsed.Equal(now) || got != activated {
		t.Fatalf("activation = %q, want exact %s", got, now.Format(time.RFC3339Nano))
	}
}

func TestMultiColumnMaintenanceValuesRoundTripAllPhysicalColumns(t *testing.T) {
	fields := []model.EntityField{
		{Field: "window", Type: "datetimerange", Status: model.FieldStatusEnabled},
		{Field: "geo", Type: "location", Status: model.FieldStatusEnabled},
	}
	row := map[string]any{
		"window_start": "2026-03-01T00:00:00+08:00",
		"window_end":   "2026-03-02T00:00:00+08:00",
		"geo_lng":      "120.123456",
		"geo_lat":      "30.654321",
	}
	values := recordRuleValues(fields, row)
	if len(values["window"].([]any)) != 2 {
		t.Fatalf("window value = %#v, want both range endpoints", values["window"])
	}
	location, ok := values["geo"].(map[string]any)
	if !ok || location["lng"] == nil || location["lat"] == nil {
		t.Fatalf("geo value = %#v, want both coordinates", values["geo"])
	}
	for _, field := range fields {
		columns, err := convertForInsert(&field, values[field.Field])
		if err != nil {
			t.Fatalf("convertForInsert(%s) error = %v", field.Type, err)
		}
		if len(columns) != 2 {
			t.Fatalf("convertForInsert(%s) = %#v, want both physical columns", field.Type, columns)
		}
	}
}

func TestMaintenanceEmptyValuesUseTypedNullColumns(t *testing.T) {
	cases := []struct {
		field   model.EntityField
		columns []string
	}{
		{field: model.EntityField{Field: "day", Type: "date"}, columns: []string{"day"}},
		{field: model.EntityField{Field: "at", Type: "datetime"}, columns: []string{"at"}},
		{field: model.EntityField{Field: "clock", Type: "time"}, columns: []string{"clock"}},
		{
			field:   model.EntityField{Field: "window", Type: "datetimerange"},
			columns: []string{"window_start", "window_end"},
		},
		{
			field:   model.EntityField{Field: "geo", Type: "location"},
			columns: []string{"geo_lng", "geo_lat"},
		},
	}
	for _, test := range cases {
		field := test.field
		columns, err := maintenanceFieldColumns(&field, nil)
		if err != nil {
			t.Fatalf("%s empty columns error = %v", field.Type, err)
		}
		for _, name := range test.columns {
			value, exists := columns[name]
			if !exists || value != nil {
				t.Fatalf("%s column %s = %#v, want explicit NULL", field.Type, name, value)
			}
		}
		for _, value := range columns {
			if value == "" {
				t.Fatalf("%s wrote an illegal empty date/time string: %#v", field.Type, columns)
			}
		}
	}
}
