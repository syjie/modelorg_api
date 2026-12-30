package workflow

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFlowInstanceReplayAfterOfflineAgainstPostgres(t *testing.T) {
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

	rollback := errors.New("rollback flow offline replay test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid := int64(7101)
		created, err := entity.CreateEntity(tx, uid, entity.CreateInput{
			Name:    "流程下架重放实体",
			APIName: fmt.Sprintf("flow_replay_entity_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, uid, created.ID, entity.FieldInput{
			Field: "name", Type: "input", Label: "名称",
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, uid, created.ID, false); err != nil {
			return err
		}
		detail, err := entity.GetEntity(tx, created.ID)
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(
			tx, detail.Entity, detail.Fields, uid, 41, true,
			map[string]any{"name": "已有记录"},
		)
		if err != nil {
			return err
		}
		definition := model.FlowDefinition{
			Name:      "流程下架重放",
			APIName:   fmt.Sprintf("flow_replay_%d", suffix),
			FormMode:  model.FlowFormModeReference,
			EntityID:  created.ID,
			Status:    model.FlowStatusPublished,
			Type:      model.FlowKindNormal,
			CreateUID: uid,
			UpdateUID: uid,
		}
		if err := tx.Create(&definition).Error; err != nil {
			return err
		}
		actor := Actor{UID: uid, DeptID: 41, IsSuper: true}
		input := CreateInstanceInput{
			RecordID:  recordID,
			RequestID: fmt.Sprintf("offline-replay-%d", suffix),
		}
		first, err := CreateInstance(
			tx, actor, definition.ID, input,
		)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.FlowDefinition{}).
			Where("id = ?", definition.ID).
			Update("status", model.FlowStatusOffline).Error; err != nil {
			return err
		}
		second, err := CreateInstance(
			tx, actor, definition.ID, input,
		)
		if err != nil {
			return fmt.Errorf("replay after offline: %w", err)
		}
		if first.Instance.ID != second.Instance.ID {
			return errors.New("offline replay returned a different flow instance")
		}
		var count int64
		if err := tx.Model(&model.FlowInstance{}).
			Where(
				"flow_id = ? AND applicant_uid = ?",
				definition.ID, actor.UID,
			).
			Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return errors.New("offline replay created more than one flow instance")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("flow offline replay transaction: %v", err)
	}
}
