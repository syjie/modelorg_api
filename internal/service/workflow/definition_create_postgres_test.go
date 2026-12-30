package workflow

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCreateSelfFormDefinitionGeneratesAPINames(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	rollback := errors.New("rollback test transaction")
	err = db.Transaction(func(tx *gorm.DB) error {
		actor := Actor{UID: 990001, DeptID: 990002, IsSuper: true}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "自建表单流程",
			FormMode: model.FlowFormModeSelf,
			Fields:   []entity.FieldInput{{Field: "memo", Label: "备注", Type: "input"}},
			Type:     model.FlowKindNormal,
		})
		if err != nil {
			return err
		}
		if !strings.HasPrefix(created.Definition.APIName, "flow_") ||
			!flowAPINameRE.MatchString(created.Definition.APIName) {
			t.Fatalf("unexpected generated flow api_name: %q", created.Definition.APIName)
		}
		if !strings.HasPrefix(created.Entity.APIName, "flow_private_") ||
			!flowAPINameRE.MatchString(created.Entity.APIName) {
			t.Fatalf("unexpected generated private entity api_name: %q", created.Entity.APIName)
		}
		pub, err := PublishDefinition(tx, actor, created.Definition.ID)
		if err != nil {
			return err
		}
		id := created.Entity.ID
		first, err := entity.OpenDesignDraft(tx, id, actor.UID)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(first.DesignJSON)
		if err != nil {
			return err
		}
		var detail entity.DesignSnapshot
		if err := json.Unmarshal(raw, &detail); err != nil {
			return err
		}
		detail.Entity.Name = "联合发布"
		detail.Fields = append(detail.Fields, model.EntityField{ID: -1, EntityID: id, Field: "draft_note", Label: "追加", Type: "input", Status: 1})
		saved, err := entity.SaveDesignDraft(tx, id, actor.UID, first.Revision, detail)
		if err != nil {
			return err
		}
		plan, err := entity.PreviewDesignDraft(tx, id, saved.Revision)
		if err != nil {
			return err
		}
		if !plan.Allowed || plan.OwnerFlowID != created.Definition.ID {
			t.Fatalf("joint plan: %+v", plan)
		}
		if _, err := entity.PublishDesignDraft(tx, id, actor.UID, saved.Revision, plan.Fingerprint); !errors.Is(err, entity.ErrVersionConflict) {
			t.Fatalf("standalone publish: %v", err)
		}
		if _, err := PublishEntityWithOwner(tx, Actor{UID: 999}, id, saved.Revision, plan.Fingerprint); !errors.Is(err, entity.ErrNoPermission) {
			t.Fatalf("permission: %v", err)
		}
		fail := errors.New("模拟流程切换失败")
		table := entity.EntityTableName(created.Entity.APIName)
		if _, err := entity.PublishWithOwner(tx, id, actor.UID, saved.Revision, plan.Fingerprint, plan.OwnerFlowID, func(inner *gorm.DB) error {
			if !inner.Migrator().HasColumn(table, "draft_note") {
				t.Fatal("did not reach switch stage")
			}
			return fail
		}); !errors.Is(err, fail) {
			t.Fatalf("injected failure: %v", err)
		}
		unchanged, err := entity.GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		live, err := entity.GetEntity(tx, id)
		if err != nil {
			return err
		}
		if unchanged.Revision != saved.Revision || *live.Entity.PublishedVersionID != first.BaseVersionID || tx.Migrator().HasColumn(table, "draft_note") {
			t.Fatal("partial publish")
		}
		if _, err := entity.CreateRecord(tx, live.Entity, live.Fields, actor.UID, actor.DeptID, true, map[string]any{"memo": "仍可录入"}); err != nil {
			return err
		}
		if _, err := PublishEntityWithOwner(tx, actor, id, saved.Revision, plan.Fingerprint); !errors.Is(err, entity.ErrVersionConflict) {
			t.Fatalf("old plan accepted: %v", err)
		}
		shared, err := GetFlowDraft(tx, actor, created.Definition.ID, true)
		if err != nil {
			return err
		}
		plan, err = entity.PreviewDesignDraft(tx, id, saved.Revision)
		if err != nil {
			return err
		}
		if _, err := PublishEntityWithOwner(tx, actor, id, saved.Revision, plan.Fingerprint); err != nil {
			return err
		}
		def, err := GetDefinitionDetail(tx, created.Definition.ID)
		if err != nil {
			return err
		}
		if def.Definition.Version != pub.Version+1 {
			t.Fatal("owner not published")
		}
		rebased, err := GetFlowDraft(tx, actor, created.Definition.ID, false)
		if err != nil || rebased == nil || rebased.Revision != shared.Revision+1 ||
			rebased.BaseVersionID != *def.Definition.PublishedVersionID ||
			valueText(rebased.DesignJSON) != valueText(shared.DesignJSON) {
			t.Fatalf("shared draft after entity release: %+v %v", rebased, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("create definition in transaction: %v", err)
	}
}
