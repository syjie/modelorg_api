package workflow

import (
	"errors"
	"fmt"
	"log"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultBackgroundInterval = 60 * time.Second
	writebackReconcileBatch   = 200
	flowLogActionTimeout      = "timeout"
)

// ScanTimeoutTasks 扫描已超时的当前待办任务，逐条标记、写日志、发站内消息并写审计。
// 返回本次成功标记超时的任务数；同一任务靠 timeout_notified 条件更新保证只提醒一次。
func ScanTimeoutTasks(db *gorm.DB, now time.Time) (int, error) {
	if db == nil {
		return 0, errors.New("扫描超时任务失败：数据库未初始化")
	}
	var candidates []model.FlowTask
	if err := db.Where(
		"status = ? AND is_current = ? AND timeout_notified = ? AND due_time IS NOT NULL AND due_time < ?",
		model.FlowTaskStatusPending, true, false, now,
	).Order("id asc").Find(&candidates).Error; err != nil {
		return 0, err
	}
	notified := 0
	for i := range candidates {
		task := candidates[i]
		var inst model.FlowInstance
		err := db.Select("id", "status").First(&inst, task.InstanceID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return notified, err
		}
		if inst.Status != model.FlowInstanceStatusRunning {
			continue
		}
		marked := false
		err = db.Transaction(func(tx *gorm.DB) error {
			tx = apptime.WithDB(tx, now)
			var txErr error
			marked, txErr = markTaskTimeoutTx(tx, task.ID, now)
			return txErr
		})
		if err != nil {
			return notified, err
		}
		if marked {
			notified++
		}
	}
	return notified, nil
}

// shouldNotifyTimeout 判断任务在给定时刻是否满足超时提醒条件。
func shouldNotifyTimeout(task *model.FlowTask, inst *model.FlowInstance, now time.Time) bool {
	if task == nil || inst == nil {
		return false
	}
	if task.Status != model.FlowTaskStatusPending || !task.IsCurrent || task.TimeoutNotified {
		return false
	}
	if task.DueTime == nil || !task.DueTime.Before(now) {
		return false
	}
	return inst.Status == model.FlowInstanceStatusRunning
}

// markTaskTimeoutTx 在独立事务内复核并标记单个任务超时，条件更新防止并发重复提醒。
func markTaskTimeoutTx(tx *gorm.DB, taskID int64, now time.Time) (bool, error) {
	var probe model.FlowTask
	if err := tx.Select("id", "instance_id").First(&probe, taskID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	inst, err := lockInstanceByID(tx, probe.InstanceID)
	if err != nil {
		if errors.Is(err, ErrInstanceNotFound) {
			return false, nil
		}
		return false, err
	}
	var task model.FlowTask
	if err := tx.Clauses(lockForUpdate()).First(&task, taskID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if task.InstanceID != inst.ID || !shouldNotifyTimeout(&task, inst, now) {
		return false, nil
	}
	res := tx.Model(&model.FlowTask{}).
		Where("id = ? AND timeout_notified = ?", task.ID, false).
		Updates(map[string]any{
			"timeout_notified": true,
			"update_time":      apptime.FromDB(tx),
		})
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	if err := appendLogTx(tx, inst.ID, flowLogActionTimeout, task.NodeKey, 0,
		fmt.Sprintf("任务「%s」已超时", task.NodeName)); err != nil {
		return false, err
	}
	if err := notifyFlowMessageTx(tx, 0, task.AssigneeUID, model.MessageTypeTodo,
		"审批任务已超时",
		fmt.Sprintf("任务「%s」已超时，请及时处理", task.NodeName),
		inst.ID); err != nil {
		return false, err
	}
	if err := auditUpdateTx(tx, model.FlowTask{}.TableName(), task.ID, 0, []fieldChange{
		fieldChangeOf("timeout_notified", task.TimeoutNotified, true),
	}); err != nil {
		return false, err
	}
	return true, nil
}

// expectedWritebackEvents 按流程实例状态返回当前版本应存在的回写事件。
func expectedWritebackEvents(status int) []string {
	switch status {
	case model.FlowInstanceStatusRunning:
		return []string{model.FlowWritebackSubmit}
	case model.FlowInstanceStatusApproved:
		return []string{model.FlowWritebackSubmit, model.FlowWritebackApprove}
	case model.FlowInstanceStatusRejected:
		return []string{model.FlowWritebackSubmit, model.FlowWritebackReject}
	case model.FlowInstanceStatusClosed:
		return []string{model.FlowWritebackSubmit, model.FlowWritebackClose}
	default:
		return nil
	}
}

// ReconcileWritebacks 按实例当前状态与版本补写缺失的审批回写记录（幂等），返回补写条数。
func ReconcileWritebacks(db *gorm.DB) (int, error) {
	if db == nil {
		return 0, errors.New("回写对账失败：数据库未初始化")
	}
	repaired := 0
	var lastID int64
	for {
		var batch []model.FlowInstance
		if err := db.Select("id", "entity_id", "record_id", "status", "version").
			Where("id > ? AND status IN ?", lastID, []int{
				model.FlowInstanceStatusRunning,
				model.FlowInstanceStatusApproved,
				model.FlowInstanceStatusRejected,
				model.FlowInstanceStatusClosed,
			}).
			Order("id asc").
			Limit(writebackReconcileBatch).
			Find(&batch).Error; err != nil {
			return repaired, err
		}
		for i := range batch {
			inst := batch[i]
			lastID = inst.ID
			for _, event := range expectedWritebackEvents(inst.Status) {
				wb := model.FlowWriteback{
					InstanceID: inst.ID,
					EntityID:   inst.EntityID,
					RecordID:   inst.RecordID,
					Event:      event,
					Version:    inst.Version,
					Status:     inst.Status,
				}
				res := db.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "instance_id"}, {Name: "event"}, {Name: "version"}},
					DoNothing: true,
				}).Create(&wb)
				if res.Error != nil {
					return repaired, res.Error
				}
				if res.RowsAffected > 0 {
					repaired++
				}
			}
		}
		if len(batch) < writebackReconcileBatch {
			break
		}
	}
	return repaired, nil
}

// StartBackground 启动流程后台周期任务（超时扫描 + 回写对账），interval<=0 时默认 60 秒。
func StartBackground(db *gorm.DB, interval time.Duration) {
	interval = normalizeBackgroundInterval(interval)
	go func() {
		runBackgroundCycle(db, time.Now())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			runBackgroundCycle(db, time.Now())
		}
	}()
}

func normalizeBackgroundInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return defaultBackgroundInterval
	}
	return interval
}

func runBackgroundCycle(db *gorm.DB, now time.Time) {
	if _, err := ScanTimeoutTasks(db, now); err != nil {
		log.Printf("flow worker: scan timeout tasks failed: %v", err)
	}
	if _, err := ProcessFlowNodeExecutions(db, now, 100); err != nil {
		log.Printf("flow worker: process node executions failed: %v", err)
	}
	if _, err := ReconcileWritebacks(db); err != nil {
		log.Printf("flow worker: reconcile writebacks failed: %v", err)
	}
}
