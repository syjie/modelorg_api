package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

func TestEntityRuleCannotWriteHiddenTargetAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback entity rule target security")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		current, err := CreateEntity(tx, 1, CreateInput{
			Name:    "规则目标权限",
			APIName: fmt.Sprintf("rule_target_acl_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		inputs := []FieldInput{
			{Field: "amount", Type: "number", Label: "金额", Sort: 1},
			{Field: "secret", Type: "number", Label: "隐藏目标", Sort: 2},
			{Field: "visible", Type: "number", Label: "可见目标", Sort: 3},
			{Field: "locked", Type: "number", Label: "只读目标", Sort: 4},
			{Field: "probe", Type: "number", Label: "隐藏来源探测", Sort: 5},
		}
		for _, input := range inputs {
			if _, err := AddField(tx, nil, 1, current.ID, input); err != nil {
				return err
			}
		}
		if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
			return err
		}
		if err := tx.Model(current).Update("field_acl_enabled", true).Error; err != nil {
			return err
		}
		detail, err := GetEntity(tx, current.ID)
		if err != nil {
			return err
		}
		byName := fieldIndex(detail.Fields)
		user := model.User{
			Username: fmt.Sprintf("rule_target_user_%d", suffix), Nickname: "规则用户",
			Status: model.UserStatusEnabled,
		}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		role := model.Role{
			Name: "规则目标角色", Code: fmt.Sprintf("rta%d", suffix%100000000), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{UserID: user.ID, RoleID: role.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: current.ID, RoleID: role.ID, CanView: true, CanCreate: true, CanEdit: true,
		}).Error; err != nil {
			return err
		}
		grants := []model.EntityFieldAcl{
			{EntityID: current.ID, RoleID: role.ID, FieldID: byName["amount"].ID, Access: FieldAccessEdit},
			{EntityID: current.ID, RoleID: role.ID, FieldID: byName["secret"].ID, Access: FieldAccessHidden},
			{EntityID: current.ID, RoleID: role.ID, FieldID: byName["visible"].ID, Access: FieldAccessEdit},
			{EntityID: current.ID, RoleID: role.ID, FieldID: byName["locked"].ID, Access: FieldAccessRead},
			{EntityID: current.ID, RoleID: role.ID, FieldID: byName["probe"].ID, Access: FieldAccessEdit},
		}
		if err := tx.Create(&grants).Error; err != nil {
			return err
		}
		ruleList := []rules.Rule{
			{
				ID: "write_hidden", Name: "写隐藏目标", Enabled: true, Priority: 1,
				Trigger: rules.TriggerSubmit,
				When:    rules.Condition{Field: "amount", Op: "gt", Value: 0},
				Then: []rules.Action{
					{Target: "secret", Action: rules.ActionSet, Value: 99},
				},
			},
			{
				ID: "write_visible", Name: "写可见目标", Enabled: true, Priority: 2,
				Trigger: rules.TriggerSubmit,
				When:    rules.Condition{Field: "amount", Op: "gt", Value: 0},
				Then: []rules.Action{
					{Target: "visible", Action: rules.ActionSet, Value: 7},
				},
			},
			{
				ID: "write_readonly", Name: "写只读目标", Enabled: true, Priority: 3,
				Trigger: rules.TriggerSubmit,
				When:    rules.Condition{Field: "amount", Op: "gt", Value: 0},
				Then: []rules.Action{
					{Target: "locked", Action: rules.ActionSet, Value: 88},
				},
			},
			{
				ID: "probe_hidden", Name: "隐藏来源推导", Enabled: true, Priority: 4,
				Trigger: rules.TriggerSubmit,
				When:    rules.Condition{Field: "secret", Op: "eq", Value: 5},
				Then: []rules.Action{
					{Target: "probe", Action: rules.ActionSet, Value: 77},
				},
			},
		}
		if _, err := SaveEntityRules(tx, user.ID, current.ID, SaveEntityRulesInput{
			ExpectedRevision: detail.Entity.DesignRevision, Rules: ruleList,
		}); err != nil {
			return err
		}
		recordID, err := CreateRecord(
			tx, detail.Entity, detail.Fields, user.ID, user.DeptID, false,
			map[string]any{"amount": 10},
		)
		if err != nil {
			return err
		}
		var stored struct {
			Secret  *int64
			Visible *int64
			Locked  *int64
			Probe   *int64
		}
		if err := tx.Table(EntityTableName(detail.Entity.APIName)).
			Select(
				"secret::bigint AS secret", "visible::bigint AS visible",
				"locked::bigint AS locked", "probe::bigint AS probe",
			).
			Where("id = ?", recordID).Take(&stored).Error; err != nil {
			return err
		}
		if stored.Secret != nil {
			return fmt.Errorf("hidden target was written: %d", *stored.Secret)
		}
		if stored.Visible == nil || *stored.Visible != 7 {
			return fmt.Errorf("visible rule target = %v, want 7", stored.Visible)
		}
		if stored.Locked != nil {
			return fmt.Errorf("readonly target was written: %d", *stored.Locked)
		}
		if stored.Probe != nil {
			return fmt.Errorf("hidden source leaked through rule: %d", *stored.Probe)
		}
		if err := tx.Table(EntityTableName(detail.Entity.APIName)).
			Where("id = ?", recordID).
			Updates(map[string]any{"secret": 5, "locked": 4}).Error; err != nil {
			return err
		}
		var updateTime time.Time
		if err := tx.Table(EntityTableName(detail.Entity.APIName)).
			Select("update_time").Where("id = ?", recordID).
			Take(&updateTime).Error; err != nil {
			return err
		}
		if err := UpdateRecord(
			tx, detail.Entity, detail.Fields, user.ID, user.DeptID, false,
			recordID, map[string]any{"amount": 20}, updateTime,
		); err != nil {
			return err
		}
		if err := UpdateRecordByAutomation(
			tx, detail.Entity, detail.Fields, user.ID, user.DeptID, false,
			recordID, map[string]any{"amount": 30},
		); err != nil {
			return err
		}
		stored = struct {
			Secret  *int64
			Visible *int64
			Locked  *int64
			Probe   *int64
		}{}
		if err := tx.Table(EntityTableName(detail.Entity.APIName)).
			Select(
				"secret::bigint AS secret", "visible::bigint AS visible",
				"locked::bigint AS locked", "probe::bigint AS probe",
			).
			Where("id = ?", recordID).Take(&stored).Error; err != nil {
			return err
		}
		if stored.Secret == nil || *stored.Secret != 5 ||
			stored.Locked == nil || *stored.Locked != 4 ||
			stored.Probe != nil ||
			stored.Visible == nil || *stored.Visible != 7 {
			return fmt.Errorf("updated protected targets = %+v", stored)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("entity rule hidden target security: %v", err)
	}
}
