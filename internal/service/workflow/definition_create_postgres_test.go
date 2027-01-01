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
		if plan.Allowed || len(plan.DDL) == 0 {
			t.Fatalf("unprepared joint plan: %+v", plan)
		}
		for _, statement := range plan.DDL {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		plan, err = entity.PreviewDesignDraft(tx, id, saved.Revision)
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
		if unchanged.Revision != saved.Revision || *live.Entity.PublishedVersionID != first.BaseVersionID || !tx.Migrator().HasColumn(table, "draft_note") {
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

func TestManagedPrivateFlowFirstReleaseAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback managed first flow")
	err := db.Transaction(func(tx *gorm.DB) error {
		user := model.User{Username: "managed_flow_signer", Nickname: "签署人", PasswordHash: "test", Status: 1, IsSuper: true}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		actor := Actor{UID: user.ID, IsSuper: true}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "受控私有流程", FormMode: model.FlowFormModeSelf, Type: model.FlowKindNormal, ManagedDesign: true,
			Fields: []entity.FieldInput{{Field: "memo", Label: "备注", Type: "input"}},
		})
		if err != nil {
			return err
		}
		table := entity.EntityTableName(created.Entity.APIName)
		if tx.Migrator().HasTable(table) {
			t.Fatal("flow creation performed DDL")
		}
		form := map[string]any{"rule": []any{
			map[string]any{"field": "memo", "title": "备注", "type": "input"},
			map[string]any{"field": "contract_no", "title": "编号", "type": "input", "props": map[string]any{"formFieldType": "serial", "prefix": "HT", "digits": 4}},
			map[string]any{"field": "signature", "title": "手写签名", "type": "upload", "props": map[string]any{"formFieldType": "signature", "signature_mode": "handwritten", "designer_component": "signature"}},
		}}
		if _, err := SaveDefinitionDesign(tx, actor, created.Definition.ID, SaveDefinitionDesignInput{FormJSON: form}); err != nil {
			return err
		}
		if tx.Migrator().HasTable(table) {
			t.Fatal("flow save performed DDL")
		}
		draft, err := entity.GetDesignDraft(tx, created.Entity.ID)
		if err != nil {
			return err
		}
		plan, err := entity.PreviewDesignDraft(tx, created.Entity.ID, draft.Revision)
		if err != nil {
			return err
		}
		if plan.Allowed || len(plan.DDL) == 0 || plan.OwnerFlowID != created.Definition.ID {
			t.Fatalf("unexpected plan: %+v", plan)
		}
		for _, statement := range plan.DDL {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		plan, err = entity.PreviewDesignDraft(tx, created.Entity.ID, draft.Revision)
		if err != nil {
			return err
		}
		if !plan.Allowed {
			t.Fatalf("prepared private flow blocked: %+v", plan)
		}
		if _, err := PublishEntityWithOwner(tx, actor, created.Entity.ID, draft.Revision, plan.Fingerprint); err != nil {
			return err
		}
		detail, err := GetDefinitionDetail(tx, created.Definition.ID)
		if err != nil {
			return err
		}
		if detail.Definition.Status != model.FlowStatusPublished || detail.Entity.Status != model.EntityStatusPublished {
			t.Fatal("joint first publication failed")
		}
		instance, err := CreateInstance(tx, actor, detail.Definition.ID, CreateInstanceInput{Data: map[string]any{
			"memo": "合同签署", "signature": map[string]any{"request_id": "flow-signature-test", "source": "drawn", "strokes": [][]entity.SignaturePoint{{{X: .1, Y: .1}, {X: .8, Y: .6}}}},
		}})
		if err != nil {
			return err
		}
		var snapshot model.RecordSignature
		if err := tx.First(&snapshot, "entity_id = ? AND record_id = ?", detail.Entity.ID, instance.Instance.RecordID).Error; err != nil {
			return err
		}
		if _, err := ReadInstanceSignature(tx, actor, instance.Instance.ID, snapshot.ID); err != nil {
			return err
		}
		provisional, err := CreateInstance(tx, actor, detail.Definition.ID, CreateInstanceInput{Draft: true, RequestID: "managed-draft-serial", Data: map[string]any{
			"memo": "待提交合同", "signature": map[string]any{"request_id": "draft-not-signed", "source": "drawn", "strokes": [][]entity.SignaturePoint{{{X: .1, Y: .2}, {X: .6, Y: .4}}}},
		}})
		if err != nil {
			return err
		}
		if toStrValue(provisional.Record["contract_no"]) != "" || provisional.Record["signature"] != nil {
			t.Fatalf("draft allocated number/signature: %+v", provisional.Record)
		}
		var snapshots int64
		if err := tx.Model(&model.RecordSignature{}).Where("entity_id = ? AND record_id = ?", detail.Entity.ID, provisional.Instance.RecordID).Count(&snapshots).Error; err != nil {
			return err
		}
		if snapshots != 0 {
			t.Fatal("business draft saved signature")
		}
		submitted, err := SubmitInstance(tx, actor, provisional.Instance.ID, map[string]any{"signature": map[string]any{"request_id": "draft-final-signed", "source": "drawn", "strokes": [][]entity.SignaturePoint{{{X: .1, Y: .2}, {X: .6, Y: .4}}}}})
		if err != nil {
			return err
		}
		if toStrValue(submitted.Record["contract_no"]) == "" || submitted.Record["signature"] == nil {
			t.Fatalf("submission lacked number/signature: %+v", submitted.Record)
		}
		flowDraft, err := GetFlowDraft(tx, actor, detail.Definition.ID, true)
		if err != nil {
			return err
		}
		form["rule"] = append(form["rule"].([]any), map[string]any{"field": "new_note", "type": "input", "title": "新增备注"})
		draftDesign, err := draftInput(flowDraft.DesignJSON)
		if err != nil {
			return err
		}
		draftDesign.FormJSON = form
		savedFlow, err := SaveFlowDraft(tx, actor, detail.Definition.ID, FlowDraftInput{
			DraftRevision: DraftRevision{BaseVersionID: flowDraft.BaseVersionID, Revision: flowDraft.Revision},
			Design:        draftDesign,
		}, 0)
		if err != nil {
			return err
		}
		revision := DraftRevision{BaseVersionID: savedFlow.BaseVersionID, Revision: savedFlow.Revision}
		releasePlan, err := PreviewFlowDraft(tx, actor, detail.Definition.ID, revision)
		if err != nil {
			return err
		}
		if releasePlan.EntityPlan == nil || len(releasePlan.EntityPlan.DDL) == 0 || len(releasePlan.Blockers) == 0 || tx.Migrator().HasColumn(table, "new_note") {
			t.Fatalf("unprepared flow revision: %+v", releasePlan)
		}
		for _, statement := range releasePlan.EntityPlan.DDL {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		releasePlan, err = PreviewFlowDraft(tx, actor, detail.Definition.ID, revision)
		if err != nil {
			return err
		}
		if len(releasePlan.Blockers) != 0 || !releasePlan.Validation.Valid {
			t.Fatalf("prepared flow revision: %+v", releasePlan)
		}
		released, err := PublishFlowDraft(tx, actor, detail.Definition.ID, DraftReleaseInput{DraftRevision: revision, Fingerprint: releasePlan.Fingerprint, RequestID: "managed-flow-revision"})
		if err != nil {
			return err
		}
		if released.Version != detail.Definition.Version+1 {
			t.Fatal("joint flow revision failed")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}
