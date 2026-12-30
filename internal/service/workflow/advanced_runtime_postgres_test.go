package workflow

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func openAdvancedFlowTestDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	return db
}

func TestHandleAndUpdateNodesSimulateRetryAndWriteOnceAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback advanced flow test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("advanced_admin_%d", suffix),
			Nickname: "管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		applicant := model.User{
			Username: fmt.Sprintf("advanced_applicant_%d", suffix),
			Nickname: "发起人", Status: model.UserStatusEnabled,
		}
		approver := model.User{
			Username: fmt.Sprintf("advanced_approver_%d", suffix),
			Nickname: "办理人", Status: model.UserStatusEnabled,
		}
		for _, user := range []*model.User{&admin, &applicant, &approver} {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		adminActor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		applicantActor := Actor{UID: applicant.ID, DeptID: applicant.DeptID}
		source, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name:    "高级节点来源",
			APIName: fmt.Sprintf("advanced_source_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, admin.ID, source.ID, entity.FieldInput{
			Field: "memo", Type: "input", Label: "说明", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, admin.ID, source.ID, false); err != nil {
			return err
		}
		target, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name:    "高级节点目标",
			APIName: fmt.Sprintf("advanced_target_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, admin.ID, target.ID, entity.FieldInput{
			Field: "memo", Type: "input", Label: "说明", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, admin.ID, target.ID, false); err != nil {
			return err
		}
		targetDetail, err := entity.GetEntity(tx, target.ID)
		if err != nil {
			return err
		}
		targetRecordID, err := entity.CreateRecord(
			tx, targetDetail.Entity, targetDetail.Fields, admin.ID, admin.DeptID, true,
			map[string]any{"memo": "等待更新"},
		)
		if err != nil {
			return err
		}
		created, err := CreateDefinition(tx, adminActor, CreateDefinitionInput{
			Name:     "办理与数据更新",
			APIName:  fmt.Sprintf("advanced_flow_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: source.ID,
			Type:     model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		flowID := created.Definition.ID
		updateConfig := map[string]any{
			"target_entity_id": target.ID,
			"record_ref":       fmt.Sprintf("id:%d", targetRecordID),
			"mapping": []any{
				map[string]any{
					"target": "memo",
					"source": map[string]any{"kind": "literal", "value": "已由流程更新"},
					"type":   "input", "missing": "error",
				},
			},
		}
		if _, err := SaveDefinitionDesign(tx, adminActor, flowID, SaveDefinitionDesignInput{
			FlowJSON: JSONList{
				{
					"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
					"nodeName": "开始", "nodeTo": []string{"update"},
				},
				{
					"nodeId": "update", "nodeType": FlowNodeTypeNumUpdate,
					"nodeName": "回写目标", "nodeTo": []string{"handle"},
					"nodeProperty": map[string]any{"updateConfig": updateConfig},
				},
				{
					"nodeId": "handle", "nodeType": FlowNodeTypeNumHandle,
					"nodeName": "人工办理", "nodeTo": []string{"end"},
					"nodeProperty": map[string]any{
						"handlerType": 3,
						"assigneeList": []any{
							map[string]any{"type": 1, "targetId": approver.ID},
						},
						"requiredFields": []string{"memo"},
						"timeoutHours":   1,
					},
				},
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd, "nodeName": "结束"},
			},
		}); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, adminActor, flowID); err != nil {
			return err
		}
		role := model.Role{
			Name: "高级流程发起角色", Code: fmt.Sprintf("advanced_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: applicant.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}
		flowMenu := model.Menu{
			Title: "办理与更新流程", Path: "/app/flows/" + fmt.Sprint(flowID),
			TargetType: model.MenuTargetTypeFlow, TargetID: flowID, Status: 1,
		}
		if err := tx.Create(&flowMenu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: role.ID, MenuID: flowMenu.ID,
		}).Error; err != nil {
			return err
		}

		definition, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		simulationInput := FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: definition.FormJSON,
					FillJSON: definition.FillJSON,
					FlowJSON: definition.FlowJSON,
				},
				ClientRevision: 21,
			},
			IdentityUID: applicant.ID,
			FormData:    map[string]any{"memo": "来源记录"},
		}
		permissionStopped, err := SimulateFlow(tx, adminActor, flowID, simulationInput)
		if err != nil {
			return err
		}
		if permissionStopped.StopReason != FlowSimulationStopPermissionDenied ||
			permissionStopped.ActiveNodeID != "update" {
			return fmt.Errorf("advanced simulation permission stop = %+v", permissionStopped)
		}
		foundUpdateStep := false
		for _, step := range permissionStopped.Steps {
			if step.NodeKey == "update" {
				foundUpdateStep = step.Status == FlowSimulationStepUncertain &&
					strings.Contains(step.Reason, "无权更新目标实体")
			}
		}
		if !foundUpdateStep {
			return fmt.Errorf("advanced simulation did not expose update permission failure: %+v", permissionStopped.Steps)
		}

		instance, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "来源记录"},
		})
		if err != nil {
			return err
		}
		if !instance.Instance.Paused ||
			!strings.Contains(instance.Instance.PauseReason, "无权更新目标实体") {
			return fmt.Errorf("permission failure did not pause: %+v", instance.Instance)
		}
		if len(instance.NodeExecutions) != 1 ||
			instance.NodeExecutions[0].Status != model.FlowNodeExecutionStatusFailed {
			return fmt.Errorf("failed update execution = %+v", instance.NodeExecutions)
		}
		if !strings.Contains(instance.NodeExecutions[0].ErrorSummary, "无权更新目标实体") {
			return fmt.Errorf("failed update reason is not traceable: %+v", instance.NodeExecutions[0])
		}
		executionID := instance.NodeExecutions[0].ID
		var failedAudits []model.SystemLog
		if err := tx.Where(
			"table_name = ? AND pk_id = ? AND field = ?",
			model.FlowNodeExecution{}.TableName(), executionID, "status",
		).Order("id asc").Find(&failedAudits).Error; err != nil {
			return err
		}
		failedAuditValues := make(map[string]bool, len(failedAudits))
		for _, item := range failedAudits {
			failedAuditValues[item.NewValue] = true
		}
		for _, status := range []string{
			model.FlowNodeExecutionStatusPending,
			model.FlowNodeExecutionStatusRunning,
			model.FlowNodeExecutionStatusFailed,
		} {
			if !failedAuditValues[status] {
				return fmt.Errorf("missing node execution audit status %s: %+v", status, failedAudits)
			}
		}
		if _, err := ResumeInstance(
			tx, applicantActor, instance.Instance.ID,
		); !errors.Is(err, ErrNodeExecutionRequiresRetry) {
			return fmt.Errorf("ordinary resume bypassed failed node execution: %v", err)
		}
		targetMenu := model.Menu{
			Title: "高级节点目标", Path: "/app/entities/" + fmt.Sprint(target.ID),
			TargetType: model.MenuTargetTypeEntity, TargetID: target.ID, Status: 1,
		}
		if err := tx.Create(&targetMenu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: role.ID, MenuID: targetMenu.ID,
		}).Error; err != nil {
			return err
		}
		firstInputMissing := simulationInput
		firstInputMissing.FormData = map[string]any{"memo": ""}
		firstRequired, err := SimulateFlow(
			tx, adminActor, flowID, firstInputMissing,
		)
		if err != nil {
			return err
		}
		if firstRequired.StopReason != FlowSimulationStopAwaitingInput ||
			firstRequired.ActiveNodeID != "handle" ||
			len(firstRequired.RequiredInputs) != 1 ||
			firstRequired.RequiredInputs[0].Field != "memo" ||
			firstRequired.RequiredInputs[0].FixPath != "form.memo" {
			return fmt.Errorf(
				"advanced simulation first required input = %+v",
				firstRequired,
			)
		}
		waiting, err := SimulateFlow(tx, adminActor, flowID, simulationInput)
		if err != nil {
			return err
		}
		if waiting.StopReason != FlowSimulationStopAwaitingAction ||
			waiting.ActiveNodeID != "handle" {
			return fmt.Errorf("advanced simulation waiting = %+v", waiting)
		}
		foundUpdateStep = false
		for _, step := range waiting.Steps {
			if step.NodeKey == "update" {
				foundUpdateStep = step.Status == FlowSimulationStepPassed &&
					strings.Contains(step.Reason, "不会修改业务记录")
			}
			if step.NodeKey == "handle" {
				foundRequiredPermission := false
				for _, permission := range step.FieldPermissions {
					if permission.Field == "memo" && permission.Required {
						foundRequiredPermission = true
					}
				}
				if !foundRequiredPermission {
					return fmt.Errorf(
						"advanced simulation handle did not mark required field: %+v",
						step.FieldPermissions,
					)
				}
			}
		}
		if !foundUpdateStep {
			return fmt.Errorf("advanced simulation did not describe update node: %+v", waiting.Steps)
		}
		var waitingTaskID string
		for _, step := range waiting.Steps {
			if step.NodeKey != "handle" {
				continue
			}
			for _, task := range step.Tasks {
				if task.Status == "pending" {
					waitingTaskID = task.ID
					break
				}
			}
		}
		simulationInput.Actions = []FlowSimulationAction{{
			Type: "approve", NodeID: "handle", TaskID: waitingTaskID,
			AssigneeUID: approver.ID, Data: map[string]any{"memo": ""},
		}}
		missingRequired, err := SimulateFlow(tx, adminActor, flowID, simulationInput)
		if err != nil {
			return err
		}
		if missingRequired.StopReason != FlowSimulationStopAwaitingInput {
			return fmt.Errorf("advanced simulation required input stop = %+v", missingRequired)
		}
		foundRequiredInput := false
		for _, input := range missingRequired.RequiredInputs {
			if input.Kind == "field" && input.Field == "memo" &&
				input.NodeID == "handle" && strings.Contains(input.FixPath, "actions[") {
				foundRequiredInput = true
			}
		}
		if !foundRequiredInput {
			return fmt.Errorf("advanced simulation did not expose required input: %+v", missingRequired.RequiredInputs)
		}
		simulationInput.Actions = []FlowSimulationAction{{
			Type: "approve", NodeID: "handle", TaskID: waitingTaskID,
			AssigneeUID: approver.ID,
		}}
		completedSimulation, err := SimulateFlow(tx, adminActor, flowID, simulationInput)
		if err != nil {
			return err
		}
		if completedSimulation.StopReason != FlowSimulationStopCompleted {
			return fmt.Errorf("advanced simulation completion = %+v", completedSimulation)
		}
		retried, err := RetryFlowNodeExecution(
			tx, applicantActor, instance.Instance.ID, executionID,
			RetryNodeExecutionInput{},
		)
		if err != nil {
			return err
		}
		if retried.Instance.Paused || retried.Instance.CurrentNodeKey != "handle" {
			return fmt.Errorf("retry did not advance to handle: %+v", retried.Instance)
		}
		if len(retried.CurrentTasks) != 1 || retried.CurrentTasks[0].AssigneeUID != approver.ID {
			return fmt.Errorf("handle task was not assigned: %+v", retried.CurrentTasks)
		}
		if retried.CurrentTasks[0].DueTime == nil {
			return fmt.Errorf("handle task did not receive overdue deadline: %+v", retried.CurrentTasks[0])
		}
		if _, err := ScanTimeoutTasks(tx, time.Now().Add(48*time.Hour)); err != nil {
			return err
		}
		var remindedTask model.FlowTask
		if err := tx.First(&remindedTask, retried.CurrentTasks[0].ID).Error; err != nil {
			return err
		}
		if !remindedTask.TimeoutNotified {
			return fmt.Errorf("handle task was not marked overdue: %+v", remindedTask)
		}
		targetRow, err := entity.GetRecord(
			tx, targetDetail.Entity, targetDetail.Fields, nil,
			targetRecordID, admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if targetRow["memo"] != "已由流程更新" {
			return fmt.Errorf("target memo after retry = %#v", targetRow["memo"])
		}
		if _, err := RejectTask(
			tx,
			Actor{UID: approver.ID},
			instance.Instance.ID,
			retried.CurrentTasks[0].ID,
			RejectInput{Comment: "尝试驳回"},
		); !errors.Is(err, ErrRejectNotAllowed) {
			return fmt.Errorf("handle node reject error = %v", err)
		}
		approved, err := ApproveTask(
			tx, Actor{UID: approver.ID}, instInstanceID(instance),
			retried.CurrentTasks[0].ID, ApproveInput{Comment: "办理完成"},
		)
		if err != nil {
			return err
		}
		if approved.Instance.Status != model.FlowInstanceStatusApproved {
			return fmt.Errorf("instance after handle completion = %+v", approved.Instance)
		}
		var executionCount int64
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("instance_id = ?", instance.Instance.ID).Count(&executionCount).Error; err != nil {
			return err
		}
		if executionCount != 1 {
			return fmt.Errorf("update execution rows = %d, want 1", executionCount)
		}
		var completedAudits []model.SystemLog
		if err := tx.Where(
			"table_name = ? AND pk_id = ? AND field = ?",
			model.FlowNodeExecution{}.TableName(), executionID, "status",
		).Order("id asc").Find(&completedAudits).Error; err != nil {
			return err
		}
		foundCompletedAudit := false
		for _, item := range completedAudits {
			if item.NewValue == model.FlowNodeExecutionStatusCompleted {
				foundCompletedAudit = true
				break
			}
		}
		if !foundCompletedAudit {
			return fmt.Errorf("missing completed node execution audit: %+v", completedAudits)
		}
		if _, err := RetryFlowNodeExecution(
			tx, applicantActor, instance.Instance.ID, executionID,
			RetryNodeExecutionInput{},
		); !errors.Is(err, ErrStateConflict) {
			return fmt.Errorf("completed execution retry error = %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("advanced flow test: %v", err)
	}
}

func instInstanceID(detail *FlowInstanceDetail) int64 {
	if detail == nil {
		return 0
	}
	return detail.Instance.ID
}

func TestPauseAdvancedNodePreservesUncertainExecutionAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback uncertain pause test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		inst := model.FlowInstance{
			FlowID:       1,
			Title:        "不确定结果保留",
			Status:       model.FlowInstanceStatusRunning,
			Version:      1,
			ApplicantUID: 100,
		}
		if err := tx.Create(&inst).Error; err != nil {
			return err
		}
		branch := model.FlowBranch{
			InstanceID: inst.ID,
			NodeKey:    "update",
			Status:     model.FlowBranchStatusActive,
			Version:    1,
		}
		if err := tx.Create(&branch).Error; err != nil {
			return err
		}
		execution := model.FlowNodeExecution{
			InstanceID:     inst.ID,
			BranchID:       branch.ID,
			NodeKey:        "update",
			NodeType:       model.FlowNodeTypeUpdate,
			RoundNo:        1,
			Status:         model.FlowNodeExecutionStatusUncertain,
			IdempotencyKey: fmt.Sprintf("uncertain-%d", suffix),
		}
		if err := tx.Create(&execution).Error; err != nil {
			return err
		}
		node := FlowNodeDTO{
			NodeKey: "update",
			Name:    "回写目标",
			Type:    model.FlowNodeTypeUpdate,
		}
		paused, _, err := pauseAdvancedNodeTx(
			tx,
			Actor{UID: 1},
			&inst,
			&branch,
			node,
			&execution,
			errors.New("外部结果不确定"),
		)
		if err != nil {
			return err
		}
		if !paused {
			return errors.New("uncertain node did not pause")
		}
		var saved model.FlowNodeExecution
		if err := tx.First(&saved, execution.ID).Error; err != nil {
			return err
		}
		if saved.Status != model.FlowNodeExecutionStatusUncertain {
			return fmt.Errorf("uncertain execution status changed to %s", saved.Status)
		}
		if !strings.Contains(saved.ErrorSummary, "外部结果不确定") {
			return fmt.Errorf("uncertain execution reason = %q", saved.ErrorSummary)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("uncertain pause test: %v", err)
	}
}

func TestSimulationUpdateOfAnotherRecordDoesNotMutateCurrentContextAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback simulation update target test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("simulation_update_admin_%d", suffix),
			Nickname: "管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		source, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name:    "模拟更新同实体",
			APIName: fmt.Sprintf("simulation_update_source_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, admin.ID, source.ID, entity.FieldInput{
			Field: "decision_state", Type: "input", Label: "状态", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, admin.ID, source.ID, false); err != nil {
			return err
		}
		detail, err := entity.GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		currentRecordID, err := entity.CreateRecord(
			tx, detail.Entity, detail.Fields, admin.ID, admin.DeptID, true,
			map[string]any{"decision_state": "0"},
		)
		if err != nil {
			return err
		}
		otherRecordID, err := entity.CreateRecord(
			tx, detail.Entity, detail.Fields, admin.ID, admin.DeptID, true,
			map[string]any{"decision_state": "0"},
		)
		if err != nil {
			return err
		}
		updateConfig := map[string]any{
			"target_entity_id": source.ID,
			"record_ref":       fmt.Sprintf("id:%d", otherRecordID),
			"mapping": []any{
				map[string]any{
					"target": "decision_state",
					"source": map[string]any{"kind": "literal", "value": "1"},
					"type":   "input", "missing": "error",
				},
			},
		}
		nodes := []FlowNodeDTO{
			{
				NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart,
				Sort: 0, SettingsJSON: &NodeSettings{NextNodeKey: "update"},
			},
			{
				NodeKey: "update", Name: "更新另一条记录", Type: model.FlowNodeTypeUpdate,
				Sort: 1, SettingsJSON: &NodeSettings{NextNodeKey: "check"},
				NodePropertyJSON: map[string]any{"updateConfig": updateConfig},
			},
			{
				NodeKey: "check", Name: "检查当前记录", Type: model.FlowNodeTypeCondition,
				Sort: 2, ConditionJSON: &NodeCondition{
					Field: "decision_state", Op: "eq", Value: "1",
				},
				SettingsJSON: &NodeSettings{NextNodeKey: "updated", ElseNodeKey: "unchanged"},
			},
			{NodeKey: "updated", Name: "已更新", Type: model.FlowNodeTypeEnd, Sort: 3},
			{NodeKey: "unchanged", Name: "未更新", Type: model.FlowNodeTypeEnd, Sort: 4},
		}
		record := map[string]any{
			"id":               currentRecordID,
			"__flow_entity_id": source.ID,
			"decision_state":   "0",
		}
		session := &flowSimulationSession{
			db: simulationReadOnlyDB(tx),
			identity: FlowSimulationIdentity{
				UID: admin.ID, ApplicantDeptID: admin.DeptID, IsSuper: true,
			},
			identityUser: admin,
		}
		plan, err := planFromStartWithTransitionsUsing(
			nodes, record, session.applyFlowUpdatePreview,
		)
		if err != nil {
			return err
		}
		if record["decision_state"] != "0" {
			return fmt.Errorf("simulation mutated current record context: %#v", record)
		}
		decision, exists := session.updatePreviews["update"]
		if !exists || decision.MutatesContext || decision.TargetRecordID != otherRecordID {
			return fmt.Errorf("simulation update decision = %+v", decision)
		}
		if plan.Result.End == nil || plan.Result.End.NodeKey != "unchanged" {
			return fmt.Errorf("simulation followed branch for target record: %+v", plan.Result)
		}
		explicitConfig := map[string]any{
			"target_entity_id": source.ID,
			"record_ref":       fmt.Sprintf("id:%d", currentRecordID),
			"mapping": []any{
				map[string]any{
					"target": "decision_state",
					"source": map[string]any{"kind": "literal", "value": "1"},
					"type":   "input", "missing": "error",
				},
			},
		}
		explicitNodes := append([]FlowNodeDTO{}, nodes...)
		explicitNodes[1].NodePropertyJSON = map[string]any{
			"updateConfig": explicitConfig,
		}
		explicitRecord := map[string]any{
			"id":               currentRecordID,
			"__flow_entity_id": source.ID,
			"decision_state":   "0",
		}
		explicitSession := &flowSimulationSession{
			db: simulationReadOnlyDB(tx),
			identity: FlowSimulationIdentity{
				UID: admin.ID, ApplicantDeptID: admin.DeptID, IsSuper: true,
			},
			identityUser: admin,
		}
		explicitPlan, err := planFromStartWithTransitionsUsing(
			explicitNodes, explicitRecord, explicitSession.applyFlowUpdatePreview,
		)
		if err != nil {
			return err
		}
		if explicitRecord["decision_state"] != "0" {
			return fmt.Errorf(
				"explicit current record ID mutated simulation context: %#v",
				explicitRecord,
			)
		}
		explicitDecision, exists := explicitSession.updatePreviews["update"]
		if !exists || explicitDecision.MutatesContext {
			return fmt.Errorf(
				"explicit current record ID decision = %+v",
				explicitDecision,
			)
		}
		if explicitPlan.Result.End == nil ||
			explicitPlan.Result.End.NodeKey != "unchanged" {
			return fmt.Errorf(
				"explicit current record ID followed branch from preview: %+v",
				explicitPlan.Result,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("simulation update target test: %v", err)
	}
}
