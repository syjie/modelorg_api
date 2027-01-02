package workflow

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
)

func TestPairedParallelFlowCompletesJoinOnceAndRejectCancelsSiblingsAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback parallel flow test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("parallel_admin_%d", suffix),
			Nickname: "管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		applicant := model.User{
			Username: fmt.Sprintf("parallel_applicant_%d", suffix),
			Nickname: "发起人", Status: model.UserStatusEnabled,
		}
		approverA := model.User{
			Username: fmt.Sprintf("parallel_a_%d", suffix),
			Nickname: "并行 A", Status: model.UserStatusEnabled,
		}
		approverB := model.User{
			Username: fmt.Sprintf("parallel_b_%d", suffix),
			Nickname: "并行 B", Status: model.UserStatusEnabled,
		}
		for _, user := range []*model.User{&admin, &applicant, &approverA, &approverB} {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		adminActor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		applicantActor := Actor{UID: applicant.ID, DeptID: applicant.DeptID}
		actorA := Actor{UID: approverA.ID, DeptID: approverA.DeptID}
		actorB := Actor{UID: approverB.ID, DeptID: approverB.DeptID}

		source, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name: "并行测试来源", APIName: fmt.Sprintf("parallel_source_%d", suffix),
			AclMode: model.AclModeAll, TitleField: "memo",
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
		created, err := CreateDefinition(tx, adminActor, CreateDefinitionInput{
			Name: "并行分叉汇合", APIName: fmt.Sprintf("parallel_flow_%d", suffix),
			FormMode: model.FlowFormModeReference, EntityID: source.ID,
			Type: model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		flowID := created.Definition.ID
		approverProperty := func(uid int64) map[string]any {
			return map[string]any{
				"handlerType": 4,
				"assigneeList": []any{
					map[string]any{"type": 1, "targetId": uid},
				},
			}
		}
		approverPropertyWithPermission := func(uid int64, permission string) map[string]any {
			property := approverProperty(uid)
			property["fieldPrems"] = []any{
				map[string]any{"fieldId": "memo", "perm": permission},
			}
			return property
		}
		if _, err := SaveDefinitionDesign(tx, adminActor, flowID, SaveDefinitionDesignInput{
			FlowJSON: JSONList{
				{
					"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
					"nodeName": "开始", "nodeTo": []string{"fork"},
				},
				{
					"nodeId": "fork", "nodeType": FlowNodeTypeNumFork,
					"nodeName": "并行分叉", "nodeTo": []string{"branch_a", "branch_b"},
					"nodeProperty": map[string]any{
						"joinMode": "all", "requiredCount": 2, "joinNodeId": "join",
					},
				},
				{
					"nodeId": "branch_a", "nodeType": FlowNodeTypeNumApproval,
					"nodeName": "A 审批", "nodeTo": []string{"join"},
					"nodeProperty": approverPropertyWithPermission(approverA.ID, "E"),
				},
				{
					"nodeId": "branch_b", "nodeType": FlowNodeTypeNumApproval,
					"nodeName": "B 审批", "nodeTo": []string{"join"},
					"nodeProperty": approverPropertyWithPermission(approverB.ID, "R"),
				},
				{
					"nodeId": "join", "nodeType": FlowNodeTypeNumJoin,
					"nodeName": "全部完成", "nodeTo": []string{"after"},
					"nodeProperty": map[string]any{
						"joinMode": "all", "requiredCount": 2, "forkNodeId": "fork",
					},
				},
				{
					"nodeId": "after", "nodeType": FlowNodeTypeNumApproval,
					"nodeName": "汇合后审批", "nodeTo": []string{"end"},
					"nodeProperty": approverProperty(approverA.ID),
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
			Name: "并行流程发起角色", Code: fmt.Sprintf("parallel_role_%d", suffix),
			Status: 1,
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
			Title: "并行流程", Path: "/app/flows/" + fmt.Sprint(flowID),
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
		simulation := FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: definition.FormJSON,
					FillJSON: definition.FillJSON,
					FlowJSON: definition.FlowJSON,
				},
			},
			IdentityUID: applicant.ID,
			FormData:    map[string]any{"memo": "并行模拟"},
		}
		parallelWaiting, err := SimulateFlow(
			tx, adminActor, flowID, simulation,
		)
		if err != nil {
			return err
		}
		if parallelWaiting.StopReason != FlowSimulationStopAwaitingAction ||
			len(parallelWaiting.ParallelRegions) != 1 ||
			len(parallelWaiting.ParallelRegions[0].Branches) != 2 {
			return fmt.Errorf("parallel simulation summary = %+v", parallelWaiting)
		}
		branchStep := func(
			result *FlowSimulationResult, nodeKey string,
		) *FlowSimulationStep {
			for index := range result.Steps {
				if result.Steps[index].NodeKey == nodeKey &&
					result.Steps[index].Status == FlowSimulationStepCurrent {
					return &result.Steps[index]
				}
			}
			return nil
		}
		pendingTask := func(step *FlowSimulationStep) string {
			if step == nil {
				return ""
			}
			for _, task := range step.Tasks {
				if task.Status == "pending" {
					return task.ID
				}
			}
			return ""
		}
		stepA := branchStep(parallelWaiting, "branch_a")
		if stepA == nil || stepA.BranchID != "fork:b1" ||
			pendingTask(stepA) == "" {
			return fmt.Errorf("parallel simulation branch A = %+v", parallelWaiting.Steps)
		}
		simulation.Actions = []FlowSimulationAction{{
			Type: "approve", NodeID: "branch_a",
			TaskID: pendingTask(stepA), AssigneeUID: approverA.ID,
		}}
		parallelSecond, err := SimulateFlow(
			tx, adminActor, flowID, simulation,
		)
		if err != nil {
			return err
		}
		stepB := branchStep(parallelSecond, "branch_b")
		if stepB == nil || stepB.BranchID != "fork:b2" ||
			pendingTask(stepB) == "" {
			return fmt.Errorf("parallel simulation branch B = %+v", parallelSecond.Steps)
		}
		if len(parallelSecond.ParallelRegions) != 1 ||
			parallelSecond.ParallelRegions[0].Branches[0].Status != "completed" ||
			parallelSecond.ParallelRegions[0].Branches[1].Status != "waiting" {
			return fmt.Errorf(
				"parallel simulation branch statuses = %+v",
				parallelSecond.ParallelRegions,
			)
		}
		simulation.Actions = append(simulation.Actions, FlowSimulationAction{
			Type: "approve", NodeID: "branch_b",
			TaskID: pendingTask(stepB), AssigneeUID: approverB.ID,
		})
		parallelJoined, err := SimulateFlow(
			tx, adminActor, flowID, simulation,
		)
		if err != nil {
			return err
		}
		stepAfter := branchStep(parallelJoined, "after")
		if stepAfter == nil || stepAfter.BranchID != "" {
			return fmt.Errorf("parallel simulation after join = %+v", parallelJoined.Steps)
		}
		simulation.Actions = append(simulation.Actions, FlowSimulationAction{
			Type: "approve", NodeID: "after",
			TaskID: pendingTask(stepAfter), AssigneeUID: approverA.ID,
		})
		parallelCompleted, err := SimulateFlow(
			tx, adminActor, flowID, simulation,
		)
		if err != nil {
			return err
		}
		if parallelCompleted.StopReason != FlowSimulationStopCompleted {
			return fmt.Errorf("parallel simulation completion = %+v", parallelCompleted)
		}
		first, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "并行实例"},
		})
		if err != nil {
			return err
		}
		if len(first.ForkBatches) != 1 ||
			first.ForkBatches[0].RequiredCount != 2 ||
			first.ForkBatches[0].JoinNodeKey != "join" {
			return fmt.Errorf("fork batch = %+v", first.ForkBatches)
		}
		if len(first.CurrentTasks) != 2 {
			return fmt.Errorf("parallel current tasks = %+v", first.CurrentTasks)
		}
		var taskA, taskB FlowTaskDTO
		for _, task := range first.CurrentTasks {
			switch task.NodeKey {
			case "branch_a":
				taskA = task
			case "branch_b":
				taskB = task
			}
		}
		if taskA.ID == 0 || taskB.ID == 0 || taskA.BranchID == taskB.BranchID {
			return fmt.Errorf("parallel branch tasks = %+v", first.CurrentTasks)
		}
		var instanceModel model.FlowInstance
		if err := tx.First(&instanceModel, first.Instance.ID).Error; err != nil {
			return err
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, &instanceModel)
		if err != nil {
			return err
		}
		var sourceBranch model.FlowBranch
		if err := tx.Where(
			"instance_id = ? AND node_key = ? AND branch_no = 0",
			first.Instance.ID, "fork",
		).First(&sourceBranch).Error; err != nil {
			return err
		}
		var branchCountBefore int64
		if err := tx.Model(&model.FlowBranch{}).
			Where("instance_id = ?", first.Instance.ID).
			Count(&branchCountBefore).Error; err != nil {
			return err
		}
		if err := executeParallelForkTx(
			tx,
			applicantActor,
			&instanceModel,
			nodes,
			&sourceBranch,
			nodeByKey(nodes, "fork"),
			map[string]any{},
		); err != nil {
			return err
		}
		var branchCountAfter int64
		if err := tx.Model(&model.FlowBranch{}).
			Where("instance_id = ?", first.Instance.ID).
			Count(&branchCountAfter).Error; err != nil {
			return err
		}
		if branchCountAfter != branchCountBefore {
			return fmt.Errorf(
				"replayed fork created branches: before=%d after=%d",
				branchCountBefore, branchCountAfter,
			)
		}
		detailA, err := GetInstanceDetail(tx, actorA, first.Instance.ID)
		if err != nil {
			return err
		}
		if !detailA.Permissions.CanApprove || !detailA.Permissions.CanHandle {
			return fmt.Errorf("branch A permissions = %+v", detailA.Permissions)
		}

		afterFirst, err := ApproveTask(
			tx, actorA, first.Instance.ID, taskA.ID, ApproveInput{},
		)
		if err != nil {
			return err
		}
		if len(afterFirst.JoinArrivals) != 1 {
			return fmt.Errorf("join arrivals after A = %+v", afterFirst.JoinArrivals)
		}
		for _, task := range afterFirst.CurrentTasks {
			if task.NodeKey == "after" {
				return fmt.Errorf("continuation created before all branches arrived: %+v", task)
			}
		}

		afterSecond, err := ApproveTask(
			tx, actorB, first.Instance.ID, taskB.ID, ApproveInput{},
		)
		if err != nil {
			return err
		}
		if len(afterSecond.JoinArrivals) != 2 {
			return fmt.Errorf("join arrivals after B = %+v", afterSecond.JoinArrivals)
		}
		var arrivedBranchBefore, arrivedBranchAfter model.FlowBranch
		for _, branch := range afterFirst.Branches {
			if branch.ID == taskB.BranchID {
				arrivedBranchBefore = branch
			}
		}
		for _, branch := range afterSecond.Branches {
			if branch.ID == taskB.BranchID {
				arrivedBranchAfter = branch
			}
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"node_key", arrivedBranchBefore.NodeKey, arrivedBranchAfter.NodeKey},
			{"status", arrivedBranchBefore.Status, arrivedBranchAfter.Status},
			{"arrived_at", arrivedBranchBefore.ArrivedAt, arrivedBranchAfter.ArrivedAt},
			{"completed_at", arrivedBranchBefore.CompletedAt, arrivedBranchAfter.CompletedAt},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowBranch{}.TableName(), arrivedBranchAfter.ID,
				"parallel branch join", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		foundBatchCompleted := false
		var completedBatch model.FlowForkBatch
		for _, batch := range afterSecond.ForkBatches {
			if batch.ID == first.ForkBatches[0].ID &&
				batch.Status == "completed" &&
				batch.FinishTime != nil {
				foundBatchCompleted = true
				completedBatch = batch
			}
		}
		if !foundBatchCompleted {
			return fmt.Errorf("completed fork batch = %+v", afterSecond.ForkBatches)
		}
		var sourceBefore, sourceAfter model.FlowBranch
		for _, branch := range afterFirst.Branches {
			if branch.ID == completedBatch.SourceBranchID {
				sourceBefore = branch
			}
		}
		for _, branch := range afterSecond.Branches {
			if branch.ID == completedBatch.SourceBranchID {
				sourceAfter = branch
			}
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"node_key", sourceBefore.NodeKey, "join"},
			{"status", sourceBefore.Status, model.FlowBranchStatusActive},
			{"arrived_at", sourceBefore.ArrivedAt, sourceAfter.ArrivedAt},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowBranch{}.TableName(), sourceAfter.ID,
				"parallel join source", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		batchBefore := first.ForkBatches[0]
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", batchBefore.Status, completedBatch.Status},
			{"finish_time", batchBefore.FinishTime, completedBatch.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowForkBatch{}.TableName(), completedBatch.ID,
				"parallel fork completion", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		continuations := make([]FlowTaskDTO, 0, 1)
		for _, task := range afterSecond.CurrentTasks {
			if task.NodeKey == "after" {
				continuations = append(continuations, task)
			}
		}
		if len(continuations) != 1 {
			return fmt.Errorf("continuation tasks = %+v", afterSecond.CurrentTasks)
		}
		if _, err := ApproveTask(
			tx, actorB, first.Instance.ID, taskB.ID, ApproveInput{},
		); !errors.Is(err, ErrTaskNotCurrent) {
			return fmt.Errorf("duplicate branch completion error = %v", err)
		}
		afterDuplicate, err := GetInstanceDetail(tx, actorA, first.Instance.ID)
		if err != nil {
			return err
		}
		continuationCount := 0
		for _, task := range afterDuplicate.Tasks {
			if task.NodeKey == "after" {
				continuationCount++
			}
		}
		if continuationCount != 1 {
			return fmt.Errorf("continuation task count = %d", continuationCount)
		}
		completed, err := ApproveTask(
			tx, actorA, first.Instance.ID, continuations[0].ID, ApproveInput{},
		)
		if err != nil {
			return err
		}
		if completed.Instance.Status != model.FlowInstanceStatusApproved ||
			completed.Instance.FinishTime == nil {
			return fmt.Errorf("parallel flow completion = %+v", completed.Instance)
		}

		second, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "待驳回并行实例"},
		})
		if err != nil {
			return err
		}
		var secondA, secondB FlowTaskDTO
		for _, task := range second.CurrentTasks {
			switch task.NodeKey {
			case "branch_a":
				secondA = task
			case "branch_b":
				secondB = task
			}
		}
		if secondA.ID == 0 || secondB.ID == 0 {
			return fmt.Errorf("second instance tasks = %+v", second.CurrentTasks)
		}
		pendingExecution := model.FlowNodeExecution{
			InstanceID:      second.Instance.ID,
			BranchID:        secondB.BranchID,
			NodeKey:         secondB.NodeKey,
			NodeType:        model.FlowNodeTypeExternal,
			RoundNo:         1,
			Status:          model.FlowNodeExecutionStatusPending,
			IdempotencyKey:  fmt.Sprintf("parallel-cancel-%d", suffix),
			TargetEntityID:  source.ID,
			TargetRecordID:  0,
			ChildInstanceID: 0,
		}
		if err := tx.Create(&pendingExecution).Error; err != nil {
			return err
		}
		rejected, err := RejectTask(
			tx, actorA, second.Instance.ID, secondA.ID,
			RejectInput{Comment: "并行区驳回"},
		)
		if err != nil {
			return err
		}
		if rejected.Instance.Status != model.FlowInstanceStatusRejected {
			return fmt.Errorf("rejected instance = %+v", rejected.Instance)
		}
		for _, task := range rejected.Tasks {
			if task.ID == secondB.ID && task.Status != model.FlowTaskStatusCanceled {
				return fmt.Errorf("sibling task was not canceled: %+v", task)
			}
		}
		for _, batch := range rejected.ForkBatches {
			if batch.Status != "canceled" {
				return fmt.Errorf("fork batch not canceled: %+v", batch)
			}
		}
		if _, err := ApproveTask(
			tx, actorB, second.Instance.ID, secondB.ID, ApproveInput{},
		); !errors.Is(err, ErrStateConflict) {
			return fmt.Errorf("late sibling approval error = %v", err)
		}
		var canceledExecution model.FlowNodeExecution
		if err := tx.First(&canceledExecution, pendingExecution.ID).Error; err != nil {
			return err
		}
		if canceledExecution.Status != model.FlowNodeExecutionStatusCanceled ||
			canceledExecution.FinishTime == nil {
			return fmt.Errorf("canceled execution = %+v", canceledExecution)
		}
		resubmitted, err := ResubmitInstance(
			tx, applicantActor, second.Instance.ID, ResubmitInput{Fields: map[string]any{"memo": "修订后的并行申请"}},
		)
		if err != nil {
			return err
		}
		if resubmitted.Instance.Version != second.Instance.Version+1 ||
			len(resubmitted.CurrentTasks) != 2 {
			return fmt.Errorf("resubmitted parallel instance = %+v", resubmitted.Instance)
		}
		if resubmitted.Instance.Title != "修订后的并行申请" || resubmitted.Record["title"] != "修订后的并行申请" {
			return fmt.Errorf("resubmitted record and instance titles = %q / %v", resubmitted.Instance.Title, resubmitted.Record["title"])
		}
		for _, task := range resubmitted.CurrentTasks {
			if task.Round != resubmitted.Instance.Version {
				return fmt.Errorf("current task round = %d, instance version = %d", task.Round, resubmitted.Instance.Version)
			}
		}
		runningBatches := 0
		for _, batch := range resubmitted.ForkBatches {
			if batch.Status == "running" {
				runningBatches++
			}
		}
		if runningBatches != 1 {
			return fmt.Errorf("resubmitted running batches = %+v", resubmitted.ForkBatches)
		}

		transferredInstance, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "转办并行实例"},
		})
		if err != nil {
			return err
		}
		var transferA, transferB FlowTaskDTO
		for _, task := range transferredInstance.CurrentTasks {
			switch task.NodeKey {
			case "branch_a":
				transferA = task
			case "branch_b":
				transferB = task
			}
		}
		if transferA.ID == 0 || transferB.ID == 0 {
			return fmt.Errorf("transfer instance tasks = %+v", transferredInstance.CurrentTasks)
		}
		transferred, err := TransferTask(
			tx, actorB, transferredInstance.Instance.ID, TransferInput{
				TaskID: transferB.ID, ToUID: approverA.ID, Comment: "并行分支转办",
			},
		)
		if err != nil {
			return err
		}
		var transferredB FlowTaskDTO
		for _, task := range transferred.CurrentTasks {
			if task.NodeKey == "branch_b" && task.AssigneeUID == approverA.ID {
				transferredB = task
			}
		}
		if transferredB.ID == 0 || transferredB.BranchID != transferB.BranchID {
			return fmt.Errorf(
				"transferred branch task = %+v, original = %+v",
				transferredB, transferB,
			)
		}
		afterTransfer, err := ApproveTask(
			tx, actorA, transferredInstance.Instance.ID, transferredB.ID, ApproveInput{},
		)
		if err != nil {
			return err
		}
		if len(afterTransfer.JoinArrivals) != 1 {
			return fmt.Errorf("join arrivals after transfer = %+v", afterTransfer.JoinArrivals)
		}
		for _, task := range afterTransfer.CurrentTasks {
			if task.NodeKey == "after" {
				return fmt.Errorf("transfer bypassed parallel join: %+v", task)
			}
		}

		third, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "待撤回并行实例"},
		})
		if err != nil {
			return err
		}
		withdrawn, err := WithdrawInstance(
			tx, applicantActor, third.Instance.ID, WithdrawInput{Comment: "撤回"},
		)
		if err != nil {
			return err
		}
		if withdrawn.Instance.Status != model.FlowInstanceStatusClosed {
			return fmt.Errorf("withdrawn instance = %+v", withdrawn.Instance)
		}
		for _, task := range withdrawn.Tasks {
			if task.Status != model.FlowTaskStatusCanceled {
				return fmt.Errorf("withdrawn task not canceled: %+v", task)
			}
		}
		for _, branch := range withdrawn.Branches {
			if branch.Status != model.FlowBranchStatusCanceled {
				return fmt.Errorf("withdrawn branch not canceled: %+v", branch)
			}
		}
		for _, batch := range withdrawn.ForkBatches {
			if batch.Status != "canceled" {
				return fmt.Errorf("withdrawn batch not canceled: %+v", batch)
			}
		}
		if _, err := ApproveTask(
			tx, actorA, third.Instance.ID, third.CurrentTasks[0].ID, ApproveInput{},
		); !errors.Is(err, ErrStateConflict) {
			return fmt.Errorf("approval after withdraw error = %v", err)
		}

		fourth, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "待关闭并行实例"},
		})
		if err != nil {
			return err
		}
		closed, err := CloseInstance(
			tx, adminActor, fourth.Instance.ID, CloseInput{Reason: "管理员关闭"},
		)
		if err != nil {
			return err
		}
		if closed.Instance.Status != model.FlowInstanceStatusClosed {
			return fmt.Errorf("closed instance = %+v", closed.Instance)
		}
		for _, task := range closed.Tasks {
			if task.Status != model.FlowTaskStatusCanceled {
				return fmt.Errorf("closed task not canceled: %+v", task)
			}
		}
		for _, branch := range closed.Branches {
			if branch.Status != model.FlowBranchStatusCanceled {
				return fmt.Errorf("closed branch not canceled: %+v", branch)
			}
		}
		for _, batch := range closed.ForkBatches {
			if batch.Status != "canceled" {
				return fmt.Errorf("closed batch not canceled: %+v", batch)
			}
		}

		observing, err := CreateInstance(tx, applicantActor, flowID, CreateInstanceInput{
			Data: map[string]any{"memo": "观察多活动节点"},
		})
		if err != nil {
			return err
		}
		var observingB FlowTaskDTO
		for _, task := range observing.CurrentTasks {
			if task.NodeKey == "branch_b" {
				observingB = task
			}
		}
		if observingB.ID == 0 {
			return fmt.Errorf("observing tasks = %+v", observing.CurrentTasks)
		}
		if err := tx.Model(&model.FlowTask{}).Where("id = ?", observingB.ID).
			Updates(map[string]any{
				"status": model.FlowTaskStatusWaiting, "is_current": false,
			}).Error; err != nil {
			return err
		}
		observed, err := GetInstanceDetail(tx, applicantActor, observing.Instance.ID)
		if err != nil {
			return err
		}
		activeNodes := make(map[string]struct{}, len(observed.ActiveNodeKeys))
		for _, nodeKey := range observed.ActiveNodeKeys {
			activeNodes[nodeKey] = struct{}{}
		}
		if _, exists := activeNodes["branch_a"]; !exists {
			return fmt.Errorf("active node keys omit task branch: %v", observed.ActiveNodeKeys)
		}
		if _, exists := activeNodes["branch_b"]; !exists {
			return fmt.Errorf(
				"active node keys omit waiting branch without task: %v",
				observed.ActiveNodeKeys,
			)
		}
		if _, exists := activeNodes["fork"]; exists {
			return fmt.Errorf(
				"active node keys include running container branch: %v",
				observed.ActiveNodeKeys,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("parallel flow transaction: %v", err)
	}
}

func TestParallelJoinReloadsCurrentRecordBeforeConditionRoutingAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback join reload test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		applicant := model.User{
			Username: fmt.Sprintf("join_reload_%d", suffix),
			Nickname: "汇合申请人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&applicant).Error; err != nil {
			return err
		}
		source, err := entity.CreateEntity(tx, applicant.ID, entity.CreateInput{
			Name:    "汇合重载来源",
			APIName: fmt.Sprintf("join_reload_source_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, applicant.ID, source.ID, entity.FieldInput{
			Field: "memo", Type: "input", Label: "说明", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, applicant.ID, source.ID, false); err != nil {
			return err
		}
		sourceDetail, err := entity.GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields,
			applicant.ID, applicant.DeptID, true, map[string]any{"memo": "new"},
		)
		if err != nil {
			return err
		}

		instance := model.FlowInstance{
			FlowID: 1, EntityID: source.ID, RecordID: recordID,
			Title: "汇合重载", Status: model.FlowInstanceStatusRunning,
			CurrentNodeKey: "fork", ApplicantUID: applicant.ID, Version: 1,
		}
		if err := tx.Create(&instance).Error; err != nil {
			return err
		}
		batch := model.FlowForkBatch{
			InstanceID: instance.ID, ForkNodeKey: "fork", JoinNodeKey: "join",
			JoinMode: "all", RequiredCount: 2, Status: "running",
		}
		if err := tx.Create(&batch).Error; err != nil {
			return err
		}
		sourceBranch := model.FlowBranch{
			InstanceID: instance.ID, ForkBatchID: batch.ID,
			ForkNodeKey: "fork", NodeKey: "fork",
			Status: model.FlowBranchStatusWaiting, Version: 1,
		}
		if err := tx.Create(&sourceBranch).Error; err != nil {
			return err
		}
		if err := tx.Model(&batch).Update("source_branch_id", sourceBranch.ID).Error; err != nil {
			return err
		}
		completedBranch := model.FlowBranch{
			InstanceID: instance.ID, ForkBatchID: batch.ID,
			ParentBranchID: sourceBranch.ID, ForkNodeKey: "fork",
			NodeKey: "join", BranchNo: 1,
			Status: model.FlowBranchStatusCompleted, Version: 1,
		}
		if err := tx.Create(&completedBranch).Error; err != nil {
			return err
		}
		waitingBranch := model.FlowBranch{
			InstanceID: instance.ID, ForkBatchID: batch.ID,
			ParentBranchID: sourceBranch.ID, ForkNodeKey: "fork",
			NodeKey: "branch_b", BranchNo: 2,
			Status: model.FlowBranchStatusWaiting, Version: 1,
		}
		if err := tx.Create(&waitingBranch).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.FlowJoinArrival{
			InstanceID: instance.ID, ForkBatchID: batch.ID,
			JoinNodeKey: "join", BranchID: completedBranch.ID,
		}).Error; err != nil {
			return err
		}

		nodes := []FlowNodeDTO{
			{NodeKey: "fork", Type: model.FlowNodeTypeFork, NodeTypeNum: FlowNodeTypeNumFork,
				Sort: 1, EdgeJSON: map[string]any{"nodeTo": []string{"branch_a", "branch_b"}},
				NodePropertyJSON: map[string]any{"joinMode": "all", "joinNodeId": "join"}},
			{NodeKey: "branch_a", Type: model.FlowNodeTypeApproval,
				NodeTypeNum: FlowNodeTypeNumApproval, Sort: 2,
				EdgeJSON: map[string]any{"nodeTo": []string{"join"}}},
			{NodeKey: "branch_b", Type: model.FlowNodeTypeApproval,
				NodeTypeNum: FlowNodeTypeNumApproval, Sort: 3,
				EdgeJSON: map[string]any{"nodeTo": []string{"join"}}},
			{NodeKey: "join", Type: model.FlowNodeTypeJoin, NodeTypeNum: FlowNodeTypeNumJoin,
				Sort: 4, EdgeJSON: map[string]any{"nodeTo": []string{"check"}},
				NodePropertyJSON: map[string]any{"joinMode": "all", "forkNodeId": "fork"}},
			{NodeKey: "check", Type: model.FlowNodeTypeCondition,
				NodeTypeNum: FlowNodeTypeNumCondition, Sort: 5,
				EdgeJSON: map[string]any{"nodeTo": []string{"yes", "no"}},
				NodePropertyJSON: map[string]any{
					"defaultTransitionNodeId": "no",
					"groupConditions": []any{map[string]any{
						"groupId": "yes", "weight": 0, "condRelation": true,
						"targetNodeId": "yes", "conditionList": []any{map[string]any{
							"field": "memo", "op": "eq", "value": "new",
						}},
					}},
				}},
			{NodeKey: "yes", Type: model.FlowNodeTypeApproval,
				NodeTypeNum: FlowNodeTypeNumApproval, Sort: 6,
				EdgeJSON:         map[string]any{"nodeTo": []string{"end"}},
				NodePropertyJSON: map[string]any{"handlerType": 1}},
			{NodeKey: "no", Type: model.FlowNodeTypeApproval,
				NodeTypeNum: FlowNodeTypeNumApproval, Sort: 7,
				EdgeJSON:         map[string]any{"nodeTo": []string{"end"}},
				NodePropertyJSON: map[string]any{"handlerType": 1}},
			{NodeKey: "end", Type: model.FlowNodeTypeEnd,
				NodeTypeNum: FlowNodeTypeNumEnd, Sort: 8},
		}
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		if err := arriveParallelJoinTx(
			tx,
			Actor{UID: applicant.ID, DeptID: applicant.DeptID, IsSuper: true},
			&instance,
			nodes,
			&waitingBranch,
			nodeByKey(nodes, "join"),
			map[string]any{"memo": "stale"},
		); err != nil {
			return err
		}
		var stored model.FlowInstance
		if err := tx.First(&stored, instance.ID).Error; err != nil {
			return err
		}
		if stored.CurrentNodeKey != "yes" {
			return fmt.Errorf(
				"join routed with stale record: current node %s",
				stored.CurrentNodeKey,
			)
		}
		var yesTaskCount, noTaskCount int64
		if err := tx.Model(&model.FlowTask{}).
			Where("instance_id = ? AND node_key = ?", instance.ID, "yes").
			Count(&yesTaskCount).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.FlowTask{}).
			Where("instance_id = ? AND node_key = ?", instance.ID, "no").
			Count(&noTaskCount).Error; err != nil {
			return err
		}
		if yesTaskCount != 1 || noTaskCount != 0 {
			return fmt.Errorf("condition task counts = yes:%d no:%d", yesTaskCount, noTaskCount)
		}
		var conditionLogs []model.FlowLog
		if err := tx.Where("instance_id = ? AND action = ?", instance.ID, "condition").Find(&conditionLogs).Error; err != nil {
			return err
		}
		if len(conditionLogs) != 1 || conditionLogs[0].NodeKey != "check" || conditionLogs[0].Content != "条件判断完成" {
			return fmt.Errorf("condition decision log = %+v", conditionLogs)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("parallel join reload transaction: %v", err)
	}
}

func TestConcurrentParallelJoinCreatesSingleContinuationAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	suffix := time.Now().UnixNano()
	applicant := model.User{
		Username: fmt.Sprintf("parallel_join_%d", suffix),
		Nickname: "并行申请人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&applicant).Error; err != nil {
		t.Fatalf("create applicant: %v", err)
	}
	now := time.Now()
	instance := model.FlowInstance{
		FlowID:         1,
		Title:          "并发汇合",
		Status:         model.FlowInstanceStatusRunning,
		CurrentNodeKey: "fork",
		ApplicantUID:   applicant.ID,
		Version:        1,
		CreateTime:     now,
		UpdateTime:     now,
	}
	if err := db.Create(&instance).Error; err != nil {
		t.Fatalf("create instance: %v", err)
	}
	batch := model.FlowForkBatch{
		InstanceID:    instance.ID,
		ForkNodeKey:   "fork",
		JoinNodeKey:   "join",
		JoinMode:      "all",
		RequiredCount: 2,
		Status:        "running",
		CreateTime:    now,
		UpdateTime:    now,
	}
	if err := db.Create(&batch).Error; err != nil {
		t.Fatalf("create fork batch: %v", err)
	}
	source := model.FlowBranch{
		InstanceID:  instance.ID,
		ForkBatchID: batch.ID,
		ForkNodeKey: "fork",
		NodeKey:     "fork",
		Status:      model.FlowBranchStatusWaiting,
		Version:     1,
		CreateTime:  now,
		UpdateTime:  now,
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatalf("create source branch: %v", err)
	}
	if err := db.Model(&batch).Update("source_branch_id", source.ID).Error; err != nil {
		t.Fatalf("bind source branch: %v", err)
	}
	children := make([]model.FlowBranch, 0, 2)
	for index, nodeKey := range []string{"branch_a", "branch_b"} {
		child := model.FlowBranch{
			InstanceID:     instance.ID,
			ForkBatchID:    batch.ID,
			ParentBranchID: source.ID,
			ForkNodeKey:    "fork",
			NodeKey:        nodeKey,
			BranchNo:       index + 1,
			Status:         model.FlowBranchStatusWaiting,
			Version:        1,
			CreateTime:     now,
			UpdateTime:     now,
		}
		if err := db.Create(&child).Error; err != nil {
			t.Fatalf("create child branch: %v", err)
		}
		children = append(children, child)
	}
	t.Cleanup(func() {
		db.Where("instance_id = ?", instance.ID).Delete(&model.FlowJoinArrival{})
		db.Where("instance_id = ?", instance.ID).Delete(&model.FlowTask{})
		db.Where("instance_id = ?", instance.ID).Delete(&model.FlowBranch{})
		db.Where("instance_id = ?", instance.ID).Delete(&model.FlowForkBatch{})
		db.Where("instance_id = ?", instance.ID).Delete(&model.FlowLog{})
		db.Where("biz_type = ? AND biz_id = ?", "flow_instance", instance.ID).
			Delete(&model.Message{})
		db.Delete(&model.FlowInstance{}, instance.ID)
		db.Delete(&model.User{}, applicant.ID)
	})

	nodes := []FlowNodeDTO{
		{NodeKey: "fork", Name: "fork", Type: model.FlowNodeTypeFork, NodeTypeNum: FlowNodeTypeNumFork,
			Sort: 1, EdgeJSON: map[string]any{"nodeTo": []string{"branch_a", "branch_b"}},
			NodePropertyJSON: map[string]any{"joinMode": "all", "joinNodeId": "join"}},
		{NodeKey: "branch_a", Name: "branch A", Type: model.FlowNodeTypeApproval,
			NodeTypeNum: FlowNodeTypeNumApproval, Sort: 2,
			EdgeJSON: map[string]any{"nodeTo": []string{"join"}}},
		{NodeKey: "branch_b", Name: "branch B", Type: model.FlowNodeTypeApproval,
			NodeTypeNum: FlowNodeTypeNumApproval, Sort: 3,
			EdgeJSON: map[string]any{"nodeTo": []string{"join"}}},
		{NodeKey: "join", Name: "join", Type: model.FlowNodeTypeJoin, NodeTypeNum: FlowNodeTypeNumJoin,
			Sort: 4, EdgeJSON: map[string]any{"nodeTo": []string{"after"}},
			NodePropertyJSON: map[string]any{"joinMode": "all", "forkNodeId": "fork"}},
		{NodeKey: "after", Name: "after", Type: model.FlowNodeTypeApproval,
			NodeTypeNum: FlowNodeTypeNumApproval, Sort: 5,
			EdgeJSON:         map[string]any{"nodeTo": []string{"end"}},
			NodePropertyJSON: map[string]any{"handlerType": 1}},
		{NodeKey: "end", Name: "end", Type: model.FlowNodeTypeEnd,
			NodeTypeNum: FlowNodeTypeNumEnd, Sort: 6},
	}
	joinNode := nodeByKey(nodes, "join")
	start := make(chan struct{})
	errorsByBranch := make(chan error, len(children))
	var wait sync.WaitGroup
	for _, child := range children {
		wait.Add(1)
		go func(branchID int64) {
			defer wait.Done()
			<-start
			err := db.Transaction(func(tx *gorm.DB) error {
				tx = apptime.WithDB(tx, apptime.FromDB(tx))
				locked, err := lockInstanceByID(tx, instance.ID)
				if err != nil {
					return err
				}
				var branch model.FlowBranch
				if err := tx.Clauses(lockForUpdate()).
					Where("id = ? AND instance_id = ?", branchID, instance.ID).
					First(&branch).Error; err != nil {
					return err
				}
				return arriveParallelJoinTx(
					tx,
					Actor{UID: applicant.ID},
					locked,
					nodes,
					&branch,
					joinNode,
					map[string]any{},
				)
			})
			if err != nil {
				errorsByBranch <- err
			}
		}(child.ID)
	}
	close(start)
	wait.Wait()
	close(errorsByBranch)
	for err := range errorsByBranch {
		t.Fatalf("concurrent join arrival: %v", err)
	}

	var continuationCount int64
	if err := db.Model(&model.FlowTask{}).
		Where("instance_id = ? AND node_key = ?", instance.ID, "after").
		Count(&continuationCount).Error; err != nil {
		t.Fatalf("count continuation tasks: %v", err)
	}
	if continuationCount != 1 {
		t.Fatalf("continuation task count = %d, want 1", continuationCount)
	}
	var arrivalCount int64
	if err := db.Model(&model.FlowJoinArrival{}).
		Where("instance_id = ? AND fork_batch_id = ?", instance.ID, batch.ID).
		Count(&arrivalCount).Error; err != nil {
		t.Fatalf("count join arrivals: %v", err)
	}
	if arrivalCount != 2 {
		t.Fatalf("join arrival count = %d, want 2", arrivalCount)
	}
	var storedBatch model.FlowForkBatch
	if err := db.First(&storedBatch, batch.ID).Error; err != nil {
		t.Fatalf("load fork batch: %v", err)
	}
	if storedBatch.Status != "completed" || storedBatch.FinishTime == nil {
		t.Fatalf("completed fork batch = %+v", storedBatch)
	}
	var storedSource model.FlowBranch
	if err := db.First(&storedSource, source.ID).Error; err != nil {
		t.Fatalf("load source branch: %v", err)
	}
	if storedSource.NodeKey != "after" ||
		storedSource.Status != model.FlowBranchStatusWaiting {
		t.Fatalf("source branch after join = %+v", storedSource)
	}
}
