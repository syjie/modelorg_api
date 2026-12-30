package entity

import (
	"strings"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

func TestPublishRemapsDraftEditAuthors(t *testing.T) {
	draft := &DesignSnapshot{EntityDetail: EntityDetail{
		Fields:    []model.EntityField{{ID: -1, Field: "category"}},
		Relations: []model.EntityRelation{{ID: -2, FieldID: -1}},
		Layouts:   []model.EntityLayout{{LayoutType: "new"}},
	}, FieldACLs: []model.EntityFieldAcl{{RoleID: 7, FieldID: -1}},
		Edits: map[string]designEdit{"field_roles.7:-1.access": {UID: 2}, "relations.-2.title_field": {UID: 3}},
	}
	draft.Edits["layouts.new#0.schema_json"] = designEdit{UID: 4}
	live := &DesignSnapshot{EntityDetail: EntityDetail{
		Layouts:   []model.EntityLayout{{LayoutType: "new", ID: 73}},
		Fields:    []model.EntityField{{ID: 81, Field: "category"}},
		Relations: []model.EntityRelation{{ID: 92, FieldID: 81}},
	}}
	edits := publishedDesignEdits(draft, live)
	if len(edits) != 3 || edits["layouts.new#73.schema_json"].UID != 4 || edits["field_roles.7:81.access"].UID != 2 || edits["relations.92.title_field"].UID != 3 {
		t.Fatalf("published authors: %+v", edits)
	}
}

func TestCompareDesignSnapshotsCoversStableIdentitiesAndOrder(t *testing.T) {
	left := &DesignSnapshot{EntityDetail: EntityDetail{
		Entity:    &model.Entity{ID: 1, Name: "旧名称", LabelsJSON: model.JSONObject{"group": "a"}},
		Fields:    []model.EntityField{{ID: 10, EntityID: 1, Field: "amount", Type: "number", Label: "金额", PropsJSON: model.JSONObject{"precision": 16, "scale": 2}}},
		Relations: []model.EntityRelation{{ID: 20, EntityID: 1, FieldID: 10, TargetEntityID: 2, Type: "lookup"}},
		Layouts:   []model.EntityLayout{{ID: 30, EntityID: 1, LayoutType: "new", SchemaJSON: model.JSONObject{"fields": []any{"amount", "memo"}}}},
		Acls:      []model.EntityAcl{{ID: 40, EntityID: 1, RoleID: 7, CanEdit: true}},
		Rules:     []rules.Rule{{ID: "rule-1", Name: "金额规则", Enabled: true}},
	}}
	left.FieldACLs = []model.EntityFieldAcl{{EntityID: 1, RoleID: 7, FieldID: 10, Access: "edit"}}
	right := &DesignSnapshot{}
	*right = *left
	right.Entity = &model.Entity{ID: 1, Name: "新名称", LabelsJSON: model.JSONObject{"group": "b"}}
	right.Fields = []model.EntityField{{ID: 10, EntityID: 1, Field: "amount", Type: "number", Label: "新金额", PropsJSON: model.JSONObject{"precision": 16, "scale": 2}}}
	right.Relations = []model.EntityRelation{{ID: 20, EntityID: 1, FieldID: 10, TargetEntityID: 3, Type: "lookup"}}
	right.Layouts = []model.EntityLayout{{ID: 30, EntityID: 1, LayoutType: "new", SchemaJSON: model.JSONObject{"fields": []any{"memo", "amount"}}}}
	right.Acls = []model.EntityAcl{{ID: 40, EntityID: 1, RoleID: 7, CanEdit: false}}
	right.Rules = []rules.Rule{{ID: "rule-1", Name: "金额规则", Enabled: false}}
	right.FieldACLs = []model.EntityFieldAcl{{EntityID: 1, RoleID: 7, FieldID: 10, Access: "read"}}

	items := compareDesignSnapshots(left, right)
	keys := map[string]bool{}
	for _, item := range items {
		keys[item.Key] = true
	}
	for _, expected := range []string{
		"settings.name", "settings.labels_json", "fields.amount.label", "relations.20.target_entity_id",
		"layouts.new#30.schema_json", "rules.rule-1.enabled", "roles.7.can_edit", "field_roles.7:10.access",
	} {
		if !keys[expected] {
			t.Errorf("missing diff %q in %#v", expected, keys)
		}
	}
	for _, item := range items {
		if strings.Contains(item.Key, "update_time") {
			t.Fatalf("transient timestamp included: %#v", item)
		}
	}
}
