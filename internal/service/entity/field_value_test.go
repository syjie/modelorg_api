package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestFieldValueEmptyUsesFieldTypePhysicalSemantics(t *testing.T) {
	multiple := func(fieldType string) *model.EntityField {
		return &model.EntityField{
			Field: "items", Type: fieldType,
			PropsJSON: map[string]any{"multiple": true},
		}
	}
	cases := []struct {
		name  string
		field *model.EntityField
		value any
		empty bool
	}{
		{"lookup zero", &model.EntityField{Field: "owner", Type: "lookup"}, int64(0), true},
		{"lookup selected", &model.EntityField{Field: "owner", Type: "lookup"}, int64(12), false},
		{"member single zero", &model.EntityField{Field: "owner", Type: "member"}, int64(0), true},
		{"member single selected", &model.EntityField{Field: "owner", Type: "member"}, int64(9), false},
		{"member multiple empty", multiple("member"), []any{}, true},
		{"member multiple selected", multiple("member"), []any{int64(9)}, false},
		{"department single zero", &model.EntityField{Field: "dept", Type: "department"}, int64(0), true},
		{"range empty", &model.EntityField{Field: "range", Type: "datetimerange"}, []any{nil, nil}, true},
		{"range selected", &model.EntityField{Field: "range", Type: "datetimerange"}, []any{"2026-01-01", "2026-01-02"}, false},
		{"location empty", &model.EntityField{Field: "location", Type: "location"}, map[string]any{"lng": float64(0), "lat": float64(0)}, true},
		{"location selected", &model.EntityField{Field: "location", Type: "location"}, map[string]any{"lng": 120.1, "lat": 30.2}, false},
		{"checkbox empty", &model.EntityField{Field: "tags", Type: "checkbox"}, []string{}, true},
		{"checkbox selected", &model.EntityField{Field: "tags", Type: "checkbox"}, []string{"a"}, false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := FieldValueEmpty(item.field, item.value); got != item.empty {
				t.Fatalf("FieldValueEmpty() = %v, want %v", got, item.empty)
			}
		})
	}
}

func TestRecordFieldValueEmptyReadsSplitPhysicalColumns(t *testing.T) {
	lookup := &model.EntityField{Field: "owner", Type: "lookup"}
	if RecordFieldValueEmpty(map[string]any{"owner_id": int64(12)}, lookup) {
		t.Fatal("selected lookup physical ID was treated as empty")
	}
	if !RecordFieldValueEmpty(map[string]any{"owner_id": int64(0)}, lookup) {
		t.Fatal("zero lookup physical ID was treated as present")
	}
	rangeField := &model.EntityField{Field: "range", Type: "datetimerange"}
	if !RecordFieldValueEmpty(
		map[string]any{"range_start": nil, "range_end": nil}, rangeField,
	) {
		t.Fatal("empty datetimerange was treated as present")
	}
	location := &model.EntityField{Field: "location", Type: "location"}
	if !RecordFieldValueEmpty(
		map[string]any{"location_lng": nil, "location_lat": nil}, location,
	) {
		t.Fatal("empty location was treated as present")
	}
}

func TestAutomationMappingsUseSourceFieldEmptySemantics(t *testing.T) {
	fields := []model.EntityField{
		{Field: "owner", Type: "lookup"},
		{Field: "members", Type: "member", PropsJSON: map[string]any{"multiple": true}},
	}
	config := AutomationActionConfig{
		Mapping: []AutomationActionMapping{
			{
				Target:  "owner_id",
				Source:  AutomationActionSource{Kind: "field", Field: "owner"},
				Missing: "error",
			},
		},
	}
	if _, _, err := ResolveAutomationMappingsForFields(
		config, map[string]any{"owner_id": int64(0)},
		AutomationIdentity{UID: 1}, fields,
	); err == nil {
		t.Fatal("zero lookup ID should trigger the missing-value policy")
	}
	values, _, err := ResolveAutomationMappingsForFields(
		config, map[string]any{"owner_id": int64(12)},
		AutomationIdentity{UID: 1}, fields,
	)
	if err != nil || values["owner_id"] != int64(12) {
		t.Fatalf("selected lookup mapping = %#v, err = %v", values, err)
	}
}
