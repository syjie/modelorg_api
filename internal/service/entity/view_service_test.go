package entity

import (
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestNormalizeEntityViewConfig(t *testing.T) {
	visibilityPolicy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"name":   FieldAccessRead,
			"status": FieldAccessRead,
			"secret": FieldAccessHidden,
		},
	}
	fields := []model.EntityField{
		{Field: "name", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "status", Type: "select", Status: model.FieldStatusEnabled},
		{Field: "secret", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "items", Type: "masterDetail", Status: model.FieldStatusEnabled},
	}
	entity := &model.Entity{TitleField: "title"}
	config := EntityViewConfig{
		Fields:      []string{"title", "name", "name"},
		FilterLogic: " OR ",
		FilterGroups: []EntityViewFilterGroup{{
			Logic: "AND",
			Filters: []EntityViewFilter{{
				Field: "status", Operator: "EQ", Value: "open",
			}},
		}},
		Sorts:   []EntityViewSort{{Field: "name", Direction: "DESC"}},
		GroupBy: []string{"status", "status"},
		Kanban:  &EntityViewKanban{Field: "status"},
		Calendar: &EntityViewCalendar{
			DateField: "name",
		},
	}
	normalized, err := normalizeEntityViewConfig(entity, fields, config, ViewTypeKanban)
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	if strings.Join(normalized.Fields, ",") != "title,name" {
		t.Fatalf("fields = %v", normalized.Fields)
	}
	if normalized.FilterLogic != "or" ||
		normalized.FilterGroups[0].Logic != "and" ||
		normalized.FilterGroups[0].Filters[0].Operator != "eq" {
		t.Fatalf("filter config was not normalized: %+v", normalized)
	}
	if normalized.Kanban == nil || normalized.Calendar != nil {
		t.Fatalf("view-specific config = kanban:%+v calendar:%+v", normalized.Kanban, normalized.Calendar)
	}
	if normalized.Sorts[0].Direction != "desc" ||
		len(normalized.GroupBy) != 1 || normalized.GroupBy[0] != "status" {
		t.Fatalf("sort/group config = %+v", normalized)
	}

	issues := viewConfigIssues(
		EntityViewConfig{FilterGroups: []EntityViewFilterGroup{{
			Logic:   "and",
			Filters: []EntityViewFilter{{Field: "secret", Operator: "eq", Value: "x"}},
		}}},
		entity,
		fields,
		NewFieldVisibility(visibilityPolicy, fields),
	)
	issueText := strings.Join(issues, "；")
	if len(issues) == 0 || !strings.Contains(issueText, "当前不可用") ||
		strings.Contains(issueText, "secret") {
		t.Fatalf("hidden filter field issues = %v", issues)
	}
}

func TestEntityViewTypeSpecificFieldsAreValidated(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "status", Type: "select", Status: model.FieldStatusEnabled},
		{Field: "day", Type: "date", Status: model.FieldStatusEnabled},
	}
	entity := &model.Entity{TitleField: "title"}
	if _, err := normalizeEntityViewConfig(entity, fields, EntityViewConfig{
		Fields: []string{"name"},
		Kanban: &EntityViewKanban{Field: "name"},
	}, ViewTypeKanban); err == nil {
		t.Fatal("kanban accepted a non-single-select field")
	}
	if _, err := normalizeEntityViewConfig(entity, fields, EntityViewConfig{
		Fields:   []string{"day"},
		Calendar: &EntityViewCalendar{DateField: "name"},
	}, ViewTypeCalendar); err == nil {
		t.Fatal("calendar accepted a non-date field")
	}
}

func TestEntityViewFilterColumnsUseStoredColumns(t *testing.T) {
	fields := []model.EntityField{
		{Field: "customer", Type: "lookup", Status: model.FieldStatusEnabled},
		{Field: "range", Type: "datetimerange", Status: model.FieldStatusEnabled},
		{Field: "site", Type: "location", Status: model.FieldStatusEnabled},
	}
	for want, input := range map[string]string{
		"customer_id": "customer",
		"range_start": "range",
		"site_lng":    "site",
	} {
		column, err := entityViewFilterColumn(input, fields)
		if err != nil {
			t.Fatalf("column for %s: %v", input, err)
		}
		if column != want {
			t.Fatalf("column for %s = %s, want %s", input, column, want)
		}
	}
}

func TestViewConfigIssuesReportDisabledDisplayField(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Status: model.FieldStatusDisabled},
		{Field: "status", Type: "select", Status: model.FieldStatusEnabled},
	}
	entity := &model.Entity{TitleField: "title"}
	visibility := NewFieldVisibility(RuntimeFieldPolicy{Restricts: false}, fields)
	issues := viewConfigIssues(
		EntityViewConfig{Fields: []string{"title", "name", "status"}},
		entity,
		fields,
		visibility,
	)
	issueText := strings.Join(issues, "；")
	if !strings.Contains(issueText, "展示字段 name") ||
		!strings.Contains(issueText, "不存在或已停用") {
		t.Fatalf("disabled display field issues = %v", issues)
	}
}
