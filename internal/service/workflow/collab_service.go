package workflow

import (
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
)

// AddComment 对可见实例发表评论。
func AddComment(db *gorm.DB, actor Actor, instanceID int64, in CommentInput) (*FlowCommentDTO, error) {
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return nil, ErrCommentRequired
	}
	var dto *FlowCommentDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		inst, err := loadInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		tasks, err := loadTaskModels(tx, instanceID)
		if err != nil {
			return err
		}
		ccs, err := loadCcModels(tx, instanceID)
		if err != nil {
			return err
		}
		if !CanViewInstance(inst, tasks, ccs, actor.UID, actor.IsSuper) {
			return ErrNoPermission
		}
		comment, err := appendCommentTx(tx, inst.ID, 0, inst.CurrentNodeKey, actor.UID, model.FlowCommentActionComment, content)
		if err != nil {
			return err
		}
		names, err := loadUserNames(tx, []int64{actor.UID})
		if err != nil {
			return err
		}
		dto = &FlowCommentDTO{
			ID:         comment.ID,
			InstanceID: comment.InstanceID,
			TaskID:     comment.TaskID,
			NodeKey:    comment.NodeKey,
			UID:        comment.UID,
			UserName:   names[comment.UID],
			Action:     comment.Action,
			Content:    comment.Content,
			CreateTime: comment.CreateTime,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dto, nil
}

// TransferTask 转办当前任务：旧任务置转办状态，生成新处理人的待处理任务。
func TransferTask(db *gorm.DB, actor Actor, instanceID int64, in TransferInput) (*FlowInstanceDetail, error) {
	if in.TaskID <= 0 {
		return nil, fmt.Errorf("%w：task_id 不能为空", ErrInvalidQuery)
	}
	if in.ToUID <= 0 {
		return nil, ErrTransferTargetInvalid
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		inst, err := lockInstanceByID(tx, instanceID)
		if err != nil {
			return err
		}
		task, err := lockTaskByID(tx, instanceID, in.TaskID)
		if err != nil {
			return err
		}
		if err := requireActionableTask(inst, task, actor); err != nil {
			return err
		}
		if in.ToUID == actor.UID {
			return ErrTransferSelf
		}
		var target model.User
		if err := tx.Where("id = ? AND status = ?", in.ToUID, model.UserStatusEnabled).Take(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTransferTargetInvalid
			}
			return err
		}
		now := apptime.FromDB(tx)
		if err := updateTaskTx(tx, actor, task, map[string]any{
			"status":      model.FlowTaskStatusTransferred,
			"comment":     in.Comment,
			"handle_time": now,
			"is_current":  false,
		}, []fieldChange{
			fieldChangeOf("status", task.Status, model.FlowTaskStatusTransferred),
			fieldChangeOf("comment", task.Comment, in.Comment),
			fieldChangeOf("handle_time", task.HandleTime, now),
			fieldChangeOf("is_current", task.IsCurrent, false),
		}); err != nil {
			return err
		}
		newTask := model.FlowTask{
			InstanceID:  inst.ID,
			NodeKey:     task.NodeKey,
			NodeName:    task.NodeName,
			AssigneeUID: in.ToUID,
			Status:      model.FlowTaskStatusPending,
			IsCurrent:   true,
			DueTime:     task.DueTime,
			Version:     inst.Version,
			BranchID:    task.BranchID,
			CreateTime:  now,
			UpdateTime:  now,
		}
		if err := tx.Create(&newTask).Error; err != nil {
			return err
		}
		if err := auditAddTx(tx, model.FlowTask{}.TableName(), newTask.ID, actor.UID, "assignee_uid", valueText(newTask.AssigneeUID)); err != nil {
			return err
		}
		if _, err := appendCommentTx(tx, inst.ID, task.ID, task.NodeKey, actor.UID, model.FlowCommentActionTransfer, in.Comment); err != nil {
			return err
		}
		return appendLogTx(tx, inst.ID, model.FlowCommentActionTransfer, task.NodeKey, actor.UID, in.Comment)
	})
	if err != nil {
		return nil, err
	}
	return GetInstanceDetail(db, actor, instanceID)
}

// ReadCc 标记抄送已读（幂等）。
func ReadCc(db *gorm.DB, actor Actor, instanceID, ccID int64) (*CcReadResult, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		if _, err := loadInstanceByID(tx, instanceID); err != nil {
			return err
		}
		var cc model.FlowCc
		if err := tx.Where("id = ? AND instance_id = ?", ccID, instanceID).Take(&cc).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCcNotFound
			}
			return err
		}
		if cc.UID != actor.UID && !actor.IsSuper {
			return ErrNoPermission
		}
		if cc.IsRead {
			return nil
		}
		now := apptime.FromDB(tx)
		if err := tx.Model(&model.FlowCc{}).Where("id = ?", cc.ID).Updates(map[string]any{
			"is_read":   true,
			"read_time": now,
		}).Error; err != nil {
			return err
		}
		return auditUpdateTx(tx, model.FlowCc{}.TableName(), cc.ID, actor.UID, []fieldChange{
			fieldChangeOf("is_read", false, true),
			fieldChangeOf("read_time", "", now),
		})
	})
	if err != nil {
		return nil, err
	}
	return &CcReadResult{ID: ccID}, nil
}
