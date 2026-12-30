package design

import "testing"

func TestNormalizeIssuesDeduplicatesByFullObjectIdentityAndUsesStageOrder(t *testing.T) {
	issues := []Issue{
		{Rule: "condition.field_invalid", Severity: SeverityError, Step: "flow", RelationID: 2, Path: "flow_json[10].field"},
		{Rule: "fill.config_invalid", Severity: SeverityError, Step: "fill", Path: "fill_json"},
		{Rule: "form.field_invalid", Severity: SeverityError, Step: "form", Path: "form_json.rule"},
		{Rule: "permission.field_duplicate", Severity: SeverityError, Step: "form", FieldID: 1, Field: "same", Path: "same"},
		{Rule: "permission.field_duplicate", Severity: SeverityError, Step: "form", FieldID: 2, Field: "same", Path: "same"},
		{Rule: "condition.field_invalid", Severity: SeverityError, Step: "flow", RelationID: 1, Path: "flow_json[10].field"},
		{Rule: "condition.field_invalid", Severity: SeverityError, Step: "flow", RelationID: 2, Path: "flow_json[10].field"},
		{Rule: "condition.field_invalid", Severity: SeverityError, Step: "flow", RelationID: 2, NodeID: "review", Path: "flow_json[2].field"},
	}
	normalized := NormalizeIssues(issues)
	if len(normalized) != 7 {
		t.Fatalf("normalized issues = %#v", normalized)
	}
	if normalized[0].Step != "form" || normalized[3].Step != "fill" {
		t.Fatalf("stage order = %s, %s", normalized[0].Step, normalized[3].Step)
	}
	if normalized[4].NodeID != "review" {
		t.Fatalf("natural canvas order was not applied: %#v", normalized)
	}
	if normalized[5].RelationID != 1 || normalized[6].RelationID != 2 {
		t.Fatalf("full relation identity was not retained: %#v", normalized)
	}
}
