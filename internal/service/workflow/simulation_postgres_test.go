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

func TestFlowSimulationApprovalBranchHasNoSideEffectsAgainstPostgres(t *testing.T) {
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

	rollback := errors.New("rollback simulation test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		applicant := model.User{
			Username: fmt.Sprintf("sim_applicant_%d", suffix),
			Nickname: "模拟发起人", Status: model.UserStatusEnabled,
			IsSuper: true, DeptID: 9101,
		}
		if err := tx.Create(&applicant).Error; err != nil {
			return err
		}
		approver := model.User{
			Username: fmt.Sprintf("sim_approver_%d", suffix),
			Nickname: "模拟审批人", Status: model.UserStatusEnabled,
			DeptID: 9101,
		}
		if err := tx.Create(&approver).Error; err != nil {
			return err
		}
		actor := Actor{UID: applicant.ID, DeptID: applicant.DeptID, IsSuper: true}
		createdEntity, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name: "流程模拟金额实体",
			APIName: fmt.Sprintf(
				"flow_sim_entity_%d", suffix,
			),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, createdEntity.ID, entity.FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 1,
		}); err != nil {
			return err
		}
		category, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name: "模拟分类", APIName: fmt.Sprintf("sim_category_%d", suffix), AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, category.ID, entity.FieldInput{
			Field: "short_name", Type: "input", Label: "分类简称", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, actor.UID, category.ID, false); err != nil {
			return err
		}
		publishedCategory, err := entity.GetEntity(tx, category.ID)
		if err != nil {
			return err
		}
		categoryRecordID, err := entity.CreateRecord(
			tx, publishedCategory.Entity, publishedCategory.Fields,
			actor.UID, actor.DeptID, true,
			map[string]any{"short_name": "原料"},
		)
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, createdEntity.ID, entity.FieldInput{
			Field: "category", Type: "lookup", Label: "分类", Sort: 2,
			Relation: &entity.RelationInput{
				TargetEntityID: category.ID,
				RelationName:   "模拟分类",
				TitleField:     "short_name",
			},
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(
			tx, tx, actor.UID, createdEntity.ID, false,
		); err != nil {
			return err
		}
		if _, err := entity.SaveUniqueRule(tx, actor.UID, createdEntity.ID, entity.UniqueRuleInput{
			RuleKey: "unique_amount", Name: "金额", Fields: []string{"amount"}, Enabled: true, IgnoreEmpty: true,
		}); err != nil {
			return err
		}
		source, err := entity.GetEntity(tx, createdEntity.ID)
		if err != nil {
			return err
		}
		if _, err := entity.CreateRecord(tx, source.Entity, source.Fields, actor.UID, actor.DeptID, true, map[string]any{"amount": "999"}); err != nil {
			return err
		}
		createdFlow, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "流程模拟分支流程",
			APIName: fmt.Sprintf(
				"flow_sim_definition_%d", suffix,
			),
			FormMode: model.FlowFormModeReference,
			EntityID: createdEntity.ID,
			Type:     model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		approvalProperty := map[string]any{
			"handlerType": 3,
			"assigneeList": []any{
				map[string]any{"type": 1, "targetId": approver.ID},
			},
			"fieldPrems": []any{
				map[string]any{"fieldId": "amount", "perm": "E"},
			},
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, createdFlow.Definition.ID,
			SaveDefinitionDesignInput{
				FormJSON: JSONMap{
					"rule": []any{
						map[string]any{
							"field": "amount", "type": "number", "title": "金额",
						},
						map[string]any{
							"field": "category", "type": "lookup", "title": "分类",
							"props": map[string]any{"related_entity_id": category.ID},
						},
					},
				},
				FlowJSON: JSONList{
					{"nodeId": "start", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"approval"}},
					{
						"nodeId": "approval", "nodeType": 4, "nodeName": "初审",
						"nodeTo":       []string{"condition"},
						"nodeProperty": approvalProperty,
					},
					{
						"nodeId": "condition", "nodeType": 3, "nodeName": "金额判断",
						"nodeTo": []string{"high", "fallback"},
						"nodeProperty": map[string]any{
							"defaultTransitionNodeId": "fallback",
							"groupConditions": []any{map[string]any{
								"groupId": "high", "weight": 0, "condRelation": true,
								"targetNodeId": "high",
								"conditionList": []any{map[string]any{
									"field": "amount", "op": "gt", "value": "5000",
								}},
							}},
						},
					},
					{
						"nodeId": "high", "nodeType": 4, "nodeName": "高额复核",
						"nodeTo": []string{"end"},
						"nodeProperty": map[string]any{
							"handlerType": 3,
							"assigneeList": []any{
								map[string]any{"type": 1, "targetId": approver.ID},
							},
						},
					},
					{
						"nodeId": "fallback", "nodeType": 4, "nodeName": "默认复核",
						"nodeTo": []string{"end"},
						"nodeProperty": map[string]any{
							"handlerType": 3,
							"assigneeList": []any{
								map[string]any{"type": 1, "targetId": approver.ID},
							},
						},
					},
					{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
				},
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, createdFlow.Definition.ID); err != nil {
			return err
		}
		limited := model.User{
			Username: fmt.Sprintf("sim_limited_%d", suffix),
			Nickname: "无流程菜单", Status: model.UserStatusEnabled,
			DeptID: applicant.DeptID,
		}
		if err := tx.Create(&limited).Error; err != nil {
			return err
		}
		menuDenied, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, FlowSimulationInput{
			IdentityUID: limited.ID,
			FixedTime:   "2026-12-24T09:00:00+08:00",
			FormData:    map[string]any{"amount": "100", "category": categoryRecordID},
		})
		if err != nil {
			return err
		}
		menuIssueFound := false
		for _, issue := range menuDenied.Validation.Issues {
			if issue.Rule == "flow.permission_denied" {
				menuIssueFound = true
				break
			}
		}
		if menuDenied.StopReason != FlowSimulationStopPermissionDenied ||
			len(menuDenied.Steps) != 0 || !menuIssueFound {
			return fmt.Errorf("missing flow menu was not explained: %+v", menuDenied)
		}
		detail, err := GetDefinitionDetail(tx, createdFlow.Definition.ID)
		if err != nil {
			return err
		}
		input := FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: detail.FormJSON,
					FillJSON: detail.FillJSON,
					FlowJSON: detail.FlowJSON,
				},
				ClientRevision: 17,
			},
			IdentityUID: applicant.ID,
			FixedTime:   "2026-12-24T09:00:00+08:00",
			FormData:    map[string]any{"amount": "100"},
		}
		before, err := simulationTableCounts(tx, createdEntity)
		if err != nil {
			return err
		}
		for rule, data := range map[string]map[string]any{
			"unique.conflict":  {"amount": "999"},
			"relation.invalid": {"amount": "100", "category": 999999},
		} {
			invalid := input
			invalid.FormData = data
			if rule == "unique.conflict" {
				invalid.StopAt = "start"
			}
			blocked, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, invalid)
			if err != nil {
				return err
			}
			if len(blocked.Steps) == 0 || blocked.Steps[0].Status == FlowSimulationStepPassed {
				t.Errorf("failed simulation marked as passed: %+v", blocked.Steps)
			}
			if blocked.StopReason != FlowSimulationStopValidationFailed || len(blocked.Validation.Issues) == 0 || blocked.Validation.Issues[0].Rule != rule {
				t.Errorf("want %s, got %s %+v", rule, blocked.StopReason, blocked.Validation.Issues)
			}
		}
		waiting, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if waiting.StopReason != FlowSimulationStopAwaitingAction ||
			waiting.ActiveNodeID != "approval" {
			return fmt.Errorf(
				"waiting simulation = stop %q active %q",
				waiting.StopReason, waiting.ActiveNodeID,
			)
		}
		if waiting.ContextFingerprint == "" {
			return errors.New("simulation did not return a context fingerprint")
		}
		var taskID string
		for index := len(waiting.Steps) - 1; index >= 0; index-- {
			if waiting.Steps[index].NodeID == "approval" &&
				len(waiting.Steps[index].Tasks) == 1 {
				taskID = waiting.Steps[index].Tasks[0].ID
				break
			}
		}
		if taskID == "" {
			return errors.New("simulation did not expose synthetic approval task")
		}
		input.Actions = []FlowSimulationAction{{
			Type: "approve", NodeID: "approval", TaskID: taskID,
			AssigneeUID: approver.ID,
			Data:        map[string]any{"amount": "5000.01"},
		}}
		advanced, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if advanced.StopReason != FlowSimulationStopAwaitingAction ||
			advanced.ActiveNodeID != "high" {
			return fmt.Errorf(
				"advanced simulation = stop %q active %q",
				advanced.StopReason, advanced.ActiveNodeID,
			)
		}
		if advanced.ContextFingerprint != waiting.ContextFingerprint {
			return fmt.Errorf(
				"context fingerprint changed without metadata changes: %q != %q",
				advanced.ContextFingerprint, waiting.ContextFingerprint,
			)
		}
		if err := tx.Model(&model.User{}).Where("id = ?", approver.ID).
			Update("dept_id", 9102).Error; err != nil {
			return err
		}
		changed, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if changed.ContextFingerprint == waiting.ContextFingerprint {
			return errors.New("context fingerprint did not detect organization change")
		}
		if err := tx.Model(&model.User{}).Where("id = ?", approver.ID).
			Update("dept_id", approver.DeptID).Error; err != nil {
			return err
		}
		restored, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if restored.ContextFingerprint != waiting.ContextFingerprint {
			return errors.New("restoring organization metadata changed the context fingerprint")
		}

		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", category.ID, "short_name").
			Update("status", model.FieldStatusDisabled).Error; err != nil {
			return err
		}
		fieldDisabled, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if fieldDisabled.ContextFingerprint == waiting.ContextFingerprint {
			return errors.New("context fingerprint did not detect target field revocation")
		}
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", category.ID, "short_name").
			Update("status", model.FieldStatusEnabled).Error; err != nil {
			return err
		}

		if err := tx.Model(&model.Entity{}).
			Where("id = ?", category.ID).
			Update("status", model.EntityStatusDraft).Error; err != nil {
			return err
		}
		targetDisabled, err := SimulateFlow(tx, actor, createdFlow.Definition.ID, input)
		if err != nil {
			return err
		}
		if targetDisabled.ContextFingerprint == waiting.ContextFingerprint {
			return errors.New("context fingerprint did not detect target entity withdrawal")
		}
		if err := tx.Model(&model.Entity{}).
			Where("id = ?", category.ID).
			Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}

		menuUser := model.User{
			Username: fmt.Sprintf("sim_menu_user_%d", suffix),
			Nickname: "流程菜单测试", Status: model.UserStatusEnabled,
			DeptID: applicant.DeptID,
		}
		if err := tx.Create(&menuUser).Error; err != nil {
			return err
		}
		role := model.Role{
			Name: "模拟流程角色", Code: fmt.Sprintf("sim_flow_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: menuUser.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title: "模拟流程菜单", TargetType: model.MenuTargetTypeFlow,
			TargetID: createdFlow.Definition.ID, Status: 1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		roleMenu := model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}
		if err := tx.Create(&roleMenu).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", category.ID).
			Update("field_acl_enabled", true).Error; err != nil {
			return err
		}
		categoryACL := model.EntityAcl{
			EntityID: category.ID, RoleID: role.ID, CanView: true,
		}
		if err := tx.Create(&categoryACL).Error; err != nil {
			return err
		}
		var titleField model.EntityField
		if err := tx.Where(
			"entity_id = ? AND field = ?", category.ID, "short_name",
		).First(&titleField).Error; err != nil {
			return err
		}
		fieldACL := model.EntityFieldAcl{
			EntityID: category.ID, RoleID: role.ID,
			FieldID: titleField.ID, Access: entity.FieldAccessRead,
		}
		if err := tx.Create(&fieldACL).Error; err != nil {
			return err
		}
		menuInput := input
		menuInput.IdentityUID = menuUser.ID
		menuInput.Actions = nil
		menuWaiting, err := SimulateFlow(
			tx, actor, createdFlow.Definition.ID, menuInput,
		)
		if err != nil {
			return err
		}
		if menuWaiting.StopReason != FlowSimulationStopAwaitingAction {
			return fmt.Errorf(
				"menu-enabled simulation = %s %+v",
				menuWaiting.StopReason, menuWaiting.Validation.Issues,
			)
		}
		if err := tx.Delete(&fieldACL).Error; err != nil {
			return err
		}
		fieldRevoked, err := SimulateFlow(
			tx, actor, createdFlow.Definition.ID, menuInput,
		)
		if err != nil {
			return err
		}
		if fieldRevoked.ContextFingerprint == menuWaiting.ContextFingerprint {
			return errors.New("context fingerprint did not detect target field ACL revocation")
		}
		if err := tx.Create(&fieldACL).Error; err != nil {
			return err
		}
		if err := tx.Delete(&roleMenu).Error; err != nil {
			return err
		}
		menuRevoked, err := SimulateFlow(
			tx, actor, createdFlow.Definition.ID, menuInput,
		)
		if err != nil {
			return err
		}
		if menuRevoked.ContextFingerprint == menuWaiting.ContextFingerprint {
			return errors.New("context fingerprint did not detect flow menu revocation")
		}
		if menuRevoked.StopReason != FlowSimulationStopPermissionDenied {
			return fmt.Errorf(
				"revoked flow menu simulation stop = %s",
				menuRevoked.StopReason,
			)
		}
		after, err := simulationTableCounts(tx, createdEntity)
		if err != nil {
			return err
		}
		for table, count := range before {
			if after[table] != count {
				return fmt.Errorf(
					"simulation changed %s: before=%d after=%d",
					table, count, after[table],
				)
			}
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("flow simulation integration error = %v", err)
	}
}

func TestFlowSimulationCurrentUpdateFeedsConditionWithoutWritingAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback simulation current update test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		applicant := model.User{
			Username: fmt.Sprintf("sim_current_update_%d", suffix),
			Nickname: "模拟发起人", Status: model.UserStatusEnabled,
			IsSuper: true, DeptID: 9201,
		}
		approver := model.User{
			Username: fmt.Sprintf("sim_current_approver_%d", suffix),
			Nickname: "模拟审批人", Status: model.UserStatusEnabled,
			DeptID: 9201,
		}
		for _, user := range []*model.User{&applicant, &approver} {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		actor := Actor{
			UID: applicant.ID, DeptID: applicant.DeptID, IsSuper: true,
		}
		source, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name: "模拟当前记录更新",
			APIName: fmt.Sprintf(
				"flow_sim_current_update_%d", suffix,
			),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, source.ID, entity.FieldInput{
			Field: "decision_state", Type: "input", Label: "状态", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(
			tx, tx, actor.UID, source.ID, false,
		); err != nil {
			return err
		}
		sourceDetail, err := entity.GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		existingID, err := entity.CreateRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields,
			actor.UID, actor.DeptID, true,
			map[string]any{"decision_state": "0"},
		)
		if err != nil {
			return err
		}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "模拟当前记录更新流程",
			APIName: fmt.Sprintf(
				"flow_sim_current_update_def_%d", suffix,
			),
			FormMode: model.FlowFormModeReference,
			EntityID: source.ID, Type: model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		updateConfig := map[string]any{
			"target_entity_id": source.ID,
			"record_ref":       "current",
			"mapping": []any{
				map[string]any{
					"target": "decision_state",
					"source": map[string]any{"kind": "literal", "value": "1"},
					"type":   "input", "missing": "error",
				},
			},
		}
		approvalProperty := map[string]any{
			"handlerType": 3,
			"assigneeList": []any{
				map[string]any{"type": 1, "targetId": approver.ID},
			},
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, created.Definition.ID,
			SaveDefinitionDesignInput{
				FormJSON: JSONMap{
					"rule": []any{
						map[string]any{
							"field": "decision_state", "type": "input", "title": "状态",
						},
					},
				},
				FlowJSON: JSONList{
					{
						"nodeId": "start", "nodeType": 1, "nodeName": "开始",
						"nodeTo": []string{"update"},
					},
					{
						"nodeId": "update", "nodeType": 9, "nodeName": "更新当前记录",
						"nodeTo":       []string{"check"},
						"nodeProperty": map[string]any{"updateConfig": updateConfig},
					},
					{
						"nodeId": "check", "nodeType": 3, "nodeName": "检查模拟值",
						"nodeTo": []string{"updated", "unchanged"},
						"nodeProperty": map[string]any{
							"defaultTransitionNodeId": "unchanged",
							"groupConditions": []any{map[string]any{
								"groupId": "updated", "weight": 0, "condRelation": true,
								"targetNodeId": "updated",
								"conditionList": []any{map[string]any{
									"field": "decision_state", "op": "eq", "value": "1",
								}},
							}},
						},
					},
					{
						"nodeId": "updated", "nodeType": 4, "nodeName": "拟写值命中",
						"nodeTo": []string{"end"}, "nodeProperty": approvalProperty,
					},
					{
						"nodeId": "unchanged", "nodeType": 4, "nodeName": "原值命中",
						"nodeTo": []string{"end"}, "nodeProperty": approvalProperty,
					},
					{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
				},
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, created.Definition.ID); err != nil {
			return err
		}
		definition, err := GetDefinitionDetail(tx, created.Definition.ID)
		if err != nil {
			return err
		}
		before, err := simulationTableCounts(tx, source)
		if err != nil {
			return err
		}
		result, err := SimulateFlow(tx, actor, created.Definition.ID, FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: definition.FormJSON,
					FillJSON: definition.FillJSON,
					FlowJSON: definition.FlowJSON,
				},
				ClientRevision: 23,
			},
			IdentityUID: applicant.ID,
			FixedTime:   "2026-12-24T09:00:00+08:00",
			FormData:    map[string]any{"decision_state": "0"},
		})
		if err != nil {
			return err
		}
		if result.StopReason != FlowSimulationStopAwaitingAction ||
			result.ActiveNodeID != "updated" {
			return fmt.Errorf(
				"current update simulation = stop %q active %q issues %+v",
				result.StopReason, result.ActiveNodeID, result.Validation.Issues,
			)
		}
		after, err := simulationTableCounts(tx, source)
		if err != nil {
			return err
		}
		for table, count := range before {
			if after[table] != count {
				return fmt.Errorf(
					"simulation current update changed %s: before=%d after=%d",
					table, count, after[table],
				)
			}
		}
		row, err := entity.GetRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields, nil,
			existingID, actor.UID, actor.DeptID, true,
		)
		if err != nil {
			return err
		}
		if row["decision_state"] != "0" {
			return fmt.Errorf("simulation changed persisted current record: %#v", row)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("simulation current update test: %v", err)
	}
}

func TestParallelSimulationStopsAtFirstApprovalBeforeConditionAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback parallel simulation task-entry test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		applicant := model.User{
			Username: fmt.Sprintf("parallel_sim_applicant_%d", suffix),
			Nickname: "并行模拟发起人", Status: model.UserStatusEnabled,
			DeptID: 9101, IsSuper: true,
		}
		approver := model.User{
			Username: fmt.Sprintf("parallel_sim_approver_%d", suffix),
			Nickname: "并行模拟审批人", Status: model.UserStatusEnabled,
			DeptID: 9101,
		}
		for _, user := range []*model.User{&applicant, &approver} {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		actor := Actor{UID: applicant.ID, DeptID: applicant.DeptID, IsSuper: true}
		source, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:    "并行模拟审批入口",
			APIName: fmt.Sprintf("parallel_sim_entry_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, source.ID, entity.FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, actor.UID, source.ID, false); err != nil {
			return err
		}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "并行模拟先进入审批",
			APIName:  fmt.Sprintf("parallel_sim_flow_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: source.ID,
			Type:     model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		approvalProperty := func(fieldPermission string) map[string]any {
			return map[string]any{
				"handlerType": 3,
				"assigneeList": []any{
					map[string]any{"type": 1, "targetId": approver.ID},
				},
				"fieldPrems": []any{map[string]any{
					"fieldId": "amount", "fieldName": "金额", "perm": fieldPermission,
				}},
			}
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, created.Definition.ID, SaveDefinitionDesignInput{
				FormJSON: JSONMap{
					"rule": []any{
						map[string]any{
							"field": "amount", "type": "number", "title": "金额",
						},
					},
				},
				FlowJSON: JSONList{
					{
						"nodeId": "start", "nodeType": 1, "nodeName": "开始",
						"nodeTo": []string{"fork"},
					},
					{
						"nodeId": "fork", "nodeType": 10, "nodeName": "并行分叉",
						"nodeTo": []string{"branch_a", "branch_b"},
						"nodeProperty": map[string]any{
							"joinMode": "all", "requiredCount": 2, "joinNodeId": "join",
						},
					},
					{
						"nodeId": "branch_a", "nodeType": 4, "nodeName": "分支审批",
						"nodeTo":       []string{"condition"},
						"nodeProperty": approvalProperty("E"),
					},
					{
						"nodeId": "branch_b", "nodeType": 4, "nodeName": "另一分支",
						"nodeTo":       []string{"join"},
						"nodeProperty": approvalProperty("R"),
					},
					{
						"nodeId": "condition", "nodeType": 3, "nodeName": "金额判断",
						"nodeTo": []string{"join"},
						"nodeProperty": map[string]any{
							"defaultTransitionNodeId": "join",
							"groupConditions": []any{map[string]any{
								"groupId": "high", "weight": 0, "condRelation": true,
								"targetNodeId": "join",
								"conditionList": []any{map[string]any{
									"field": "amount", "op": "gt", "value": "5000",
								}},
							}},
						},
					},
					{
						"nodeId": "join", "nodeType": 11, "nodeName": "全部汇合",
						"nodeTo": []string{"end"},
						"nodeProperty": map[string]any{
							"joinMode": "all", "requiredCount": 2, "forkNodeId": "fork",
						},
					},
					{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
				},
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, created.Definition.ID); err != nil {
			return err
		}
		definition, err := GetDefinitionDetail(tx, created.Definition.ID)
		if err != nil {
			return err
		}
		result, err := SimulateFlow(tx, actor, created.Definition.ID, FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: definition.FormJSON,
					FillJSON: definition.FillJSON,
					FlowJSON: definition.FlowJSON,
				},
				ClientRevision: 31,
			},
			IdentityUID: applicant.ID,
			FixedTime:   "2026-12-24T09:00:00+08:00",
		})
		if err != nil {
			return err
		}
		if result.StopReason != FlowSimulationStopAwaitingAction ||
			result.ActiveNodeID != "branch_a" {
			return fmt.Errorf(
				"parallel entry simulation = stop %q active %q required %+v",
				result.StopReason, result.ActiveNodeID, result.RequiredInputs,
			)
		}
		for _, step := range result.Steps {
			if step.NodeID == "condition" {
				return fmt.Errorf(
					"parallel simulation crossed branch_a approval into condition: %+v",
					result.Steps,
				)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("parallel simulation task-entry test: %v", err)
	}
}

func simulationTableCounts(
	db *gorm.DB,
	createdEntity *model.Entity,
) (map[string]int64, error) {
	counts := make(map[string]int64)
	models := []struct {
		name  string
		model any
	}{
		{"flow_instance", &model.FlowInstance{}},
		{"flow_design_version", &model.FlowDesignVersion{}},
		{"flow_branch", &model.FlowBranch{}},
		{"flow_node_execution", &model.FlowNodeExecution{}},
		{"flow_task", &model.FlowTask{}},
		{"flow_comment", &model.FlowComment{}},
		{"flow_cc", &model.FlowCc{}},
		{"flow_log", &model.FlowLog{}},
		{"flow_writeback", &model.FlowWriteback{}},
		{"message", &model.Message{}},
		{"attachment", &model.Attachment{}},
		{"system_log", &model.SystemLog{}},
		{"entity_serial", &model.EntitySerial{}},
		{"maintenance_task", &model.EntityMaintenanceTask{}},
	}
	for _, item := range models {
		var count int64
		if err := db.Model(item.model).Count(&count).Error; err != nil {
			return nil, err
		}
		counts[item.name] = count
	}
	var recordCount int64
	if err := db.Table(entity.EntityTableName(createdEntity.APIName)).
		Count(&recordCount).Error; err != nil {
		return nil, err
	}
	counts["entity_record"] = recordCount
	return counts, nil
}
