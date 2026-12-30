package entity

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
	"modelorg-api/internal/service/system"
)

// MaxAutomationTriggerDepth 是自动化链式触发的最大深度。
const MaxAutomationTriggerDepth = 5

// AutomationTriggerContext 记录当前写入所属的自动化触发链上下文。
type AutomationTriggerContext struct {
	Depth       int
	ParentRunID int64
	Chain       string
	ActorUID    int64
}

type automationContextKey struct{}

// WithAutomationContext 将触发链上下文绑定到 GORM 会话，供嵌套写入继续传递。
func WithAutomationContext(db *gorm.DB, trigger AutomationTriggerContext) *gorm.DB {
	if db == nil {
		return nil
	}
	base := context.Background()
	if db.Statement != nil && db.Statement.Context != nil {
		base = db.Statement.Context
	}
	return db.WithContext(context.WithValue(base, automationContextKey{}, trigger))
}

func automationContextFromDB(db *gorm.DB) AutomationTriggerContext {
	if db == nil || db.Statement == nil || db.Statement.Context == nil {
		return AutomationTriggerContext{}
	}
	trigger, _ := db.Statement.Context.Value(automationContextKey{}).(AutomationTriggerContext)
	return trigger
}

// enqueueRecordAutomationRuns 在业务写入事务内登记自动化执行意图。
// 事务回滚时意图一并回滚，提交后由后台执行器异步处理。
func enqueueRecordAutomationRuns(
	tx *gorm.DB,
	e *model.Entity,
	recordID int64,
	triggerKind string,
	changedFields []string,
	changeKey string,
	actorUID int64,
) error {
	chain, parentRunID, depth, blocked := automationTriggerChain(tx, e, recordID)
	if blocked {
		return nil
	}
	var automations []model.EntityAutomation
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
		Where("entity_id = ? AND enabled = ?", e.ID, true).
		Order("id asc").Find(&automations).Error; err != nil {
		return err
	}
	for _, automation := range automations {
		if !automationTriggerMatches(automation, triggerKind, changedFields) {
			continue
		}
		changed := changedFields
		if changed == nil {
			changed = []string{}
		}
		key := fmt.Sprintf("run:%d:%d:%d:%s", automation.ID, automation.Version, recordID, changeKey)
		run := model.EntityAutomationRun{
			AutomationID:      automation.ID,
			AutomationVersion: automation.Version,
			EntityID:          e.ID,
			RecordID:          recordID,
			ChangeKey:         changeKey,
			IdempotencyKey:    key,
			Status:            model.AutomationRunStatusPending,
			TriggerDepth:      depth,
			ParentRunID:       parentRunID,
			ActorUID:          actorUID,
			ChangedFields:     changed,
			TriggerChain:      chain,
		}
		if _, err := insertAutomationRun(tx, &run, automation.ID); err != nil {
			return err
		}
	}
	return nil
}

func automationTriggerChain(
	tx *gorm.DB,
	e *model.Entity,
	recordID int64,
) (string, int64, int, bool) {
	trigger := automationContextFromDB(tx)
	if trigger.Depth >= MaxAutomationTriggerDepth {
		return "", 0, trigger.Depth, true
	}
	recordKey := fmt.Sprintf("%d:%d", e.ID, recordID)
	chain := recordKey
	if trigger.Chain != "" {
		if triggerChainContains(trigger.Chain, recordKey) {
			return "", 0, trigger.Depth, true
		}
		chain = trigger.Chain + "|" + recordKey
	}
	return chain, trigger.ParentRunID, trigger.Depth, false
}

func automationTriggerMatches(automation model.EntityAutomation, triggerKind string, changedFields []string) bool {
	switch automation.TriggerType {
	case "after_create":
		return triggerKind == "create"
	case "field_change":
		if triggerKind != "update" {
			return false
		}
		triggers := stringList(automation.TriggerJSON["fields"])
		for _, field := range triggers {
			if stringInSlice(changedFields, field) {
				return true
			}
		}
	case "status_change":
		if triggerKind != "update" {
			return false
		}
		field := automationString(automation.TriggerJSON["field"])
		return field != "" && stringInSlice(changedFields, field)
	}
	return false
}

func triggerChainContains(chain, recordKey string) bool {
	for _, item := range strings.Split(chain, "|") {
		if item == recordKey {
			return true
		}
	}
	return false
}

func stringInSlice(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func automationFieldNames(fields []model.EntityField) []string {
	names := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled {
			names = append(names, field.Field)
		}
	}
	return names
}

func insertAutomationRun(tx *gorm.DB, run *model.EntityAutomationRun, automationID int64) (bool, error) {
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "idempotency_key"}},
		DoNothing: true,
	}).Create(run)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	var actions []model.EntityAutomationAction
	if err := tx.Where("automation_id = ? AND enabled = ?", automationID, true).Order("seq asc").Find(&actions).Error; err != nil {
		return false, err
	}
	for _, action := range actions {
		config, err := DecodeAutomationActionConfig(map[string]any(action.ConfigJSON))
		if err != nil {
			return false, err
		}
		targetEntityID, targetRecordID := automationActionTarget(action.ActionType, config, run.EntityID, run.RecordID)
		if targetRecordID == 0 {
			targetRecordID, err = automationFieldTargetRecordID(tx, *run, action.ActionType, config)
			if err != nil {
				return false, err
			}
		}
		runAction := model.EntityAutomationRunAction{
			RunID:          run.ID,
			AutomationID:   automationID,
			Seq:            action.Seq,
			ActionType:     action.ActionType,
			ConfigJSON:     action.ConfigJSON,
			IdempotencyKey: fmt.Sprintf("action:%s:%d", run.IdempotencyKey, action.Seq),
			Status:         model.AutomationActionStatusPending,
			TargetEntityID: targetEntityID,
			TargetRecordID: targetRecordID,
			TargetLocked: action.ActionType == model.AutomationActionCreateRecord ||
				action.ActionType == model.AutomationActionUpdateRecord,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "idempotency_key"}},
			DoNothing: true,
		}).Create(&runAction).Error; err != nil {
			return false, err
		}
	}
	return true, nil
}

func automationActionTarget(
	actionType string,
	config AutomationActionConfig,
	sourceEntityID, sourceRecordID int64,
) (int64, int64) {
	switch actionType {
	case model.AutomationActionCreateRecord:
		return config.TargetEntityID, 0
	case model.AutomationActionUpdateRecord:
		if config.TargetEntityID <= 0 {
			return 0, 0
		}
		recordRef := strings.TrimSpace(config.RecordRef)
		if recordRef == "" || recordRef == "current" {
			if config.TargetEntityID == sourceEntityID {
				return config.TargetEntityID, sourceRecordID
			}
			return config.TargetEntityID, 0
		}
		if strings.HasPrefix(recordRef, "id:") {
			recordID, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64)
			if err == nil && recordID > 0 {
				return config.TargetEntityID, recordID
			}
		}
		return config.TargetEntityID, 0
	default:
		return 0, 0
	}
}

func automationFieldTargetRecordID(
	tx *gorm.DB,
	run model.EntityAutomationRun,
	actionType string,
	config AutomationActionConfig,
) (int64, error) {
	if actionType != model.AutomationActionUpdateRecord {
		return 0, nil
	}
	recordRef := strings.TrimSpace(config.RecordRef)
	if !strings.HasPrefix(recordRef, "field:") {
		return 0, nil
	}
	fieldName := strings.TrimSpace(strings.TrimPrefix(recordRef, "field:"))
	if fieldName == "" {
		return 0, nil
	}
	var automation model.EntityAutomation
	if err := tx.Select("id", "run_as_uid").
		First(&automation, run.AutomationID).Error; err != nil {
		return 0, err
	}
	var executor model.User
	if err := tx.Select("id", "dept_id", "is_super", "status").
		First(&executor, automation.RunAsUID).Error; err != nil {
		return 0, err
	}
	if executor.Status != model.UserStatusEnabled {
		return 0, nil
	}
	if err := system.CheckRuntimeEntityAccess(tx, system.Actor{
		UID: executor.ID, IsSuper: executor.IsSuper,
	}, run.EntityID); err != nil {
		if errors.Is(err, system.ErrRuntimeForbidden) {
			return 0, nil
		}
		return 0, err
	}
	detail, err := GetEntity(tx, run.EntityID)
	if err != nil {
		return 0, err
	}
	var locator *model.EntityField
	for index := range detail.Fields {
		field := &detail.Fields[index]
		if field.Status == model.FieldStatusEnabled && field.Field == fieldName {
			locator = field
			break
		}
	}
	if locator == nil {
		return 0, nil
	}
	switch locator.Type {
	case "lookup", "number", "serial":
	default:
		return 0, nil
	}
	row, err := GetRecord(
		tx, detail.Entity, detail.Fields, detail.Relations, run.RecordID,
		executor.ID, executor.DeptID, executor.IsSuper,
	)
	if err != nil {
		if errors.Is(err, ErrNoPermission) || errors.Is(err, ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	value, exists := row[fieldName]
	if !exists {
		value, exists = row[fieldName+"_id"]
	}
	if !exists {
		return 0, nil
	}
	recordID, ok := automationRecordID(value)
	if !ok || recordID <= 0 {
		return 0, nil
	}
	return recordID, nil
}

func automationRecordID(value any) (int64, bool) {
	number, ok := decimal.Parse(value)
	if !ok || !number.IsInt() || !number.Num().IsInt64() {
		return 0, false
	}
	return number.Num().Int64(), true
}

const dateAutomationScanBatch = 500

// enqueueDateAutomationRuns 在业务写入事务内按最终字段值登记或重排日期计划。
func enqueueDateAutomationRuns(
	tx *gorm.DB,
	e *model.Entity,
	recordID int64,
	values map[string]any,
	changedFields []string,
	sourceVersion string,
	actorUID int64,
) error {
	if len(changedFields) == 0 {
		return nil
	}
	var automations []model.EntityAutomation
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where(
		"entity_id = ? AND enabled = ? AND trigger_type = ?",
		e.ID, true, "date_reached",
	).Order("id asc").Find(&automations).Error; err != nil {
		return err
	}
	fieldTypes := make(map[string]string)
	if len(automations) > 0 {
		var fields []model.EntityField
		if err := tx.Select("field", "type").
			Where("entity_id = ? AND status = ?", e.ID, model.FieldStatusEnabled).
			Find(&fields).Error; err != nil {
			return err
		}
		for _, field := range fields {
			fieldTypes[field.Field] = field.Type
		}
	}
	for _, automation := range automations {
		field := automationString(automation.TriggerJSON["field"])
		if field == "" || !stringInSlice(changedFields, field) {
			continue
		}
		scheduled, ok := parseAutomationDateValue(values[field], fieldTypes[field])
		if !ok {
			continue
		}
		key := fmt.Sprintf("date:%d:%d:%d:%s", automation.ID, automation.Version, recordID, sourceVersion)
		run := dateAutomationRun(automation, e.ID, recordID, field, scheduled, sourceVersion, key, actorUID)
		if _, err := insertAutomationRun(tx, &run, automation.ID); err != nil {
			return err
		}
	}
	return nil
}

func dateAutomationRun(
	automation model.EntityAutomation,
	entityID, recordID int64,
	field string,
	scheduled time.Time,
	sourceVersion, key string,
	actorUID int64,
) model.EntityAutomationRun {
	nextRunTime := scheduled
	return model.EntityAutomationRun{
		AutomationID:      automation.ID,
		AutomationVersion: automation.Version,
		EntityID:          entityID,
		RecordID:          recordID,
		ChangeKey:         sourceVersion,
		IdempotencyKey:    key,
		Status:            model.AutomationRunStatusPending,
		NextRunTime:       &nextRunTime,
		ActorUID:          actorUID,
		ChangedFields:     []string{field},
		TriggerChain:      fmt.Sprintf("%d:%d", entityID, recordID),
		ScheduledFor:      &scheduled,
	}
}

func parseAutomationDateValue(value any, fieldType string) (time.Time, bool) {
	if parsed, ok := value.(time.Time); ok && !parsed.IsZero() {
		return normalizeAutomationScheduled(parsed, fieldType), true
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return normalizeAutomationScheduled(parsed, fieldType), true
		}
	}
	return time.Time{}, false
}

func normalizeAutomationScheduled(value time.Time, fieldType string) time.Time {
	if fieldType != "date" {
		return value
	}
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func cancelDateAutomationRuns(
	tx *gorm.DB,
	e *model.Entity,
	recordID int64,
	changedFields []string,
	reason string,
	now time.Time,
) error {
	if len(changedFields) == 0 {
		return nil
	}
	var automations []model.EntityAutomation
	if err := tx.Where("entity_id = ? AND trigger_type = ?", e.ID, "date_reached").
		Order("id asc").Find(&automations).Error; err != nil {
		return err
	}
	for _, automation := range automations {
		field := automationString(automation.TriggerJSON["field"])
		if field == "" || !stringInSlice(changedFields, field) {
			continue
		}
		if err := cancelAutomationRuns(
			tx, automation.ID, []int64{recordID}, reason, now,
		); err != nil {
			return err
		}
	}
	return nil
}

func cancelAutomationRuns(
	tx *gorm.DB,
	automationID int64,
	recordIDs []int64,
	reason string,
	now time.Time,
) error {
	query := tx.Model(&model.EntityAutomationRun{}).
		Where("automation_id = ? AND status IN ?", automationID, []string{
			model.AutomationRunStatusPending,
			model.AutomationRunStatusRunning,
			model.AutomationRunStatusRetrying,
			model.AutomationRunStatusPaused,
		})
	if len(recordIDs) == 1 && recordIDs[0] > 0 {
		query = query.Where("record_id = ?", recordIDs[0])
	} else if len(recordIDs) > 0 {
		query = query.Where("record_id IN ?", recordIDs)
	}
	return query.Updates(map[string]any{
		"status":        model.AutomationRunStatusCanceled,
		"error_summary": reason,
		"lease_until":   nil,
		"finish_time":   now,
	}).Error
}

// EnqueueDateReachedAutomations 扫描已到期的日期字段并补偿登记日期触发意图。
// 正常写入已在原事务内计划；扫描用于规则新增或历史记录，按主键游标处理全部到期行。
func EnqueueDateReachedAutomations(db *gorm.DB, now time.Time) (int, error) {
	var automations []model.EntityAutomation
	if err := db.Where("enabled = ? AND trigger_type = ?", true, "date_reached").Order("id asc").Find(&automations).Error; err != nil {
		return 0, err
	}
	enqueued := 0
	for _, automation := range automations {
		field := automationString(automation.TriggerJSON["field"])
		if field == "" {
			continue
		}
		var e model.Entity
		if err := db.First(&e, automation.EntityID).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				continue
			}
			return enqueued, err
		}
		if e.Status == model.EntityStatusDraft {
			continue
		}
		var fieldRows []model.EntityField
		if err := db.Where("entity_id = ? AND field = ? AND status = ?", e.ID, field, model.FieldStatusEnabled).
			Limit(1).Find(&fieldRows).Error; err != nil {
			return enqueued, err
		}
		if len(fieldRows) == 0 || (fieldRows[0].Type != "date" && fieldRows[0].Type != "datetime") {
			continue
		}
		table := EntityTableName(e.APIName)
		cursor := int64(0)
		for {
			rows := make([]struct {
				ID          int64
				Scheduled   time.Time
				VersionTime time.Time
			}, 0)
			inserted := 0
			stale := false
			if err := db.Transaction(func(tx *gorm.DB) error {
				var current model.EntityAutomation
				if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
					Where("id = ?", automation.ID).First(&current).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						stale = true
						return nil
					}
					return err
				}
				if !current.Enabled ||
					current.TriggerType != "date_reached" ||
					current.Version != automation.Version ||
					automationString(current.TriggerJSON["field"]) != field {
					stale = true
					return nil
				}
				fieldColumn := clause.Column{Name: field}
				query := clause.Expr{
					SQL: "? IS NOT NULL AND ? <= ? AND is_deleted = 0",
					Vars: []any{
						fieldColumn,
						fieldColumn,
						now,
					},
				}
				if err := tx.Table(table).
					Clauses(clause.Locking{Strength: "SHARE"}).
					Select(
						"?, ? AS scheduled, ? AS version_time",
						clause.Column{Name: "id"},
						clause.Column{Name: field},
						clause.Column{Name: "update_time"},
					).
					Where("id > ?", cursor).
					Where(query).
					Order("id asc").
					Limit(dateAutomationScanBatch).
					Scan(&rows).Error; err != nil {
					return err
				}
				for _, row := range rows {
					cursor = row.ID
					scheduled := normalizeAutomationScheduled(row.Scheduled, fieldRows[0].Type)
					exists, err := hasScheduledAutomationRun(
						tx, automation.ID, automation.Version, row.ID, scheduled,
					)
					if err != nil {
						return err
					}
					if exists {
						continue
					}
					sourceVersion, err := dateScanSourceVersion(
						tx, automation.ID, automation.Version,
						row.ID, scheduled, row.VersionTime,
					)
					if err != nil {
						return err
					}
					key := fmt.Sprintf(
						"date:%d:%d:%d:%s",
						automation.ID, automation.Version, row.ID, sourceVersion,
					)
					run := dateAutomationRun(
						automation, e.ID, row.ID, field, scheduled,
						sourceVersion, key, 0,
					)
					ok, err := insertAutomationRun(tx, &run, automation.ID)
					if err != nil {
						return err
					}
					if ok {
						inserted++
					}
				}
				return nil
			}); err != nil {
				return enqueued, err
			}
			if stale {
				break
			}
			enqueued += inserted
			if len(rows) < dateAutomationScanBatch {
				break
			}
		}
	}
	return enqueued, nil
}

func hasScheduledAutomationRun(
	tx *gorm.DB,
	automationID int64,
	version int,
	recordID int64,
	scheduled time.Time,
) (bool, error) {
	var count int64
	err := tx.Model(&model.EntityAutomationRun{}).
		Where(
			"automation_id = ? AND automation_version = ? AND record_id = ? AND status <> ? AND scheduled_for BETWEEN ? AND ?",
			automationID, version, recordID,
			model.AutomationRunStatusCanceled,
			scheduled.Add(-time.Microsecond), scheduled.Add(time.Microsecond),
		).
		Count(&count).Error
	return count > 0, err
}

func dateScanSourceVersion(
	tx *gorm.DB,
	automationID int64,
	version int,
	recordID int64,
	scheduled, recordVersion time.Time,
) (string, error) {
	var aggregate struct {
		MaxID int64
	}
	if err := tx.Model(&model.EntityAutomationRun{}).
		Select("COALESCE(MAX(id), 0) AS max_id").
		Where(
			"automation_id = ? AND automation_version = ? AND record_id = ? AND scheduled_for BETWEEN ? AND ?",
			automationID, version, recordID,
			scheduled.Add(-time.Microsecond), scheduled.Add(time.Microsecond),
		).
		Scan(&aggregate).Error; err != nil {
		return "", err
	}
	sourceVersion := fmt.Sprintf("scan-%d", recordVersion.UnixNano())
	if aggregate.MaxID > 0 {
		sourceVersion = fmt.Sprintf("%s-g%d", sourceVersion, aggregate.MaxID+1)
	}
	return sourceVersion, nil
}
