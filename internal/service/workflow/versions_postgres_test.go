package workflow

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestDefinitionVersionHistoryAgainstPostgres(t *testing.T) {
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
		suffix := time.Now().UnixNano()
		actor := Actor{UID: 990001, IsSuper: true}
		versionEntity := model.Entity{
			Name:       "版本历史测试实体",
			APIName:    fmt.Sprintf("version_entity_%d", suffix),
			TitleField: "title",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
			Version:    1,
			IsSystem:   true,
		}
		if err := tx.Create(&versionEntity).Error; err != nil {
			return err
		}
		definition := model.FlowDefinition{
			Name:     "版本 A",
			APIName:  fmt.Sprintf("version_flow_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: versionEntity.ID,
			Status:   model.FlowStatusDraft,
			Version:  0,
			Type:     model.FlowKindNormal,
			BgColor:  "#1677ff",
			Icon:     "account_tree",
			FormJSON: map[string]any{},
			FillJSON: map[string]any{},
			FlowJSON: []map[string]any{},
			SettingsJSON: map[string]any{
				"mode": "v1",
			},
			CreateUID:   actor.UID,
			UpdateUID:   actor.UID,
			Description: "v1",
		}
		if err := tx.Create(&definition).Error; err != nil {
			return err
		}
		if err := createDefinitionVersionTx(tx, definition.ID, actor.UID, model.FlowDesignVersionSourceCreate, 0); err != nil {
			return err
		}
		if err := tx.Model(&model.FlowDefinition{}).
			Where("id = ?", definition.ID).
			Updates(map[string]any{
				"name":          "版本 B",
				"description":   "v2",
				"settings_json": `{"mode":"v2"}`,
			}).Error; err != nil {
			return err
		}
		if err := createDefinitionVersionTx(tx, definition.ID, actor.UID, model.FlowDesignVersionSourceSave, 0); err != nil {
			return err
		}

		var versions []model.FlowDesignVersion
		if err := tx.Where("flow_id = ?", definition.ID).Order("version_no asc").Find(&versions).Error; err != nil {
			return err
		}
		if len(versions) != 2 {
			return fmt.Errorf("versions before rollback = %d, want 2", len(versions))
		}
		if versions[0].SettingsJSON["mode"] != "v1" || versions[1].SettingsJSON["mode"] != "v2" {
			return fmt.Errorf("version settings = %+v / %+v, want v1/v2", versions[0].SettingsJSON, versions[1].SettingsJSON)
		}

		restored, err := RollbackDefinitionVersion(tx, actor, definition.ID, versions[0].ID)
		if err != nil {
			return err
		}
		if restored.Definition.Name != "版本 A" || restored.Definition.Description != "v1" {
			return fmt.Errorf("restored definition = %+v, want 版本 A/v1", restored.Definition)
		}
		if restored.Definition.SettingsJSON["mode"] != "v1" {
			return fmt.Errorf("restored settings = %+v, want mode=v1", restored.Definition.SettingsJSON)
		}
		if err := tx.Where("flow_id = ?", definition.ID).Order("version_no asc").Find(&versions).Error; err != nil {
			return err
		}
		if len(versions) != 3 || versions[2].Source != model.FlowDesignVersionSourceRollback ||
			versions[2].SourceVersionNo != 1 {
			return fmt.Errorf("rollback version = %+v, want rollback from v1", versions)
		}

		if _, err := RollbackDefinitionVersion(tx, actor, definition.ID, versions[0].ID); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.FlowDesignVersion{}).Where("flow_id = ?", definition.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 4 {
			return fmt.Errorf("versions after identical rollback = %d, want 4", count)
		}

		snapshot, err := GetDefinitionVersion(tx, definition.ID, versions[0].ID)
		if err != nil {
			return err
		}
		if snapshot.SettingsJSON == nil || snapshot.SettingsJSON["mode"] != "v1" ||
			snapshot.FormJSON == nil || snapshot.FillJSON == nil || snapshot.FlowJSON == nil {
			return fmt.Errorf("snapshot JSON blocks must not be nil: %+v", snapshot)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("definition version history test error = %v", err)
	}
}
