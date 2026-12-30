package workflow

import (
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
)

func executeParallelForkTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	source *model.FlowBranch,
	fork FlowNodeDTO,
	record map[string]any,
) error {
	region, err := parallelRegionForFork(nodes, fork.NodeKey)
	if err != nil {
		return err
	}
	var existing model.FlowForkBatch
	err = tx.Where(
		"instance_id = ? AND source_branch_id = ? AND fork_node_key = ?",
		inst.ID, source.ID, fork.NodeKey,
	).Order("id asc").First(&existing).Error
	if err == nil {
		return nil
	}
	if err != nil && err != gorm.ErrRecordNotFound {
		return err
	}

	now := apptime.FromDB(tx)
	batch := model.FlowForkBatch{
		InstanceID:     inst.ID,
		ForkNodeKey:    fork.NodeKey,
		JoinNodeKey:    region.Join.NodeKey,
		JoinMode:       "all",
		RequiredCount:  len(region.BranchTargets),
		SourceBranchID: source.ID,
		Status:         "running",
		CreateTime:     now,
		UpdateTime:     now,
	}
	if err := tx.Create(&batch).Error; err != nil {
		return err
	}
	if err := auditAddTx(
		tx, model.FlowForkBatch{}.TableName(), batch.ID, actor.UID,
		"instance_id", fmt.Sprintf("%d", inst.ID),
	); err != nil {
		return err
	}
	oldSourceArrivedAt := source.ArrivedAt
	oldSourceCompletedAt := source.CompletedAt
	if err := updateParallelBranchTx(
		tx, actor, source,
		map[string]any{
			"fork_batch_id": batch.ID,
			"node_key":      fork.NodeKey,
			"status":        model.FlowBranchStatusWaiting,
			"arrived_at":    now,
			"completed_at":  nil,
		},
		[]fieldChange{
			fieldChangeOf("fork_batch_id", source.ForkBatchID, batch.ID),
			fieldChangeOf("node_key", source.NodeKey, fork.NodeKey),
			fieldChangeOf("status", source.Status, model.FlowBranchStatusWaiting),
			fieldChangeOf("arrived_at", oldSourceArrivedAt, now),
			fieldChangeOf("completed_at", oldSourceCompletedAt, nil),
		},
	); err != nil {
		return err
	}
	source.ForkBatchID = batch.ID
	source.NodeKey = fork.NodeKey
	source.Status = model.FlowBranchStatusWaiting
	source.ArrivedAt = &now
	source.CompletedAt = nil

	for index, target := range region.BranchTargets {
		child := model.FlowBranch{
			InstanceID:     inst.ID,
			ForkBatchID:    batch.ID,
			ParentBranchID: source.ID,
			ForkNodeKey:    fork.NodeKey,
			NodeKey:        fork.NodeKey,
			BranchNo:       index + 1,
			Status:         model.FlowBranchStatusActive,
			Version:        inst.Version,
			CreateTime:     now,
			UpdateTime:     now,
		}
		if err := tx.Create(&child).Error; err != nil {
			return err
		}
		if err := auditAddTx(
			tx, model.FlowBranch{}.TableName(), child.ID, actor.UID,
			"fork_batch_id", fmt.Sprintf("%d", batch.ID),
		); err != nil {
			return err
		}
		sorted := SortedNodes(nodes)
		indexByKey := make(map[string]int, len(sorted))
		for nodeIndex := range sorted {
			indexByKey[sorted[nodeIndex].NodeKey] = nodeIndex
		}
		if err := advanceAdvancedBranchAtKeyTx(
			tx, actor, inst, sorted, indexByKey, &child, record, target,
		); err != nil {
			return err
		}
	}
	return appendLogTx(
		tx, inst.ID, "parallel_fork", fork.NodeKey, actor.UID,
		fmt.Sprintf(
			"进入并行区，创建 %d 个分支，汇合节点 %s",
			len(region.BranchTargets), region.Join.NodeKey,
		),
	)
}

func arriveParallelJoinTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	branch *model.FlowBranch,
	join FlowNodeDTO,
	record map[string]any,
) error {
	if branch.ForkBatchID <= 0 {
		return fmt.Errorf(
			"%w：分支 %d 缺少分叉批次，不能进入汇合节点 %s",
			ErrParallelStructureInvalid, branch.ID, join.NodeKey,
		)
	}
	var batch model.FlowForkBatch
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND instance_id = ?", branch.ForkBatchID, inst.ID).
		First(&batch).Error; err != nil {
		return err
	}
	if batch.JoinNodeKey != join.NodeKey {
		return fmt.Errorf(
			"%w：分支 %d 到达的汇合节点 %s 与批次约定 %s 不一致",
			ErrParallelStructureInvalid, branch.ID, join.NodeKey, batch.JoinNodeKey,
		)
	}
	if batch.Status == "completed" {
		return nil
	}
	if batch.Status == "canceled" {
		return nil
	}
	if branch.Status == model.FlowBranchStatusCompleted {
		return nil
	}

	now := apptime.FromDB(tx)
	arrival := model.FlowJoinArrival{
		InstanceID:  inst.ID,
		ForkBatchID: batch.ID,
		JoinNodeKey: join.NodeKey,
		BranchID:    branch.ID,
		CreateTime:  now,
	}
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "branch_id"}},
		DoNothing: true,
	}).Create(&arrival)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		if err := auditAddTx(
			tx, model.FlowJoinArrival{}.TableName(), arrival.ID, actor.UID,
			"fork_batch_id", fmt.Sprintf("%d", batch.ID),
		); err != nil {
			return err
		}
	}
	oldBranchNode := branch.NodeKey
	oldBranchStatus := branch.Status
	oldBranchArrived := branch.ArrivedAt
	oldBranchCompleted := branch.CompletedAt
	if err := updateParallelBranchTx(
		tx, actor, branch,
		map[string]any{
			"node_key":     join.NodeKey,
			"status":       model.FlowBranchStatusCompleted,
			"arrived_at":   now,
			"completed_at": now,
		},
		[]fieldChange{
			fieldChangeOf("node_key", oldBranchNode, join.NodeKey),
			fieldChangeOf("status", oldBranchStatus, model.FlowBranchStatusCompleted),
			fieldChangeOf("arrived_at", oldBranchArrived, now),
			fieldChangeOf("completed_at", oldBranchCompleted, now),
		},
	); err != nil {
		return err
	}
	branch.NodeKey = join.NodeKey
	branch.Status = model.FlowBranchStatusCompleted
	branch.ArrivedAt = &now
	branch.CompletedAt = &now

	var arrived int64
	if err := tx.Model(&model.FlowJoinArrival{}).
		Where(
			"instance_id = ? AND fork_batch_id = ? AND join_node_key = ?",
			inst.ID, batch.ID, join.NodeKey,
		).Count(&arrived).Error; err != nil {
		return err
	}
	required := batch.RequiredCount
	if required <= 0 {
		required = len(uniqueStrings(nodeEdgeTargets(
			nodeByKey(nodes, batch.ForkNodeKey),
		)))
	}
	if arrived < int64(required) {
		return nil
	}

	oldBatchStatus := batch.Status
	oldBatchFinish := batch.FinishTime
	batch.Status = "completed"
	batch.FinishTime = &now
	batch.UpdateTime = now
	if err := tx.Model(&model.FlowForkBatch{}).Where("id = ?", batch.ID).Updates(map[string]any{
		"status": batch.Status, "finish_time": now, "update_time": now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(
		tx, model.FlowForkBatch{}.TableName(), batch.ID, actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldBatchStatus, batch.Status),
			fieldChangeOf("finish_time", oldBatchFinish, now),
		},
	); err != nil {
		return err
	}

	var source model.FlowBranch
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND instance_id = ?", batch.SourceBranchID, inst.ID).
		First(&source).Error; err != nil {
		return err
	}
	if source.Status == model.FlowBranchStatusCanceled {
		return nil
	}
	oldSourceNode := source.NodeKey
	oldSourceStatus := source.Status
	oldSourceArrivedAt := source.ArrivedAt
	oldSourceCompletedAt := source.CompletedAt
	if err := updateParallelBranchTx(
		tx, actor, &source,
		map[string]any{
			"node_key":     join.NodeKey,
			"status":       model.FlowBranchStatusActive,
			"arrived_at":   now,
			"completed_at": nil,
		},
		[]fieldChange{
			fieldChangeOf("node_key", oldSourceNode, join.NodeKey),
			fieldChangeOf("status", oldSourceStatus, model.FlowBranchStatusActive),
			fieldChangeOf("arrived_at", oldSourceArrivedAt, now),
			fieldChangeOf("completed_at", oldSourceCompletedAt, nil),
		},
	); err != nil {
		return err
	}
	source.NodeKey = join.NodeKey
	source.Status = model.FlowBranchStatusActive
	source.ArrivedAt = &now
	source.CompletedAt = nil
	if inst.RecordID > 0 {
		runner, err := flowRuntimeActor(tx, inst)
		if err != nil {
			return err
		}
		detail, err := entity.GetEntity(tx, inst.EntityID)
		if err != nil {
			return err
		}
		refreshed, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, inst.RecordID,
			runner.UID, runner.DeptID, runner.IsSuper,
		)
		if err != nil {
			return err
		}
		record = withFlowSystemFields(refreshed, inst)
	} else {
		record = withFlowSystemFields(record, inst)
	}
	if err := appendLogTx(
		tx, inst.ID, "parallel_join", join.NodeKey, actor.UID,
		fmt.Sprintf("并行区 %d 个分支全部完成，继续后续流程", arrived),
	); err != nil {
		return err
	}
	return advanceAdvancedBranchTx(tx, actor, inst, nodes, &source, record)
}

func nodeByKey(nodes []FlowNodeDTO, nodeKey string) FlowNodeDTO {
	for _, node := range nodes {
		if node.NodeKey == nodeKey {
			return node
		}
	}
	return FlowNodeDTO{}
}

func updateParallelBranchTx(
	tx *gorm.DB,
	actor Actor,
	branch *model.FlowBranch,
	updates map[string]any,
	changes []fieldChange,
) error {
	now := apptime.FromDB(tx)
	updates["update_time"] = now
	if err := tx.Model(&model.FlowBranch{}).
		Where("id = ?", branch.ID).Updates(updates).Error; err != nil {
		return err
	}
	return auditUpdateTx(tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID, changes)
}

func cancelInstanceRuntimeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	cancelTasks bool,
) error {
	now := apptime.FromDB(tx)
	reason := inst.PauseReason
	if reason == "" {
		reason = "流程已终止"
	}
	var branches []model.FlowBranch
	if err := tx.Where(
		"instance_id = ? AND status IN ?", inst.ID,
		[]string{model.FlowBranchStatusActive, model.FlowBranchStatusWaiting},
	).Find(&branches).Error; err != nil {
		return err
	}
	for index := range branches {
		oldStatus := branches[index].Status
		oldCompletedAt := branches[index].CompletedAt
		if err := updateParallelBranchTx(
			tx, actor, &branches[index],
			map[string]any{
				"status": model.FlowBranchStatusCanceled, "completed_at": now,
			},
			[]fieldChange{
				fieldChangeOf(
					"status", oldStatus, model.FlowBranchStatusCanceled,
				),
				fieldChangeOf("completed_at", oldCompletedAt, now),
			},
		); err != nil {
			return err
		}
	}
	var batches []model.FlowForkBatch
	if err := tx.Where(
		"instance_id = ? AND status = ?", inst.ID, "running",
	).Find(&batches).Error; err != nil {
		return err
	}
	for index := range batches {
		oldFinish := batches[index].FinishTime
		if err := tx.Model(&model.FlowForkBatch{}).
			Where("id = ?", batches[index].ID).Updates(map[string]any{
			"status": "canceled", "finish_time": now, "update_time": now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowForkBatch{}.TableName(), batches[index].ID, actor.UID,
			[]fieldChange{
				fieldChangeOf("status", batches[index].Status, "canceled"),
				fieldChangeOf("finish_time", oldFinish, now),
			},
		); err != nil {
			return err
		}
	}
	var executions []model.FlowNodeExecution
	if err := tx.Where(
		"instance_id = ? AND status IN ?", inst.ID,
		[]string{
			model.FlowNodeExecutionStatusPending,
			model.FlowNodeExecutionStatusRunning,
			model.FlowNodeExecutionStatusWaiting,
		},
	).Find(&executions).Error; err != nil {
		return err
	}
	for index := range executions {
		oldStatus := executions[index].Status
		oldError := executions[index].ErrorSummary
		oldFinish := executions[index].FinishTime
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", executions[index].ID).Updates(map[string]any{
			"status":        model.FlowNodeExecutionStatusCanceled,
			"error_summary": reason,
			"finish_time":   now,
			"update_time":   now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), executions[index].ID,
			actor.UID,
			[]fieldChange{
				fieldChangeOf(
					"status", oldStatus, model.FlowNodeExecutionStatusCanceled,
				),
				fieldChangeOf("error_summary", oldError, reason),
				fieldChangeOf("finish_time", oldFinish, now),
			},
		); err != nil {
			return err
		}
		if executions[index].NodeType == model.FlowNodeTypeSubflow &&
			executions[index].ChildInstanceID > 0 {
			var child model.FlowInstance
			if err := tx.First(
				&child, executions[index].ChildInstanceID,
			).Error; err != nil {
				return err
			}
			if err := cancelSubflowChildForParentTx(
				tx, actor, &child, executions[index].ID,
			); err != nil {
				return err
			}
		}
	}
	var failedSubflowExecutions []model.FlowNodeExecution
	if err := tx.Where(
		"instance_id = ? AND node_type = ? AND child_instance_id > 0 AND status IN ?",
		inst.ID, model.FlowNodeTypeSubflow,
		[]string{
			model.FlowNodeExecutionStatusFailed,
			model.FlowNodeExecutionStatusUncertain,
		},
	).Find(&failedSubflowExecutions).Error; err != nil {
		return err
	}
	for index := range failedSubflowExecutions {
		var child model.FlowInstance
		if err := tx.First(
			&child, failedSubflowExecutions[index].ChildInstanceID,
		).Error; err != nil {
			return err
		}
		if err := cancelSubflowChildForParentTx(
			tx, actor, &child, failedSubflowExecutions[index].ID,
		); err != nil {
			return err
		}
	}
	if !cancelTasks {
		return nil
	}
	var tasks []model.FlowTask
	if err := tx.Where(
		"instance_id = ? AND status IN ?", inst.ID,
		[]int{model.FlowTaskStatusPending, model.FlowTaskStatusWaiting},
	).Find(&tasks).Error; err != nil {
		return err
	}
	for index := range tasks {
		oldStatus := tasks[index].Status
		oldCurrent := tasks[index].IsCurrent
		if err := updateTaskTx(tx, actor, &tasks[index], map[string]any{
			"status": model.FlowTaskStatusCanceled, "is_current": false,
		}, []fieldChange{
			fieldChangeOf("status", oldStatus, model.FlowTaskStatusCanceled),
			fieldChangeOf("is_current", oldCurrent, false),
		}); err != nil {
			return err
		}
	}
	return nil
}
