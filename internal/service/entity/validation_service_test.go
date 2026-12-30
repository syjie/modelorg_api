package entity

import (
	"errors"
	"testing"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
)

func TestCollectPhysicalFieldIssuesDetectsGeneratedColumnCollision(t *testing.T) {
	fields := []model.EntityField{
		{ID: 1, Field: "period", Label: "周期", Type: "datetimerange", Status: model.FieldStatusEnabled},
		{ID: 2, Field: "period_start", Label: "开始时间", Type: "datetime", Status: model.FieldStatusEnabled},
	}

	issues := collectPhysicalFieldIssues(9, fields)
	if len(issues) == 0 {
		t.Fatal("expected generated column collision")
	}
	found := false
	for _, issue := range issues {
		if issue.Rule == "field.physical_column_conflict" &&
			issue.Field == "period_start" && issue.EntityID == 9 {
			found = true
		}
	}
	if !found {
		t.Fatalf("collision issue not found: %+v", issues)
	}
}

func TestCollectPhysicalFieldIssuesRetainsDisabledColumnOwnership(t *testing.T) {
	fields := []model.EntityField{
		{ID: 1, Field: "period", Label: "周期", Type: "datetimerange", Status: model.FieldStatusDisabled},
		{ID: 2, Field: "period_start", Label: "开始时间", Type: "datetime", Status: model.FieldStatusEnabled},
	}
	if issues := collectPhysicalFieldIssues(9, fields); len(issues) == 0 {
		t.Fatal("a disabled field's retained column must not be reused")
	}
}

func TestRelationTargetFieldAvailabilityUsesTargetStatuses(t *testing.T) {
	statuses := map[string]int{
		"code": model.FieldStatusEnabled,
		"off":  model.FieldStatusDisabled,
	}
	if !relationTargetFieldAvailable(statuses, "code") {
		t.Fatal("enabled target field should be available")
	}
	if relationTargetFieldAvailable(statuses, "off") {
		t.Fatal("disabled target field should be unavailable")
	}
	if relationTargetFieldAvailable(statuses, "missing") {
		t.Fatal("missing target field should be unavailable")
	}
	if !relationTargetFieldAvailable(statuses, "title") {
		t.Fatal("reserved title field should be available")
	}
}

func TestDesignValidationErrorKeepsBusinessCause(t *testing.T) {
	err := designValidationError(ErrEntityDesignInvalid, design.Result{
		Valid: false,
		Issues: []design.Issue{{
			Rule:     "layout.duplicate_binding",
			Severity: design.SeverityError,
			Message:  "布局重复绑定字段",
		}},
	})
	if !errors.Is(err, ErrEntityDesignInvalid) {
		t.Fatalf("error %v does not wrap ErrEntityDesignInvalid", err)
	}
}

func TestExplicitEmptyNewLayoutIsConfigured(t *testing.T) {
	layouts := []model.EntityLayout{{
		LayoutType: "new",
		SchemaJSON: map[string]any{"fields": []any{}},
	}}
	if !hasExplicitNewLayout(layouts) {
		t.Fatal("an explicit empty fields array must not be treated as unconfigured")
	}
	layouts[0].SchemaJSON = map[string]any{}
	if hasExplicitNewLayout(layouts) {
		t.Fatal("a missing fields property is not an explicit layout")
	}
}
