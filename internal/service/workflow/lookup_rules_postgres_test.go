package workflow

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"
)

func TestLookupRuleCandidateParityAgainstPostgres(t *testing.T) {
	tx := openAdvancedFlowTestDB(t).Begin()
	defer tx.Rollback()
	create := func(name string, fields ...entity.FieldInput) *entity.EntityDetail {
		t.Helper()
		e, err := entity.CreateEntity(tx, 1, entity.CreateInput{
			Name: name, APIName: fmt.Sprintf("rule_%s_%d", name, time.Now().UnixNano()), AclMode: model.AclModeAll,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fields {
			if _, err := entity.AddField(tx, nil, 1, e.ID, f); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := entity.PublishEntity(tx, tx, 1, e.ID, false); err != nil {
			t.Fatal(err)
		}
		detail, err := entity.GetEntity(tx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	target := create("target", entity.FieldInput{Field: "name", Label: "名称", Type: "input"},
		entity.FieldInput{Field: "note", Label: "备注", Type: "input"},
		entity.FieldInput{Field: "amount", Label: "金额", Type: "number"})
	source := create("source", entity.FieldInput{Field: "memo", Label: "说明", Type: "input"},
		entity.FieldInput{Field: "category", Label: "分类", Type: "lookup", Relation: &entity.RelationInput{
			TargetEntityID: target.Entity.ID, TitleField: "name", RelationName: "分类",
			FieldFiltersJSON: map[string]any{"name": "甲", "amount": []any{100, 200}},
		}})
	id, err := entity.CreateRecord(tx, target.Entity, target.Fields, 1, 1, true, map[string]any{"name": "甲", "note": "可带出", "amount": 100})
	if err != nil {
		t.Fatal(err)
	}
	action := rules.Action{Action: rules.ActionFillLookup, Target: "memo", LookupField: "category", SourceField: "note"}
	forged := action
	forged.SourceField = "owner"
	if _, ok, err := resolveFormLookupValue(tx, source, forged, map[string]any{"category": id}, 1, 1, true); ok || !errors.Is(err, entity.ErrNoPermission) {
		t.Errorf("system column accepted as a rule source: %v", err)
	}
	for i, patch := range []map[string]any{{"status": 1}, {"status": 0}, {"status": 1, "name": "乙"}} {
		if err := tx.Table(entity.EntityTableName(target.Entity.APIName)).Where("id = ?", id).Updates(patch).Error; err != nil {
			t.Fatal(err)
		}
		page, err := entity.PreviewRelationCandidates(tx, source.Entity.ID, source.Relations[0].ID, 1, 1, true, "", 1, 10, "note")
		if err != nil {
			t.Fatal(err)
		}
		value, ok, err := resolveFormLookupValue(tx, source, action, map[string]any{"category": id}, 1, 1, true)
		if i == 0 {
			if err != nil || !ok || value != "可带出" || len(page.Records.List) != 1 || page.Records.List[0]["note"] != value {
				t.Fatalf("candidate and rule disagree: %+v %v %v", page, value, err)
			}
		} else if !errors.Is(err, entity.ErrValidateFailed) || ok || len(page.Records.List) != 0 {
			t.Fatalf("unavailable lookup accepted: %+v %v %v", page, value, err)
		}
	}
}
