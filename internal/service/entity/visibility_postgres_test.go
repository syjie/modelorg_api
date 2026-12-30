package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestRestrictedRecordPresentationAndAutomationRecordAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback test transaction")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		e := &model.Entity{
			Name:            "标题权限测试",
			APIName:         fmt.Sprintf("title_acl_%d", suffix),
			TitleField:      "secret",
			AclMode:         model.AclModeAll,
			FieldAclEnabled: true,
			Status:          model.EntityStatusPublished,
		}
		if err := tx.Create(e).Error; err != nil {
			return err
		}
		fields := []model.EntityField{
			{
				EntityID: e.ID, Field: "safe", Type: "input", Label: "可见",
				Status: model.FieldStatusEnabled,
			},
			{
				EntityID: e.ID, Field: "secret", Type: "input", Label: "隐藏",
				Status: model.FieldStatusEnabled,
			},
		}
		if err := tx.Create(&fields).Error; err != nil {
			return err
		}
		uid := 800000 + suffix%100000
		roleID := 900000 + suffix%100000
		if err := tx.Table("ya_user_role").Create(map[string]any{
			"user_id": uid,
			"role_id": roleID,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: e.ID, RoleID: roleID, CanView: true,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: e.ID, RoleID: roleID, FieldID: fields[1].ID, Access: FieldAccessHidden,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: e.ID, RoleID: roleID, FieldID: fields[0].ID, Access: FieldAccessRead,
		}).Error; err != nil {
			return err
		}

		readable, err := CanViewEntityTitle(tx, e.ID, uid, false)
		if err != nil {
			return err
		}
		if readable {
			return fmt.Errorf("hidden title field is readable")
		}

		table := EntityTableName(e.APIName)
		if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
			id bigserial PRIMARY KEY,
			title varchar(255) NOT NULL DEFAULT '',
			safe varchar(255),
			secret varchar(255),
			owner bigint NOT NULL DEFAULT 0,
			owner_dept bigint NOT NULL DEFAULT 0,
			is_deleted smallint NOT NULL DEFAULT 0
		)`, table)).Error; err != nil {
			return err
		}
		type visibilityRow struct {
			ID     int64 `gorm:"primaryKey"`
			Title  string
			Safe   string
			Secret string
		}
		row := visibilityRow{
			Title: "secret-value", Safe: "visible-value", Secret: "secret-value",
		}
		if err := tx.Table(table).Create(&row).Error; err != nil {
			return err
		}

		presented, err := GetRecord(
			tx, e, fields, nil, row.ID, uid, 0, false,
		)
		if err != nil {
			return err
		}
		if _, exists := presented["secret"]; exists {
			return fmt.Errorf("presented record leaked secret: %+v", presented)
		}
		if _, exists := presented["title"]; exists {
			return fmt.Errorf("presented record leaked derived title: %+v", presented)
		}
		if presented["safe"] != "visible-value" {
			return fmt.Errorf("presented safe = %#v", presented["safe"])
		}

		automation, err := GetRecordForAutomation(
			tx, e, fields, row.ID, uid, 0, false,
		)
		if err != nil {
			return err
		}
		if automation["secret"] != "secret-value" ||
			automation["title"] != "secret-value" {
			return fmt.Errorf("automation record was unexpectedly restricted: %+v", automation)
		}

		if err := tx.Model(&model.EntityFieldAcl{}).
			Where(
				"entity_id = ? AND role_id = ? AND field_id = ?",
				e.ID, roleID, fields[1].ID,
			).
			Update("access", FieldAccessRead).Error; err != nil {
			return err
		}
		readable, err = CanViewEntityTitle(tx, e.ID, uid, false)
		if err != nil {
			return err
		}
		if !readable {
			return fmt.Errorf("granted title field remained hidden")
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("record visibility test error = %v", err)
	}
}
