package automation

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"
)

// ErrAutomationRunNotFound 表示自动化运行记录不存在或不属于当前自动化。
var ErrAutomationRunNotFound = errors.New("自动化运行记录不存在")

// ErrAutomationRunNotRetryable 表示当前运行状态不允许重试。
var ErrAutomationRunNotRetryable = errors.New("当前运行状态不允许重试")

// ErrAutomationRunNeedsReconciliation 表示不确定动作必须先完成人工对账确认。
var ErrAutomationRunNeedsReconciliation = errors.New("自动化运行包含结果不确定的动作，需完成对账确认后重试")

// SimulationInput 是只读试运行的入参：可指定真实记录，或提供字段样例。
type SimulationInput struct {
	RecordID      int64          `json:"record_id"`
	Sample        map[string]any `json:"sample"`
	ChangedFields []string       `json:"changed_fields"`
}

// RetryAutomationRunInput 是安全重试入参；结果不确定时必须显式确认并填写对账说明。
type RetryAutomationRunInput struct {
	ConfirmUncertain   bool   `json:"confirm_uncertain"`
	ReconciliationNote string `json:"reconciliation_note"`
	Resolution         string `json:"resolution"`
}

// SimulationResult 是只读试运行结果；不写入任何运行记录或外部系统。
type SimulationResult struct {
	EntityID          int64            `json:"entity_id"`
	AutomationID      int64            `json:"automation_id"`
	AutomationVersion int              `json:"automation_version"`
	RecordID          int64            `json:"record_id"`
	Matched           bool             `json:"matched"`
	ChangedFields     []string         `json:"changed_fields"`
	ConditionJSON     model.JSONObject `json:"condition_json"`
	Actions           []PlannedAction  `json:"actions"`
}

// SimulateEntityAutomation 以只读方式演示条件判定与动作解析，不执行外部调用。
func SimulateEntityAutomation(
	db *gorm.DB,
	actorUID int64,
	entityID, automationID int64,
	input SimulationInput,
) (*SimulationResult, error) {
	var automation model.EntityAutomation
	if err := db.Where("id = ? AND entity_id = ?", automationID, entityID).First(&automation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, entity.ErrAutomationNotFound
		}
		return nil, err
	}
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var actor model.User
	if err := db.Select("id", "dept_id", "is_super").First(&actor, actorUID).Error; err != nil {
		return nil, fmt.Errorf("模拟身份不存在")
	}
	if err := entity.CanAccessEntity(db, detail.Entity, actor.ID, actor.IsSuper, "can_view"); err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, actor.ID, actor.IsSuper, "can_view",
	)
	if err != nil {
		return nil, err
	}
	identity := Identity{}
	var runAs model.User
	runAsErr := db.Select("id", "dept_id", "is_super", "status").First(&runAs, automation.RunAsUID).Error
	if runAsErr != nil {
		if errors.Is(runAsErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w：执行身份不存在，无法试运行", entity.ErrValidateFailed)
		}
		return nil, runAsErr
	}
	if runAs.Status != model.UserStatusEnabled {
		return nil, fmt.Errorf("%w：执行身份已停用，无法试运行", entity.ErrValidateFailed)
	}
	identity = Identity{UID: runAs.ID, DeptID: runAs.DeptID, IsSuper: runAs.IsSuper}
	if err := system.CheckRuntimeEntityAccess(db, system.Actor{
		UID: identity.UID, IsSuper: identity.IsSuper,
	}, entityID); err != nil {
		return nil, fmt.Errorf("%w：执行身份无权访问来源实体", entity.ErrValidateFailed)
	}
	if err := entity.CanAccessEntity(
		db, detail.Entity, identity.UID, identity.IsSuper, "can_view",
	); err != nil {
		if errors.Is(err, entity.ErrNoPermission) {
			return nil, fmt.Errorf("%w：执行身份无权查看来源实体", entity.ErrValidateFailed)
		}
		return nil, err
	}
	values := map[string]any{}
	if input.RecordID > 0 {
		if _, readErr := entity.GetRecord(
			db, detail.Entity, detail.Fields, detail.Relations, input.RecordID,
			actor.ID, actor.DeptID, actor.IsSuper,
		); readErr != nil {
			return nil, readErr
		}
		row, readErr := entity.GetRecord(
			db, detail.Entity, detail.Fields, detail.Relations, input.RecordID,
			identity.UID, identity.DeptID, identity.IsSuper,
		)
		if readErr != nil {
			return nil, readErr
		}
		values = row
	} else {
		runAsPolicy, policyErr := entity.LoadRuntimeFieldPolicyForOperation(
			db, detail.Entity, detail.Fields, identity.UID, identity.IsSuper, "can_view",
		)
		if policyErr != nil {
			return nil, policyErr
		}
		values = automationSampleValues(detail.Fields, runAsPolicy, input.Sample)
		if entity.EntityTitleReadable(runAsPolicy, detail.Entity, detail.Fields) {
			values["title"] = ""
			if value, exists := input.Sample["title"]; exists {
				values["title"] = value
			}
		}
	}
	matched, err := ConditionMatched(&automation, values)
	if err != nil {
		return nil, err
	}
	var configured []model.EntityAutomationAction
	if err := db.Where("automation_id = ?", automation.ID).Order("seq asc").Find(&configured).Error; err != nil {
		return nil, err
	}
	planned := make([]PlannedAction, 0, len(configured))
	changed := simulationChangedFields(&automation, input.ChangedFields, detail.Fields, policy)
	for _, row := range configured {
		action := planAction(row.Seq, row, values, identity)
		action.Mappings = redactPlannedMappings(action.Mappings, detail.Entity, detail.Fields, policy)
		planned = append(planned, action)
	}
	return &SimulationResult{
		EntityID:          entityID,
		AutomationID:      automation.ID,
		AutomationVersion: automation.Version,
		RecordID:          input.RecordID,
		Matched:           matched,
		ChangedFields:     changed,
		ConditionJSON:     automation.ConditionJSON,
		Actions:           planned,
	}, nil
}

func automationSampleValues(
	fields []model.EntityField,
	policy entity.RuntimeFieldPolicy,
	sample map[string]any,
) map[string]any {
	values := make(map[string]any, len(fields)+2)
	if value, exists := sample["id"]; exists {
		values["id"] = value
	}
	defaults := entity.AutomationSampleDefaults(fields)
	for _, field := range fields {
		if !entity.FieldValueReadable(policy, fields, field.Field) {
			continue
		}
		value, hasDefault := defaults[field.Field]
		if hasDefault {
			values[field.Field] = value
		}
		if aliasDefault, exists := defaults[field.Field+"_id"]; exists {
			values[field.Field+"_id"] = aliasDefault
		}
		switch field.Type {
		case "lookup":
			raw, exists := sample[field.Field+"_id"]
			if !exists {
				raw, exists = sample[field.Field]
			}
			recordID := int64(0)
			if exists {
				if parsed, ok := toInt64(raw); ok {
					recordID = parsed
				}
			}
			values[field.Field] = recordID
			values[field.Field+"_id"] = recordID
		case "member", "department":
			if _, single := value.(int64); single {
				raw, exists := sample[field.Field]
				if !exists {
					raw, exists = sample[field.Field+"_id"]
				}
				memberID := int64(0)
				if exists {
					if parsed, ok := toInt64(raw); ok {
						memberID = parsed
					}
				}
				values[field.Field] = memberID
				values[field.Field+"_id"] = memberID
				continue
			}
			if value, exists := sample[field.Field]; exists {
				values[field.Field] = value
			}
		default:
			if value, exists := sample[field.Field]; exists {
				values[field.Field] = value
			}
		}
	}
	return values
}

func simulationChangedFields(
	automation *model.EntityAutomation,
	input []string,
	fields []model.EntityField,
	policy entity.RuntimeFieldPolicy,
) []string {
	source := input
	if source == nil {
		switch automation.TriggerType {
		case "field_change":
			source = observedStringList(automation.TriggerJSON["fields"])
		case "status_change", "date_reached":
			if field := textValue(automation.TriggerJSON["field"]); field != "" {
				source = []string{field}
			}
		}
	}
	enabled := make(map[string]bool, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled {
			enabled[field.Field] = true
		}
	}
	result := make([]string, 0, len(source))
	seen := make(map[string]bool, len(source))
	for _, field := range source {
		field = strings.TrimSpace(field)
		if field == "" || seen[field] || !enabled[field] || !policy.CanRead(field) {
			continue
		}
		seen[field] = true
		result = append(result, field)
	}
	return result
}

func observedStringList(value any) []string {
	switch items := value.(type) {
	case []string:
		return items
	case []any:
		result := make([]string, 0, len(items))
		for _, item := range items {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				result = append(result, strings.TrimSpace(text))
			}
		}
		return result
	default:
		return nil
	}
}

func redactPlannedMappings(
	mappings []PlannedMapping,
	e *model.Entity,
	fields []model.EntityField,
	policy entity.RuntimeFieldPolicy,
) []PlannedMapping {
	for index := range mappings {
		mapping := &mappings[index]
		readable := true
		switch mapping.SourceKind {
		case "field":
			readable = entity.FieldValueReadable(policy, fields, mapping.SourceField)
		case "system":
			if mapping.SourceName == "record.title" {
				readable = entity.EntityTitleReadable(policy, e, fields)
			}
		}
		if readable {
			continue
		}
		mapping.Value = nil
		mapping.Redacted = true
	}
	return mappings
}

// RunView 是带动作时间线的自动化运行记录。
type RunView struct {
	model.EntityAutomationRun
	Actions []model.EntityAutomationRunAction `json:"actions"`
}

// ListAutomationRuns 返回按当前账号字段权限裁剪后的自动化执行时间线。
func ListAutomationRuns(db *gorm.DB, actorUID, entityID, automationID int64, limit int) ([]RunView, error) {
	var automation model.EntityAutomation
	if err := db.Select("id").Where("id = ? AND entity_id = ?", automationID, entityID).First(&automation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, entity.ErrAutomationNotFound
		}
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var actor model.User
	if err := db.Select("id", "is_super").First(&actor, actorUID).Error; err != nil {
		return nil, fmt.Errorf("当前账号不存在")
	}
	if err := entity.CanAccessEntity(db, detail.Entity, actor.ID, actor.IsSuper, "can_view"); err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, actor.ID, actor.IsSuper, "can_view",
	)
	if err != nil {
		return nil, err
	}
	var runs []model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automationID).Order("id desc").Limit(limit).Find(&runs).Error; err != nil {
		return nil, err
	}
	result := make([]RunView, 0, len(runs))
	for _, run := range runs {
		view := RunView{EntityAutomationRun: run}
		readable := make([]string, 0, len(run.ChangedFields))
		for _, field := range run.ChangedFields {
			if entity.FieldValueReadable(policy, detail.Fields, field) {
				readable = append(readable, field)
			}
		}
		view.ChangedFields = readable
		if err := db.Where("run_id = ?", run.ID).Order("seq asc").Find(&view.Actions).Error; err != nil {
			return nil, err
		}
		result = append(result, view)
	}
	return result, nil
}

// RetryAutomationRun 安全重试普通失败的运行。
func RetryAutomationRun(db *gorm.DB, uid, entityID, automationID, runID int64) (*RunView, error) {
	return RetryAutomationRunWithInput(
		db, uid, entityID, automationID, runID, RetryAutomationRunInput{},
	)
}

// RetryAutomationRunWithInput 安全重置失败或暂停运行；不确定动作必须显式对账确认。
func RetryAutomationRunWithInput(
	db *gorm.DB,
	uid, entityID, automationID, runID int64,
	input RetryAutomationRunInput,
) (*RunView, error) {
	input.ReconciliationNote = strings.TrimSpace(input.ReconciliationNote)
	input.Resolution = strings.ToLower(strings.TrimSpace(input.Resolution))
	if input.Resolution == "" {
		input.Resolution = "retry"
	}
	var view RunView
	err := db.Transaction(func(tx *gorm.DB) error {
		var run model.EntityAutomationRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND automation_id = ? AND entity_id = ?", runID, automationID, entityID).First(&run).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAutomationRunNotFound
			}
			return err
		}
		var actions []model.EntityAutomationRunAction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("run_id = ?", run.ID).Order("seq asc").Find(&actions).Error; err != nil {
			return err
		}
		needsReconciliation := false
		for index := range actions {
			action := &actions[index]
			if action.Status == model.AutomationActionStatusUncertain ||
				(action.ActionType == model.AutomationActionCallConnection &&
					action.Status == model.AutomationActionStatusRunning) {
				needsReconciliation = true
				break
			}
		}
		canceledReconciliation := run.Status == model.AutomationRunStatusCanceled && needsReconciliation
		if run.Status != model.AutomationRunStatusPaused &&
			run.Status != model.AutomationRunStatusFailed &&
			!canceledReconciliation {
			return ErrAutomationRunNotRetryable
		}
		if needsReconciliation {
			if !input.ConfirmUncertain {
				return ErrAutomationRunNeedsReconciliation
			}
			if input.ReconciliationNote == "" || len([]rune(input.ReconciliationNote)) > 500 {
				return fmt.Errorf("%w：对账说明不能为空且不超过 500 字", entity.ErrValidateFailed)
			}
			if input.Resolution != "retry" && input.Resolution != "completed" {
				return fmt.Errorf("%w：对账处理结果必须为 retry 或 completed", entity.ErrValidateFailed)
			}
		} else if input.ConfirmUncertain || input.ReconciliationNote != "" {
			return fmt.Errorf("%w：当前运行没有需要确认的不确定动作", entity.ErrValidateFailed)
		}
		if !canceledReconciliation {
			var automation model.EntityAutomation
			if err := tx.First(&automation, automationID).Error; err != nil {
				return entity.ErrAutomationNotFound
			}
			if !automation.Enabled {
				return fmt.Errorf("%w：自动化已停用，请先启用", entity.ErrValidateFailed)
			}
			if automation.Version != run.AutomationVersion {
				return fmt.Errorf("%w：自动化已更新，请重新触发", entity.ErrValidateFailed)
			}
			var user model.User
			if err := tx.Select("id", "status").First(&user, automation.RunAsUID).Error; err != nil || user.Status != model.UserStatusEnabled {
				return fmt.Errorf("%w：执行身份已停用，请启用后重试", entity.ErrValidateFailed)
			}
			if err := tx.Model(&model.EntityAutomationRun{}).Where("id = ?", run.ID).Updates(map[string]any{
				"status":        model.AutomationRunStatusPending,
				"error_summary": "",
				"next_run_time": nil,
				"lease_until":   nil,
				"finish_time":   nil,
			}).Error; err != nil {
				return err
			}
		}
		confirmedAt := apptime.FromDB(tx)
		for index := range actions {
			action := &actions[index]
			resetFailed := !canceledReconciliation &&
				action.Status == model.AutomationActionStatusFailed
			uncertainAction := needsReconciliation &&
				(action.Status == model.AutomationActionStatusUncertain ||
					(action.ActionType == model.AutomationActionCallConnection &&
						action.Status == model.AutomationActionStatusRunning))
			if input.Resolution == "completed" {
				resetFailed = false
			}
			if !resetFailed && !uncertainAction {
				continue
			}
			updates := map[string]any{
				"status":              model.AutomationActionStatusPending,
				"error_summary":       "",
				"lease_until":         nil,
				"finish_time":         nil,
				"reconciled_uid":      0,
				"reconciled_time":     nil,
				"reconciliation_note": "",
			}
			nextStatus := model.AutomationActionStatusPending
			if uncertainAction {
				updates["reconciled_uid"] = uid
				updates["reconciled_time"] = confirmedAt
				updates["reconciliation_note"] = input.ReconciliationNote
				switch {
				case canceledReconciliation && input.Resolution == "retry":
					nextStatus = model.AutomationActionStatusSkipped
					updates["result_summary"] = "人工对账确认未执行，失效计划不再重试"
					updates["finish_time"] = confirmedAt
				case input.Resolution == "completed":
					nextStatus = model.AutomationActionStatusCompleted
					updates["result_summary"] = "人工对账确认已完成"
					updates["finish_time"] = confirmedAt
				}
			}
			updates["status"] = nextStatus
			if err := tx.Model(&model.EntityAutomationRunAction{}).
				Where("id = ? AND run_id = ?", action.ID, run.ID).
				Updates(updates).Error; err != nil {
				return err
			}
			if err := audit.Record(
				tx, model.EntityAutomationRunAction{}.TableName(), action.ID,
				model.LogEventUpdate, "status", action.Status,
				nextStatus, uid,
			); err != nil {
				return err
			}
			if uncertainAction {
				if err := audit.Record(
					tx, model.EntityAutomationRunAction{}.TableName(), action.ID,
					model.LogEventUpdate, "reconciled", "false", "true", uid,
				); err != nil {
					return err
				}
				if err := audit.Record(
					tx, model.EntityAutomationRunAction{}.TableName(), action.ID,
					model.LogEventUpdate, "reconciliation_note", "", "[已填写]", uid,
				); err != nil {
					return err
				}
			}
		}
		if canceledReconciliation {
			if err := audit.Record(
				tx, model.EntityAutomationRun{}.TableName(), run.ID,
				model.LogEventUpdate, "reconciliation", "canceled", input.Resolution, uid,
			); err != nil {
				return err
			}
		} else {
			if err := audit.Record(tx, model.EntityAutomationRun{}.TableName(), run.ID, model.LogEventUpdate, "retry", run.Status, "pending", uid); err != nil {
				return err
			}
		}
		if err := tx.Where("id = ?", run.ID).First(&view.EntityAutomationRun).Error; err != nil {
			return err
		}
		return tx.Where("run_id = ?", run.ID).Order("seq asc").Find(&view.Actions).Error
	})
	if err != nil {
		return nil, err
	}
	return &view, nil
}

// RunOnce 执行一轮日期触发扫描与到期运行处理，供后台任务与测试复用。
func RunOnce(db *gorm.DB, now time.Time) (int, error) {
	if _, err := entity.EnqueueDateReachedAutomations(db, now); err != nil {
		return 0, err
	}
	return ProcessDue(db, now, defaultRunBatch)
}

// StartBackground 启动自动化后台周期任务（日期触发扫描 + 到期运行处理）。
func StartBackground(db *gorm.DB, interval time.Duration) {
	if db == nil {
		return
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			now := time.Now()
			if _, err := RunOnce(db, now); err != nil {
				log.Printf("自动化后台任务失败：%v", err)
			}
			<-ticker.C
		}
	}()
}
