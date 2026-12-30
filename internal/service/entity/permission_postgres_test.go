package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestSavePermissionsRejectsFieldPolicyWithoutRolesAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback permission policy test")
	err := db.Transaction(func(tx *gorm.DB) error {
		current, err := CreateEntity(tx, 1, CreateInput{
			Name: "权限策略校验", APIName: fmt.Sprintf("permission_policy_%d", time.Now().UnixNano()),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		permissions, err := GetEntityPermissions(tx, current.ID)
		if err != nil {
			return err
		}
		_, err = SaveEntityPermissions(tx, 1, current.ID, SavePermissionsInput{
			ExpectedRevision: permissions.DesignRevision,
			FieldACLEnabled:  true,
		})
		if !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("field policy without role ACL error = %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}
