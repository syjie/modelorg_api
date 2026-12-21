package workflow

import (
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

func requireInstanceManage(inst *model.FlowInstance, actor Actor) error {
	if actor.IsSuper || inst.ApplicantUID == actor.UID {
		return nil
	}
	return ErrNoPermission
}

func loadRecordForAction(tx *gorm.DB, ed *entity.EntityDetail, inst *model.FlowInstance, actor Actor) (map[string]any, error) {
	if inst.RecordID <= 0 {
		return map[string]any{}, nil
	}
	row, err := entity.GetRecord(tx, ed.Entity, ed.Fields, ed.Relations,
		inst.RecordID, actor.UID, actor.DeptID, actor.IsSuper)
	if err != nil {
		return nil, err
	}
	return row, nil
}

func loadInstanceNodesAndEntity(tx *gorm.DB, inst *model.FlowInstance) ([]FlowNodeDTO, *entity.EntityDetail, error) {
	nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
	if err != nil {
		return nil, nil, err
	}
	ed, err := entity.GetEntity(tx, inst.EntityID)
	if err != nil {
		return nil, nil, err
	}
	return nodes, ed, nil
}

func requireActionableTask(inst *model.FlowInstance, task *model.FlowTask, actor Actor) error {
	if task.AssigneeUID != actor.UID {
		return ErrTaskForbidden
	}
	if inst.Status != model.FlowInstanceStatusRunning {
		return ErrStateConflict
	}
	if inst.Paused {
		return ErrInstancePaused
	}
	if !task.IsCurrent || task.Status != model.FlowTaskStatusPending ||
		task.NodeKey != inst.CurrentNodeKey || task.Version != inst.Version {
		return ErrTaskNotCurrent
	}
	return nil
}

// SubmitInstance 提交草稿实例。
func SubmitInstance(db *gorm.DB, actor Actor, instanceID int64) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusDraft {
			return ErrStateConflict
		}
		def, err := loadDefinitionByID(tx, inst.FlowID)
		if err != nil {
			return err
		}
		if def.Status != model.FlowStatusPublished {
			return ErrDefinitionNotPublished
		}
		nodes, ed, err := loadInstanceNodesAndEntity(tx, inst)
		if err != nil {
			return err
		}
		if err := ensureInstanceSnapshotTx(tx, inst, def, nodes, ed); err != nil {
			return err
		}
		fillCfg := fillConfigForDefinition(def)
		if len(inst.FillSnapshotJSON) > 0 {
			fillCfg = NormalizeFillConfig(inst.FillSnapshotJSON)
		}
		if !fillScopeAllows(fillCfg, actor.UID, actor.DeptID) {
			return ErrFillScopeDenied
		}
		record, err := loadRecordForAction(tx, ed, inst, actor)
		if err != nil {
			return err
		}
		if def.Type == model.FlowKindNormal {
			return completeNormalFlowTx(tx, actor, inst, "submit", "submit", "")
		}
		return startFlowTx(tx, actor, inst, nodes, record, "submit", "submit", "")
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// ApproveTask 审批通过当前任务；可选 fields 先更新记录。
func ApproveTask(db *gorm.DB, actor Actor, instanceID, taskID int64, in ApproveInput) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		task, err := lockTaskByID(tx, instanceID, taskID)
		if err != nil {
			return err
		}
		if err := requireActionableTask(inst, task, actor); err != nil {
			return err
		}
		nodes, ed, err := loadInstanceNodesAndEntity(tx, inst)
		if err != nil {
			return err
		}
		record, err := loadRecordForAction(tx, ed, inst, actor)
		if err != nil {
			return err
		}
		var currentNode *FlowNodeDTO
		for i := range nodes {
			if nodes[i].NodeKey == task.NodeKey {
				currentNode = &nodes[i]
				break
			}
		}
		if len(in.Fields) > 0 {
			if err := enforceApprovalFieldPermissions(currentNode, in.Fields); err != nil {
				return err
			}
			if inst.RecordID <= 0 {
				return entity.ErrRecordNotFound
			}
			if err := entity.UpdateRecord(tx, ed.Entity, ed.Fields, actor.UID, actor.DeptID, actor.IsSuper,
				inst.RecordID, in.Fields, record["update_time"]); err != nil {
				return err
			}
			record, err = loadRecordForAction(tx, ed, inst, actor)
			if err != nil {
				return err
			}
		}

		now := time.Now()
		if err := updateTaskTx(tx, actor, task, map[string]any{
			"status":      model.FlowTaskStatusApproved,
			"comment":     in.Comment,
			"handle_time": now,
			"is_current":  false,
		}, []fieldChange{
			fieldChangeOf("status", task.Status, model.FlowTaskStatusApproved),
			fieldChangeOf("comment", task.Comment, in.Comment),
			fieldChangeOf("handle_time", task.HandleTime, now),
			fieldChangeOf("is_current", task.IsCurrent, false),
		}); err != nil {
			return err
		}
		if _, err := appendCommentTx(tx, inst.ID, task.ID, task.NodeKey, actor.UID, model.FlowCommentActionApprove, in.Comment); err != nil {
			return err
		}
		if err := appendLogTx(tx, inst.ID, model.FlowCommentActionApprove, task.NodeKey, actor.UID, in.Comment); err != nil {
			return err
		}

		var remaining int64
		if err := tx.Model(&model.FlowTask{}).
			Where("instance_id = ? AND node_key = ? AND version = ? AND status = ? AND is_current = ?",
				inst.ID, task.NodeKey, inst.Version, model.FlowTaskStatusPending, true).
			Count(&remaining).Error; err != nil {
			return err
		}
		if remaining > 0 {
			countersign, explicit := false, false
			if currentNode != nil {
				countersign, explicit = nodeCountersignExplicit(*currentNode)
			}
			if !explicit || countersign {
				return tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Update("update_time", now).Error
			}
			var siblings []model.FlowTask
			if err := tx.Where(
				"instance_id = ? AND node_key = ? AND version = ? AND status = ? AND is_current = ? AND id <> ?",
				inst.ID, task.NodeKey, inst.Version, model.FlowTaskStatusPending, true, task.ID,
			).Find(&siblings).Error; err != nil {
				return err
			}
			for i := range siblings {
				if err := updateTaskTx(tx, actor, &siblings[i], map[string]any{
					"status":     model.FlowTaskStatusWaiting,
					"is_current": false,
				}, []fieldChange{
					fieldChangeOf("status", siblings[i].Status, model.FlowTaskStatusWaiting),
					fieldChangeOf("is_current", siblings[i].IsCurrent, false),
				}); err != nil {
					return err
				}
			}
		}
		return advanceAfterApprovalTx(tx, actor, inst, nodes, task.NodeKey, record)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// RejectTask 驳回答复当前任务，实例进入退审状态。
func RejectTask(db *gorm.DB, actor Actor, instanceID, taskID int64, in RejectInput) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		task, err := lockTaskByID(tx, instanceID, taskID)
		if err != nil {
			return err
		}
		if err := requireActionableTask(inst, task, actor); err != nil {
			return err
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
		if err != nil {
			return err
		}
		if !nodeAllowsReject(nodes, inst.CurrentNodeKey) {
			return ErrRejectNotAllowed
		}

		now := time.Now()
		if err := updateTaskTx(tx, actor, task, map[string]any{
			"status":      model.FlowTaskStatusRejected,
			"comment":     in.Comment,
			"handle_time": now,
			"is_current":  false,
		}, []fieldChange{
			fieldChangeOf("status", task.Status, model.FlowTaskStatusRejected),
			fieldChangeOf("comment", task.Comment, in.Comment),
			fieldChangeOf("handle_time", task.HandleTime, now),
			fieldChangeOf("is_current", task.IsCurrent, false),
		}); err != nil {
			return err
		}

		var siblings []model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND node_key = ? AND version = ? AND status = ? AND is_current = ? AND id <> ?",
			inst.ID, task.NodeKey, inst.Version, model.FlowTaskStatusPending, true, task.ID,
		).Find(&siblings).Error; err != nil {
			return err
		}
		for i := range siblings {
			if err := updateTaskTx(tx, actor, &siblings[i], map[string]any{
				"status":     model.FlowTaskStatusWaiting,
				"is_current": false,
			}, []fieldChange{
				fieldChangeOf("status", siblings[i].Status, model.FlowTaskStatusWaiting),
				fieldChangeOf("is_current", siblings[i].IsCurrent, false),
			}); err != nil {
				return err
			}
		}

		oldStatus := inst.Status
		inst.Status = model.FlowInstanceStatusRejected
		inst.UpdateTime = now
		if err := updateInstanceTx(tx, inst, actor, map[string]any{
			"status": inst.Status,
		}, []fieldChange{
			fieldChangeOf("status", oldStatus, inst.Status),
		}); err != nil {
			return err
		}
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionReject); err != nil {
			return err
		}
		content := "您的申请已被驳回"
		if in.Comment != "" {
			content += "：" + in.Comment
		}
		if err := notifyFlowMessageTx(tx, actor.UID, inst.ApplicantUID, model.MessageTypeAudit,
			"审批被驳回："+inst.Title, content, inst.ID); err != nil {
			return err
		}
		if _, err := appendCommentTx(tx, inst.ID, task.ID, task.NodeKey, actor.UID, model.FlowCommentActionReject, in.Comment); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, model.FlowCommentActionReject, task.NodeKey, actor.UID, in.Comment)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

func updateTaskTx(tx *gorm.DB, actor Actor, task *model.FlowTask, updates map[string]any, changes []fieldChange) error {
	now := time.Now()
	updates["update_time"] = now
	if err := tx.Model(&model.FlowTask{}).Where("id = ?", task.ID).Updates(updates).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(tx, model.FlowTask{}.TableName(), task.ID, actor.UID, changes); err != nil {
		return err
	}
	if v, ok := updates["status"].(int); ok {
		task.Status = v
	}
	if v, ok := updates["comment"].(string); ok {
		task.Comment = v
	}
	if v, ok := updates["is_current"].(bool); ok {
		task.IsCurrent = v
	}
	if t, ok := updates["handle_time"].(time.Time); ok {
		task.HandleTime = &t
	}
	task.UpdateTime = now
	return nil
}

// ResubmitInstance 发起人重提退审实例：可更新记录，版本号递增并重新从首节点生成任务。
func ResubmitInstance(db *gorm.DB, actor Actor, instanceID int64, in ResubmitInput) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if inst.ApplicantUID != actor.UID {
			return ErrNotApplicant
		}
		if inst.Status != model.FlowInstanceStatusRejected {
			return ErrStateConflict
		}
		def, err := loadDefinitionByID(tx, inst.FlowID)
		if err != nil {
			return err
		}
		if def.Status != model.FlowStatusPublished {
			return ErrDefinitionNotPublished
		}
		nodes, ed, err := loadInstanceNodesAndEntity(tx, inst)
		if err != nil {
			return err
		}
		record, err := loadRecordForAction(tx, ed, inst, actor)
		if err != nil {
			return err
		}
		if len(in.Fields) > 0 {
			if inst.RecordID <= 0 {
				return entity.ErrRecordNotFound
			}
			if err := entity.UpdateRecord(tx, ed.Entity, ed.Fields, actor.UID, actor.DeptID, actor.IsSuper,
				inst.RecordID, in.Fields, record["update_time"]); err != nil {
				return err
			}
			record, err = loadRecordForAction(tx, ed, inst, actor)
			if err != nil {
				return err
			}
		}

		if _, err := deactivateCurrentTasksTx(tx, actor, inst, true); err != nil {
			return err
		}
		oldVersion := inst.Version
		inst.Version = oldVersion + 1
		if err := tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Update("version", inst.Version).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID, []fieldChange{
			fieldChangeOf("version", oldVersion, inst.Version),
		}); err != nil {
			return err
		}
		if err := startFlowTx(tx, actor, inst, nodes, record, "resubmit", model.FlowCommentActionResubmit, in.Comment); err != nil {
			return err
		}
		_, err = appendCommentTx(tx, inst.ID, 0, inst.CurrentNodeKey, actor.UID, model.FlowCommentActionResubmit, in.Comment)
		return err
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// WithdrawInstance 撤回实例（审批中/退审 → 已关闭）。
func WithdrawInstance(db *gorm.DB, actor Actor, instanceID int64, in WithdrawInput) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning && inst.Status != model.FlowInstanceStatusRejected {
			return ErrStateConflict
		}
		if _, err := deactivateCurrentTasksTx(tx, actor, inst, false); err != nil {
			return err
		}
		now := time.Now()
		oldStatus := inst.Status
		inst.Status = model.FlowInstanceStatusClosed
		inst.FinishTime = &now
		inst.UpdateTime = now
		if err := updateInstanceTx(tx, inst, actor, map[string]any{
			"status":      inst.Status,
			"finish_time": now,
		}, []fieldChange{
			fieldChangeOf("status", oldStatus, inst.Status),
			fieldChangeOf("finish_time", "", now),
		}); err != nil {
			return err
		}
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionWithdraw); err != nil {
			return err
		}
		if _, err := appendCommentTx(tx, inst.ID, 0, inst.CurrentNodeKey, actor.UID, model.FlowCommentActionWithdraw, in.Comment); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, model.FlowCommentActionWithdraw, inst.CurrentNodeKey, actor.UID, in.Comment)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// PauseInstance 暂停审批中实例。
func PauseInstance(db *gorm.DB, actor Actor, instanceID int64, in PauseInput) (*FlowInstanceDetail, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return nil, ErrReasonRequired
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning || inst.Paused {
			return ErrStateConflict
		}
		inst.Paused = true
		inst.PauseReason = reason
		inst.UpdateTime = time.Now()
		if err := updateInstanceTx(tx, inst, actor, map[string]any{
			"paused":       true,
			"pause_reason": reason,
		}, []fieldChange{
			fieldChangeOf("paused", false, true),
			fieldChangeOf("pause_reason", "", reason),
		}); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, "pause", inst.CurrentNodeKey, actor.UID, reason)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// ResumeInstance 恢复已暂停实例。
func ResumeInstance(db *gorm.DB, actor Actor, instanceID int64) (*FlowInstanceDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning || !inst.Paused {
			return ErrStateConflict
		}
		oldReason := inst.PauseReason
		inst.Paused = false
		inst.PauseReason = ""
		inst.UpdateTime = time.Now()
		if err := updateInstanceTx(tx, inst, actor, map[string]any{
			"paused":       false,
			"pause_reason": "",
		}, []fieldChange{
			fieldChangeOf("paused", true, false),
			fieldChangeOf("pause_reason", oldReason, ""),
		}); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, "resume", inst.CurrentNodeKey, actor.UID, "")
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// UrgeInstance 催办当前待办任务（urged_count++ 并写日志）。
func UrgeInstance(db *gorm.DB, actor Actor, instanceID int64) (*UrgeResult, error) {
	var result UrgeResult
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
		if inst.Paused {
			return ErrInstancePaused
		}
		var tasks []model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND version = ? AND is_current = ? AND status = ?",
			inst.ID, inst.Version, true, model.FlowTaskStatusPending,
		).Order("id asc").Find(&tasks).Error; err != nil {
			return err
		}
		for i := range tasks {
			oldCount := tasks[i].UrgedCount
			if err := tx.Model(&model.FlowTask{}).Where("id = ?", tasks[i].ID).
				Updates(map[string]any{
					"urged_count": gorm.Expr("urged_count + 1"),
					"update_time": time.Now(),
				}).Error; err != nil {
				return err
			}
			if err := auditUpdateTx(tx, model.FlowTask{}.TableName(), tasks[i].ID, actor.UID, []fieldChange{
				fieldChangeOf("urged_count", oldCount, oldCount+1),
			}); err != nil {
				return err
			}
		}
		result.Urged = len(tasks)
		if len(tasks) == 0 {
			return nil
		}
		return appendLogTx(tx, inst.ID, "urge", inst.CurrentNodeKey, actor.UID, fmt.Sprintf("催办 %d 个待办任务", len(tasks)))
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// CloseInstance 关闭实例（审批中/退审 → 已关闭）。
func CloseInstance(db *gorm.DB, actor Actor, instanceID int64, in CloseInput) (*FlowInstanceDetail, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return nil, ErrReasonRequired
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		if err := requireInstanceManage(inst, actor); err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning && inst.Status != model.FlowInstanceStatusRejected {
			return ErrStateConflict
		}
		if _, err := deactivateCurrentTasksTx(tx, actor, inst, false); err != nil {
			return err
		}
		now := time.Now()
		oldStatus := inst.Status
		inst.Status = model.FlowInstanceStatusClosed
		inst.FinishTime = &now
		inst.UpdateTime = now
		if err := updateInstanceTx(tx, inst, actor, map[string]any{
			"status":      inst.Status,
			"finish_time": now,
		}, []fieldChange{
			fieldChangeOf("status", oldStatus, inst.Status),
			fieldChangeOf("finish_time", "", now),
		}); err != nil {
			return err
		}
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionClose); err != nil {
			return err
		}
		if _, err := appendCommentTx(tx, inst.ID, 0, inst.CurrentNodeKey, actor.UID, model.FlowCommentActionClose, reason); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, model.FlowCommentActionClose, inst.CurrentNodeKey, actor.UID, reason)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

func deactivateCurrentTasksTx(tx *gorm.DB, actor Actor, inst *model.FlowInstance, setWaiting bool) (int, error) {
	var tasks []model.FlowTask
	if err := tx.Where(
		"instance_id = ? AND is_current = ? AND status = ?",
		inst.ID, true, model.FlowTaskStatusPending,
	).Find(&tasks).Error; err != nil {
		return 0, err
	}
	for i := range tasks {
		updates := map[string]any{"is_current": false}
		changes := []fieldChange{fieldChangeOf("is_current", true, false)}
		if setWaiting {
			updates["status"] = model.FlowTaskStatusWaiting
			changes = append(changes, fieldChangeOf("status", tasks[i].Status, model.FlowTaskStatusWaiting))
		}
		if err := updateTaskTx(tx, actor, &tasks[i], updates, changes); err != nil {
			return 0, err
		}
	}
	return len(tasks), nil
}
