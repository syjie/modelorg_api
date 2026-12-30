package automation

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

func openAutomationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	return db
}

func automationPhysicalTable(apiName string) string {
	return fmt.Sprintf(`CREATE TABLE %s (
		id bigserial PRIMARY KEY,
		title varchar(255) NOT NULL DEFAULT '',
		owner bigint NOT NULL DEFAULT 0,
		owner_dept bigint NOT NULL DEFAULT 0,
		status int NOT NULL DEFAULT 1,
		is_deleted smallint NOT NULL DEFAULT 0,
		master_id bigint NOT NULL DEFAULT 0,
		sort_no bigint NOT NULL DEFAULT 0,
		create_uid bigint NOT NULL DEFAULT 0,
		update_uid bigint NOT NULL DEFAULT 0,
		create_time timestamptz NOT NULL DEFAULT now(),
		update_time timestamptz NOT NULL DEFAULT now(),
		amount numeric(16,2),
		state varchar(64) NOT NULL DEFAULT '',
		note text NOT NULL DEFAULT '',
		due timestamptz,
		total numeric(16,2)
	)`, entity.EntityTableName(apiName))
}

func seedAutomationEntity(t *testing.T, tx *gorm.DB, suffix int64, uid int64, label string) (*model.Entity, []model.EntityField) {
	t.Helper()
	apiName := fmt.Sprintf("auto_%s_%d", label, suffix)
	if err := tx.Exec(automationPhysicalTable(apiName)).Error; err != nil {
		t.Fatalf("create physical table: %v", err)
	}
	record := &model.Entity{Name: "自动化" + label, APIName: apiName, TitleField: "note", AclMode: model.AclModeAll, Status: model.EntityStatusPublished, CreateUID: uid, UpdateUID: uid}
	if err := tx.Create(record).Error; err != nil {
		t.Fatalf("create entity: %v", err)
	}
	fields := []model.EntityField{
		{EntityID: record.ID, Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled, PropsJSON: model.JSONObject{"precision": 16, "scale": 2}},
		{EntityID: record.ID, Field: "state", Type: "input", Label: "状态", Status: model.FieldStatusEnabled},
		{EntityID: record.ID, Field: "note", Type: "input", Label: "备注", Status: model.FieldStatusEnabled},
		{EntityID: record.ID, Field: "due", Type: "datetime", Label: "到期", Status: model.FieldStatusEnabled},
		{EntityID: record.ID, Field: "total", Type: "number", Label: "合计", Status: model.FieldStatusEnabled, PropsJSON: model.JSONObject{"precision": 16, "scale": 2}},
	}
	for index := range fields {
		if err := tx.Create(&fields[index]).Error; err != nil {
			t.Fatalf("create field: %v", err)
		}
	}
	return record, fields
}

func actionEnabled(value bool) *bool { return &value }

func TestAutomationActionsAndExecutionAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback automation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("auto_runner_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled, IsSuper: true}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, sourceFields := seedAutomationEntity(t, tx, suffix, runner.ID, "source")
		target, targetFields := seedAutomationEntity(t, tx, suffix, runner.ID, "target")

		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "大额处理", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"amount"}},
			ConditionJSON: map[string]any{"field": "amount", "op": "gt", "value": 100},
			Enabled:       true, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		inputs := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionSendMessage, Enabled: actionEnabled(true), Config: map[string]any{
				"mapping": []any{
					map[string]any{"source": map[string]any{"kind": "literal", "value": runner.ID}, "target": "receiver", "type": "number", "missing": "error"},
					map[string]any{"source": map[string]any{"kind": "literal", "value": "大额提醒"}, "target": "title", "type": "input", "missing": "skip"},
					map[string]any{"source": map[string]any{"kind": "field", "field": "note"}, "target": "content", "type": "input", "missing": "default", "default": "无备注"},
				},
			}},
			{ActionType: model.AutomationActionUpdateRecord, Enabled: actionEnabled(true), Config: map[string]any{
				"target_entity_id": source.ID, "record_ref": "current",
				"mapping": []any{
					map[string]any{"source": map[string]any{"kind": "literal", "value": "自动处理"}, "target": "note", "type": "input", "missing": "error"},
					map[string]any{"source": map[string]any{"kind": "system", "name": "record.id"}, "target": "total", "type": "number", "missing": "error"},
				},
			}},
			{ActionType: model.AutomationActionCreateRecord, Enabled: actionEnabled(true), Config: map[string]any{
				"target_entity_id": target.ID,
				"mapping": []any{
					map[string]any{"source": map[string]any{"kind": "field", "field": "amount"}, "target": "total", "type": "number", "missing": "error"},
					map[string]any{"source": map[string]any{"kind": "field", "field": "due"}, "target": "note", "type": "input", "missing": "skip"},
				},
			}},
		}
		actions, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1, inputs)
		if err != nil || len(actions) != 3 {
			return fmt.Errorf("save actions: %+v %v", actions, err)
		}
		var reloaded model.EntityAutomation
		if err := tx.First(&reloaded, automation.ID).Error; err != nil || reloaded.Version != 2 {
			return fmt.Errorf("version after saving actions = %d, err=%v", reloaded.Version, err)
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1, inputs); !errors.Is(err, entity.ErrVersionConflict) {
			return fmt.Errorf("stale actions version: %v", err)
		}
		invalidInputs := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": source.ID,
				"mapping":          []any{map[string]any{"source": map[string]any{"kind": "field", "field": "amount"}, "target": "not_exists", "type": "number", "missing": "error"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, invalidInputs); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("invalid action target field: %v", err)
		}
		badMissing := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": source.ID,
				"mapping":          []any{map[string]any{"source": map[string]any{"kind": "field", "field": "amount"}, "target": "total", "type": "number", "missing": "weird"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badMissing); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("invalid missing policy: %v", err)
		}

		createdID, err := entity.CreateRecord(tx, source, sourceFields, runner.ID, 0, false, map[string]any{"amount": 150, "state": "new", "note": "初始"})
		if err != nil {
			return err
		}
		var row map[string]any
		if err := tx.Table(entity.EntityTableName(source.APIName)).Where("id = ?", createdID).Take(&row).Error; err != nil {
			return err
		}
		updateTime := row["update_time"]
		if err := entity.UpdateRecord(tx, source, sourceFields, runner.ID, 0, false, createdID, map[string]any{"amount": 200}, updateTime); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, createdID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusPending || run.AutomationVersion != 2 || run.TriggerDepth != 0 {
			return fmt.Errorf("enqueued run: %+v", run)
		}
		if strings.Join(run.ChangedFields, ",") != "amount" {
			return fmt.Errorf("changed fields: %v", run.ChangedFields)
		}
		var messageCount int64
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 0 {
			return fmt.Errorf("message sent before async processing: %d", messageCount)
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusCompleted || !run.ConditionMatched {
			return fmt.Errorf("run after processing: %+v", run)
		}
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 1 {
			return fmt.Errorf("message count after processing: %d", messageCount)
		}
		var updatedNote string
		if err := tx.Table(entity.EntityTableName(source.APIName)).Select("note").Where("id = ?", createdID).Scan(&updatedNote).Error; err != nil {
			return err
		}
		if updatedNote != "自动处理" {
			return fmt.Errorf("note after update action: %q", updatedNote)
		}
		var targetRow struct {
			ID    int64
			Total string
		}
		if err := tx.Table(entity.EntityTableName(target.APIName)).Select("id, total::text AS total").Where("total = ?", 200).Take(&targetRow).Error; err != nil {
			return fmt.Errorf("created target record: %w", err)
		}
		var runActions []model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Order("seq asc").Find(&runActions).Error; err != nil {
			return err
		}
		if len(runActions) != 3 || runActions[0].Status != model.AutomationActionStatusCompleted ||
			runActions[1].TargetRecordID != createdID || runActions[2].TargetRecordID != targetRow.ID {
			return fmt.Errorf("run actions: %+v", runActions)
		}
		// 重复投递不会重复处理
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 1 {
			return fmt.Errorf("duplicate processing sent %d messages", messageCount)
		}
		// 只读试运行不写入
		simulation, err := SimulateEntityAutomation(tx, runner.ID, source.ID, automation.ID, SimulationInput{RecordID: createdID})
		if err != nil {
			return err
		}
		if !simulation.Matched || len(simulation.Actions) != 3 || simulation.Actions[0].Summary == "" {
			return fmt.Errorf("simulation: %+v", simulation)
		}
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 1 {
			return fmt.Errorf("simulation wrote messages: %d", messageCount)
		}
		// 业务事务回滚时意图一并回滚，不发送消息
		rollbackErr := errors.New("business rollback")
		row = nil
		if err := tx.Table(entity.EntityTableName(source.APIName)).Where("id = ?", createdID).Take(&row).Error; err != nil {
			return err
		}
		nestedErr := tx.Transaction(func(inner *gorm.DB) error {
			if err := entity.UpdateRecord(inner, source, sourceFields, runner.ID, 0, false, createdID, map[string]any{"amount": 500}, row["update_time"]); err != nil {
				return err
			}
			return rollbackErr
		})
		if !errors.Is(nestedErr, rollbackErr) {
			return fmt.Errorf("nested rollback: %v", nestedErr)
		}
		var runCount int64
		if err := tx.Model(&model.EntityAutomationRun{}).Where("automation_id = ? AND record_id = ?", automation.ID, createdID).Count(&runCount).Error; err != nil {
			return err
		}
		if runCount != 1 {
			return fmt.Errorf("rolled back update enqueued run, count=%d", runCount)
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 1 {
			return fmt.Errorf("rolled back transaction produced %d messages", messageCount)
		}
		// 执行身份停用后暂停并提示，重试只执行一次
		row = nil
		if err := tx.Table(entity.EntityTableName(source.APIName)).Where("id = ?", createdID).Take(&row).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(tx, source, sourceFields, runner.ID, 0, false, createdID, map[string]any{"amount": 300}, row["update_time"]); err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", runner.ID).Update("status", model.UserStatusDisabled).Error; err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		var pendingRun model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ? AND status = ?", automation.ID, createdID, model.AutomationRunStatusPaused).Order("id desc").Take(&pendingRun).Error; err != nil {
			return fmt.Errorf("pending run for disabled identity: %w", err)
		}
		if pendingRun.Status != model.AutomationRunStatusPaused || !strings.Contains(pendingRun.ErrorSummary, "执行身份已停用") {
			return fmt.Errorf("paused run: %+v", pendingRun)
		}
		if _, err := RetryAutomationRun(tx, runner.ID, source.ID, automation.ID, pendingRun.ID); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("retry with disabled identity: %v", err)
		}
		if err := tx.Model(&model.User{}).Where("id = ?", runner.ID).Update("status", model.UserStatusEnabled).Error; err != nil {
			return err
		}
		if _, err := RetryAutomationRun(tx, runner.ID, source.ID, automation.ID, pendingRun.ID); err != nil {
			return fmt.Errorf("retry: %w", err)
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		if err := tx.First(&pendingRun, pendingRun.ID).Error; err != nil {
			return err
		}
		if pendingRun.Status != model.AutomationRunStatusCompleted {
			return fmt.Errorf("retried run: %+v", pendingRun)
		}
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 2 {
			return fmt.Errorf("message count after retry: %d", messageCount)
		}
		if _, err := RetryAutomationRun(tx, runner.ID, source.ID, automation.ID, pendingRun.ID); !errors.Is(err, ErrAutomationRunNotRetryable) {
			return fmt.Errorf("retry completed run: %v", err)
		}
		_ = targetFields
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("automation integration test: %v", err)
	}
}

func TestAutomationDateReachedCancellationAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback date automation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("auto_date_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled, IsSuper: true}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "date")
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "到期提醒", TriggerType: "date_reached", TriggerJSON: map[string]any{"field": "due"},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		_, err = entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1, []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionSendMessage, Config: map[string]any{
				"mapping": []any{
					map[string]any{"source": map[string]any{"kind": "literal", "value": runner.ID}, "target": "receiver", "type": "number", "missing": "error"},
					map[string]any{"source": map[string]any{"kind": "literal", "value": "到期提醒"}, "target": "title", "type": "input", "missing": "skip"},
				},
			}},
		})
		if err != nil {
			return err
		}
		now := time.Now()
		recordID, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1, "state": "open", "note": "到期测试", "due": now.Add(-time.Hour),
		})
		if err != nil {
			return err
		}
		if _, err := entity.EnqueueDateReachedAutomations(tx, now); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).Order("id desc").Take(&run).Error; err != nil {
			return fmt.Errorf("first date run: %w", err)
		}
		// 调整日期后旧计划失效
		var row map[string]any
		if err := tx.Table(entity.EntityTableName(source.APIName)).Where("id = ?", recordID).Take(&row).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(tx, source, fields, runner.ID, 0, false, recordID, map[string]any{"due": now.Add(time.Hour)}, row["update_time"]); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, now.Add(time.Minute), 10); err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return fmt.Errorf("reload date run: %w", err)
		}
		if run.Status != model.AutomationRunStatusCanceled || !strings.Contains(run.ErrorSummary, "日期已调整") {
			return fmt.Errorf("stale date run: %+v", run)
		}
		var messageCount int64
		if err := tx.Model(&model.Message{}).Where("receiver_uid = ?", runner.ID).Count(&messageCount).Error; err != nil {
			return err
		}
		if messageCount != 0 {
			return fmt.Errorf("stale plan sent message")
		}
		// 规则停用后未执行计划取消
		if err := tx.Table(entity.EntityTableName(source.APIName)).Where("id = ?", recordID).Update("due", now.Add(-2*time.Hour)).Error; err != nil {
			return fmt.Errorf("update due: %w", err)
		}
		if _, err := entity.EnqueueDateReachedAutomations(tx, now); err != nil {
			return fmt.Errorf("enqueue date: %w", err)
		}
		if err := tx.Model(&model.EntityAutomation{}).Where("id = ?", automation.ID).Update("enabled", false).Error; err != nil {
			return err
		}
		var newest model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ? AND status = ?", automation.ID, recordID, model.AutomationRunStatusPending).Order("id desc").Take(&newest).Error; err != nil {
			return err
		}
		if _, err := ProcessDue(tx, now, 10); err != nil {
			return err
		}
		if err := tx.First(&newest, newest.ID).Error; err != nil {
			return err
		}
		if newest.Status != model.AutomationRunStatusCanceled {
			return fmt.Errorf("disabled automation run: %+v", newest)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("date automation test: %v", err)
	}
}

func TestAutomationActionConfigValidationAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback action config test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("auto_cfg_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "config")
		other, _ := seedAutomationEntity(t, tx, suffix+2, runner.ID, "configother")
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "配置校验", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		flow := model.FlowDefinition{
			Name: "自动化流程", APIName: fmt.Sprintf("auto_flow_%d", suffix),
			EntityID: source.ID, Status: model.FlowStatusPublished, Version: 1, Type: 2,
		}
		if err := tx.Create(&flow).Error; err != nil {
			return err
		}
		connection := model.ExternalConnection{
			Name: fmt.Sprintf("auto_conn_%d", suffix), BaseURL: "https://api.example.com",
			AllowedHosts: []string{"api.example.com"}, Enabled: true,
		}
		if err := tx.Create(&connection).Error; err != nil {
			return err
		}
		operation := model.ExternalOperation{
			ConnectionID: connection.ID, Name: "notify", Method: "POST", Path: "/notify",
			TimeoutMs: 5000, Idempotent: true, Enabled: true,
		}
		if err := tx.Create(&operation).Error; err != nil {
			return err
		}
		saved, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1, []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionStartFlow, Config: map[string]any{
				"flow_id": flow.ID,
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "field", "field": "note"}, "target": "note", "type": "input", "missing": "skip"}},
			}},
			{ActionType: model.AutomationActionCallConnection, Config: map[string]any{
				"connection_id": connection.ID, "operation_id": operation.ID,
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "created"}, "target": "event", "type": "input", "missing": "error"}},
			}},
		})
		if err != nil || len(saved) != 2 {
			return fmt.Errorf("save flow/connection actions: %+v %v", saved, err)
		}
		if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", connection.ID).Update("enabled", false).Error; err != nil {
			return err
		}
		badConnection := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionCallConnection, Config: map[string]any{
				"connection_id": connection.ID, "operation_id": operation.ID,
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "created"}, "target": "event", "type": "input", "missing": "error"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badConnection); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("disabled connection accepted: %v", err)
		}
		badFlow := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionStartFlow, Config: map[string]any{"flow_id": flow.ID + 1000}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badFlow); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("unknown flow accepted: %v", err)
		}
		badCrossEntityCurrent := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": other.ID, "record_ref": "current",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "x"}, "target": "note", "type": "input", "missing": "error"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badCrossEntityCurrent); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("cross-entity current locator accepted: %v", err)
		}
		badLocator := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": source.ID, "record_ref": "field:note",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "x"}, "target": "note", "type": "input", "missing": "error"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badLocator); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("input field locator accepted: %v", err)
		}
		badMappingType := []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": source.ID, "record_ref": "current",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "field", "field": "note"}, "target": "total", "type": "number", "missing": "skip"}},
			}},
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 2, badMappingType); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("incompatible mapping type accepted: %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("action config test: %v", err)
	}
}

func TestAutomationEnableRevalidatesActionsAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback enable revalidation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("auto_enable_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "enable")
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "启停校验", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: false, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1, []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": source.ID, "record_ref": "current",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "x"}, "target": "not_exists", "type": "input", "missing": "error"}},
			}},
		}); err != nil {
			return fmt.Errorf("disabled automation should accept draft action: %w", err)
		}
		input := entity.EntityAutomationInput{
			Name: "启停校验", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause", ExpectedVersion: 2,
		}
		if _, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, automation.ID, input); !errors.Is(err, entity.ErrValidateFailed) {
			return fmt.Errorf("enabling invalid actions accepted: %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("enable revalidation test: %v", err)
	}
}

func TestAutomationCycleBlockedAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback cycle test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("auto_cycle_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled, IsSuper: true}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		entityA, fieldsA := seedAutomationEntity(t, tx, suffix, runner.ID, "cyclea")
		entityB, fieldsB := seedAutomationEntity(t, tx, suffix+1, runner.ID, "cycleb")
		automationA, err := entity.SaveEntityAutomation(tx, runner.ID, entityA.ID, 0, entity.EntityAutomationInput{
			Name: "A→B", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"state"}},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, entityA.ID, automationA.ID, 1, []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": entityB.ID, "record_ref": "field:total",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "from-a"}, "target": "state", "type": "input", "missing": "error"}},
			}},
		}); err != nil {
			return err
		}
		automationB, err := entity.SaveEntityAutomation(tx, runner.ID, entityB.ID, 0, entity.EntityAutomationInput{
			Name: "B→A", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"state"}},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, entityB.ID, automationB.ID, 1, []entity.EntityAutomationActionInput{
			{ActionType: model.AutomationActionUpdateRecord, Config: map[string]any{
				"target_entity_id": entityA.ID, "record_ref": "field:amount",
				"mapping": []any{map[string]any{"source": map[string]any{"kind": "literal", "value": "from-b"}, "target": "state", "type": "input", "missing": "error"}},
			}},
		}); err != nil {
			return err
		}
		recordA, err := entity.CreateRecord(tx, entityA, fieldsA, runner.ID, 0, false, map[string]any{"amount": 1, "state": "start", "note": "A"})
		if err != nil {
			return err
		}
		recordB, err := entity.CreateRecord(tx, entityB, fieldsB, runner.ID, 0, false, map[string]any{"amount": recordA, "state": "init", "note": "B"})
		if err != nil {
			return err
		}
		var rowA map[string]any
		if err := tx.Table(entity.EntityTableName(entityA.APIName)).Where("id = ?", recordA).Take(&rowA).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(tx, entityA, fieldsA, runner.ID, 0, false, recordA, map[string]any{"total": recordB}, rowA["update_time"]); err != nil {
			return err
		}
		rowA = nil
		if err := tx.Table(entity.EntityTableName(entityA.APIName)).Where("id = ?", recordA).Take(&rowA).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(tx, entityA, fieldsA, runner.ID, 0, false, recordA, map[string]any{"state": "go"}, rowA["update_time"]); err != nil {
			return err
		}
		for step := 0; step < 5; step++ {
			if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
				return err
			}
		}
		var finalA, finalB map[string]any
		if err := tx.Table(entity.EntityTableName(entityA.APIName)).Where("id = ?", recordA).Take(&finalA).Error; err != nil {
			return err
		}
		if err := tx.Table(entity.EntityTableName(entityB.APIName)).Where("id = ?", recordB).Take(&finalB).Error; err != nil {
			return err
		}
		if fmt.Sprint(finalA["state"]) != "from-b" || fmt.Sprint(finalB["state"]) != "from-a" {
			return fmt.Errorf("cycle states: A=%v B=%v", finalA["state"], finalB["state"])
		}
		var runsA, runsB int64
		if err := tx.Model(&model.EntityAutomationRun{}).Where("automation_id = ?", automationA.ID).Count(&runsA).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.EntityAutomationRun{}).Where("automation_id = ?", automationB.ID).Count(&runsB).Error; err != nil {
			return err
		}
		if runsA != 1 || runsB != 1 {
			return fmt.Errorf("cycle runs: A=%d B=%d", runsA, runsB)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("cycle test: %v", err)
	}
}

func TestAutomationExecutionRechecksRuntimeMenuAccessAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback access automation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("auto_access_%d", suffix), Nickname: "受限执行人",
			Status: model.UserStatusEnabled,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "access")
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "受限执行", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
			FailurePolicy: "pause",
		})
		if err != nil {
			return err
		}
		if _, err := entity.SaveEntityAutomationActions(tx, runner.ID, source.ID, automation.ID, 1,
			[]entity.EntityAutomationActionInput{{
				ActionType: model.AutomationActionSendMessage,
				Config: map[string]any{"mapping": []any{
					map[string]any{
						"source": map[string]any{"kind": "literal", "value": runner.ID},
						"target": "receiver", "type": "number", "missing": "error",
					},
				}},
			}}); err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1, "note": "待处理",
		})
		if err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		var paused model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Order("id desc").Take(&paused).Error; err != nil {
			return err
		}
		if paused.Status != model.AutomationRunStatusPaused || !strings.Contains(paused.ErrorSummary, "无权访问来源实体") {
			return fmt.Errorf("menu access was not rechecked: %+v", paused)
		}
		role := model.Role{Name: "自动化执行角色", Code: fmt.Sprintf("auto_access_%d", suffix), Status: 1}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title: "自动化实体", Path: "/app/entities/" + fmt.Sprint(source.ID),
			TargetType: model.MenuTargetTypeEntity, TargetID: source.ID, Status: 1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{UserID: runner.ID, RoleID: role.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
			return err
		}
		if _, err := RetryAutomationRun(tx, runner.ID, source.ID, automation.ID, paused.ID); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now(), 10); err != nil {
			return err
		}
		if err := tx.First(&paused, paused.ID).Error; err != nil {
			return err
		}
		if paused.Status != model.AutomationRunStatusCompleted {
			return fmt.Errorf("run after menu grant: %+v", paused)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("runtime access automation test: %v", err)
	}
}
