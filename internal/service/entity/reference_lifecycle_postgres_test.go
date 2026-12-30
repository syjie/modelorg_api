package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"
)

func TestReferenceLifecycleAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(tx.Error)
	suffix := time.Now().UnixNano()
	user := model.User{Username: fmt.Sprintf("ref_%d", suffix), Nickname: "依赖检查", Status: model.UserStatusEnabled}
	check(tx.Create(&user).Error)
	create := func(name string) *model.Entity {
		item, err := CreateEntity(tx, user.ID, CreateInput{Name: name, APIName: fmt.Sprintf("%s_%d", name, suffix), AclMode: model.AclModeAll})
		check(err)
		for _, key := range []string{"source_value", "target_value", "caption"} {
			_, err = AddField(tx, nil, user.ID, item.ID, FieldInput{Field: key, Label: key, Type: "input"})
			check(err)
		}
		check(tx.Model(item).Update("title_field", "caption").Error)
		_, err = PublishEntity(tx, tx, user.ID, item.ID, false)
		check(err)
		return item
	}
	source, target := create("ref_source"), create("ref_target")
	actions := []EntityAutomationActionInput{{ActionType: model.AutomationActionCreateRecord, Config: map[string]any{
		"target_entity_id": target.ID, "mapping": []any{map[string]any{"type": "input", "target": "target_value", "source": map[string]any{"kind": "field", "field": "source_value"}, "missing": "error"}},
	}}}
	auto, err := SaveEntityAutomation(tx, user.ID, source.ID, 0, EntityAutomationInput{Name: "跨实体赋值", TriggerType: "after_create", TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: user.ID, FailurePolicy: "pause", Actions: &actions})
	check(err)
	for _, tc := range []struct {
		entityID int64
		field    string
		blocked  bool
	}{
		{source.ID, "source_value", true}, {target.ID, "target_value", true},
		{source.ID, "target_value", false}, {target.ID, "source_value", false},
	} {
		refs, err := CollectEntityReferences(tx, tc.entityID, tc.field)
		check(err)
		found := false
		for _, ref := range refs.References {
			if ref.Source != ReferenceSourceAutomation {
				continue
			}
			found = true
			if !ref.Blocking || ref.SourceID != auto.ID || ref.JumpURL != fmt.Sprintf("/admin/entities/%d?tab=rules&automation=%d", source.ID, auto.ID) {
				t.Fatalf("wrong automation reference %+v", ref)
			}
			if err := DisableField(tx, user.ID, ref.FieldID); !errors.Is(err, ErrFieldInUse) {
				t.Fatalf("disabled referenced field: %v", err)
			}
		}
		if found != tc.blocked {
			t.Fatalf("%+v refs=%+v", tc, refs.References)
		}
	}
	title, err := CollectEntityReferences(tx, target.ID, "caption")
	check(err)
	if !title.Blocking["caption"] {
		t.Fatalf("missing title dependency: %+v", title)
	}
	preview, err := PreviewFields(tx, source.ID, []FieldInput{{Field: "items", Label: "明细", Type: "masterDetail", Relation: &RelationInput{TargetEntityID: target.ID}}, {Field: "note", Label: "备注", Type: "input"}})
	check(err)
	if !preview.Valid || preview.Rows[0].WillAddColumn || !preview.Rows[1].WillAddColumn {
		t.Fatalf("incorrect physical column preview: %+v", preview)
	}
	check(tx.Model(&model.EntityAutomation{}).Where("id = ?", auto.ID).Delete(&model.EntityAutomation{}).Error)

	var sourceField model.EntityField
	check(tx.Where("entity_id = ? AND field = ?", source.ID, "source_value").First(&sourceField).Error)
	relation := model.EntityRelation{
		EntityID:          source.ID,
		Type:              "lookup",
		FieldID:           sourceField.ID,
		TargetEntityID:    target.ID,
		RelationName:      "引用目标",
		TitleField:        "caption",
		DisplayFieldsJSON: []string{"target_value"},
	}
	check(tx.Create(&relation).Error)
	if err := OfflineEntity(tx, user.ID, target.ID); !errors.Is(err, ErrEntityInUse) {
		t.Fatalf("offline target with incoming relation = %v, want ErrEntityInUse", err)
	}
	check(tx.Delete(&relation).Error)
	check(OfflineEntity(tx, user.ID, target.ID))
}

func TestLiveInlineFormReferencesAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(tx.Error)
	suffix := time.Now().UnixNano()
	user := model.User{Username: fmt.Sprintf("inline_%d", suffix), Nickname: "内嵌依赖", Status: model.UserStatusEnabled}
	check(tx.Create(&user).Error)
	e, err := CreateEntity(tx, user.ID, CreateInput{Name: "测试表单", APIName: fmt.Sprintf("inline_%d", suffix), AclMode: model.AclModeAll})
	check(err)
	ids := map[string]int64{}
	for _, key := range []string{"amount", "category", "memo", "other", "owner_ref", "remark"} {
		field, err := AddField(tx, nil, user.ID, e.ID, FieldInput{Field: key, Label: key, Type: "input"})
		check(err)
		ids[key] = field.ID
	}
	_, err = PublishEntity(tx, tx, user.ID, e.ID, false)
	check(err)
	props := map[string]any{
		"formula":      "amount + 1",
		"displayLogic": map[string]any{"all": []any{map[string]any{"field": "category", "op": "eq", "value": "other"}}},
	}
	def := model.FlowDefinition{
		Name: "引用核对", APIName: fmt.Sprintf("inline_check_%d", suffix), EntityID: e.ID,
		FormJSON: model.JSONObject{"rule": []any{map[string]any{"field": "memo", "props": props}}},
		FlowJSON: model.JSONArray{
			{"nodeId": "work", "nodeProperty": map[string]any{"requiredFields": []any{"remark"}}},
			{"nodeId": "write", "nodeProperty": map[string]any{"updateConfig": map[string]any{"record_ref": "field:owner_ref"}}},
		},
	}
	check(tx.Create(&def).Error)
	draft, err := CollectEntityReferences(tx, e.ID, "memo")
	check(err)
	if len(draft.References) != 1 || draft.References[0].State != ReferenceStateDraft || draft.Blocking["memo"] {
		t.Errorf("draft binding: %+v", draft)
	}
	check(tx.Model(&def).Update("status", model.FlowStatusPublished).Error)
	refs, err := CollectEntityReferences(tx, e.ID, "")
	check(err)
	want := map[string]string{
		"amount":    "form_json.rule[0].props.formula",
		"category":  "form_json.rule[0].props.displayLogic.all[0].field",
		"memo":      "form_json.rule[0].field",
		"remark":    "flow_json[0].nodeProperty.requiredFields",
		"owner_ref": "flow_json[1].nodeProperty.updateConfig.record_ref",
	}
	for _, ref := range refs.References {
		if ref.Source == ReferenceSourceFlow && ref.Blocking && ref.Path == want[ref.Field] {
			delete(want, ref.Field)
			if err := DisableField(tx, user.ID, ref.FieldID); !errors.Is(err, ErrFieldInUse) {
				t.Errorf("dependency not enforced for %s: %v", ref.Field, err)
			}
		}
	}
	if len(want) != 0 || refs.Blocking["other"] {
		t.Errorf("missing=%v refs=%+v", want, refs)
	}
	props["formula"] = "amount + ("
	check(tx.Model(&def).Update("form_json", def.FormJSON).Error)
	if err := DisableField(tx, user.ID, ids["other"]); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("broken live formula should block direct disable: %v", err)
	}
}
