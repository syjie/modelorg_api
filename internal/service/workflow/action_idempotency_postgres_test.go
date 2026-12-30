package workflow

import (
	"errors"
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFlowActionRequestScopesDifferentActionsAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	rollback := errors.New("rollback action idempotency test")
	err = db.Transaction(func(tx *gorm.DB) error {
		actor := Actor{UID: 7001, DeptID: 31}
		duplicate, err := claimFlowActionRequest(
			tx, "approve", 8001, 9001, actor,
			"shared-request", "approve-digest",
		)
		if err != nil || duplicate {
			return errors.New("first approve claim must insert")
		}
		duplicate, err = claimFlowActionRequest(
			tx, "resubmit", 8001, 0, actor,
			"shared-request", "resubmit-digest",
		)
		if err != nil || duplicate {
			return errors.New("resubmit must not collide with approve request id")
		}
		duplicate, err = claimFlowActionRequest(
			tx, "approve", 8001, 9001, actor,
			"shared-request", "approve-digest",
		)
		if err != nil || !duplicate {
			return errors.New("same action and payload must replay")
		}
		if _, err := claimFlowActionRequest(
			tx, "approve", 8001, 9001, actor,
			"shared-request", "changed-digest",
		); !errors.Is(err, ErrActionRequestConflict) {
			return errors.New("same action with changed payload must conflict")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("action idempotency transaction: %v", err)
	}
}
