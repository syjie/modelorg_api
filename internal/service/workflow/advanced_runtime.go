package workflow

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"
)

func hasAdvancedFlowNodes(nodes []FlowNodeDTO) bool {
	for _, node := range nodes {
		switch node.Type {
		case model.FlowNodeTypeHandle, model.FlowNodeTypeUpdate, model.FlowNodeTypeFork,
			model.FlowNodeTypeJoin, model.FlowNodeTypeDelay, model.FlowNodeTypeSubflow,
			model.FlowNodeTypeExternal:
			return true
		}
	}
	return false
}

func validateHandleRequiredFields(
	node FlowNodeDTO,
	record map[string]any,
	fields []model.EntityField,
) error {
	byCode := make(map[string]model.EntityField, len(fields))
	for _, field := range fields {
		byCode[field.Field] = field
	}
	for _, field := range normalizeNodeToValue(nodePropertyMap(node)["requiredFields"]) {
		definition, exists := byCode[field]
		if !exists {
			return fmt.Errorf("%w：办理节点要求填写字段 %s 不存在", entity.ErrValidateFailed, field)
		}
		if entity.RecordFieldValueEmpty(record, &definition) {
			return fmt.Errorf("%w：办理节点要求填写字段 %s", entity.ErrValidateFailed, field)
		}
	}
	return nil
}

func applyFlowUpdatePreview(node FlowNodeDTO, record map[string]any) error {
	config, err := flowUpdateActionConfig(nodePropertyMap(node))
	if err != nil {
		return err
	}
	if sourceID, sourceErr := flowRecordID(record["__flow_entity_id"]); sourceErr == nil &&
		config.TargetEntityID > 0 && sourceID != config.TargetEntityID {
		return nil
	}
	for _, mapping := range config.Mapping {
		var value any
		present := false
		switch mapping.Source.Kind {
		case "field":
			value, present = record[mapping.Source.Field]
			if !present {
				value, present = record[mapping.Source.Field+"_id"]
			}
		case "system":
			switch mapping.Source.Name {
			case "record.id":
				value, present = record["id"]
			case "record.title":
				value, present = record["title"]
			case "run_as.uid":
				value, present = record["submitter"]
			case "run_as.dept_id":
				value, present = record["submitter_dept"]
			}
		case "literal":
			value, present = mapping.Source.Value, true
		}
		if !present || entity.AutomationValueEmpty(value) {
			switch mapping.Missing {
			case "skip":
				continue
			case "default":
				value, present = mapping.Default, true
			default:
				return fmt.Errorf(
					"更新节点 %s 的映射目标 %s 缺值",
					node.NodeKey, mapping.Target,
				)
			}
		}
		if present {
			record[mapping.Target] = value
		}
	}
	return nil
}

func startAdvancedFlowTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	record map[string]any,
	writebackAction string,
	logAction string,
	content string,
) error {
	start, err := FindStartNode(nodes)
	if err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	branch := model.FlowBranch{
		InstanceID: inst.ID,
		NodeKey:    start.NodeKey,
		Status:     model.FlowBranchStatusActive,
		Version:    inst.Version,
		ArrivedAt:  &now,
	}
	if err := tx.Create(&branch).Error; err != nil {
		return err
	}
	if err := auditAddTx(tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID, "instance_id", fmt.Sprintf("%d", inst.ID)); err != nil {
		return err
	}
	oldStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	oldFinishTime := inst.FinishTime
	inst.Status = model.FlowInstanceStatusRunning
	inst.CurrentNodeKey = start.NodeKey
	inst.FinishTime = nil
	if err := updateInstanceTx(tx, inst, actor, map[string]any{
		"status": inst.Status, "current_node_key": start.NodeKey,
		"finish_time": nil,
	}, []fieldChange{
		fieldChangeOf("status", oldStatus, inst.Status),
		fieldChangeOf("current_node_key", oldNode, start.NodeKey),
		fieldChangeOf("finish_time", oldFinishTime, nil),
	}); err != nil {
		return err
	}
	if err := writeInstanceWritebackTx(tx, inst, writebackAction); err != nil {
		return err
	}
	if err := advanceAdvancedBranchTx(tx, actor, inst, nodes, &branch, record); err != nil {
		return err
	}
	if err := appendLogTx(tx, inst.ID, logAction, inst.CurrentNodeKey, actor.UID, content); err != nil {
		return err
	}
	return nil
}

func advanceAdvancedBranchTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	branch *model.FlowBranch,
	record map[string]any,
) error {
	sorted := SortedNodes(nodes)
	indexByKey := make(map[string]int, len(sorted))
	for index := range sorted {
		indexByKey[sorted[index].NodeKey] = index
	}
	currentKey := branch.NodeKey
	currentIndex, exists := indexByKey[currentKey]
	if !exists {
		return fmt.Errorf("%w：分支节点 %s 不存在", ErrNodeReferenceInvalid, currentKey)
	}
	resolution, err := resolveNextNodeKeyWithTrace(
		sorted[currentIndex], sorted, currentIndex, record,
	)
	if err != nil {
		return err
	}
	nextKey := strings.TrimSpace(resolution.NextNodeKey)
	if nextKey == "" {
		return finishAdvancedBranchTx(tx, actor, inst, branch, currentKey)
	}
	return advanceAdvancedBranchAtKeyTx(
		tx, actor, inst, sorted, indexByKey, branch, record, nextKey,
	)
}

func advanceAdvancedBranchAtKeyTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	sorted []FlowNodeDTO,
	indexByKey map[string]int,
	branch *model.FlowBranch,
	record map[string]any,
	nextKey string,
) error {
	for {
		nextKey = strings.TrimSpace(nextKey)
		if nextKey == "" {
			return finishAdvancedBranchTx(tx, actor, inst, branch, branch.NodeKey)
		}
		nextIndex, exists := indexByKey[nextKey]
		if !exists {
			return fmt.Errorf("%w：节点 %s 指向不存在的节点 %s", ErrNodeReferenceInvalid, branch.NodeKey, nextKey)
		}
		next := sorted[nextIndex]
		switch next.Type {
		case model.FlowNodeTypeCC:
			if err := createCCNodesTx(tx, actor, inst, []FlowNodeDTO{next}, record); err != nil {
				return err
			}
		case model.FlowNodeTypeCondition:
		case model.FlowNodeTypeUpdate:
			paused, updatedRecord, err := executeFlowUpdateNodeTx(
				tx, actor, inst, branch, next, record, next.NodeKey,
			)
			if err != nil {
				return err
			}
			if paused {
				return nil
			}
			record = updatedRecord
		case model.FlowNodeTypeApproval, model.FlowNodeTypeHandle:
			return waitAtAdvancedTaskNodeTx(
				tx, actor, inst, branch, next, record,
			)
		case model.FlowNodeTypeFork:
			return executeParallelForkTx(
				tx, actor, inst, sorted, branch, next, record,
			)
		case model.FlowNodeTypeJoin:
			return arriveParallelJoinTx(
				tx, actor, inst, sorted, branch, next, record,
			)
		case model.FlowNodeTypeEnd:
			branch.NodeKey = next.NodeKey
			return finishAdvancedBranchTx(tx, actor, inst, branch, next.NodeKey)
		case model.FlowNodeTypeStart:
			return fmt.Errorf("%w：流程指向开始节点 %s", ErrFlowLoop, next.NodeKey)
		case model.FlowNodeTypeDelay:
			return waitAtDelayNodeTx(tx, actor, inst, branch, next)
		case model.FlowNodeTypeSubflow:
			detail, err := entity.GetEntity(tx, inst.EntityID)
			if err != nil {
				return err
			}
			return waitAtSubflowNodeTx(
				tx, actor, inst, branch, next, record, detail.Fields,
			)
		case model.FlowNodeTypeExternal:
			return waitAtExternalRequestNodeTx(
				tx, actor, inst, branch, next, record,
			)
		default:
			return fmt.Errorf("%w：%s", ErrNodeTypeInvalid, next.Type)
		}
		resolution, err := resolveNextNodeKeyWithTrace(
			next, sorted, nextIndex, record,
		)
		if err != nil {
			return err
		}
		if err := appendConditionLogsTx(tx, inst.ID, actor.UID, []transitionTrace{resolution.Trace}); err != nil {
			return err
		}
		nextKey = resolution.NextNodeKey
	}
}

func waitAtAdvancedTaskNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	record map[string]any,
) error {
	if _, err := createApprovalTasksTx(tx, actor, inst, &node, record, branch.ID); err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	oldBranchStatus := branch.Status
	oldBranchNode := branch.NodeKey
	oldBranchArrived := branch.ArrivedAt
	branch.Status = model.FlowBranchStatusWaiting
	branch.NodeKey = node.NodeKey
	branch.ArrivedAt = &now
	if err := tx.Model(&model.FlowBranch{}).Where("id = ?", branch.ID).Updates(map[string]any{
		"status": branch.Status, "node_key": branch.NodeKey,
		"arrived_at": now, "update_time": now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID, []fieldChange{
		fieldChangeOf("status", oldBranchStatus, branch.Status),
		fieldChangeOf("node_key", oldBranchNode, branch.NodeKey),
		fieldChangeOf("arrived_at", oldBranchArrived, now),
	}); err != nil {
		return err
	}
	oldStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	oldFinishTime := inst.FinishTime
	inst.Status = model.FlowInstanceStatusRunning
	inst.CurrentNodeKey = node.NodeKey
	inst.FinishTime = nil
	updates := map[string]any{
		"status": inst.Status, "current_node_key": node.NodeKey,
		"finish_time": nil,
	}
	changes := []fieldChange{
		fieldChangeOf("status", oldStatus, inst.Status),
		fieldChangeOf("current_node_key", oldNode, node.NodeKey),
		fieldChangeOf("finish_time", oldFinishTime, nil),
	}
	return updateInstanceTx(tx, inst, actor, updates, changes)
}

func finishAdvancedBranchTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	endNodeKey string,
) error {
	now := apptime.FromDB(tx)
	oldStatus := branch.Status
	oldBranchNode := branch.NodeKey
	oldCompletedAt := branch.CompletedAt
	branch.Status = model.FlowBranchStatusCompleted
	branch.CompletedAt = &now
	branch.NodeKey = endNodeKey
	if err := tx.Model(&model.FlowBranch{}).Where("id = ?", branch.ID).Updates(map[string]any{
		"status": branch.Status, "node_key": endNodeKey,
		"completed_at": now, "update_time": now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID, []fieldChange{
		fieldChangeOf("status", oldStatus, branch.Status),
		fieldChangeOf("node_key", oldBranchNode, endNodeKey),
		fieldChangeOf("completed_at", oldCompletedAt, now),
	}); err != nil {
		return err
	}
	var openBranches int64
	if err := tx.Model(&model.FlowBranch{}).Where(
		"instance_id = ? AND status IN ?", inst.ID,
		[]string{model.FlowBranchStatusActive, model.FlowBranchStatusWaiting},
	).Count(&openBranches).Error; err != nil {
		return err
	}
	var openBatches int64
	if err := tx.Model(&model.FlowForkBatch{}).Where(
		"instance_id = ? AND status = ?", inst.ID, "running",
	).Count(&openBatches).Error; err != nil {
		return err
	}
	if openBranches > 0 || openBatches > 0 {
		return nil
	}
	oldInstStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	oldFinish := inst.FinishTime
	oldPaused := inst.Paused
	oldPauseReason := inst.PauseReason
	oldPausedAt := inst.PausedAt
	inst.Status = model.FlowInstanceStatusApproved
	inst.CurrentNodeKey = endNodeKey
	inst.FinishTime = &now
	inst.Paused = false
	inst.PauseReason = ""
	inst.PausedAt = nil
	if err := updateInstanceTx(tx, inst, actor, map[string]any{
		"status": inst.Status, "current_node_key": endNodeKey,
		"finish_time": now, "paused": false, "pause_reason": "", "paused_at": nil,
	}, []fieldChange{
		fieldChangeOf("status", oldInstStatus, inst.Status),
		fieldChangeOf("current_node_key", oldNode, endNodeKey),
		fieldChangeOf("finish_time", oldFinish, now),
		fieldChangeOf("paused", oldPaused, false),
		fieldChangeOf("pause_reason", oldPauseReason, ""),
		fieldChangeOf("paused_at", oldPausedAt, nil),
	}); err != nil {
		return err
	}
	if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionApprove); err != nil {
		return err
	}
	if err := notifyFlowMessageTx(tx, actor.UID, inst.ApplicantUID, model.MessageTypeAudit,
		"流程已办结", "您的流程已全部处理完成", inst.ID); err != nil {
		return err
	}
	if err := appendLogTx(tx, inst.ID, "finish", endNodeKey, actor.UID, "流程已办结"); err != nil {
		return err
	}
	return settleParentSubflowForTerminalChildTx(tx, actor, inst)
}

func executeFlowUpdateNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	sourceRecord map[string]any,
	nodeKey string,
) (bool, map[string]any, error) {
	config, err := flowUpdateActionConfig(nodePropertyMap(node))
	if err != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, nil, err)
	}
	execution, _, err := flowNodeExecutionTx(
		tx, actor.UID, inst.ID, branch.ID, nodeKey, node.Type, 1,
	)
	if err != nil {
		return false, sourceRecord, err
	}
	if execution.Status == model.FlowNodeExecutionStatusCompleted {
		return false, sourceRecord, nil
	}
	if execution.Status == model.FlowNodeExecutionStatusUncertain ||
		execution.Status == model.FlowNodeExecutionStatusCanceled {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution,
			fmt.Errorf("节点执行状态 %s 不允许自动重复写入", execution.Status))
	}
	source, err := entity.GetEntity(tx, inst.EntityID)
	if err != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution, err)
	}
	target, err := entity.GetEntity(tx, config.TargetEntityID)
	if err != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution, err)
	}
	runner, err := flowRuntimeActor(tx, inst)
	if err != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution, err)
	}
	recordRef := strings.TrimSpace(config.RecordRef)
	if recordRef == "" {
		recordRef = "current"
	}
	targetRecordID, err := resolveFlowUpdateRecordID(
		inst, sourceRecord, config.TargetEntityID, recordRef,
	)
	if err != nil || targetRecordID <= 0 {
		if err == nil {
			err = fmt.Errorf("目标记录为空或无法定位")
		}
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution,
			err)
	}
	now := apptime.FromDB(tx)
	leaseUntil := now.Add(time.Minute)
	if err := tx.Model(&model.FlowNodeExecution{}).Where("id = ?", execution.ID).Updates(map[string]any{
		"status":           model.FlowNodeExecutionStatusRunning,
		"attempts":         gorm.Expr("attempts + 1"),
		"target_entity_id": target.Entity.ID,
		"target_record_id": targetRecordID,
		"error_summary":    "",
		"lease_until":      leaseUntil,
		"finish_time":      nil,
	}).Error; err != nil {
		return false, sourceRecord, err
	}
	oldExecutionStatus := execution.Status
	oldAttempts := execution.Attempts
	oldErrorSummary := execution.ErrorSummary
	oldTargetEntityID := execution.TargetEntityID
	oldTargetRecordID := execution.TargetRecordID
	oldLeaseUntil := execution.LeaseUntil
	oldFinishTime := execution.FinishTime
	execution.Status = model.FlowNodeExecutionStatusRunning
	execution.Attempts++
	execution.TargetEntityID = target.Entity.ID
	execution.TargetRecordID = targetRecordID
	execution.ErrorSummary = ""
	execution.LeaseUntil = &leaseUntil
	execution.FinishTime = nil
	if err := auditUpdateTx(tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID, []fieldChange{
		fieldChangeOf("status", oldExecutionStatus, execution.Status),
		fieldChangeOf("attempts", oldAttempts, execution.Attempts),
		fieldChangeOf("target_entity_id", oldTargetEntityID, execution.TargetEntityID),
		fieldChangeOf("target_record_id", oldTargetRecordID, execution.TargetRecordID),
		fieldChangeOf("error_summary", oldErrorSummary, execution.ErrorSummary),
		fieldChangeOf("lease_until", oldLeaseUntil, leaseUntil),
		fieldChangeOf("finish_time", oldFinishTime, nil),
	}); err != nil {
		return false, sourceRecord, err
	}
	if err := system.CheckRuntimeEntityAccess(tx, system.Actor{
		UID: runner.UID, IsSuper: runner.IsSuper,
	}, target.Entity.ID); err != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution,
			fmt.Errorf("执行身份无权更新目标实体：%w", err))
	}
	if target.Entity.Status != model.EntityStatusPublished {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution,
			fmt.Errorf("目标实体尚未发布"))
	}
	values, _, mapErr := entity.ResolveAutomationMappingsForFields(
		config, sourceRecord,
		entity.AutomationIdentity{UID: runner.UID, DeptID: runner.DeptID, IsSuper: runner.IsSuper},
		source.Fields,
	)
	if mapErr != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution, mapErr)
	}
	if updateErr := entity.UpdateRecordByAutomation(
		tx, target.Entity, target.Fields,
		runner.UID, runner.DeptID, runner.IsSuper, targetRecordID, values,
	); updateErr != nil {
		return pauseAdvancedNodeTx(tx, actor, inst, branch, node, &execution, updateErr)
	}
	if target.Entity.ID == inst.EntityID && targetRecordID == inst.RecordID {
		refreshed, loadErr := entity.GetRecordForAutomation(
			tx, source.Entity, source.Fields, inst.RecordID,
			runner.UID, runner.DeptID, runner.IsSuper,
		)
		if loadErr != nil {
			return false, sourceRecord, loadErr
		}
		sourceRecord = refreshed
	}
	completedAt := apptime.FromDB(tx)
	resultSummary := fmt.Sprintf("已更新记录 #%d", targetRecordID)
	if err := tx.Model(&model.FlowNodeExecution{}).Where("id = ?", execution.ID).Updates(map[string]any{
		"status":         model.FlowNodeExecutionStatusCompleted,
		"result_summary": resultSummary,
		"error_summary":  "",
		"lease_until":    nil,
		"finish_time":    completedAt,
	}).Error; err != nil {
		return false, sourceRecord, err
	}
	oldExecutionStatus = execution.Status
	oldResultSummary := execution.ResultSummary
	oldErrorSummary = execution.ErrorSummary
	oldLeaseUntil = execution.LeaseUntil
	oldFinishTime = execution.FinishTime
	execution.Status = model.FlowNodeExecutionStatusCompleted
	execution.ResultSummary = resultSummary
	execution.ErrorSummary = ""
	execution.LeaseUntil = nil
	execution.FinishTime = &completedAt
	if err := auditUpdateTx(tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID, []fieldChange{
		fieldChangeOf("status", oldExecutionStatus, execution.Status),
		fieldChangeOf("result_summary", oldResultSummary, execution.ResultSummary),
		fieldChangeOf("error_summary", oldErrorSummary, ""),
		fieldChangeOf("lease_until", oldLeaseUntil, nil),
		fieldChangeOf("finish_time", oldFinishTime, completedAt),
	}); err != nil {
		return false, sourceRecord, err
	}
	return false, sourceRecord, nil
}

// RetryNodeExecutionInput 是节点失败重试或不确定结果对账入参。
type RetryNodeExecutionInput struct {
	ConfirmUncertain   bool   `json:"confirm_uncertain"`
	ReconciliationNote string `json:"reconciliation_note"`
	Resolution         string `json:"resolution"`
}

// RetryFlowNodeExecution 安全重置失败节点；不确定外部结果必须显式对账。
func RetryFlowNodeExecution(
	db *gorm.DB,
	actor Actor,
	instanceID, executionID int64,
	input RetryNodeExecutionInput,
) (*FlowInstanceDetail, error) {
	input.ReconciliationNote = strings.TrimSpace(input.ReconciliationNote)
	input.Resolution = strings.ToLower(strings.TrimSpace(input.Resolution))
	if input.Resolution == "" {
		input.Resolution = "retry"
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning {
			return ErrStateConflict
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", executionID, instanceID).
			First(&execution).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：节点执行记录不存在", ErrStateConflict)
			}
			return err
		}
		switch execution.Status {
		case model.FlowNodeExecutionStatusFailed:
		case model.FlowNodeExecutionStatusUncertain:
			if !input.ConfirmUncertain || input.ReconciliationNote == "" {
				return fmt.Errorf("%w：不确定结果必须先填写对账说明", entity.ErrValidateFailed)
			}
			if input.Resolution != "retry" && input.Resolution != "completed" {
				return fmt.Errorf("%w：对账结果必须为 retry 或 completed", entity.ErrValidateFailed)
			}
		default:
			return fmt.Errorf("%w：当前节点执行状态不允许重试", ErrStateConflict)
		}
		updates := map[string]any{
			"status":              model.FlowNodeExecutionStatusPending,
			"error_summary":       "",
			"lease_until":         nil,
			"finish_time":         nil,
			"reconciled_uid":      actor.UID,
			"reconciled_time":     apptime.FromDB(tx),
			"reconciliation_note": input.ReconciliationNote,
		}
		if execution.Status == model.FlowNodeExecutionStatusUncertain &&
			input.Resolution == "completed" {
			updates["status"] = model.FlowNodeExecutionStatusCompleted
			updates["result_summary"] = "人工对账确认节点已完成"
			updates["finish_time"] = apptime.FromDB(tx)
		}
		if execution.NodeType == model.FlowNodeTypeSubflow &&
			updates["status"] == model.FlowNodeExecutionStatusPending {
			updates["child_instance_id"] = 0
			updates["due_at"] = nil
			updates["remaining_seconds"] = 0
			updates["timing_mode"] = ""
			updates["round_no"] = execution.RoundNo + 1
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(updates).Error; err != nil {
			return err
		}
		executionChanges := []fieldChange{
			fieldChangeOf("status", execution.Status, updates["status"]),
			fieldChangeOf("error_summary", execution.ErrorSummary, ""),
			fieldChangeOf("lease_until", execution.LeaseUntil, nil),
			fieldChangeOf("finish_time", execution.FinishTime, updates["finish_time"]),
			fieldChangeOf("reconciled_uid", execution.ReconciledUID, actor.UID),
			fieldChangeOf("reconciled_time", execution.ReconciledTime, updates["reconciled_time"]),
			fieldChangeOf("reconciliation_note", execution.ReconciliationNote, input.ReconciliationNote),
		}
		if execution.NodeType == model.FlowNodeTypeSubflow &&
			updates["status"] == model.FlowNodeExecutionStatusPending {
			executionChanges = append(executionChanges,
				fieldChangeOf("child_instance_id", execution.ChildInstanceID, 0),
				fieldChangeOf("due_at", execution.DueAt, nil),
				fieldChangeOf("remaining_seconds", execution.RemainingSeconds, 0),
				fieldChangeOf("timing_mode", execution.TimingMode, ""),
				fieldChangeOf("round_no", execution.RoundNo, execution.RoundNo+1),
			)
		}
		if updates["status"] == model.FlowNodeExecutionStatusCompleted {
			executionChanges = append(executionChanges,
				fieldChangeOf("result_summary", execution.ResultSummary, updates["result_summary"]),
			)
		}
		if err := auditUpdateTx(
			tx,
			model.FlowNodeExecution{}.TableName(),
			execution.ID,
			actor.UID,
			executionChanges,
		); err != nil {
			return err
		}
		oldPaused := inst.Paused
		oldPauseReason := inst.PauseReason
		oldPausedAt := inst.PausedAt
		inst.Paused = false
		inst.PauseReason = ""
		inst.PausedAt = nil
		if err := tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Updates(map[string]any{
			"paused": false, "pause_reason": "", "paused_at": nil,
			"update_time": apptime.FromDB(tx),
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID, []fieldChange{
			fieldChangeOf("paused", oldPaused, false),
			fieldChangeOf("pause_reason", oldPauseReason, ""),
			fieldChangeOf("paused_at", oldPausedAt, nil),
		}); err != nil {
			return err
		}
		if err := resumeWaitingDelayTimersTx(
			tx, actor, inst, apptime.FromDB(tx),
		); err != nil {
			return err
		}
		if updates["status"] != model.FlowNodeExecutionStatusCompleted {
			return nil
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
		if err != nil {
			return err
		}
		var branch model.FlowBranch
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", execution.BranchID, inst.ID).
			First(&branch).Error; err != nil {
			return err
		}
		detail, err := entity.GetEntity(tx, inst.EntityID)
		if err != nil {
			return err
		}
		runner, err := flowRuntimeActor(tx, inst)
		if err != nil {
			return err
		}
		record, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, inst.RecordID,
			runner.UID, runner.DeptID, runner.IsSuper,
		)
		if err != nil {
			return err
		}
		branch.NodeKey = execution.NodeKey
		return advanceAdvancedBranchTx(tx, runner, inst, nodes, &branch, record)
	})
	if err != nil {
		return nil, err
	}
	if _, err := ProcessFlowNodeExecutions(db, apptime.Now(), 100); err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// ProcessFlowNodeExecutions 推进已到期的异步节点执行记录，供后台任务与重试复用。
func ProcessFlowNodeExecutions(db *gorm.DB, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var candidates []model.FlowNodeExecution
	terminalChildren := db.Model(&model.FlowInstance{}).
		Select("id").
		Where("status IN ?", []int{
			model.FlowInstanceStatusApproved,
			model.FlowInstanceStatusRejected,
			model.FlowInstanceStatusClosed,
		})
	if err := db.Table("ya_flow_node_execution AS execution").
		Select("execution.*").
		Joins("JOIN ya_flow_instance AS instance ON instance.id = execution.instance_id").
		Where("instance.status = ? AND instance.paused = ?",
			model.FlowInstanceStatusRunning, false).
		Where(
			"((execution.status = ? AND (execution.due_at IS NULL OR execution.due_at <= ?)) OR "+
				"(execution.status = ? AND execution.node_type = ? AND "+
				"(execution.due_at IS NULL OR execution.due_at <= ?)) OR "+
				"(execution.status = ? AND execution.node_type = ? AND "+
				"execution.lease_until IS NOT NULL AND execution.lease_until <= ?) OR "+
				"(execution.status = ? AND execution.node_type = ? AND "+
				"((execution.due_at IS NOT NULL AND execution.due_at <= ?) OR "+
				"execution.child_instance_id IN (?))))",
			model.FlowNodeExecutionStatusPending, now,
			model.FlowNodeExecutionStatusWaiting, model.FlowNodeTypeDelay, now,
			model.FlowNodeExecutionStatusRunning, model.FlowNodeTypeExternal, now,
			model.FlowNodeExecutionStatusWaiting, model.FlowNodeTypeSubflow,
			now, terminalChildren,
		).Order("execution.id asc").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	processed := 0
	var failures []error
	for _, candidate := range candidates {
		if candidate.NodeType == model.FlowNodeTypeExternal {
			done, processErr := processExternalFlowExecution(
				db, candidate.ID, now,
			)
			if processErr != nil {
				failures = append(failures, fmt.Errorf(
					"处理外部请求执行 #%d：%w", candidate.ID, processErr,
				))
				if markErr := failFlowNodeExecutionForWorker(
					db, candidate.ID, now, processErr,
				); markErr != nil {
					failures = append(failures, fmt.Errorf(
						"登记外部请求执行 #%d 失败状态：%w",
						candidate.ID, markErr,
					))
				}
				continue
			}
			if done {
				processed++
			}
			continue
		}
		done := false
		err := db.Transaction(func(tx *gorm.DB) error {
			tx = apptime.WithDB(tx, now)
			inst, err := lockInstanceByID(tx, candidate.InstanceID)
			if err != nil {
				if errors.Is(err, ErrInstanceNotFound) {
					return nil
				}
				return err
			}
			if inst.Status != model.FlowInstanceStatusRunning || inst.Paused {
				return nil
			}
			var execution model.FlowNodeExecution
			if err := tx.Clauses(lockForUpdate()).First(&execution, candidate.ID).Error; err != nil {
				return err
			}
			if execution.Status != model.FlowNodeExecutionStatusPending {
				if execution.Status != model.FlowNodeExecutionStatusWaiting ||
					(execution.NodeType != model.FlowNodeTypeDelay &&
						execution.NodeType != model.FlowNodeTypeSubflow) {
					return nil
				}
			}
			nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
			if err != nil {
				return err
			}
			var node *FlowNodeDTO
			for index := range nodes {
				if nodes[index].NodeKey == execution.NodeKey {
					node = &nodes[index]
					break
				}
			}
			if node == nil {
				return fmt.Errorf("%w：节点 %s 不存在", ErrNodeReferenceInvalid, execution.NodeKey)
			}
			var branch model.FlowBranch
			if err := tx.Clauses(lockForUpdate()).
				Where("id = ? AND instance_id = ?", execution.BranchID, inst.ID).
				First(&branch).Error; err != nil {
				return err
			}
			actor, err := flowRuntimeActor(tx, inst)
			if err != nil {
				return err
			}
			detail, err := entity.GetEntity(tx, inst.EntityID)
			if err != nil {
				return err
			}
			record, err := entity.GetRecordForAutomation(
				tx, detail.Entity, detail.Fields, inst.RecordID,
				actor.UID, actor.DeptID, actor.IsSuper,
			)
			if err != nil {
				return err
			}
			switch node.Type {
			case model.FlowNodeTypeUpdate:
				paused, updatedRecord, err := executeFlowUpdateNodeTx(
					tx, actor, inst, &branch, *node, record, node.NodeKey,
				)
				if err != nil {
					return err
				}
				if paused {
					done = true
					return nil
				}
				branch.NodeKey = node.NodeKey
				if err := advanceAdvancedBranchTx(tx, actor, inst, nodes, &branch, updatedRecord); err != nil {
					return err
				}
				done = true
			case model.FlowNodeTypeDelay:
				if execution.Status == model.FlowNodeExecutionStatusPending {
					if err := waitAtDelayNodeTx(
						tx, actor, inst, &branch, *node,
					); err != nil {
						return err
					}
					done = true
					return nil
				}
				if execution.DueAt != nil && execution.DueAt.After(now) {
					return nil
				}
				if err := completeDueDelayExecutionTx(
					tx, actor, inst, &branch, &execution, *node, record,
				); err != nil {
					return err
				}
				done = true
			case model.FlowNodeTypeSubflow:
				if execution.Status == model.FlowNodeExecutionStatusPending {
					if err := waitAtSubflowNodeTx(
						tx, actor, inst, &branch, *node,
						record, detail.Fields,
					); err != nil {
						return err
					}
					var refreshed model.FlowNodeExecution
					if err := tx.Select("status").First(
						&refreshed, execution.ID,
					).Error; err != nil {
						return err
					}
					done = refreshed.Status != model.FlowNodeExecutionStatusPending
					return nil
				}
				if err := settleSubflowExecutionTx(
					tx, actor, inst, &branch, execution, *node, now,
				); err != nil {
					return err
				}
				var refreshed model.FlowNodeExecution
				if err := tx.Select("status").First(
					&refreshed, execution.ID,
				).Error; err != nil {
					return err
				}
				done = refreshed.Status != model.FlowNodeExecutionStatusWaiting
			default:
				return nil
			}
			return nil
		})
		if err != nil {
			failures = append(failures, fmt.Errorf(
				"处理节点执行 #%d：%w", candidate.ID, err,
			))
			if markErr := failFlowNodeExecutionForWorker(
				db, candidate.ID, now, err,
			); markErr != nil {
				failures = append(failures, fmt.Errorf(
					"登记节点执行 #%d 失败状态：%w", candidate.ID, markErr,
				))
			}
			continue
		}
		if done {
			processed++
		}
	}
	return processed, errors.Join(failures...)
}

func failFlowNodeExecutionForWorker(
	db *gorm.DB,
	executionID int64,
	now time.Time,
	cause error,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, now)
		var candidate model.FlowNodeExecution
		if err := tx.Select("id", "instance_id").
			First(&candidate, executionID).Error; err != nil {
			return err
		}
		inst, err := lockInstanceByID(tx, candidate.InstanceID)
		if err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning || inst.Paused {
			return nil
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			First(&execution, executionID).Error; err != nil {
			return err
		}
		if execution.Status != model.FlowNodeExecutionStatusPending &&
			execution.Status != model.FlowNodeExecutionStatusWaiting &&
			execution.Status != model.FlowNodeExecutionStatusRunning {
			return nil
		}
		if err := pauseWaitingDelayTimersTx(
			tx, Actor{UID: inst.ApplicantUID}, inst, now,
		); err != nil {
			return err
		}
		reason := fmt.Sprintf(
			"节点「%s」执行失败：%v", execution.NodeKey, cause,
		)
		if len([]rune(reason)) > 255 {
			reason = string([]rune(reason)[:255])
		}
		oldStatus := execution.Status
		oldError := execution.ErrorSummary
		oldLease := execution.LeaseUntil
		oldFinish := execution.FinishTime
		nextStatus := model.FlowNodeExecutionStatusFailed
		if execution.NodeType == model.FlowNodeTypeExternal &&
			execution.Status == model.FlowNodeExecutionStatusRunning {
			nextStatus = model.FlowNodeExecutionStatusUncertain
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(map[string]any{
			"status":        nextStatus,
			"error_summary": cause.Error(),
			"lease_until":   nil,
			"finish_time":   now,
			"update_time":   now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			inst.ApplicantUID,
			[]fieldChange{
				fieldChangeOf("status", oldStatus, nextStatus),
				fieldChangeOf("error_summary", oldError, cause.Error()),
				fieldChangeOf("lease_until", oldLease, nil),
				fieldChangeOf("finish_time", oldFinish, now),
			},
		); err != nil {
			return err
		}
		oldNode := inst.CurrentNodeKey
		oldReason := inst.PauseReason
		oldPausedAt := inst.PausedAt
		inst.CurrentNodeKey = execution.NodeKey
		inst.Paused = true
		inst.PauseReason = reason
		inst.PausedAt = &now
		if err := tx.Model(&model.FlowInstance{}).
			Where("id = ?", inst.ID).Updates(map[string]any{
			"current_node_key": execution.NodeKey,
			"paused":           true,
			"pause_reason":     reason,
			"paused_at":        now,
			"update_time":      now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowInstance{}.TableName(), inst.ID,
			inst.ApplicantUID,
			[]fieldChange{
				fieldChangeOf("current_node_key", oldNode, execution.NodeKey),
				fieldChangeOf("paused", false, true),
				fieldChangeOf("pause_reason", oldReason, reason),
				fieldChangeOf("paused_at", oldPausedAt, now),
			},
		); err != nil {
			return err
		}
		return appendLogTx(
			tx, inst.ID, "node_failed", execution.NodeKey,
			inst.ApplicantUID, reason,
		)
	})
}

func flowNodeExecutionTx(
	tx *gorm.DB,
	actorUID int64,
	instanceID, branchID int64,
	nodeKey, nodeType string,
	roundNo int,
) (model.FlowNodeExecution, bool, error) {
	key := fmt.Sprintf("flow-node:%d:%d:%s:%d", instanceID, branchID, nodeKey, roundNo)
	var execution model.FlowNodeExecution
	err := tx.Where("idempotency_key = ?", key).Take(&execution).Error
	if err == nil {
		return execution, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return execution, false, err
	}
	execution = model.FlowNodeExecution{
		InstanceID:     instanceID,
		BranchID:       branchID,
		NodeKey:        nodeKey,
		NodeType:       nodeType,
		RoundNo:        roundNo,
		Status:         model.FlowNodeExecutionStatusPending,
		IdempotencyKey: key,
	}
	if err := tx.Create(&execution).Error; err != nil {
		return execution, false, err
	}
	if err := auditAddTx(tx, model.FlowNodeExecution{}.TableName(), execution.ID, actorUID,
		"status", execution.Status); err != nil {
		return execution, false, err
	}
	return execution, true, nil
}

func resolveFlowUpdateRecordID(
	inst *model.FlowInstance,
	record map[string]any,
	targetEntityID int64,
	recordRef string,
) (int64, error) {
	switch {
	case recordRef == "" || recordRef == "current":
		if targetEntityID != inst.EntityID {
			return 0, fmt.Errorf("更新其他实体时必须定位目标记录")
		}
		return inst.RecordID, nil
	case strings.HasPrefix(recordRef, "id:"):
		return strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64)
	case strings.HasPrefix(recordRef, "field:"):
		field := strings.TrimSpace(strings.TrimPrefix(recordRef, "field:"))
		value, exists := record[field]
		if !exists {
			value, exists = record[field+"_id"]
		}
		if !exists {
			return 0, fmt.Errorf("目标记录定位字段 %s 为空", field)
		}
		return flowRecordID(value)
	default:
		return 0, fmt.Errorf("目标记录定位方式不受支持")
	}
}

func flowRecordID(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case int:
		return int64(typed), nil
	case float64:
		return int64(typed), nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	default:
		return strconv.ParseInt(strings.TrimSpace(fmt.Sprint(value)), 10, 64)
	}
}

func flowRuntimeActor(tx *gorm.DB, inst *model.FlowInstance) (Actor, error) {
	var user model.User
	if err := tx.Select("id", "dept_id", "is_super", "status").
		First(&user, inst.ApplicantUID).Error; err != nil {
		return Actor{}, fmt.Errorf("流程发起人不存在")
	}
	if user.Status != model.UserStatusEnabled {
		return Actor{}, fmt.Errorf("流程发起人已停用")
	}
	return Actor{UID: user.ID, DeptID: user.DeptID, IsSuper: user.IsSuper}, nil
}

func pauseAdvancedNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	cause error,
) (bool, map[string]any, error) {
	now := apptime.FromDB(tx)
	reason := fmt.Sprintf("节点「%s」执行失败：%v", node.Name, cause)
	if len([]rune(reason)) > 255 {
		reason = string([]rune(reason)[:255])
	}
	if execution != nil {
		oldStatus := execution.Status
		oldErrorSummary := execution.ErrorSummary
		oldLeaseUntil := execution.LeaseUntil
		oldFinishTime := execution.FinishTime
		nextStatus := model.FlowNodeExecutionStatusFailed
		if oldStatus == model.FlowNodeExecutionStatusUncertain ||
			oldStatus == model.FlowNodeExecutionStatusCanceled {
			nextStatus = oldStatus
		}
		if err := tx.Model(&model.FlowNodeExecution{}).Where("id = ?", execution.ID).Updates(map[string]any{
			"status":        nextStatus,
			"error_summary": cause.Error(),
			"lease_until":   nil,
			"finish_time":   now,
		}).Error; err != nil {
			return false, nil, err
		}
		execution.Status = nextStatus
		execution.ErrorSummary = cause.Error()
		execution.LeaseUntil = nil
		execution.FinishTime = &now
		if err := auditUpdateTx(tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID, []fieldChange{
			fieldChangeOf("status", oldStatus, execution.Status),
			fieldChangeOf("error_summary", oldErrorSummary, execution.ErrorSummary),
			fieldChangeOf("lease_until", oldLeaseUntil, nil),
			fieldChangeOf("finish_time", oldFinishTime, now),
		}); err != nil {
			return false, nil, err
		}
	}
	oldBranchStatus := branch.Status
	oldBranchNode := branch.NodeKey
	branch.Status = model.FlowBranchStatusWaiting
	branch.NodeKey = node.NodeKey
	if err := tx.Model(&model.FlowBranch{}).Where("id = ?", branch.ID).Updates(map[string]any{
		"status": branch.Status, "node_key": node.NodeKey, "update_time": now,
	}).Error; err != nil {
		return false, nil, err
	}
	if err := auditUpdateTx(tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID, []fieldChange{
		fieldChangeOf("status", oldBranchStatus, branch.Status),
		fieldChangeOf("node_key", oldBranchNode, branch.NodeKey),
	}); err != nil {
		return false, nil, err
	}
	oldStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	oldPaused := inst.Paused
	oldPauseReason := inst.PauseReason
	oldPausedAt := inst.PausedAt
	inst.CurrentNodeKey = node.NodeKey
	inst.Paused = true
	inst.PauseReason = reason
	inst.PausedAt = &now
	if err := tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Updates(map[string]any{
		"current_node_key": node.NodeKey,
		"paused":           true,
		"pause_reason":     reason,
		"paused_at":        now,
		"update_time":      now,
	}).Error; err != nil {
		return false, nil, err
	}
	if err := pauseWaitingDelayTimersTx(tx, actor, inst, now); err != nil {
		return false, nil, err
	}
	if err := auditUpdateTx(tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID, []fieldChange{
		fieldChangeOf("current_node_key", oldNode, node.NodeKey),
		fieldChangeOf("paused", oldPaused, true),
		fieldChangeOf("pause_reason", oldPauseReason, reason),
		fieldChangeOf("paused_at", oldPausedAt, now),
		fieldChangeOf("status", oldStatus, inst.Status),
	}); err != nil {
		return false, nil, err
	}
	if err := appendLogTx(tx, inst.ID, "node_failed", node.NodeKey, actor.UID, reason); err != nil {
		return false, nil, err
	}
	return true, nil, nil
}
