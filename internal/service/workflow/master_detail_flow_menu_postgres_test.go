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

func TestFlowMenuUserApprovesMasterDetailChangesAgainstPostgres(
	t *testing.T,
) {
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

	rollback := errors.New("rollback flow menu master detail approval test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		super := Actor{UID: 1, DeptID: 1, IsSuper: true}
		user := model.User{
			Username: fmt.Sprintf("flow_approver_%d", suffix),
			Nickname: "流程审批人",
			DeptID:   42,
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		role := model.Role{
			Name:   "流程审批角色",
			Code:   fmt.Sprintf("flow_approver_%d", suffix),
			Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: user.ID,
			RoleID: role.ID,
		}).Error; err != nil {
			return err
		}

		parent, err := entity.CreateEntity(tx, super.UID, entity.CreateInput{
			Name:    "流程审批主表",
			APIName: fmt.Sprintf("flow_approval_parent_%d", suffix),
			AclMode: model.AclModePrivate,
		})
		if err != nil {
			return err
		}
		child, err := entity.CreateEntity(tx, super.UID, entity.CreateInput{
			Name:    "流程审批明细",
			APIName: fmt.Sprintf("flow_approval_child_%d", suffix),
			AclMode: model.AclModePrivate,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(
			tx, nil, super.UID, parent.ID, entity.FieldInput{
				Field: "name", Type: "input", Label: "名称",
			},
		); err != nil {
			return err
		}
		if _, err := entity.AddField(
			tx, nil, super.UID, child.ID, entity.FieldInput{
				Field: "item", Type: "input", Label: "项目",
			},
		); err != nil {
			return err
		}
		relationField, err := entity.AddField(
			tx, nil, super.UID, parent.ID, entity.FieldInput{
				Field: "items", Type: "masterDetail", Label: "明细",
				Relation: &entity.RelationInput{
					TargetEntityID:      child.ID,
					RelationName:        "明细",
					InverseRelationName: "主表",
				},
			},
		)
		if err != nil {
			return err
		}
		var relation model.EntityRelation
		if err := tx.Where(
			"entity_id = ? AND field_id = ?", parent.ID, relationField.ID,
		).Take(&relation).Error; err != nil {
			return err
		}
		if _, err := entity.PublishEntity(
			tx, tx, super.UID, child.ID, false,
		); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(
			tx, tx, super.UID, parent.ID, false,
		); err != nil {
			return err
		}
		for _, entityID := range []int64{parent.ID, child.ID} {
			if err := tx.Create(&model.EntityAcl{
				EntityID:  entityID,
				RoleID:    role.ID,
				CanView:   true,
				CanCreate: true,
				CanEdit:   true,
				CanDelete: true,
			}).Error; err != nil {
				return err
			}
		}

		parentDetail, err := entity.GetEntity(tx, parent.ID)
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(
			tx,
			parentDetail.Entity,
			parentDetail.Fields,
			user.ID,
			user.DeptID,
			false,
			map[string]any{"name": "待审批主记录"},
		)
		if err != nil {
			return err
		}

		created, err := CreateDefinition(tx, super, CreateDefinitionInput{
			Name:     "流程菜单主从审批",
			APIName:  fmt.Sprintf("flow_approval_def_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: parent.ID,
			Type:     model.FlowKindApproval,
			Nodes:    DefaultNodes(user.ID),
		})
		if err != nil {
			return fmt.Errorf("create definition: %w", err)
		}
		if _, err := PublishDefinition(tx, super, created.Definition.ID); err != nil {
			return fmt.Errorf("publish definition: %w", err)
		}
		menu := model.Menu{
			Title:      "主从审批",
			Path:       fmt.Sprintf("/app/flows/%d/start", created.Definition.ID),
			TargetType: model.MenuTargetTypeFlow,
			TargetID:   created.Definition.ID,
			Status:     1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: role.ID,
			MenuID: menu.ID,
		}).Error; err != nil {
			return err
		}
		var entityMenuCount int64
		if err := tx.Model(&model.Menu{}).
			Where(
				"target_type = ? AND target_id = ?",
				model.MenuTargetTypeEntity,
				parent.ID,
			).
			Count(&entityMenuCount).Error; err != nil {
			return err
		}
		if entityMenuCount != 0 {
			return fmt.Errorf(
				"flow-only fixture unexpectedly has entity menu count %d",
				entityMenuCount,
			)
		}

		instance, err := CreateInstance(
			tx, super, created.Definition.ID, CreateInstanceInput{
				RecordID: recordID,
			},
		)
		if err != nil {
			return fmt.Errorf("create instance: %w", err)
		}
		var task model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND is_current = ? AND status = ?",
			instance.Instance.ID, true, model.FlowTaskStatusPending,
		).Take(&task).Error; err != nil {
			return err
		}

		approved, err := ApproveTask(
			tx,
			Actor{UID: user.ID, DeptID: user.DeptID},
			instance.Instance.ID,
			task.ID,
			ApproveInput{
				RequestID: fmt.Sprintf("approve-detail-%d", suffix),
				Details: MasterDetailChanges{
					Present: true,
					Items: []entity.MasterDetailChange{{
						RelationID: relation.ID,
						Rows: []entity.MasterDetailRow{{
							Operation:   "create",
							ClientRowID: "flow-menu-row",
							Fields: map[string]any{
								"item": "流程菜单新增明细",
							},
						}},
					}},
				},
			},
		)
		if err != nil {
			return err
		}
		if approved.MasterDetail == nil ||
			len(approved.MasterDetail.Details) != 1 ||
			len(approved.MasterDetail.Details[0].Created) != 1 {
			return fmt.Errorf(
				"approved master detail result = %+v",
				approved.MasterDetail,
			)
		}
		var row struct {
			Item string
		}
		if err := tx.Table(entity.EntityTableName(child.APIName)).
			Select("item").
			Where("id = ?", approved.MasterDetail.Details[0].Created[0].ID).
			Take(&row).Error; err != nil {
			return err
		}
		if row.Item != "流程菜单新增明细" {
			return fmt.Errorf("created detail item = %q", row.Item)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("flow menu master detail approval transaction: %v", err)
	}
}
