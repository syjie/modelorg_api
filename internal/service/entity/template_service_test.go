package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestEntityTemplateDefinitionDetectsAggregateDependencyCycle(t *testing.T) {
	definition := EntityTemplateDefinition{
		TitleField: "title",
		Fields: []EntityTemplateField{
			{
				Field:  "items",
				Type:   "masterDetail",
				Label:  "明细",
				Status: model.FieldStatusEnabled,
			},
			{
				Field:  "total",
				Type:   "number",
				Label:  "合计",
				Status: model.FieldStatusEnabled,
				PropsJSON: model.JSONObject{
					"aggregate": map[string]any{
						"relation_field": "items",
						"source_field":   "amount",
						"function":       "sum",
					},
				},
			},
		},
		Relations: []EntityTemplateRelation{{
			Type:                "masterDetail",
			Field:               "items",
			TargetAPIName:       "template_child",
			TargetEntityName:    "明细子实体",
			RelationName:        "明细",
			InverseRelationName: "主表",
			WritebackJSON: map[string]any{
				"total": "amount",
			},
		}},
	}

	issues := validateEntityTemplateDefinition(definition)
	if !templateHasIssue(issues, "field.dependency_cycle") {
		t.Fatalf("aggregate dependency issues = %+v, want dependency cycle", issues)
	}
}

func TestEntityTemplateDefinitionValidatesDisabledFieldFormula(t *testing.T) {
	definition := EntityTemplateDefinition{
		TitleField: "title",
		Fields: []EntityTemplateField{{
			Field:  "total",
			Type:   "number",
			Label:  "合计",
			Status: model.FieldStatusDisabled,
			FormulaJSON: model.JSONObject{
				"expression":      "1 +",
				"result_type":     "number",
				"formula_version": 1,
			},
		}},
	}

	issues := validateEntityTemplateDefinition(definition)
	if !templateHasIssue(issues, "field.formula_invalid") {
		t.Fatalf("disabled formula issues = %+v, want formula validation error", issues)
	}
}

func TestEntityTemplateDefinitionRejectsInvalidSubtableConfig(t *testing.T) {
	definition := EntityTemplateDefinition{
		TitleField: "title",
		Fields: []EntityTemplateField{{
			Field:  "items",
			Type:   "masterDetail",
			Label:  "明细",
			Status: model.FieldStatusEnabled,
		}},
		Relations: []EntityTemplateRelation{{
			Type:          "master_detail",
			Field:         "items",
			TargetAPIName: "template_child",
			RelationName:  "明细",
			SubtableJSON: map[string]any{
				"min_rows": 3,
				"max_rows": 1,
			},
		}},
	}
	issues := validateEntityTemplateDefinition(definition)
	if !templateHasIssue(issues, "relation.subtable_invalid") {
		t.Fatalf("subtable issues = %+v, want invalid config", issues)
	}
}
