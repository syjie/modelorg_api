package automation

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/external"
	"modelorg-api/internal/service/support"
	"modelorg-api/internal/service/system"
	"modelorg-api/internal/service/workflow"
)

const (
	runLeaseDuration  = time.Minute
	defaultRunBatch   = 20
	maxActionAttempts = 3
)

var (
	errRunInvalidated    = errors.New("自动化运行已失效")
	errRunLeaseLost      = errors.New("自动化运行租约已丢失")
	errActionAlreadyDone = errors.New("自动化动作已处理")
	errActionUncertain   = errors.New("自动化动作结果不确定")
	errRunPaused         = errors.New("自动化运行需暂停")
)

// ProcessDue 领取并执行到期的自动化运行，返回本次处理的运行数量。
func ProcessDue(db *gorm.DB, now time.Time, limit int) (int, error) {
	if db == nil {
		return 0, errors.New("自动化执行器未初始化")
	}
	if limit <= 0 {
		limit = defaultRunBatch
	}
	runs, err := claimDueRuns(db, now, limit)
	if err != nil {
		return 0, err
	}
	processed := 0
	for index := range runs {
		if runErr := executeRun(db, runs[index], now); runErr != nil {
			return processed, fmt.Errorf("执行自动化运行 #%d 失败：%w", runs[index].ID, runErr)
		}
		processed++
	}
	return processed, nil
}

func claimDueRuns(db *gorm.DB, now time.Time, limit int) ([]model.EntityAutomationRun, error) {
	var runs []model.EntityAutomationRun
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where(
				"((status IN ? AND (next_run_time IS NULL OR next_run_time <= ?) AND (lease_until IS NULL OR lease_until < ?)) OR (status = ? AND lease_until IS NOT NULL AND lease_until < ?))",
				[]string{model.AutomationRunStatusPending, model.AutomationRunStatusRetrying},
				now, now,
				model.AutomationRunStatusRunning, now,
			).
			Order("id asc").Limit(limit).Find(&runs).Error; err != nil {
			return err
		}
		lease := now.Add(runLeaseDuration)
		claimed := make([]model.EntityAutomationRun, 0, len(runs))
		for index := range runs {
			candidate := &runs[index]
			if candidate.Status == model.AutomationRunStatusRunning {
				handled, err := recoverExpiredRun(tx, candidate, now)
				if err != nil {
					return err
				}
				if handled {
					continue
				}
			}
			if err := tx.Model(&model.EntityAutomationRun{}).Where("id = ?", candidate.ID).
				Updates(map[string]any{
					"status":      model.AutomationRunStatusRunning,
					"lease_until": lease,
					"attempts":    gorm.Expr("attempts + 1"),
				}).Error; err != nil {
				return err
			}
			candidate.Status = model.AutomationRunStatusRunning
			candidate.LeaseUntil = &lease
			candidate.Attempts++
			claimed = append(claimed, *candidate)
		}
		runs = claimed
		return nil
	})
	return runs, err
}

// recoverExpiredRun 处理执行租约已过期的运行。数据库动作事务可安全重入；
// 第一个尚未结算的外部动作可能已经产生副作用，因此必须先转为不确定并暂停。
func recoverExpiredRun(tx *gorm.DB, run *model.EntityAutomationRun, now time.Time) (bool, error) {
	var actions []model.EntityAutomationRunAction
	if err := tx.Where("run_id = ?", run.ID).Order("seq asc").Find(&actions).Error; err != nil {
		return false, err
	}
	for index := range actions {
		action := &actions[index]
		if action.Status == model.AutomationActionStatusUncertain {
			return true, finishRun(
				tx, *run, model.AutomationRunStatusPaused,
				fmt.Sprintf("第 %d 个动作结果不确定，请对账并人工确认后重试", action.Seq), now,
			)
		}
		if action.Status == model.AutomationActionStatusCompleted ||
			action.Status == model.AutomationActionStatusSkipped ||
			action.Status == model.AutomationActionStatusFailed {
			continue
		}
		if action.ActionType != model.AutomationActionCallConnection {
			return false, nil
		}
		reason := fmt.Errorf("第 %d 个外部动作因执行租约中断，无法确认是否已执行，请对账后人工确认", action.Seq)
		if err := tx.Model(&model.EntityAutomationRunAction{}).
			Where("id = ? AND status IN ?", action.ID, []string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusRunning,
			}).
			Updates(map[string]any{
				"status":        model.AutomationActionStatusUncertain,
				"error_summary": reason.Error(),
				"lease_until":   nil,
				"finish_time":   now,
			}).Error; err != nil {
			return false, err
		}
		return true, finishRun(tx, *run, model.AutomationRunStatusPaused, reason.Error(), now)
	}
	return false, nil
}

func executeRun(db *gorm.DB, run model.EntityAutomationRun, now time.Time) error {
	var automation model.EntityAutomation
	if err := db.First(&automation, run.AutomationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return finishRun(db, run, model.AutomationRunStatusCanceled, "自动化不存在", now)
		}
		return err
	}
	if !automation.Enabled {
		return finishRun(db, run, model.AutomationRunStatusCanceled, "自动化已停用，计划已取消", now)
	}
	if automation.Version != run.AutomationVersion {
		return finishRun(db, run, model.AutomationRunStatusCanceled, "自动化已更新，旧版本计划已取消", now)
	}
	var user model.User
	if err := db.First(&user, automation.RunAsUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return finishRun(db, run, model.AutomationRunStatusPaused, "执行身份不存在，已暂停", now)
		}
		return err
	}
	if user.Status != model.UserStatusEnabled {
		return finishRun(db, run, model.AutomationRunStatusPaused, "执行身份已停用，请启用后重试", now)
	}
	identity := Identity{UID: user.ID, DeptID: user.DeptID, IsSuper: user.IsSuper}
	if err := system.CheckRuntimeEntityAccess(db, system.Actor{
		UID: identity.UID, IsSuper: identity.IsSuper,
	}, automation.EntityID); err != nil {
		return finishRun(db, run, model.AutomationRunStatusPaused, "执行身份无权访问来源实体："+err.Error(), now)
	}
	detail, err := entity.GetEntity(db, automation.EntityID)
	if err != nil {
		if errors.Is(err, entity.ErrEntityNotFound) {
			return finishRun(db, run, model.AutomationRunStatusCanceled, "实体不存在", now)
		}
		return err
	}
	row, err := entity.GetRecord(db, detail.Entity, detail.Fields, detail.Relations, run.RecordID, identity.UID, identity.DeptID, identity.IsSuper)
	if err != nil {
		if errors.Is(err, entity.ErrRecordNotFound) {
			return finishRun(db, run, model.AutomationRunStatusCanceled, "来源记录不存在", now)
		}
		return finishRun(db, run, model.AutomationRunStatusPaused, "执行身份无权读取来源记录："+err.Error(), now)
	}
	if automation.TriggerType == "date_reached" {
		field := textValue(automation.TriggerJSON["field"])
		readable, err := scheduledAutomationFieldReadable(db, detail, identity, field)
		if err != nil {
			return err
		}
		if !readable {
			return finishRun(db, run, model.AutomationRunStatusPaused, "执行身份无权读取日期触发字段，请授权后重试", now)
		}
		if !sameScheduledValue(
			row, field, run.ScheduledFor, automationFieldType(detail.Fields, field),
		) {
			return finishRun(db, run, model.AutomationRunStatusCanceled, "日期已调整，原计划失效", now)
		}
	}
	matched, err := ConditionMatched(&automation, row)
	if err != nil {
		return finishRun(db, run, model.AutomationRunStatusFailed, err.Error(), now)
	}
	if !matched {
		err := db.Transaction(func(tx *gorm.DB) error {
			updated, err := updateClaimedRun(tx, run, map[string]any{
				"status":            model.AutomationRunStatusSkipped,
				"condition_matched": false,
				"error_summary":     "",
				"lease_until":       nil,
				"finish_time":       now,
			})
			if err != nil || !updated {
				return err
			}
			return tx.Model(&model.EntityAutomationRunAction{}).
				Where("run_id = ? AND status = ?", run.ID, model.AutomationActionStatusPending).
				Updates(map[string]any{"status": model.AutomationActionStatusSkipped, "finish_time": now}).Error
		})
		if err != nil {
			return err
		}
		return nil
	}
	if updated, err := updateClaimedRun(db, run, map[string]any{"condition_matched": true}); err != nil {
		return err
	} else if !updated {
		return nil
	}
	var actions []model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).Order("seq asc").Find(&actions).Error; err != nil {
		return err
	}
	if len(actions) == 0 {
		return finishRun(db, run, model.AutomationRunStatusCompleted, "", now)
	}
	for index := range actions {
		action := &actions[index]
		if action.Status == model.AutomationActionStatusUncertain {
			return finishRun(
				db, run, model.AutomationRunStatusPaused,
				fmt.Sprintf("第 %d 个动作结果不确定，请对账并人工确认后重试", action.Seq), now,
			)
		}
	}
	for _, action := range actions {
		if action.ActionType != model.AutomationActionCallConnection ||
			action.Status != model.AutomationActionStatusRunning {
			continue
		}
		reason := fmt.Sprintf("第 %d 个外部动作已登记在途尝试但未结算，请对账后人工确认", action.Seq)
		updated, status, err := updateActionForClaimedRun(
			db, run, action.ID,
			[]string{model.AutomationActionStatusRunning},
			map[string]any{
				"status":        model.AutomationActionStatusUncertain,
				"error_summary": reason,
				"lease_until":   nil,
				"finish_time":   now,
			},
		)
		if errors.Is(err, errRunLeaseLost) {
			return nil
		}
		if err != nil {
			return finishRun(
				db, run, model.AutomationRunStatusPaused,
				reason+"；结果状态登记失败："+err.Error(), now,
			)
		}
		if !updated && (status == model.AutomationActionStatusCompleted ||
			status == model.AutomationActionStatusSkipped) {
			continue
		}
		return finishRun(db, run, model.AutomationRunStatusPaused, reason, now)
	}
	failures := make([]string, 0)
	for index := range actions {
		action := &actions[index]
		if action.Status == model.AutomationActionStatusCompleted || action.Status == model.AutomationActionStatusSkipped {
			continue
		}
		if action.Status == model.AutomationActionStatusFailed {
			switch automation.FailurePolicy {
			case "continue":
				failures = append(failures, fmt.Sprintf("第 %d 个动作失败：%s", action.Seq, action.ErrorSummary))
				continue
			case "retry":
				if action.Attempts >= maxActionAttempts {
					return finishRun(
						db, run, model.AutomationRunStatusPaused,
						fmt.Sprintf("第 %d 个动作已达到最大重试次数", action.Seq), now,
					)
				}
			default:
				message := fmt.Sprintf("第 %d 个动作失败：%s", action.Seq, action.ErrorSummary)
				return finishRun(db, run, model.AutomationRunStatusPaused, message, now)
			}
		}
		actionErr, uncertain := runAction(
			db, run, &automation, identity, detail, action, now,
		)
		if actionErr == nil {
			continue
		}
		if errors.Is(actionErr, errRunLeaseLost) {
			return nil
		}
		if errors.Is(actionErr, errRunPaused) {
			return finishRun(db, run, model.AutomationRunStatusPaused, actionErr.Error(), now)
		}
		if errors.Is(actionErr, errRunInvalidated) {
			return finishRun(db, run, model.AutomationRunStatusCanceled, actionErr.Error(), now)
		}
		if errors.Is(actionErr, errActionUncertain) {
			return finishRun(db, run, model.AutomationRunStatusPaused, actionErr.Error(), now)
		}
		var currentAction model.EntityAutomationRunAction
		if err := db.First(&currentAction, action.ID).Error; err != nil {
			if uncertain {
				return finishRun(
					db, run, model.AutomationRunStatusPaused,
					fmt.Sprintf("第 %d 个动作结果不确定且状态读取失败：%v", action.Seq, err), now,
				)
			}
			return err
		}
		if currentAction.Status == model.AutomationActionStatusCompleted ||
			currentAction.Status == model.AutomationActionStatusSkipped {
			continue
		}
		if currentAction.Status == model.AutomationActionStatusUncertain || uncertain {
			if currentAction.Status != model.AutomationActionStatusUncertain {
				updated, status, err := updateActionForClaimedRun(
					db, run, action.ID,
					[]string{
						model.AutomationActionStatusPending,
						model.AutomationActionStatusFailed,
						model.AutomationActionStatusRunning,
					},
					map[string]any{
						"status":        model.AutomationActionStatusUncertain,
						"error_summary": actionErr.Error(),
						"lease_until":   nil,
						"finish_time":   now,
					},
				)
				if errors.Is(err, errRunLeaseLost) {
					return nil
				}
				if err != nil {
					if uncertain {
						return finishRun(
							db, run, model.AutomationRunStatusPaused,
							fmt.Sprintf("第 %d 个动作结果不确定且状态登记失败：%v", action.Seq, err), now,
						)
					}
					return err
				}
				if !updated {
					if status == model.AutomationActionStatusCompleted ||
						status == model.AutomationActionStatusSkipped {
						continue
					}
					if status != model.AutomationActionStatusUncertain {
						return fmt.Errorf("第 %d 个动作状态 %s 不允许登记不确定结果", action.Seq, status)
					}
				}
			}
			return finishRun(
				db, run, model.AutomationRunStatusPaused,
				fmt.Sprintf("第 %d 个动作结果不确定，请对账并人工确认后重试", action.Seq), now,
			)
		}
		attemptsValue := any(action.Attempts)
		if action.ActionType != model.AutomationActionCallConnection {
			attemptsValue = gorm.Expr("attempts + 1")
		}
		updated, status, err := updateActionForClaimedRun(
			db, run, action.ID,
			[]string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusFailed,
				model.AutomationActionStatusRunning,
			},
			map[string]any{
				"status":        model.AutomationActionStatusFailed,
				"attempts":      attemptsValue,
				"error_summary": actionErr.Error(),
				"lease_until":   nil,
				"finish_time":   now,
			},
		)
		if errors.Is(err, errRunLeaseLost) {
			return nil
		}
		if err != nil {
			return err
		}
		if !updated {
			if status == model.AutomationActionStatusCompleted ||
				status == model.AutomationActionStatusSkipped {
				continue
			}
			if status == model.AutomationActionStatusUncertain {
				return finishRun(
					db, run, model.AutomationRunStatusPaused,
					fmt.Sprintf("第 %d 个动作结果不确定，请对账并人工确认后重试", action.Seq), now,
				)
			}
			return fmt.Errorf("第 %d 个动作状态 %s 不允许登记失败", action.Seq, status)
		}
		switch automation.FailurePolicy {
		case "continue":
			failures = append(failures, fmt.Sprintf("第 %d 个动作失败：%s", action.Seq, actionErr.Error()))
			continue
		case "retry":
			if action.Attempts < maxActionAttempts && !uncertain {
				next := now.Add(time.Duration(action.Attempts) * 30 * time.Second)
				updated, err := updateClaimedRun(db, run, map[string]any{
					"status":        model.AutomationRunStatusRetrying,
					"error_summary": actionErr.Error(),
					"next_run_time": next,
					"lease_until":   nil,
				})
				if err != nil || !updated {
					return err
				}
				return nil
			}
			fallthrough
		default:
			message := fmt.Sprintf("第 %d 个动作失败：%s", action.Seq, actionErr.Error())
			if uncertain {
				message = fmt.Sprintf("第 %d 个动作结果不确定，请人工确认后重试", action.Seq)
			}
			return finishRun(db, run, model.AutomationRunStatusPaused, message, now)
		}
	}
	if len(failures) > 0 {
		return finishRun(db, run, model.AutomationRunStatusFailed, strings.Join(failures, "；"), now)
	}
	return finishRun(db, run, model.AutomationRunStatusCompleted, "", now)
}

// runAction 执行单个动作；返回 non-nil 表示动作失败，uncertain 表示外部结果不确定。
func runAction(
	db *gorm.DB,
	run model.EntityAutomationRun,
	automation *model.EntityAutomation,
	identity Identity,
	source *entity.EntityDetail,
	action *model.EntityAutomationRunAction,
	now time.Time,
) (error, bool) {
	attemptRecorded := false
	if action.ActionType == model.AutomationActionCallConnection {
		if err := recordAutomationActionAttempt(db, run, action.ID, now); err != nil {
			if errors.Is(err, errActionAlreadyDone) {
				return nil, false
			}
			if errors.Is(err, errActionUncertain) {
				return errActionUncertain, false
			}
			action.Attempts++
			return err, false
		}
		action.Attempts++
		attemptRecorded = true
	}
	var actionErr error
	var uncertain bool
	commitReady := false
	externalAttempted := false
	var resolvedTargetEntityID, resolvedTargetRecordID int64
	err := db.Transaction(func(tx *gorm.DB) error {
		var currentAutomation model.EntityAutomation
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			First(&currentAutomation, run.AutomationID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：自动化不存在", errRunInvalidated)
			}
			return err
		}
		if !currentAutomation.Enabled {
			return fmt.Errorf("%w：自动化已停用，计划已取消", errRunInvalidated)
		}
		if currentAutomation.Version != run.AutomationVersion ||
			currentAutomation.Version != automation.Version {
			return fmt.Errorf("%w：自动化已更新，旧版本计划已取消", errRunInvalidated)
		}
		if currentAutomation.TriggerType == "date_reached" {
			var lockedID int64
			err := tx.Table(entity.EntityTableName(source.Entity.APIName)).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id").
				Where("id = ? AND is_deleted = 0", run.RecordID).
				Take(&lockedID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：来源记录不存在", errRunInvalidated)
			}
			if err != nil {
				return err
			}
		}
		var currentRun model.EntityAutomationRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&currentRun, run.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：计划已取消", errRunInvalidated)
			}
			return err
		}
		if currentRun.Attempts != run.Attempts {
			return errRunLeaseLost
		}
		if currentRun.Status != model.AutomationRunStatusRunning &&
			currentRun.Status != model.AutomationRunStatusRetrying {
			summary := currentRun.ErrorSummary
			if strings.TrimSpace(summary) == "" {
				summary = "计划已取消"
			}
			return fmt.Errorf("%w：%s", errRunInvalidated, summary)
		}
		var currentUser model.User
		if err := tx.Select("id", "dept_id", "is_super", "status").
			First(&currentUser, identity.UID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：执行身份不存在", errRunPaused)
			}
			return err
		}
		if currentUser.Status != model.UserStatusEnabled {
			return fmt.Errorf("%w：执行身份已停用，请启用后重试", errRunPaused)
		}
		currentIdentity := Identity{
			UID:     currentUser.ID,
			DeptID:  currentUser.DeptID,
			IsSuper: currentUser.IsSuper,
		}
		if err := system.CheckRuntimeEntityAccess(tx, system.Actor{
			UID:     currentIdentity.UID,
			IsSuper: currentIdentity.IsSuper,
		}, source.Entity.ID); err != nil {
			if errors.Is(err, system.ErrRuntimeForbidden) {
				return fmt.Errorf("%w：执行身份已无权访问来源实体", errRunPaused)
			}
			return err
		}
		var currentAction model.EntityAutomationRunAction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&currentAction, action.ID).Error; err != nil {
			return err
		}
		if currentAction.Status == model.AutomationActionStatusCompleted ||
			currentAction.Status == model.AutomationActionStatusSkipped {
			return errActionAlreadyDone
		}
		if currentAction.Status == model.AutomationActionStatusUncertain {
			return errActionUncertain
		}
		row, err := entity.GetRecord(
			tx, source.Entity, source.Fields, source.Relations, run.RecordID,
			currentIdentity.UID, currentIdentity.DeptID, currentIdentity.IsSuper,
		)
		if err != nil {
			if errors.Is(err, entity.ErrRecordNotFound) {
				return fmt.Errorf("%w：来源记录不存在", errRunInvalidated)
			}
			return err
		}
		if currentAutomation.TriggerType == "date_reached" {
			field := textValue(currentAutomation.TriggerJSON["field"])
			readable, err := scheduledAutomationFieldReadable(tx, source, currentIdentity, field)
			if err != nil {
				return err
			}
			if !readable {
				return fmt.Errorf("%w：执行身份无权读取日期触发字段，请授权后重试", errRunPaused)
			}
			if !sameScheduledValue(
				row, field, run.ScheduledFor, automationFieldType(source.Fields, field),
			) {
				return fmt.Errorf("%w：日期已调整，原计划失效", errRunInvalidated)
			}
		}
		config, err := entity.DecodeAutomationActionConfig(map[string]any(currentAction.ConfigJSON))
		if err != nil {
			return err
		}
		attemptUpdates := map[string]any{
			"status":      model.AutomationActionStatusRunning,
			"lease_until": now.Add(runLeaseDuration),
		}
		if !attemptRecorded {
			attemptUpdates["attempts"] = gorm.Expr("attempts + 1")
		}
		res := tx.Model(&model.EntityAutomationRunAction{}).
			Where("id = ? AND status IN ?", action.ID, []string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusFailed,
				model.AutomationActionStatusRunning,
			}).
			Updates(attemptUpdates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			var settled model.EntityAutomationRunAction
			if err := tx.First(&settled, action.ID).Error; err != nil {
				return err
			}
			if settled.Status == model.AutomationActionStatusCompleted ||
				settled.Status == model.AutomationActionStatusSkipped {
				return errActionAlreadyDone
			}
			if settled.Status == model.AutomationActionStatusUncertain {
				return errActionUncertain
			}
			return fmt.Errorf("动作状态 %s 不允许执行", settled.Status)
		}
		values, _, resolveErr := ResolveMappings(config, row, currentIdentity)
		if resolveErr != nil {
			return resolveErr
		}
		switch action.ActionType {
		case model.AutomationActionCreateRecord:
			actionErr = runCreateRecordAction(tx, run, currentIdentity, config, values, action.ID, now)
		case model.AutomationActionUpdateRecord:
			targetRecordID, targetErr := resolveAutomationUpdateTarget(
				currentAction.TargetRecordID, currentAction.TargetLocked, run, config, row,
			)
			if targetErr != nil {
				actionErr = targetErr
				break
			}
			resolvedTargetEntityID = config.TargetEntityID
			resolvedTargetRecordID = targetRecordID
			actionErr = runUpdateRecordAction(
				tx, run, currentIdentity, config, values, targetRecordID, action.ID, now,
			)
		case model.AutomationActionSendMessage:
			actionErr = runSendMessageAction(tx, run, automation.Name, currentIdentity, values, action.ID, now)
		case model.AutomationActionStartFlow:
			actionErr = runStartFlowAction(tx, run, currentIdentity, config, values, action.ID, action.IdempotencyKey, now)
		case model.AutomationActionCallConnection:
			actionErr, uncertain = runCallConnectionAction(
				tx, currentIdentity, config, values, action.ID, action.IdempotencyKey, now, &externalAttempted,
			)
		default:
			actionErr = fmt.Errorf("动作类型 %s 不受支持", action.ActionType)
		}
		if uncertain {
			commitReady = true
			return nil
		}
		commitReady = actionErr == nil
		return actionErr
	})
	if err != nil {
		if attemptRecorded && !externalAttempted {
			restoreErr := restoreAutomationActionAttempt(
				db, run.ID, action.ID, action.Attempts,
				action.Status, action.Attempts-1, action.LeaseUntil,
			)
			if restoreErr != nil {
				return fmt.Errorf("%w；未执行外部请求的状态回退失败：%v", err, restoreErr), false
			}
			action.Attempts--
		}
		if resolvedTargetEntityID > 0 && resolvedTargetRecordID > 0 {
			if targetErr := db.Model(&model.EntityAutomationRunAction{}).
				Where("id = ?", action.ID).
				Updates(map[string]any{
					"target_entity_id": resolvedTargetEntityID,
					"target_record_id": resolvedTargetRecordID,
				}).Error; targetErr != nil {
				return fmt.Errorf("%w；目标记录登记失败：%v", err, targetErr), uncertain
			}
		}
		if errors.Is(err, errActionAlreadyDone) {
			return nil, false
		}
		if errors.Is(err, errActionUncertain) {
			return errActionUncertain, false
		}
		if errors.Is(err, errRunInvalidated) {
			return err, false
		}
		if commitReady && externalAttempted {
			reason := fmt.Errorf("外部请求结果不确定，请对账后人工确认：%w", err)
			updated, status, markErr := updateActionForClaimedRun(
				db, run, action.ID,
				[]string{
					model.AutomationActionStatusPending,
					model.AutomationActionStatusFailed,
					model.AutomationActionStatusRunning,
				},
				map[string]any{
					"status":        model.AutomationActionStatusUncertain,
					"error_summary": reason.Error(),
					"lease_until":   nil,
					"finish_time":   now,
				},
			)
			if markErr != nil {
				if !attemptRecorded {
					action.Attempts++
				}
				if errors.Is(markErr, errRunLeaseLost) {
					return errRunLeaseLost, true
				}
				return fmt.Errorf("%w：%s；结果状态登记失败：%v", errActionUncertain, reason.Error(), markErr), true
			}
			if !attemptRecorded {
				action.Attempts++
			}
			if !updated {
				switch status {
				case model.AutomationActionStatusCompleted, model.AutomationActionStatusSkipped:
					return nil, false
				case model.AutomationActionStatusUncertain:
					return errActionUncertain, false
				default:
					return fmt.Errorf(
						"%w：%s；动作状态 %s 不允许登记不确定结果",
						errActionUncertain, reason.Error(), status,
					), true
				}
			}
			return reason, true
		}
		if !attemptRecorded {
			action.Attempts++
		}
		return err, uncertain
	}
	if !attemptRecorded {
		action.Attempts++
	}
	return actionErr, uncertain
}

func recordAutomationActionAttempt(
	db *gorm.DB,
	run model.EntityAutomationRun,
	actionID int64,
	now time.Time,
) error {
	updated, status, err := updateActionForClaimedRun(
		db, run, actionID,
		[]string{
			model.AutomationActionStatusPending,
			model.AutomationActionStatusFailed,
			model.AutomationActionStatusRunning,
		},
		map[string]any{
			"status":      model.AutomationActionStatusRunning,
			"attempts":    gorm.Expr("attempts + 1"),
			"lease_until": now.Add(runLeaseDuration),
		},
	)
	if err != nil {
		return err
	}
	if updated {
		return nil
	}
	switch status {
	case model.AutomationActionStatusCompleted, model.AutomationActionStatusSkipped:
		return errActionAlreadyDone
	case model.AutomationActionStatusUncertain:
		return errActionUncertain
	default:
		return fmt.Errorf("动作状态 %s 不允许执行", status)
	}
}

func runCreateRecordAction(
	db *gorm.DB,
	run model.EntityAutomationRun,
	identity Identity,
	config entity.AutomationActionConfig,
	values map[string]any,
	actionID int64,
	now time.Time,
) error {
	target, err := entity.GetEntity(db, config.TargetEntityID)
	if err != nil {
		return fmt.Errorf("目标实体不存在")
	}
	if target.Entity.Status == model.EntityStatusDraft {
		return fmt.Errorf("目标实体尚未发布")
	}
	if err := system.CheckRuntimeEntityAccess(db, system.Actor{
		UID: identity.UID, IsSuper: identity.IsSuper,
	}, target.Entity.ID); err != nil {
		return fmt.Errorf("执行身份无权创建目标实体记录：%w", err)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		contextTx := entity.WithAutomationContext(tx, entity.AutomationTriggerContext{
			Depth:       run.TriggerDepth + 1,
			ParentRunID: run.ID,
			Chain:       run.TriggerChain,
			ActorUID:    identity.UID,
		})
		createdID, createErr := entity.CreateRecord(contextTx, target.Entity, target.Fields, identity.UID, identity.DeptID, identity.IsSuper, values)
		if createErr != nil {
			return createErr
		}
		return markActionCompleted(tx, actionID, config.TargetEntityID, createdID, fmt.Sprintf("已创建记录 #%d", createdID), now)
	})
}

func runUpdateRecordAction(
	db *gorm.DB,
	run model.EntityAutomationRun,
	identity Identity,
	config entity.AutomationActionConfig,
	values map[string]any,
	targetRecordID int64,
	actionID int64,
	now time.Time,
) error {
	target, err := entity.GetEntity(db, config.TargetEntityID)
	if err != nil {
		return fmt.Errorf("目标实体不存在")
	}
	if target.Entity.Status == model.EntityStatusDraft {
		return fmt.Errorf("目标实体尚未发布")
	}
	if targetRecordID <= 0 {
		return fmt.Errorf("目标记录为空或无法定位")
	}
	if err := system.CheckRuntimeEntityAccess(db, system.Actor{
		UID: identity.UID, IsSuper: identity.IsSuper,
	}, target.Entity.ID); err != nil {
		return fmt.Errorf("执行身份无权更新目标实体记录：%w", err)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		contextTx := entity.WithAutomationContext(tx, entity.AutomationTriggerContext{
			Depth:       run.TriggerDepth + 1,
			ParentRunID: run.ID,
			Chain:       run.TriggerChain,
			ActorUID:    identity.UID,
		})
		if updateErr := entity.UpdateRecordByAutomation(contextTx, target.Entity, target.Fields, identity.UID, identity.DeptID, identity.IsSuper, targetRecordID, values); updateErr != nil {
			return updateErr
		}
		return markActionCompleted(tx, actionID, config.TargetEntityID, targetRecordID, fmt.Sprintf("已更新记录 #%d", targetRecordID), now)
	})
}

func resolveAutomationUpdateTarget(
	persistedRecordID int64,
	targetLocked bool,
	run model.EntityAutomationRun,
	config entity.AutomationActionConfig,
	row map[string]any,
) (int64, error) {
	recordRef := strings.TrimSpace(config.RecordRef)
	if recordRef == "" || recordRef == "current" {
		if config.TargetEntityID != run.EntityID {
			return 0, fmt.Errorf("更新其他实体的记录必须通过字段定位目标记录")
		}
		if persistedRecordID > 0 && persistedRecordID != run.RecordID {
			return 0, fmt.Errorf("目标记录快照与动作配置不一致")
		}
		if targetLocked && persistedRecordID <= 0 {
			return 0, fmt.Errorf("目标记录为空或无法定位")
		}
		return run.RecordID, nil
	}
	if strings.HasPrefix(recordRef, "id:") {
		parsed, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64)
		if err != nil || parsed <= 0 {
			return 0, fmt.Errorf("目标记录 ID 无效")
		}
		if persistedRecordID > 0 && persistedRecordID != parsed {
			return 0, fmt.Errorf("目标记录快照与动作配置不一致")
		}
		if targetLocked && persistedRecordID <= 0 {
			return 0, fmt.Errorf("目标记录为空或无法定位")
		}
		return parsed, nil
	}
	if !strings.HasPrefix(recordRef, "field:") {
		return 0, fmt.Errorf("记录定位方式不受支持")
	}
	if persistedRecordID > 0 {
		return persistedRecordID, nil
	}
	if targetLocked {
		return 0, fmt.Errorf("目标记录为空或无法定位")
	}
	return resolveAutomationRecordRef(recordRef, row)
}

func runSendMessageAction(
	db *gorm.DB,
	run model.EntityAutomationRun,
	automationName string,
	identity Identity,
	values map[string]any,
	actionID int64,
	now time.Time,
) error {
	rawReceiver, exists := values["receiver"]
	receiverID, ok := toInt64(rawReceiver)
	if !exists || !ok || receiverID <= 0 {
		return fmt.Errorf("站内消息接收人无效")
	}
	title := "自动化消息 · " + automationName
	if value, has := values["title"]; has && !emptyValue(value) {
		title = textValue(value)
	}
	content := "自动化「" + automationName + "」已触发"
	if value, has := values["content"]; has && !emptyValue(value) {
		content = textValue(value)
	}
	messageIDs, err := support.SendMessage(db, identity.UID, identity.DeptID, identity.IsSuper, support.SendMessageInput{
		Title: title, Content: content, Type: model.MessageTypeSystem,
		ReceiverUIDs: []int64{receiverID}, BizType: "entity_automation", BizID: run.ID,
	})
	if err != nil {
		return err
	}
	messageID := int64(0)
	if len(messageIDs) > 0 {
		messageID = messageIDs[0]
	}
	return markActionCompleted(db, actionID, 0, messageID, "已发送站内消息", now)
}

func runStartFlowAction(
	db *gorm.DB,
	run model.EntityAutomationRun,
	identity Identity,
	config entity.AutomationActionConfig,
	values map[string]any,
	actionID int64,
	idempotencyKey string,
	now time.Time,
) error {
	var flow model.FlowDefinition
	if err := db.First(&flow, config.FlowID).Error; err != nil {
		return fmt.Errorf("流程不存在")
	}
	if flow.Status != model.FlowStatusPublished {
		return fmt.Errorf("流程尚未发布")
	}
	input := workflow.CreateInstanceInput{RequestID: idempotencyKey}
	if flow.EntityID == run.EntityID {
		input.RecordID = run.RecordID
	} else {
		if len(values) == 0 {
			return fmt.Errorf("发起流程缺少字段映射")
		}
		input.Data = values
	}
	return db.Transaction(func(tx *gorm.DB) error {
		contextTx := entity.WithAutomationContext(tx, entity.AutomationTriggerContext{
			Depth:       run.TriggerDepth + 1,
			ParentRunID: run.ID,
			Chain:       run.TriggerChain,
			ActorUID:    identity.UID,
		})
		detail, createErr := workflow.CreateInstance(contextTx,
			workflow.Actor{UID: identity.UID, DeptID: identity.DeptID, IsSuper: identity.IsSuper},
			config.FlowID, input)
		if createErr != nil {
			return createErr
		}
		return markActionCompleted(tx, actionID, 0, detail.Instance.ID, fmt.Sprintf("已发起流程实例 #%d", detail.Instance.ID), now)
	})
}

func runCallConnectionAction(
	db *gorm.DB,
	identity Identity,
	config entity.AutomationActionConfig,
	values map[string]any,
	actionID int64,
	idempotencyKey string,
	now time.Time,
	attempted *bool,
) (error, bool) {
	var operation model.ExternalOperation
	var status int
	var callErr error
	called := false
	txErr := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			First(&operation, config.OperationID).Error; err != nil {
			return fmt.Errorf("外部操作不存在")
		}
		called = true
		status, _, callErr = external.CallWithIdempotencyKey(context.Background(), tx, external.Actor{
			UID: identity.UID, IsSuper: identity.IsSuper,
		}, config.ConnectionID, config.OperationID, values, idempotencyKey)
		*attempted = callErr == nil || !errors.Is(callErr, external.ErrNotSent)
		if callErr != nil {
			return nil
		}
		return tx.Model(&model.EntityAutomationRunAction{}).Where("id = ?", actionID).Updates(map[string]any{
			"status":         model.AutomationActionStatusCompleted,
			"result_summary": fmt.Sprintf("外部调用成功 HTTP %d", status),
			"error_summary":  "",
			"lease_until":    nil,
			"finish_time":    now,
		}).Error
	})
	if txErr != nil && !called {
		return txErr, false
	}
	if txErr != nil && callErr == nil {
		if !operation.Idempotent {
			reason := fmt.Errorf("外部请求已成功但执行结果落库失败：%w", txErr)
			if err := markActionUncertain(db, actionID, reason, now); err != nil {
				return fmt.Errorf("%w：%v；结果状态登记失败：%v", errActionUncertain, reason, err), true
			}
			return fmt.Errorf("%w：%v", errActionUncertain, reason), true
		}
		return txErr, false
	}
	if callErr != nil {
		uncertain := errors.Is(callErr, external.ErrUncertain)
		if uncertain && !operation.Idempotent {
			reason := fmt.Errorf("外部结果不确定，请对账后人工确认：%v", callErr)
			if err := markActionUncertain(db, actionID, reason, now); err != nil {
				return fmt.Errorf("%w：%v；结果状态登记失败：%v", errActionUncertain, reason, err), true
			}
			return fmt.Errorf("%w：%v", errActionUncertain, reason), true
		}
		return callErr, uncertain
	}
	return nil, false
}

func resolveAutomationRecordRef(recordRef string, row map[string]any) (int64, error) {
	recordRef = strings.TrimSpace(recordRef)
	if strings.HasPrefix(recordRef, "id:") {
		parsed, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64)
		if err != nil || parsed <= 0 {
			return 0, fmt.Errorf("目标记录 ID 无效")
		}
		return parsed, nil
	}
	if !strings.HasPrefix(recordRef, "field:") {
		return 0, fmt.Errorf("记录定位方式不受支持")
	}
	field := strings.TrimSpace(strings.TrimPrefix(recordRef, "field:"))
	if field == "" {
		return 0, fmt.Errorf("记录定位字段不能为空")
	}
	raw, exists := row[field]
	if !exists {
		raw, exists = row[field+"_id"]
	}
	parsed, ok := toInt64(raw)
	if !exists || !ok || parsed <= 0 {
		return 0, fmt.Errorf("目标记录为空或无法定位")
	}
	return parsed, nil
}

func markActionCompleted(tx *gorm.DB, actionID, targetEntityID, targetRecordID int64, summary string, now time.Time) error {
	return tx.Model(&model.EntityAutomationRunAction{}).Where("id = ?", actionID).Updates(map[string]any{
		"status":           model.AutomationActionStatusCompleted,
		"target_entity_id": targetEntityID,
		"target_record_id": targetRecordID,
		"result_summary":   summary,
		"error_summary":    "",
		"lease_until":      nil,
		"finish_time":      now,
	}).Error
}

func markActionUncertain(db *gorm.DB, actionID int64, cause error, now time.Time) error {
	return db.Model(&model.EntityAutomationRunAction{}).
		Where("id = ? AND status NOT IN ?", actionID, []string{
			model.AutomationActionStatusCompleted,
			model.AutomationActionStatusSkipped,
		}).
		Updates(map[string]any{
			"status":        model.AutomationActionStatusUncertain,
			"error_summary": cause.Error(),
			"lease_until":   nil,
			"finish_time":   now,
		}).Error
}

func updateActionForClaimedRun(
	db *gorm.DB,
	run model.EntityAutomationRun,
	actionID int64,
	allowedStatuses []string,
	updates map[string]any,
) (bool, string, error) {
	updated := false
	status := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		var claimed model.EntityAutomationRun
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"id = ? AND attempts = ? AND status = ?",
				run.ID, run.Attempts, model.AutomationRunStatusRunning,
			).
			Take(&claimed).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errRunLeaseLost
		}
		if err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND run_id = ?", actionID, run.ID).
			Take(&action).Error; err != nil {
			return err
		}
		status = action.Status
		allowed := false
		for _, candidate := range allowedStatuses {
			if action.Status == candidate {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil
		}
		result := tx.Model(&model.EntityAutomationRunAction{}).
			Where("id = ? AND run_id = ? AND status = ?", actionID, run.ID, action.Status).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("自动化动作 %d 状态更新冲突", actionID)
		}
		updated = true
		if nextStatus, ok := updates["status"].(string); ok {
			status = nextStatus
		}
		return nil
	})
	if err != nil {
		return false, "", err
	}
	return updated, status, nil
}

func restoreAutomationActionAttempt(
	db *gorm.DB,
	runID, actionID int64,
	claimedAttempts int,
	status string,
	attempts int,
	leaseUntil *time.Time,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var current model.EntityAutomationRunAction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND run_id = ?", actionID, runID).
			Take(&current).Error; err != nil {
			return err
		}
		if current.Status != model.AutomationActionStatusRunning ||
			current.Attempts != claimedAttempts {
			return fmt.Errorf(
				"自动化动作 %d 的未发送预登记已变化，当前状态 %s、尝试次数 %d",
				actionID, current.Status, current.Attempts,
			)
		}
		result := tx.Model(&model.EntityAutomationRunAction{}).
			Where(
				"id = ? AND run_id = ? AND status = ? AND attempts = ?",
				actionID, runID, model.AutomationActionStatusRunning, claimedAttempts,
			).
			Updates(map[string]any{
				"status":      status,
				"attempts":    attempts,
				"lease_until": leaseUntil,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("自动化动作 %d 的未发送状态回退冲突", actionID)
		}
		return nil
	})
}

func updateClaimedRun(
	db *gorm.DB,
	run model.EntityAutomationRun,
	updates map[string]any,
) (bool, error) {
	result := db.Model(&model.EntityAutomationRun{}).
		Where(
			"id = ? AND attempts = ? AND status = ?",
			run.ID, run.Attempts, model.AutomationRunStatusRunning,
		).
		Updates(updates)
	return result.RowsAffected > 0, result.Error
}

func finishRun(
	db *gorm.DB,
	run model.EntityAutomationRun,
	status, message string,
	now time.Time,
) error {
	_, err := updateClaimedRun(db, run, map[string]any{
		"status":        status,
		"error_summary": message,
		"lease_until":   nil,
		"finish_time":   now,
	})
	return err
}

func textValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

func toInt64(value any) (int64, bool) {
	number, ok := decimal.Parse(value)
	if !ok || !number.IsInt() || !number.Num().IsInt64() {
		return 0, false
	}
	return number.Num().Int64(), true
}

func sameScheduledValue(row map[string]any, field string, scheduled *time.Time, fieldType string) bool {
	if scheduled == nil || field == "" {
		return false
	}
	value, exists := row[field]
	if !exists || value == nil {
		return false
	}
	var current time.Time
	switch typed := value.(type) {
	case time.Time:
		current = typed
	case string:
		parsed, ok := parseScheduledText(typed)
		if !ok {
			return false
		}
		current = parsed
	default:
		return false
	}
	currentValue := current
	scheduledValue := *scheduled
	if fieldType == "date" {
		year, month, day := currentValue.Date()
		currentValue = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
		year, month, day = scheduledValue.Date()
		scheduledValue = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	return currentValue.Truncate(time.Second).Equal(scheduledValue.Truncate(time.Second))
}

func automationFieldType(fields []model.EntityField, field string) string {
	for _, candidate := range fields {
		if candidate.Field == field {
			return candidate.Type
		}
	}
	return ""
}

func scheduledAutomationFieldReadable(
	db *gorm.DB,
	detail *entity.EntityDetail,
	identity Identity,
	field string,
) (bool, error) {
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, identity.UID, identity.IsSuper, "can_view",
	)
	if err != nil {
		return false, err
	}
	return entity.FieldValueReadable(policy, detail.Fields, field), nil
}

func parseScheduledText(text string) (time.Time, bool) {
	text = strings.TrimSpace(text)
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999-07",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
