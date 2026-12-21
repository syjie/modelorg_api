package workflow

import (
	"errors"
	"os"
	"strings"
	"testing"

	"modelorg-api/internal/model"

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
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("create definition in transaction: %v", err)
	}
}
