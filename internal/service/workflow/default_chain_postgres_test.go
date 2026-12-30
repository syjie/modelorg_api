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

func TestFlowDatetimeDefaultChainAgainstPostgres(t *testing.T) {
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
		suffix := time.Now().UnixNano()
		e, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:    "流程日期时间默认值测试",
			APIName: fmt.Sprintf("flow_dt_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, e.ID, entity.FieldInput{
			Field: "reason", Type: "input", Label: "事由", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, e.ID, entity.FieldInput{
			Field: "moment", Type: "datetime", Label: "时刻", Sort: 2,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, actor.UID, e.ID, false); err != nil {
			return err
		}

		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "日期时间默认值流程",
			APIName:  fmt.Sprintf("flow_dt_def_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: e.ID,
			Type:     model.FlowKindNormal,
		})
		if err != nil {
			return err
		}
		if _, err := SaveDefinitionDesign(tx, actor, created.Definition.ID, SaveDefinitionDesignInput{
			FormJSON: map[string]any{
				"rule": []any{
					map[string]any{"field": "reason", "type": "input", "title": "事由"},
					map[string]any{
						"field": "moment", "type": "datePicker", "title": "时刻",
						"props": map[string]any{
							"formFieldType":      "datetime",
							"type":               "datetime",
							"defaultValueSource": "提单时间",
						},
					},
				},
			},
		}); err != nil {
			return err
		}
		detail, err := entity.GetEntity(tx, e.ID)
		if err != nil {
			return err
		}
		var moment *model.EntityField
		for i := range detail.Fields {
			if detail.Fields[i].Field == "moment" {
				moment = &detail.Fields[i]
				break
			}
		}
		if moment == nil || moment.Type != "datetime" ||
			moment.DefaultSource != entity.DefaultSourceDatetime ||
			moment.PropsJSON["defaultValueSource"] != entity.DefaultSourceDatetime {
			return fmt.Errorf("synced moment field = %+v, want datetime default source", moment)
		}
		if _, err := PublishDefinition(tx, actor, created.Definition.ID); err != nil {
			return fmt.Errorf("publish: %w", err)
		}

		instance, err := CreateInstance(tx, actor, created.Definition.ID, CreateInstanceInput{
			Data: map[string]any{
				"reason": "前端提交空值",
				"moment": "",
			},
		})
		if err != nil {
			return fmt.Errorf("create instance: %w", err)
		}
		if instance.Record == nil || instance.Record["moment"] == nil {
			return fmt.Errorf("datetime default not persisted in flow record: %+v", instance.Record)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("flow datetime default chain test error = %v", err)
	}
}
