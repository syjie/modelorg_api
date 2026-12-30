package workflow

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEntityFlowSimulationCandidatesFollowMenusAgainstPostgres(t *testing.T) {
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
	rollback := errors.New("rollback entity flow candidate test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		super := model.User{
			Username: fmt.Sprintf("efs_super_%d", suffix), Nickname: "验收管理员",
			PasswordHash: "x", Status: model.UserStatusEnabled, IsSuper: true,
		}
		ordinary := model.User{
			Username: fmt.Sprintf("efs_user_%d", suffix), Nickname: "流程验收人",
			PasswordHash: "x", Status: model.UserStatusEnabled,
		}
		if err := tx.Create(&super).Error; err != nil {
			return err
		}
		if err := tx.Create(&ordinary).Error; err != nil {
			return err
		}
		targetEntity := model.Entity{
			Name: "流程映射实体", APIName: fmt.Sprintf("efs_target_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusPublished,
		}
		otherEntity := model.Entity{
			Name: "其他映射实体", APIName: fmt.Sprintf("efs_other_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusPublished,
		}
		draftEntity := model.Entity{
			Name: "草稿映射实体", APIName: fmt.Sprintf("efs_draft_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusDraft,
		}
		for _, item := range []*model.Entity{&targetEntity, &otherEntity, &draftEntity} {
			if err := tx.Create(item).Error; err != nil {
				return err
			}
		}
		publishedAllowed := model.FlowDefinition{
			Name: "已授权已发布", APIName: fmt.Sprintf("efs_published_allowed_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: targetEntity.ID,
			Status: model.FlowStatusPublished, Type: model.FlowKindApproval,
		}
		publishedDenied := model.FlowDefinition{
			Name: "未授权已发布", APIName: fmt.Sprintf("efs_published_denied_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: targetEntity.ID,
			Status: model.FlowStatusPublished, Type: model.FlowKindApproval,
		}
		draftAllowed := model.FlowDefinition{
			Name: "已授权草稿", APIName: fmt.Sprintf("efs_draft_allowed_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: targetEntity.ID,
			Status: model.FlowStatusDraft, Type: model.FlowKindApproval,
		}
		otherAllowed := model.FlowDefinition{
			Name: "其他实体已授权", APIName: fmt.Sprintf("efs_other_allowed_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: otherEntity.ID,
			Status: model.FlowStatusPublished, Type: model.FlowKindApproval,
		}
		draftEntityFlow := model.FlowDefinition{
			Name: "草稿实体已发布流程", APIName: fmt.Sprintf("efs_draft_entity_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: draftEntity.ID,
			Status: model.FlowStatusPublished, Type: model.FlowKindApproval,
		}
		for _, item := range []*model.FlowDefinition{
			&publishedAllowed, &publishedDenied, &draftAllowed,
			&otherAllowed, &draftEntityFlow,
		} {
			if err := tx.Create(item).Error; err != nil {
				return err
			}
		}
		role := model.Role{
			Name: "流程模拟角色", Code: fmt.Sprintf("efs_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: ordinary.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}
		for _, flow := range []model.FlowDefinition{
			publishedAllowed, draftAllowed, otherAllowed, draftEntityFlow,
		} {
			menu := model.Menu{
				Title: flow.Name, TargetType: model.MenuTargetTypeFlow,
				TargetID: flow.ID, Status: 1,
			}
			if err := tx.Create(&menu).Error; err != nil {
				return err
			}
			if err := tx.Create(&model.RoleMenu{
				RoleID: role.ID, MenuID: menu.ID,
			}).Error; err != nil {
				return err
			}
		}

		superResult, err := ListEntityFlowSimulationCandidates(
			tx, Actor{UID: super.ID, IsSuper: true}, targetEntity.ID,
		)
		if err != nil {
			return err
		}
		if superResult.Total != 3 ||
			!containsEntityFlowCandidate(superResult.List, publishedAllowed.ID) ||
			!containsEntityFlowCandidate(superResult.List, publishedDenied.ID) ||
			!containsEntityFlowCandidate(superResult.List, draftAllowed.ID) ||
			containsEntityFlowCandidate(superResult.List, otherAllowed.ID) {
			return fmt.Errorf("super candidates = %#v", superResult.List)
		}
		ordinaryResult, err := ListEntityFlowSimulationCandidates(
			tx, Actor{UID: ordinary.ID}, targetEntity.ID,
		)
		if err != nil {
			return err
		}
		if ordinaryResult.Total != 1 ||
			!containsEntityFlowCandidate(ordinaryResult.List, publishedAllowed.ID) ||
			containsEntityFlowCandidate(ordinaryResult.List, publishedDenied.ID) ||
			containsEntityFlowCandidate(ordinaryResult.List, draftAllowed.ID) {
			return fmt.Errorf("ordinary candidates = %#v", ordinaryResult.List)
		}
		draftResult, err := ListEntityFlowSimulationCandidates(
			tx, Actor{UID: ordinary.ID}, draftEntity.ID,
		)
		if err != nil {
			return err
		}
		if draftResult.Total != 0 {
			return fmt.Errorf("draft entity candidates = %#v", draftResult.List)
		}

		input := EntityFlowSimulationMappingInput{}
		input.Operation = "not-a-real-operation"
		input.Sample = map[string]any{"amount": "5000.01"}
		if _, err := MapEntitySimulationToFlow(
			tx, Actor{UID: super.ID, IsSuper: true},
			targetEntity.ID, publishedAllowed.ID, input,
		); err == nil || !strings.Contains(err.Error(), "模拟操作类型不合法") {
			return fmt.Errorf("mapping did not execute entity validation: %v", err)
		}
		if _, err := MapEntitySimulationToFlow(
			tx, Actor{UID: super.ID, IsSuper: true},
			targetEntity.ID, otherAllowed.ID, input,
		); err == nil || !strings.Contains(err.Error(), "未引用实体") {
			return fmt.Errorf("mismatched flow binding error = %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("candidate transaction error = %v", err)
	}
}

func containsEntityFlowCandidate(
	list []EntityFlowSimulationCandidate,
	flowID int64,
) bool {
	for _, item := range list {
		if item.FlowID == flowID {
			return true
		}
	}
	return false
}
