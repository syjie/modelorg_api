package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
	"modelorg-api/internal/model"
)

func TestEntityAutomationVersioningAndValidationAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback automation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		user := model.User{Username: fmt.Sprintf("automation_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		disabled := model.User{Username: fmt.Sprintf("automation_off_%d", suffix), Nickname: "停用", Status: model.UserStatusDisabled}
		if err := tx.Create(&disabled).Error; err != nil {
			return err
		}
		if err := tx.Model(&disabled).Update("status", model.UserStatusDisabled).Error; err != nil {
			return err
		}
		entity := model.Entity{Name: "自动化测试", APIName: fmt.Sprintf("automation_entity_%d", suffix), TitleField: "title", AclMode: model.AclModeAll, Status: model.EntityStatusDraft, CreateUID: user.ID, UpdateUID: user.ID}
		if err := tx.Create(&entity).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityField{EntityID: entity.ID, Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled, PropsJSON: model.JSONObject{"precision": 16, "scale": 2}}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityField{EntityID: entity.ID, Field: "state", Type: "select", Label: "状态", Status: model.FieldStatusEnabled}).Error; err != nil {
			return err
		}
		input := EntityAutomationInput{Name: "大额提醒", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"amount"}},
			ConditionJSON: map[string]any{"field": "amount", "op": "gt", "value": 100}, Enabled: true, RunAsUID: user.ID, FailurePolicy: "pause"}
		created, err := SaveEntityAutomation(tx, user.ID, entity.ID, 0, input)
		if err != nil {
			return err
		}
		if created.Version != 1 || !created.Enabled || created.RecentRun != nil {
			t.Fatalf("created automation: %+v", created)
		}
		var amount model.EntityField
		if err := tx.Where("entity_id = ? AND field = ?", entity.ID, "amount").First(&amount).Error; err != nil {
			return err
		}
		if err := DisableField(tx, user.ID, amount.ID); !errors.Is(err, ErrFieldInUse) {
			t.Fatalf("enabled trigger allowed disabling its field: %v", err)
		}
		input.ExpectedVersion = 1
		input.Enabled = false
		updated, err := SaveEntityAutomation(tx, user.ID, entity.ID, created.ID, input)
		if err != nil || updated.Version != 2 || updated.Enabled {
			t.Fatalf("toggle automation: %+v %v", updated, err)
		}
		refs, err := CollectEntityReferences(tx, entity.ID, "amount")
		if err != nil || refs.Blocking["amount"] || refs.Counts["amount"] != 2 {
			t.Fatalf("disabled trigger and condition: %+v %v", refs, err)
		}
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, created.ID, input); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("stale version: %v", err)
		}
		items, err := ListEntityAutomations(tx, entity.ID)
		if err != nil || len(items) != 1 || items[0].Version != 2 {
			t.Fatalf("list automations: %+v %v", items, err)
		}
		input.ExpectedVersion = 2
		input.Enabled = true
		reenabled, err := SaveEntityAutomation(tx, user.ID, entity.ID, created.ID, input)
		if err != nil || reenabled.Version != 3 || !reenabled.Enabled {
			t.Fatalf("re-enable automation: %+v %v", reenabled, err)
		}
		if err := tx.Model(&model.User{}).Where("id = ?", user.ID).Update("status", model.UserStatusDisabled).Error; err != nil {
			return err
		}
		input.ExpectedVersion = 3
		input.Enabled = false
		disabledWithOffIdentity, err := SaveEntityAutomation(tx, user.ID, entity.ID, created.ID, input)
		if err != nil || disabledWithOffIdentity.Version != 4 || disabledWithOffIdentity.Enabled {
			t.Fatalf("disable automation after identity disabled: %+v %v", disabledWithOffIdentity, err)
		}
		input.ExpectedVersion = 4
		input.Enabled = true
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, created.ID, input); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("enable automation with disabled identity: %v", err)
		}
		input.ExpectedVersion = 0
		input.Name = "非法身份"
		input.RunAsUID = disabled.ID
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, 0, input); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("disabled identity: %v", err)
		}
		input.Name = "非法日期字段"
		input.RunAsUID = user.ID
		input.TriggerType = "date_reached"
		input.TriggerJSON = map[string]any{"field": "state"}
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, 0, input); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("invalid date field: %v", err)
		}
		if err := tx.Model(&model.User{}).Where("id = ?", user.ID).Update("status", model.UserStatusEnabled).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", entity.ID).Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}
		actions := []EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": entity.ID,
				"record_ref":       "current",
				"mapping": []any{map[string]any{
					"source": map[string]any{"kind": "literal", "value": 10},
					"target": "amount", "type": "number", "missing": "error",
				}},
			},
		}}
		bundleInput := EntityAutomationInput{
			Name: "事务保存", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: user.ID,
			FailurePolicy: "pause", Actions: &actions,
		}
		bundle, err := SaveEntityAutomation(tx, user.ID, entity.ID, 0, bundleInput)
		if err != nil || bundle.Version != 1 {
			t.Fatalf("combined create: %+v %v", bundle, err)
		}
		if err := DisableField(tx, user.ID, amount.ID); !errors.Is(err, ErrFieldInUse) {
			t.Fatalf("enabled action allowed disabling its target: %v", err)
		}
		stored, err := ListEntityAutomationActions(tx, entity.ID, bundle.ID)
		if err != nil || len(stored) != 1 {
			t.Fatalf("combined actions: %+v %v", stored, err)
		}
		var auditCount int64
		if err := tx.Model(&model.SystemLog{}).
			Where("table_name = ? AND pk_id = ? AND field LIKE ?",
				model.EntityAutomation{}.TableName(), bundle.ID, "action[1].%").Count(&auditCount).Error; err != nil {
			return err
		}
		if auditCount < 4 {
			t.Fatalf("combined action audit fields = %d, want at least 4", auditCount)
		}
		invalidActions := []EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": entity.ID,
				"record_ref":       "current",
				"mapping": []any{map[string]any{
					"source": map[string]any{"kind": "literal", "value": "bad"},
					"target": "amount", "type": "number", "missing": "error",
				}},
			},
		}}
		bundleInput.Name = "不应创建"
		bundleInput.Actions = &invalidActions
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, 0, bundleInput); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("invalid combined create: %v", err)
		}
		var failedCount int64
		if err := tx.Model(&model.EntityAutomation{}).
			Where("entity_id = ? AND name = ?", entity.ID, "不应创建").Count(&failedCount).Error; err != nil {
			return err
		}
		if failedCount != 0 {
			t.Fatalf("invalid combined action left automation behind: %d", failedCount)
		}
		bundleInput.Name = "不应覆盖"
		bundleInput.ExpectedVersion = bundle.Version
		if _, err := SaveEntityAutomation(tx, user.ID, entity.ID, bundle.ID, bundleInput); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("invalid combined update: %v", err)
		}
		var unchanged model.EntityAutomation
		if err := tx.First(&unchanged, bundle.ID).Error; err != nil {
			return err
		}
		if unchanged.Name != "事务保存" || unchanged.Version != bundle.Version {
			t.Fatalf("invalid combined update changed automation: %+v", unchanged)
		}
		stored, err = ListEntityAutomationActions(tx, entity.ID, bundle.ID)
		if err != nil || len(stored) != 1 {
			t.Fatalf("invalid combined update changed actions: %+v %v", stored, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("automation test: %v", err)
	}
}
