package entity

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func TestInvalidFormulaBlocksDependencyCheck(t *testing.T) {
	field := model.EntityField{Field: "total", Label: "合计", Status: model.FieldStatusEnabled, FormulaJSON: model.JSONObject{"expression": "amount + ("}}
	err := collectFormulaReferences(&model.Entity{ID: 1}, []model.EntityField{field}, func(name string) bool { return name == "amount" }, newReferenceAccumulator())
	if !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("invalid formula ignored: %v", err)
	}
}

func TestFormBindingStopsAtSubformBoundary(t *testing.T) {
	refs := liveFormBindings(map[string]any{"rule": []any{
		map[string]any{"type": "subform", "field": "items", "children": []any{map[string]any{"field": "amount"}}},
		map[string]any{"type": "group", "children": []any{map[string]any{"field": "memo"}}},
	}})
	if len(refs) != 2 || refs[0].field != "items" || refs[1].field != "memo" {
		t.Fatalf("bindings: %+v", refs)
	}
}

func TestScanFlowMetadataReferencesUsesStructuredKeys(t *testing.T) {
	flowJSON := []map[string]any{{
		"nodeId": "approval_1",
		"nodeProperty": map[string]any{
			"fieldPrems": []any{
				map[string]any{"fieldId": "amount", "perm": "R"},
			},
			"formMemberFieldIds": []any{"reviewer"},
		},
	}}
	refs := scanFlowMetadataReferences(
		map[string]any{"rule": []any{map[string]any{"field": "description"}}},
		map[string]any{},
		flowJSON,
	)
	got := map[string]bool{}
	for _, ref := range refs {
		got[ref.field] = true
	}
	if !got["amount"] || !got["reviewer"] {
		t.Fatalf("structured references = %#v, want amount and reviewer", got)
	}
	if got["description"] {
		t.Fatalf("form definition was treated as a reference: %#v", got)
	}
}

func TestScanMetadataFieldRefsKeepsStablePath(t *testing.T) {
	refs := scanMetadataFieldRefs(model.JSONObject{
		"fields": []any{
			map[string]any{"field": "amount", "visible": true},
		},
	}, "schema_json")
	if len(refs) != 1 {
		t.Fatalf("references = %#v, want one", refs)
	}
	if refs[0].field != "amount" || refs[0].path != "schema_json.fields[0].field" {
		t.Fatalf("reference = %#v", refs[0])
	}
}

func TestScanFlowMetadataReferencesCoversRuleAndCopyerFieldKeys(t *testing.T) {
	formJSON := map[string]any{
		"designer": map[string]any{
			"rules": []any{map[string]any{
				"id": "lookup_rule",
				"when": map[string]any{
					"field": "amount", "op": "gt",
					"right_field": "limit", "left_field": "lower_bound",
				},
				"then": []any{map[string]any{
					"target": "note", "action": "fill_lookup",
					"lookup_field": "account_id", "source_field": "name",
				}},
			}},
		},
	}
	flowJSON := []map[string]any{{
		"nodeId": "approval_1",
		"nodeProperty": map[string]any{
			"formDeptFieldId":    "department",
			"formMemberFieldIds": []any{"reviewer"},
			"copyerConditionConfig": map[string]any{
				"fields": []any{"copyer_amount", "copyer_limit"},
				"values": map[string]any{"copyer_kind": "vip"},
			},
			"displayLogic": map[string]any{
				"sourceFieldId": "source_id", "targetFieldId": "target_id",
				"source_field": "source_name", "source_field_id": "source_id_snake",
				"target_field": "target_name", "target_field_id": "target_id_snake",
			},
		},
	}}
	refs := scanFlowMetadataReferences(formJSON, map[string]any{}, flowJSON)
	got := map[string]string{}
	for _, ref := range refs {
		got[ref.field] = ref.path
	}
	for _, field := range []string{
		"amount", "limit", "lower_bound", "note", "account_id", "department",
		"reviewer", "copyer_amount", "copyer_limit", "source_id", "target_id",
		"name", "source_name", "source_id_snake", "target_name", "target_id_snake",
		"copyer_kind",
	} {
		if got[field] == "" {
			t.Fatalf("missing reference %q in %#v", field, got)
		}
	}
	if got["copyer_amount"] !=
		"flow_json[0].nodeProperty.copyerConditionConfig.fields" {
		t.Fatalf("copyer reference path = %q", got["copyer_amount"])
	}
}

func TestIncomingRelationReferenceCandidatesCoverRuntimeFields(t *testing.T) {
	candidates := incomingRelationReferenceCandidates(model.EntityRelation{
		TitleField:        "name",
		DisplayFieldsJSON: []string{"note"},
		FieldFiltersJSON: map[string]any{
			"status": "enabled",
		},
		SortJSON: map[string]any{"field": "created_at"},
		WritebackJSON: map[string]any{
			"amount": map[string]any{
				"source_field": "source_amount",
			},
		},
		SubtableJSON: model.JSONObject{
			"columns": []map[string]any{
				{"field": "line_amount", "permission": "edit"},
			},
		},
	})
	got := make(map[string]string, len(candidates))
	for _, candidate := range candidates {
		got[candidate.field] = candidate.path
	}
	for field, path := range map[string]string{
		"name":          "title_field",
		"status":        "field_filters_json.status",
		"created_at":    "sort_json.field",
		"source_amount": "writeback_json.amount.source_field",
		"line_amount":   "subtable_json.columns[0].field",
	} {
		if got[field] != path {
			t.Fatalf("reference %q path = %q, want %q", field, got[field], path)
		}
	}
}

func TestOutgoingRelationWritebackTargetsAreBlockingReferences(t *testing.T) {
	targets := outgoingRelationWritebackTargets(model.EntityRelation{
		WritebackJSON: map[string]any{
			"amount": map[string]any{"source_field": "source_amount"},
			"note":   "source_note",
			"broken": map[string]any{"overwrite": true},
		},
	})
	if len(targets) != 2 || targets[0] != "amount" || targets[1] != "note" {
		t.Fatalf("writeback targets = %#v, want amount and note", targets)
	}
}
