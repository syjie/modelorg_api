package automation

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/external"
)

func TestDateAutomationWriteTimeRearmAndRuleDisableAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback date reliability test")
	const dueRecordCount = 501
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("date_rearm_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "datereliability")
		now := time.Now().Truncate(time.Second)
		recordIDs := make([]int64, 0, dueRecordCount)
		for index := 0; index < dueRecordCount; index++ {
			id, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
				"amount": index, "state": "open", "note": fmt.Sprintf("到期-%d", index),
				"due": now.Add(-time.Hour),
			})
			if err != nil {
				return err
			}
			recordIDs = append(recordIDs, id)
		}

		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "全量到期扫描", TriggerType: "date_reached",
			TriggerJSON: map[string]any{"field": "due"}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause", Actions: &emptyActions,
		})
		if err != nil {
			return err
		}
		enqueued, err := entity.EnqueueDateReachedAutomations(tx, now)
		if err != nil {
			return err
		}
		if enqueued != dueRecordCount {
			return fmt.Errorf("date scan enqueued %d, want %d", enqueued, dueRecordCount)
		}
		var runCount int64
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("automation_id = ?", automation.ID).Count(&runCount).Error; err != nil {
			return err
		}
		if runCount != dueRecordCount {
			return fmt.Errorf("date run count = %d, want %d", runCount, dueRecordCount)
		}

		recordID := recordIDs[0]
		var row map[string]any
		if err := tx.Table(entity.EntityTableName(source.APIName)).
			Where("id = ?", recordID).Take(&row).Error; err != nil {
			return err
		}
		future := now.Add(2 * time.Hour)
		if err := entity.UpdateRecord(
			tx, source, fields, runner.ID, 0, false, recordID,
			map[string]any{"due": future}, row["update_time"],
		); err != nil {
			return err
		}
		row = nil
		if err := tx.Table(entity.EntityTableName(source.APIName)).
			Where("id = ?", recordID).Take(&row).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(
			tx, source, fields, runner.ID, 0, false, recordID,
			map[string]any{"due": now.Add(-time.Hour)}, row["update_time"],
		); err != nil {
			return err
		}
		var runs []model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Order("id asc").Find(&runs).Error; err != nil {
			return err
		}
		if len(runs) != 3 {
			return fmt.Errorf("rearmed date runs = %d, want 3", len(runs))
		}
		if runs[0].Status != model.AutomationRunStatusCanceled ||
			runs[1].Status != model.AutomationRunStatusCanceled ||
			runs[2].Status != model.AutomationRunStatusPending {
			return fmt.Errorf("rearmed statuses = %s,%s,%s", runs[0].Status, runs[1].Status, runs[2].Status)
		}
		keys := map[string]bool{}
		for _, run := range runs {
			if keys[run.IdempotencyKey] {
				return fmt.Errorf("duplicate rearmed idempotency key: %s", run.IdempotencyKey)
			}
			keys[run.IdempotencyKey] = true
		}
		if runs[0].ChangeKey == runs[1].ChangeKey || runs[1].ChangeKey == runs[2].ChangeKey {
			return fmt.Errorf("date rearm did not advance change version: %+v", runs)
		}

		if _, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, automation.ID, entity.EntityAutomationInput{
			Name: "全量到期扫描", TriggerType: "date_reached",
			TriggerJSON: map[string]any{"field": "due"}, ConditionJSON: map[string]any{},
			Enabled: false, RunAsUID: runner.ID, FailurePolicy: "pause",
			ExpectedVersion: automation.Version,
		}); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("automation_id = ? AND status IN ?", automation.ID, []string{
				model.AutomationRunStatusPending,
				model.AutomationRunStatusRunning,
				model.AutomationRunStatusRetrying,
				model.AutomationRunStatusPaused,
			}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 {
			return fmt.Errorf("disabled rule left %d active plans", active)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("date reliability test: %v", err)
	}
}

func TestDateAutomationScanQuotesReservedFieldNamesAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback reserved date field test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("date_reserved_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "date_reserved")
		table := entity.EntityTableName(source.APIName)
		if err := tx.Exec("ALTER TABLE " + table + ` ADD COLUMN "order" timestamptz`).Error; err != nil {
			return err
		}
		field := model.EntityField{
			EntityID: source.ID, Field: "order", Type: "datetime",
			Label: "保留字日期", Status: model.FieldStatusEnabled,
		}
		if err := tx.Create(&field).Error; err != nil {
			return err
		}
		now := time.Now().Truncate(time.Second)
		if err := tx.Table(table).Create(map[string]any{
			"title": "保留字日期记录",
			"order": now.Add(-time.Hour),
		}).Error; err != nil {
			return err
		}
		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "保留字日期扫描", TriggerType: "date_reached",
				TriggerJSON: map[string]any{"field": "order"}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &emptyActions,
			},
		)
		if err != nil {
			return err
		}
		enqueued, err := entity.EnqueueDateReachedAutomations(tx, now)
		if err != nil {
			return fmt.Errorf("enqueue reserved date field: %w", err)
		}
		if enqueued != 1 {
			return fmt.Errorf("reserved date field enqueued %d, want 1", enqueued)
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Take(&run).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusPending || run.ScheduledFor == nil {
			return fmt.Errorf("reserved date field run = %+v", run)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("reserved date field scan test: %v", err)
	}
}

func TestAutomationRunActionUsesImmutableConfigSnapshotAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback action snapshot test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("snapshot_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "snapshot")
		actionsV1 := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionSendMessage,
			Config: map[string]any{"mapping": []any{
				map[string]any{"source": map[string]any{"kind": "literal", "value": runner.ID}, "target": "receiver", "type": "number", "missing": "error"},
				map[string]any{"source": map[string]any{"kind": "literal", "value": "版本一"}, "target": "title", "type": "input", "missing": "error"},
			}},
		}}
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "动作快照", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
			FailurePolicy: "pause", Actions: &actionsV1,
		})
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1, "note": "快照",
		})
		if err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Take(&run).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
			return err
		}
		if !containsJSONValue(action.ConfigJSON, "版本一") {
			return fmt.Errorf("snapshot config missing V1 value: %+v", action.ConfigJSON)
		}
		actionsV2 := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionSendMessage,
			Config: map[string]any{"mapping": []any{
				map[string]any{"source": map[string]any{"kind": "literal", "value": runner.ID}, "target": "receiver", "type": "number", "missing": "error"},
				map[string]any{"source": map[string]any{"kind": "literal", "value": "版本二"}, "target": "title", "type": "input", "missing": "error"},
			}},
		}}
		if _, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, automation.ID, entity.EntityAutomationInput{
			Name: "动作快照", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
			FailurePolicy: "pause", ExpectedVersion: automation.Version, Actions: &actionsV2,
		}); err != nil {
			return err
		}
		action = model.EntityAutomationRunAction{}
		if err := tx.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
			return err
		}
		if containsJSONValue(action.ConfigJSON, "版本二") || !containsJSONValue(action.ConfigJSON, "版本一") {
			return fmt.Errorf("old run action was overwritten with V2 config: %+v", action.ConfigJSON)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("action snapshot test: %v", err)
	}
}

func TestMaintenanceTaskRegistersAutomationChangeAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback maintenance automation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{Username: fmt.Sprintf("maintenance_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "maintenance")
		var noteField model.EntityField
		for _, field := range fields {
			if field.Field == "note" {
				noteField = field
				break
			}
		}
		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "回填监听", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"note"}},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
			FailurePolicy: "pause", Actions: &emptyActions,
		})
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1, "note": "",
		})
		if err != nil {
			return err
		}
		task, err := entity.CreateMaintenanceTask(tx, runner.ID, source.ID, entity.MaintenanceTaskInput{
			FieldID: noteField.ID, TaskType: "fill_empty",
			ConfigJSON: map[string]any{"value": "回填值"},
		})
		if err != nil {
			return err
		}
		if _, err := entity.RunMaintenanceTask(
			tx, runner.ID, 0, source.ID, task.ID, 5,
		); err != nil {
			return err
		}
		var runs int64
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Count(&runs).Error; err != nil {
			return err
		}
		if runs != 1 {
			return fmt.Errorf("maintenance automation runs = %d, want 1", runs)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("maintenance automation test: %v", err)
	}
}

func TestConcurrentAutomationTargetUpdatesRemainDistinctAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{Username: fmt.Sprintf("target_lock_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	target, fields := seedAutomationEntity(t, db, suffix, runner.ID, "targetlock")
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(db, runner.ID, target.ID, 0, entity.EntityAutomationInput{
		Name: "目标变更", TriggerType: "field_change", TriggerJSON: map[string]any{"fields": []any{"note"}},
		ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
		FailurePolicy: "pause", Actions: &emptyActions,
	})
	if err != nil {
		t.Fatalf("save target automation: %v", err)
	}
	recordID, err := entity.CreateRecord(db, target, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "初始",
	})
	if err != nil {
		t.Fatalf("create target record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{target.ID}, automation.ID,
			[]string{entity.EntityTableName(target.APIName)},
		)
	})
	var row map[string]any
	if err := db.Table(entity.EntityTableName(target.APIName)).
		Where("id = ?", recordID).Take(&row).Error; err != nil {
		t.Fatalf("read target version: %v", err)
	}
	current, ok := row["update_time"].(time.Time)
	if !ok {
		t.Fatalf("target update_time is invalid: %v", row["update_time"])
	}
	fixedTime := current.Add(-time.Minute)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, value := range []string{"并发一", "并发二"} {
		go func(value string) {
			<-start
			results <- entity.UpdateRecordByAutomation(
				apptime.WithDB(db, fixedTime), target, fields, runner.ID, 0, false, recordID,
				map[string]any{"note": value},
			)
		}(value)
	}
	close(start)
	for index := 0; index < 2; index++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent target update: %v", err)
		}
	}
	var runs []model.EntityAutomationRun
	if err := db.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
		Order("id asc").Find(&runs).Error; err != nil {
		t.Fatalf("load target runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("concurrent target runs = %d, want 2", len(runs))
	}
	if runs[0].ChangeKey == runs[1].ChangeKey {
		t.Fatalf("concurrent target updates shared change key %s", runs[0].ChangeKey)
	}
	if runs[0].IdempotencyKey == runs[1].IdempotencyKey {
		t.Fatalf("concurrent target updates shared idempotency key")
	}
}

func TestAutomationDisableWaitsForRunningActionAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	called := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("idempotency key header is missing")
		}
		select {
		case called <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	suffix := time.Now().UnixNano()
	runner := model.User{Username: fmt.Sprintf("disable_wait_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled, IsSuper: true}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "disablewait")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("disable_wait_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "等待测试", Method: http.MethodPost,
		Path: "/slow", TimeoutMs: 5000, Idempotent: true, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID, "operation_id": operation.ID,
			"mapping": []any{map[string]any{
				"source": map[string]any{"kind": "literal", "value": 1},
				"target": "amount", "type": "number", "missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
		Name: "停用等待", TriggerType: "after_create", TriggerJSON: map[string]any{},
		ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: runner.ID,
		FailurePolicy: "pause", Actions: &actions,
	})
	if err != nil {
		t.Fatalf("save waiting automation: %v", err)
	}
	recordID, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "等待",
	})
	if err != nil {
		t.Fatalf("create source record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})

	processDone := make(chan error, 1)
	go func() {
		_, err := ProcessDue(db, time.Now(), 10)
		processDone <- err
	}()
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("external action did not start")
	}
	disableDone := make(chan error, 1)
	go func() {
		_, err := entity.SaveEntityAutomation(db, runner.ID, source.ID, automation.ID, entity.EntityAutomationInput{
			Name: "停用等待", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: false, RunAsUID: runner.ID,
			FailurePolicy: "pause", ExpectedVersion: automation.Version,
		})
		disableDone <- err
	}()
	select {
	case err := <-disableDone:
		t.Fatalf("disable committed while action was in flight: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-processDone; err != nil {
		t.Fatalf("process due: %v", err)
	}
	if err := <-disableDone; err != nil {
		t.Fatalf("disable automation: %v", err)
	}
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
		Order("id desc").Take(&run).Error; err != nil {
		t.Fatalf("load waiting run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCompleted &&
		run.Status != model.AutomationRunStatusCanceled {
		t.Fatalf("waiting run status = %s, want completed or canceled", run.Status)
	}
	var action model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
		t.Fatalf("load waiting action: %v", err)
	}
	if action.Status != model.AutomationActionStatusCompleted {
		t.Fatalf("action status = %s, want completed", action.Status)
	}
}

func TestAutomationDateAdjustmentWaitsForRunningActionAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	called := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case called <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	suffix := time.Now().UnixNano()
	runner := model.User{Username: fmt.Sprintf("date_wait_%d", suffix), Nickname: "执行人", Status: model.UserStatusEnabled, IsSuper: true}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "datewait")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("date_wait_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "日期等待", Method: http.MethodPost,
		Path: "/date-slow", TimeoutMs: 5000, Idempotent: true, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID, "operation_id": operation.ID,
			"mapping": []any{map[string]any{
				"source": map[string]any{"kind": "literal", "value": 1},
				"target": "amount", "type": "number", "missing": "error",
			}},
		},
	}}
	now := time.Now()
	automation, err := entity.SaveEntityAutomation(db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
		Name: "日期竞态", TriggerType: "date_reached",
		TriggerJSON: map[string]any{"field": "due"}, ConditionJSON: map[string]any{},
		Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause", Actions: &actions,
	})
	if err != nil {
		t.Fatalf("save date automation: %v", err)
	}
	recordID, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "日期等待", "due": now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("create source record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	var row map[string]any
	if err := db.Table(entity.EntityTableName(source.APIName)).
		Where("id = ?", recordID).Take(&row).Error; err != nil {
		t.Fatalf("read source version: %v", err)
	}
	processDone := make(chan error, 1)
	go func() {
		_, err := ProcessDue(db, now, 10)
		processDone <- err
	}()
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("date action did not start")
	}
	updateDone := make(chan error, 1)
	go func() {
		updateDone <- entity.UpdateRecord(
			db, source, fields, runner.ID, 0, false, recordID,
			map[string]any{"due": now.Add(2 * time.Hour)}, row["update_time"],
		)
	}()
	select {
	case err := <-updateDone:
		t.Fatalf("date update committed while action was in flight: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-processDone; err != nil {
		t.Fatalf("process due: %v", err)
	}
	if err := <-updateDone; err != nil {
		t.Fatalf("adjust date: %v", err)
	}
	var futureRuns []model.EntityAutomationRun
	if err := db.Where(
		"automation_id = ? AND record_id = ? AND scheduled_for > ?",
		automation.ID, recordID, now.Add(time.Hour),
	).Order("id asc").Find(&futureRuns).Error; err != nil {
		t.Fatalf("load future date runs: %v", err)
	}
	if len(futureRuns) != 1 || futureRuns[0].Status != model.AutomationRunStatusPending {
		t.Fatalf("future date runs = %+v, want one pending", futureRuns)
	}
}

func TestSaveEntityAutomationActionsCancelsOldVersionPlansAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("actions_cancel_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "actionscancel")
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "动作更新取消计划", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
			Actions: &emptyActions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	_, err = entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "待执行",
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})

	if _, err := entity.SaveEntityAutomationActions(
		db, runner.ID, source.ID, automation.ID, automation.Version, []entity.EntityAutomationActionInput{},
	); err != nil {
		t.Fatalf("save actions: %v", err)
	}
	var active int64
	if err := db.Model(&model.EntityAutomationRun{}).
		Where(
			"automation_id = ? AND status IN ?",
			automation.ID,
			[]string{
				model.AutomationRunStatusPending,
				model.AutomationRunStatusRunning,
				model.AutomationRunStatusRetrying,
				model.AutomationRunStatusPaused,
			},
		).
		Count(&active).Error; err != nil {
		t.Fatalf("count active plans: %v", err)
	}
	if active != 0 {
		t.Fatalf("saving actions left %d active plans", active)
	}
}

func TestAutomationRuleUpdateSerializesPendingPlanCreationAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("rule_fence_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "rulefence")
	recordID, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "原值",
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "并发停用", TriggerType: "field_change",
			TriggerJSON:   map[string]any{"fields": []any{"note"}},
			ConditionJSON: map[string]any{}, Enabled: true,
			RunAsUID: runner.ID, FailurePolicy: "pause", Actions: &emptyActions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})
	var row map[string]any
	if err := db.Table(entity.EntityTableName(source.APIName)).
		Where("id = ?", recordID).Take(&row).Error; err != nil {
		t.Fatalf("read record: %v", err)
	}

	entered, releaseInsert := blockAutomationRunInserts(t, db)
	updateDone := make(chan error, 1)
	go func() {
		updateDone <- entity.UpdateRecord(
			db, source, fields, runner.ID, 0, false, recordID,
			map[string]any{"note": "并发更新"}, row["update_time"],
		)
	}()
	waitForSignal(t, entered, "automation run insert")

	disableStarted := make(chan struct{})
	disableDone := make(chan error, 1)
	go func() {
		close(disableStarted)
		disableDone <- saveDisabledAutomation(
			db, runner.ID, source.ID, automation.ID, automation.Version,
			"并发停用", "field_change", map[string]any{"fields": []any{"note"}},
		)
	}()
	waitForSignal(t, disableStarted, "automation disable start")
	select {
	case err := <-disableDone:
		t.Fatalf("disable committed before pending plan insert was fenced: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	releaseInsert()
	if err := <-updateDone; err != nil {
		t.Fatalf("update record: %v", err)
	}
	if err := <-disableDone; err != nil {
		t.Fatalf("disable automation: %v", err)
	}
	assertNoActiveAutomationRuns(t, db, automation.ID)
}

func TestDateScanRuleUpdateSerializesCompensationPlanAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("scan_fence_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "scanfence")
	now := time.Now().Truncate(time.Second)
	_, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "到期", "due": now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "扫描并发停用", TriggerType: "date_reached",
			TriggerJSON:   map[string]any{"field": "due"},
			ConditionJSON: map[string]any{}, Enabled: true,
			RunAsUID: runner.ID, FailurePolicy: "pause", Actions: &emptyActions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})

	entered, releaseInsert := blockAutomationRunInserts(t, db)
	scanDone := make(chan error, 1)
	go func() {
		enqueued, err := entity.EnqueueDateReachedAutomations(db, now)
		if err == nil && enqueued != 1 {
			err = fmt.Errorf("enqueued %d date plans, want 1", enqueued)
		}
		scanDone <- err
	}()
	waitForSignal(t, entered, "date scan run insert")

	disableStarted := make(chan struct{})
	disableDone := make(chan error, 1)
	go func() {
		close(disableStarted)
		disableDone <- saveDisabledAutomation(
			db, runner.ID, source.ID, automation.ID, automation.Version,
			"扫描并发停用", "date_reached", map[string]any{"field": "due"},
		)
	}()
	waitForSignal(t, disableStarted, "automation disable start")
	select {
	case err := <-disableDone:
		t.Fatalf("disable committed before scan compensation was fenced: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	releaseInsert()
	if err := <-scanDone; err != nil {
		t.Fatalf("scan date plans: %v", err)
	}
	if err := <-disableDone; err != nil {
		t.Fatalf("disable automation: %v", err)
	}
	assertNoActiveAutomationRuns(t, db, automation.ID)
}

func TestDatePlanRearmSurvivesBlockedAutomationChainAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("date_chain_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "datechain")
	now := time.Now().Truncate(time.Second)
	firstDue := now.Add(-2 * time.Hour)
	secondDue := now.Add(time.Hour)
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "递归链日期重排", TriggerType: "date_reached",
			TriggerJSON:   map[string]any{"field": "due"},
			ConditionJSON: map[string]any{}, Enabled: true,
			RunAsUID: runner.ID, FailurePolicy: "pause", Actions: &emptyActions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	recordID, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "重排", "due": firstDue,
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})
	chainDB := entity.WithAutomationContext(db, entity.AutomationTriggerContext{
		Depth: entity.MaxAutomationTriggerDepth,
		Chain: fmt.Sprintf("%d:%d", source.ID, recordID),
	})
	var row map[string]any
	if err := db.Table(entity.EntityTableName(source.APIName)).
		Where("id = ?", recordID).Take(&row).Error; err != nil {
		t.Fatalf("read first version: %v", err)
	}
	if err := entity.UpdateRecord(
		chainDB, source, fields, runner.ID, 0, false, recordID,
		map[string]any{"due": secondDue}, row["update_time"],
	); err != nil {
		t.Fatalf("move date away: %v", err)
	}
	row = nil
	if err := db.Table(entity.EntityTableName(source.APIName)).
		Where("id = ?", recordID).Take(&row).Error; err != nil {
		t.Fatalf("read second version: %v", err)
	}
	if err := entity.UpdateRecord(
		chainDB, source, fields, runner.ID, 0, false, recordID,
		map[string]any{"due": firstDue}, row["update_time"],
	); err != nil {
		t.Fatalf("restore original date: %v", err)
	}

	var active []model.EntityAutomationRun
	if err := db.Where(
		"automation_id = ? AND record_id = ? AND status IN ?",
		automation.ID, recordID,
		[]string{
			model.AutomationRunStatusPending,
			model.AutomationRunStatusRunning,
			model.AutomationRunStatusRetrying,
			model.AutomationRunStatusPaused,
		},
	).Order("id asc").Find(&active).Error; err != nil {
		t.Fatalf("load active date plans: %v", err)
	}
	if len(active) != 1 || active[0].ScheduledFor == nil ||
		!active[0].ScheduledFor.Equal(firstDue) {
		t.Fatalf("active date plans after T->T2->T = %+v", active)
	}

	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", active[0].ID).
		Update("status", model.AutomationRunStatusCanceled).Error; err != nil {
		t.Fatalf("invalidate active plan for scan compensation: %v", err)
	}
	enqueued, err := entity.EnqueueDateReachedAutomations(db, now)
	if err != nil {
		t.Fatalf("scan canceled date plan: %v", err)
	}
	if enqueued != 1 {
		t.Fatalf("scan enqueued %d canceled date plans, want 1", enqueued)
	}
	var compensated model.EntityAutomationRun
	if err := db.Where(
		"automation_id = ? AND record_id = ? AND status = ?",
		automation.ID, recordID, model.AutomationRunStatusPending,
	).First(&compensated).Error; err != nil {
		t.Fatalf("load compensated date plan: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", compensated.ID).
		Update("status", model.AutomationRunStatusCanceled).Error; err != nil {
		t.Fatalf("invalidate scan-generated plan: %v", err)
	}
	enqueued, err = entity.EnqueueDateReachedAutomations(db, now)
	if err != nil {
		t.Fatalf("rescan invalidated scan plan: %v", err)
	}
	if enqueued != 1 {
		t.Fatalf("rescan enqueued %d invalidated scan plans, want 1", enqueued)
	}
	var pending int64
	if err := db.Model(&model.EntityAutomationRun{}).
		Where(
			"automation_id = ? AND record_id = ? AND status = ?",
			automation.ID, recordID, model.AutomationRunStatusPending,
		).Count(&pending).Error; err != nil {
		t.Fatalf("count compensated date plans: %v", err)
	}
	if pending != 1 {
		t.Fatalf("compensated pending date plans = %d, want 1", pending)
	}
}

func TestExpiredRunningAutomationLeaseIsRecoveredAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("lease_safe_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "leasesafe")
	emptyActions := []entity.EntityAutomationActionInput{}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "租约恢复", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
			Actions: &emptyActions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "待恢复",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).First(&run).Error; err != nil {
		t.Fatalf("load pending run: %v", err)
	}
	expired := time.Now().Add(-time.Minute)
	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", run.ID).
		Updates(map[string]any{
			"status":      model.AutomationRunStatusRunning,
			"lease_until": expired,
			"attempts":    1,
		}).Error; err != nil {
		t.Fatalf("expire run lease: %v", err)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("process expired run: %v", err)
	}
	run = model.EntityAutomationRun{}
	if err := db.Where("automation_id = ?", automation.ID).First(&run).Error; err != nil {
		t.Fatalf("reload recovered run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCompleted || run.Attempts != 2 {
		t.Fatalf("recovered run = %+v, want completed on second claim", run)
	}
}

func TestExpiredNonIdempotentExternalRunPausesWithoutRecallAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("lease_uncertain_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "leaseuncertain")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("lease_uncertain_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "非幂等", Method: http.MethodPost,
		Path: "/once", TimeoutMs: 5000, Idempotent: false, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID, "operation_id": operation.ID,
			"mapping": []any{map[string]any{
				"source": map[string]any{"kind": "literal", "value": 1},
				"target": "amount", "type": "number", "missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "租约非幂等", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "retry",
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "中断",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).First(&run).Error; err != nil {
		t.Fatalf("load pending run: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", run.ID).
		Updates(map[string]any{
			"status":      model.AutomationRunStatusRunning,
			"lease_until": time.Now().Add(-time.Minute),
			"attempts":    1,
		}).Error; err != nil {
		t.Fatalf("expire run lease: %v", err)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("process expired run: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expired non-idempotent action made %d HTTP calls, want 0", calls.Load())
	}
	if err := db.First(&run, run.ID).Error; err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if run.Status != model.AutomationRunStatusPaused {
		t.Fatalf("run status = %s, want paused", run.Status)
	}
	var action model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).First(&action).Error; err != nil {
		t.Fatalf("load action: %v", err)
	}
	if action.Status != model.AutomationActionStatusUncertain {
		t.Fatalf("action status = %s, want uncertain", action.Status)
	}
}

func TestRetryingNonIdempotentExternalCrashKeepsAttemptUncertainAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("retry_crash_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "retrycrash")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("retry_crash_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "重试非幂等", Method: http.MethodPost,
		Path: "/once", TimeoutMs: 5000, Idempotent: false, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID, "operation_id": operation.ID,
			"mapping": []any{map[string]any{
				"source": map[string]any{"kind": "literal", "value": 1},
				"target": "amount", "type": "number", "missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "重试崩溃", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "retry",
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "重试中断",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).Take(&run).Error; err != nil {
		t.Fatalf("load pending run: %v", err)
	}
	var action model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
		t.Fatalf("load pending action: %v", err)
	}
	now := time.Now()
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", run.ID).Updates(map[string]any{
		"status":        model.AutomationRunStatusRetrying,
		"attempts":      1,
		"next_run_time": now.Add(-time.Minute),
	}).Error; err != nil {
		t.Fatalf("prepare retrying run: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRunAction{}).Where("id = ?", action.ID).Updates(map[string]any{
		"status":        model.AutomationActionStatusFailed,
		"attempts":      1,
		"error_summary": "首次执行失败",
	}).Error; err != nil {
		t.Fatalf("prepare failed action: %v", err)
	}
	claimed, err := claimDueRuns(db, now, 10)
	if err != nil {
		t.Fatalf("claim retrying run: %v", err)
	}
	var claimedRun *model.EntityAutomationRun
	for index := range claimed {
		if claimed[index].ID == run.ID {
			claimedRun = &claimed[index]
			break
		}
	}
	if claimedRun == nil || claimedRun.Attempts != 2 {
		t.Fatalf("claimed runs = %+v, want run %d at attempt 2", claimed, run.ID)
	}
	crash := errors.New("模拟外部调用后进程中断导致事务回滚")
	var actionUpdates atomic.Int32
	callbackName := fmt.Sprintf("test:interrupt_external_completion:%d", suffix)
	if err := db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != (model.EntityAutomationRunAction{}).TableName() {
			return
		}
		if actionUpdates.Add(1) == 3 {
			panic(crash)
		}
	}); err != nil {
		t.Fatalf("register external interruption: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Callback().Update().Remove(callbackName); err != nil {
			t.Errorf("remove external interruption: %v", err)
		}
	})
	executed := make(chan any, 1)
	go func() {
		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			_ = executeRun(db, *claimedRun, now)
		}()
		executed <- recovered
	}()
	if recovered := <-executed; recovered != crash {
		t.Fatalf("executeRun interruption = %v, want simulated crash", recovered)
	}
	if calls.Load() != 1 {
		t.Fatalf("external calls before recovery = %d, want 1", calls.Load())
	}
	if err := db.First(&action, action.ID).Error; err != nil {
		t.Fatalf("reload durable action attempt: %v", err)
	}
	if action.Status != model.AutomationActionStatusRunning || action.Attempts != 2 {
		t.Fatalf("durable action after rollback = %+v, want running at attempt 2", action)
	}
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", run.ID).
		Update("lease_until", now.Add(-time.Minute)).Error; err != nil {
		t.Fatalf("expire retrying run lease: %v", err)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("recover interrupted retry: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("recovery repeated non-idempotent external call, calls = %d", calls.Load())
	}
	if err := db.First(&run, run.ID).Error; err != nil {
		t.Fatalf("reload recovered run: %v", err)
	}
	if run.Status != model.AutomationRunStatusPaused {
		t.Fatalf("recovered run status = %s, want paused", run.Status)
	}
	if err := db.First(&action, action.ID).Error; err != nil {
		t.Fatalf("reload recovered action: %v", err)
	}
	if action.Status != model.AutomationActionStatusUncertain || action.Attempts != 2 {
		t.Fatalf("recovered action = %+v, want uncertain at attempt 2", action)
	}
}

func TestNonIdempotentExternalStateWriteFailureCannotReplayAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	fixture := seedExternalAutomationFixture(
		t, db, server.URL, "external_state_failure", false, "retry",
	)
	var actionUpdates atomic.Int32
	callbackName := fmt.Sprintf("test:fail_external_state:%d", time.Now().UnixNano())
	if err := db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != (model.EntityAutomationRunAction{}).TableName() {
			return
		}
		if actionUpdates.Add(1) >= 3 {
			_ = tx.AddError(errors.New("模拟外部动作状态持续落库失败"))
		}
	}); err != nil {
		t.Fatalf("register action state failure: %v", err)
	}
	removed := false
	t.Cleanup(func() {
		if !removed {
			_ = db.Callback().Update().Remove(callbackName)
		}
	})
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("process external action with state failure: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("external calls before recovery = %d, want 1", calls.Load())
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, fixture.run.ID).Error; err != nil {
		t.Fatalf("reload paused run: %v", err)
	}
	if run.Status != model.AutomationRunStatusPaused {
		t.Fatalf("run status after uncertain state failure = %s, want paused", run.Status)
	}
	var action model.EntityAutomationRunAction
	if err := db.First(&action, fixture.action.ID).Error; err != nil {
		t.Fatalf("reload durable action: %v", err)
	}
	if action.Status != model.AutomationActionStatusRunning || action.Attempts != 1 {
		t.Fatalf("durable action after state failure = %+v", action)
	}
	if err := db.Callback().Update().Remove(callbackName); err != nil {
		t.Fatalf("remove action state failure: %v", err)
	}
	removed = true
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", run.ID).Updates(map[string]any{
		"status":        model.AutomationRunStatusPending,
		"error_summary": "",
		"next_run_time": nil,
		"lease_until":   nil,
		"finish_time":   nil,
	}).Error; err != nil {
		t.Fatalf("requeue interrupted non-idempotent run: %v", err)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("process requeued non-idempotent run: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("requeued non-idempotent action made %d calls, want 1", calls.Load())
	}
	if err := db.First(&action, action.ID).Error; err != nil {
		t.Fatalf("reload reconciled action: %v", err)
	}
	if action.Status != model.AutomationActionStatusUncertain {
		t.Fatalf("requeued action status = %s, want uncertain", action.Status)
	}
}

func TestExternalOperationIdempotencyCannotChangeDuringCallAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	called := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case called <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	defer releaseOnce.Do(func() { close(release) })
	fixture := seedExternalAutomationFixture(
		t, db, server.URL, "external_idempotency_lock", true, "pause",
	)
	now := time.Now()
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", fixture.run.ID).Updates(map[string]any{
		"status":      model.AutomationRunStatusRunning,
		"attempts":    1,
		"lease_until": now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("claim fixture run: %v", err)
	}
	fixture.run.Status = model.AutomationRunStatusRunning
	fixture.run.Attempts = 1
	executed := make(chan error, 1)
	go func() {
		executed <- executeRun(db, fixture.run, now)
	}()
	waitForSignal(t, called, "external operation call")
	updateStarted := make(chan struct{})
	updated := make(chan error, 1)
	go func() {
		close(updateStarted)
		_, err := external.SaveOperation(
			db, fixture.runner.ID, fixture.connection.ID, fixture.operation.ID,
			external.OperationInput{
				Name: fixture.operation.Name, Method: fixture.operation.Method,
				Path: fixture.operation.Path, TimeoutMs: fixture.operation.TimeoutMs,
				Idempotent: false, Enabled: true,
			},
		)
		updated <- err
	}()
	<-updateStarted
	select {
	case err := <-updated:
		t.Fatalf("operation update completed during in-flight call: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-executed; err != nil {
		t.Fatalf("execute external action: %v", err)
	}
	if err := <-updated; err != nil {
		t.Fatalf("update operation after call: %v", err)
	}
	var operation model.ExternalOperation
	if err := db.First(&operation, fixture.operation.ID).Error; err != nil {
		t.Fatalf("reload operation: %v", err)
	}
	if operation.Idempotent {
		t.Fatalf("operation idempotency was not updated")
	}
}

type externalAutomationFixture struct {
	runner     model.User
	connection model.ExternalConnection
	operation  model.ExternalOperation
	run        model.EntityAutomationRun
	action     model.EntityAutomationRunAction
}

func seedExternalAutomationFixture(
	t *testing.T,
	db *gorm.DB,
	baseURL string,
	label string,
	idempotent bool,
	failurePolicy string,
) externalAutomationFixture {
	t.Helper()
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("%s_runner_%d", label, suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create external automation runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, label)
	connection := model.ExternalConnection{
		Name:         fmt.Sprintf("%s_conn_%d", label, suffix),
		BaseURL:      baseURL,
		AllowedHosts: []string{"127.0.0.1"},
		Enabled:      true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create external automation connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID,
		Name:         label,
		Method:       http.MethodPost,
		Path:         "/external",
		TimeoutMs:    5000,
		Idempotent:   idempotent,
		Enabled:      true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create external automation operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID,
			"operation_id":  operation.ID,
			"mapping": []any{map[string]any{
				"source":  map[string]any{"kind": "literal", "value": 1},
				"target":  "amount",
				"type":    "number",
				"missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: label, TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: failurePolicy,
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save external automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1,
		"note":   label,
	}); err != nil {
		t.Fatalf("create external automation source record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).
		Order("id desc").First(&run).Error; err != nil {
		t.Fatalf("load external automation run: %v", err)
	}
	var action model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).First(&action).Error; err != nil {
		t.Fatalf("load external automation action: %v", err)
	}
	return externalAutomationFixture{
		runner: runner, connection: connection, operation: operation,
		run: run, action: action,
	}
}

func TestAutomationPausesBeforeNextActionWhenIdentityDisabledAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	called := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("midrun_disable_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "midrundisable")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("midrun_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "等待", Method: http.MethodPost,
		Path: "/slow", TimeoutMs: 5000, Idempotent: true, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{
		{
			ActionType: model.AutomationActionCallConnection,
			Config: map[string]any{
				"connection_id": connection.ID, "operation_id": operation.ID,
				"mapping": []any{map[string]any{
					"source": map[string]any{"kind": "literal", "value": 1},
					"target": "amount", "type": "number", "missing": "error",
				}},
			},
		},
		{
			ActionType: model.AutomationActionSendMessage,
			Config: map[string]any{"mapping": []any{
				map[string]any{
					"source": map[string]any{"kind": "literal", "value": runner.ID},
					"target": "receiver", "type": "number", "missing": "error",
				},
				map[string]any{
					"source": map[string]any{"kind": "literal", "value": "不应发送"},
					"target": "title", "type": "input", "missing": "error",
				},
			}},
		},
	}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "动作间停用", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "双动作",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).First(&run).Error; err != nil {
		t.Fatalf("load pending run: %v", err)
	}
	t.Cleanup(func() {
		db.Where("biz_type = ? AND biz_id = ?", "entity_automation", run.ID).Delete(&model.Message{})
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	processDone := make(chan error, 1)
	go func() {
		_, err := ProcessDue(db, time.Now(), 10)
		processDone <- err
	}()
	waitForSignal(t, called, "first automation action")
	if err := db.Model(&model.User{}).Where("id = ?", runner.ID).
		Update("status", model.UserStatusDisabled).Error; err != nil {
		t.Fatalf("disable runner during action: %v", err)
	}
	close(release)
	if err := <-processDone; err != nil {
		t.Fatalf("process due: %v", err)
	}
	if err := db.First(&run, run.ID).Error; err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if run.Status != model.AutomationRunStatusPaused {
		t.Fatalf("run status = %s, want paused", run.Status)
	}
	var runActions []model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).Order("seq asc").Find(&runActions).Error; err != nil {
		t.Fatalf("load actions: %v", err)
	}
	if len(runActions) != 2 ||
		runActions[0].Status != model.AutomationActionStatusCompleted ||
		runActions[1].Status != model.AutomationActionStatusPending {
		t.Fatalf("run actions = %+v", runActions)
	}
	var messages int64
	if err := db.Model(&model.Message{}).
		Where("biz_type = ? AND biz_id = ?", "entity_automation", run.ID).
		Count(&messages).Error; err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if messages != 0 {
		t.Fatalf("disabled identity sent %d messages, want 0", messages)
	}
}

func TestNonIdempotentExternalCompletionFailurePausesWithoutRecallAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("completion_uncertain_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "completionuncertain")
	connection := model.ExternalConnection{
		Name: fmt.Sprintf("completion_conn_%d", suffix), BaseURL: server.URL,
		AllowedHosts: []string{"127.0.0.1"}, Enabled: true,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("create connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID, Name: "非幂等完成", Method: http.MethodPost,
		Path: "/once", TimeoutMs: 5000, Idempotent: false, Enabled: true,
	}
	if err := db.Create(&operation).Error; err != nil {
		t.Fatalf("create operation: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionCallConnection,
		Config: map[string]any{
			"connection_id": connection.ID, "operation_id": operation.ID,
			"mapping": []any{map[string]any{
				"source": map[string]any{"kind": "literal", "value": 1},
				"target": "amount", "type": "number", "missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "完成落库失败", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "retry",
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "只调用一次",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("id = ?", operation.ID).Delete(&model.ExternalOperation{})
		db.Where("id = ?", connection.ID).Delete(&model.ExternalConnection{})
	})
	var actionUpdates atomic.Int32
	callbackName := fmt.Sprintf("test:fail_external_completion:%d", suffix)
	if err := db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != (model.EntityAutomationRunAction{}).TableName() {
			return
		}
		if actionUpdates.Add(1) == 3 {
			_ = tx.AddError(errors.New("模拟外部动作完成状态落库失败"))
		}
	}); err != nil {
		t.Fatalf("register completion failure: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Callback().Update().Remove(callbackName); err != nil {
			t.Errorf("remove completion failure: %v", err)
		}
	})

	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("first process due: %v", err)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("second process due: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("non-idempotent external calls = %d, want 1", calls.Load())
	}
	var run model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).First(&run).Error; err != nil {
		t.Fatalf("load run: %v", err)
	}
	if run.Status != model.AutomationRunStatusPaused {
		t.Fatalf("run status = %s, want paused", run.Status)
	}
	var action model.EntityAutomationRunAction
	if err := db.Where("run_id = ?", run.ID).First(&action).Error; err != nil {
		t.Fatalf("load action: %v", err)
	}
	if action.Status != model.AutomationActionStatusUncertain {
		t.Fatalf("action status = %s, want uncertain", action.Status)
	}
}

func TestExpiredLeaseReclaimFencesPreviousOwnerAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	runner := model.User{
		Username: fmt.Sprintf("lease_fence_%d", suffix),
		Nickname: "执行人",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, runner.ID, "leasefence")
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionSendMessage,
		Config: map[string]any{"mapping": []any{
			map[string]any{
				"source": map[string]any{"kind": "literal", "value": runner.ID},
				"target": "receiver", "type": "number", "missing": "error",
			},
			map[string]any{
				"source": map[string]any{"kind": "literal", "value": "租约栅栏"},
				"target": "title", "type": "input", "missing": "error",
			},
		}},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, runner.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "租约栅栏", TriggerType: "after_create",
			TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
			Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
			Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save automation: %v", err)
	}
	if _, err := entity.CreateRecord(db, source, fields, runner.ID, 0, false, map[string]any{
		"amount": 1, "note": "栅栏",
	}); err != nil {
		t.Fatalf("create record: %v", err)
	}
	var stale model.EntityAutomationRun
	if err := db.Where("automation_id = ?", automation.ID).First(&stale).Error; err != nil {
		t.Fatalf("load pending run: %v", err)
	}
	t.Cleanup(func() {
		db.Where("biz_type = ? AND biz_id = ?", "entity_automation", stale.ID).Delete(&model.Message{})
		cleanupAutomationFixture(
			t, db, runner.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
	})
	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", stale.ID).
		Updates(map[string]any{
			"status":      model.AutomationRunStatusRunning,
			"lease_until": time.Now().Add(-time.Minute),
			"attempts":    5,
		}).Error; err != nil {
		t.Fatalf("expire run lease: %v", err)
	}
	stale = model.EntityAutomationRun{}
	if err := db.Where("automation_id = ?", automation.ID).First(&stale).Error; err != nil {
		t.Fatalf("load stale owner run: %v", err)
	}
	claimed, err := claimDueRuns(db, time.Now(), 10)
	if err != nil {
		t.Fatalf("reclaim expired run: %v", err)
	}
	if len(claimed) != 1 || claimed[0].Attempts != 6 {
		t.Fatalf("reclaimed runs = %+v, want one attempt-six claim", claimed)
	}
	if err := executeRun(db, stale, time.Now()); err != nil {
		t.Fatalf("stale owner execute: %v", err)
	}
	var messages int64
	if err := db.Model(&model.Message{}).
		Where("biz_type = ? AND biz_id = ?", "entity_automation", stale.ID).
		Count(&messages).Error; err != nil {
		t.Fatalf("count stale owner messages: %v", err)
	}
	if messages != 0 {
		t.Fatalf("stale owner executed %d messages, want 0", messages)
	}
	if err := executeRun(db, claimed[0], time.Now()); err != nil {
		t.Fatalf("new owner execute: %v", err)
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, stale.ID).Error; err != nil {
		t.Fatalf("reload fenced run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCompleted {
		t.Fatalf("fenced run status = %s, want completed", run.Status)
	}
}

func TestActionStatusWritesRequireCurrentRunClaimAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback action fence test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("action_fence_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "actionfence")
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionSendMessage,
			Config: map[string]any{"mapping": []any{
				map[string]any{
					"source": map[string]any{"kind": "literal", "value": runner.ID},
					"target": "receiver", "type": "number", "missing": "error",
				},
				map[string]any{
					"source": map[string]any{"kind": "literal", "value": "动作栅栏"},
					"target": "title", "type": "input", "missing": "error",
				},
			}},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "动作栅栏", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		if _, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1, "note": "动作栅栏",
		}); err != nil {
			return err
		}
		var claimed model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&claimed).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("id = ?", claimed.ID).
			Updates(map[string]any{
				"status":      model.AutomationRunStatusRunning,
				"attempts":    6,
				"lease_until": time.Now().Add(time.Minute),
			}).Error; err != nil {
			return err
		}
		if err := tx.First(&claimed, claimed.ID).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", claimed.ID).Take(&action).Error; err != nil {
			return err
		}
		updated, status, err := updateActionForClaimedRun(
			tx, claimed, action.ID,
			[]string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusFailed,
				model.AutomationActionStatusRunning,
			},
			map[string]any{
				"status":        model.AutomationActionStatusFailed,
				"attempts":      gorm.Expr("attempts + 1"),
				"error_summary": "当前执行者失败",
				"lease_until":   nil,
			},
		)
		if err != nil || !updated || status != model.AutomationActionStatusFailed {
			return fmt.Errorf("current owner update = updated:%t status:%s err:%v", updated, status, err)
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if action.Attempts != 1 || action.ErrorSummary != "当前执行者失败" {
			return fmt.Errorf("current owner action = %+v", action)
		}
		if err := tx.Model(&model.EntityAutomationRunAction{}).
			Where("id = ?", action.ID).
			Updates(map[string]any{
				"status":        model.AutomationActionStatusUncertain,
				"error_summary": "新执行者结果不确定",
			}).Error; err != nil {
			return err
		}
		stale := claimed
		stale.Attempts--
		updated, _, err = updateActionForClaimedRun(
			tx, stale, action.ID,
			[]string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusFailed,
				model.AutomationActionStatusRunning,
				model.AutomationActionStatusUncertain,
			},
			map[string]any{
				"status":        model.AutomationActionStatusFailed,
				"error_summary": "旧执行者覆盖",
			},
		)
		if !errors.Is(err, errRunLeaseLost) || updated {
			return fmt.Errorf("stale owner update = updated:%t err:%v", updated, err)
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusUncertain ||
			action.ErrorSummary != "新执行者结果不确定" {
			return fmt.Errorf("stale owner overwrote action = %+v", action)
		}
		updated, status, err = updateActionForClaimedRun(
			tx, claimed, action.ID,
			[]string{
				model.AutomationActionStatusPending,
				model.AutomationActionStatusFailed,
				model.AutomationActionStatusRunning,
			},
			map[string]any{
				"status":        model.AutomationActionStatusFailed,
				"error_summary": "不确定动作不可自动失败",
			},
		)
		if err != nil || updated || status != model.AutomationActionStatusUncertain {
			return fmt.Errorf("uncertain action update = updated:%t status:%s err:%v", updated, status, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("action fence test: %v", err)
	}
}

func blockAutomationRunInserts(t *testing.T, db *gorm.DB) (<-chan struct{}, func()) {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var releaseOnce sync.Once
	name := fmt.Sprintf("test:block_automation_run_insert:%d", time.Now().UnixNano())
	if err := db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table != (model.EntityAutomationRun{}).TableName() {
			return
		}
		enteredOnce.Do(func() {
			close(entered)
			<-release
		})
	}); err != nil {
		t.Fatalf("register insert blocker: %v", err)
	}
	releaseFunc := func() {
		releaseOnce.Do(func() {
			close(release)
		})
	}
	t.Cleanup(func() {
		releaseFunc()
		if err := db.Callback().Create().Remove(name); err != nil {
			t.Errorf("remove insert blocker: %v", err)
		}
	})
	return entered, releaseFunc
}

func waitForSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func saveDisabledAutomation(
	db *gorm.DB,
	uid, entityID, automationID int64,
	expectedVersion int,
	name, triggerType string,
	triggerJSON map[string]any,
) error {
	_, err := entity.SaveEntityAutomation(
		db, uid, entityID, automationID, entity.EntityAutomationInput{
			Name:            name,
			TriggerType:     triggerType,
			TriggerJSON:     triggerJSON,
			ConditionJSON:   map[string]any{},
			Enabled:         false,
			RunAsUID:        uid,
			FailurePolicy:   "pause",
			ExpectedVersion: expectedVersion,
		},
	)
	return err
}

func assertNoActiveAutomationRuns(t *testing.T, db *gorm.DB, automationID int64) {
	t.Helper()
	var active int64
	if err := db.Model(&model.EntityAutomationRun{}).
		Where(
			"automation_id = ? AND status IN ?",
			automationID,
			[]string{
				model.AutomationRunStatusPending,
				model.AutomationRunStatusRunning,
				model.AutomationRunStatusRetrying,
				model.AutomationRunStatusPaused,
			},
		).
		Count(&active).Error; err != nil {
		t.Fatalf("count active plans: %v", err)
	}
	if active != 0 {
		t.Fatalf("automation left %d active plans", active)
	}
}

func containsJSONValue(value any, target string) bool {
	return strings.Contains(fmt.Sprint(value), target)
}

func cleanupAutomationFixture(
	t *testing.T,
	db *gorm.DB,
	runnerID int64,
	entityIDs []int64,
	automationID int64,
	tables []string,
) {
	t.Helper()
	for _, table := range tables {
		if err := db.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
			t.Errorf("drop test table %s: %v", table, err)
		}
	}
	runIDs := db.Model(&model.EntityAutomationRun{}).Select("id").
		Where("automation_id = ?", automationID)
	if err := db.Where("run_id IN (?)", runIDs).
		Delete(&model.EntityAutomationRunAction{}).Error; err != nil {
		t.Errorf("delete run actions: %v", err)
	}
	if err := db.Where("automation_id = ?", automationID).
		Delete(&model.EntityAutomationRun{}).Error; err != nil {
		t.Errorf("delete runs: %v", err)
	}
	if err := db.Where("automation_id = ?", automationID).
		Delete(&model.EntityAutomationAction{}).Error; err != nil {
		t.Errorf("delete automation actions: %v", err)
	}
	if err := db.Where("id = ?", automationID).
		Delete(&model.EntityAutomation{}).Error; err != nil {
		t.Errorf("delete automation: %v", err)
	}
	if err := db.Where("entity_id IN ?", entityIDs).
		Delete(&model.EntityField{}).Error; err != nil {
		t.Errorf("delete entity fields: %v", err)
	}
	if err := db.Where("id IN ?", entityIDs).
		Delete(&model.Entity{}).Error; err != nil {
		t.Errorf("delete entities: %v", err)
	}
	if err := db.Where("id = ?", runnerID).
		Delete(&model.User{}).Error; err != nil {
		t.Errorf("delete runner: %v", err)
	}
}

func TestExternalPreflightFailuresDoNotConsumeActionAttemptsAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	cases := []struct {
		name    string
		prepare func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture)
	}{
		{
			name: "non-super execution identity",
			prepare: func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture) {
				if err := db.Model(&model.User{}).Where("id = ?", fixture.runner.ID).
					Update("is_super", false).Error; err != nil {
					t.Fatalf("demote execution identity: %v", err)
				}
				suffix := time.Now().UnixNano()
				role := model.Role{
					Name: "外部预检执行角色", Code: fmt.Sprintf("external_preflight_%d", suffix), Status: 1,
				}
				if err := db.Create(&role).Error; err != nil {
					t.Fatalf("create execution role: %v", err)
				}
				menu := model.Menu{
					Title: "外部预检实体", Path: "/app/entities/" + fmt.Sprint(fixture.run.EntityID),
					TargetType: model.MenuTargetTypeEntity, TargetID: fixture.run.EntityID, Status: 1,
				}
				if err := db.Create(&menu).Error; err != nil {
					t.Fatalf("create execution menu: %v", err)
				}
				if err := db.Create(&model.UserRole{UserID: fixture.runner.ID, RoleID: role.ID}).Error; err != nil {
					t.Fatalf("grant execution role: %v", err)
				}
				if err := db.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
					t.Fatalf("grant execution menu: %v", err)
				}
				t.Cleanup(func() {
					db.Where("user_id = ?", fixture.runner.ID).Delete(&model.UserRole{})
					db.Where("role_id = ?", role.ID).Delete(&model.RoleMenu{})
					db.Where("id = ?", role.ID).Delete(&model.Role{})
					db.Where("id = ?", menu.ID).Delete(&model.Menu{})
				})
			},
		},
		{
			name: "disabled connection",
			prepare: func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture) {
				if err := db.Model(&model.ExternalConnection{}).
					Where("id = ?", fixture.connection.ID).Update("enabled", false).Error; err != nil {
					t.Fatalf("disable external connection: %v", err)
				}
			},
		},
		{
			name: "disabled operation",
			prepare: func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture) {
				if err := db.Model(&model.ExternalOperation{}).
					Where("id = ?", fixture.operation.ID).Update("enabled", false).Error; err != nil {
					t.Fatalf("disable external operation: %v", err)
				}
			},
		},
		{
			name: "missing operation",
			prepare: func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture) {
				if err := db.Delete(&model.ExternalOperation{}, fixture.operation.ID).Error; err != nil {
					t.Fatalf("delete external operation: %v", err)
				}
			},
		},
		{
			name: "missing credential",
			prepare: func(t *testing.T, db *gorm.DB, fixture externalAutomationFixture) {
				reference := fmt.Sprintf("env:MODELORG_AUTOMATION_MISSING_%d", fixture.runner.ID)
				if err := db.Model(&model.ExternalConnection{}).
					Where("id = ?", fixture.connection.ID).
					Update("credential_ref", reference).Error; err != nil {
					t.Fatalf("set missing credential reference: %v", err)
				}
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			fixture := seedExternalAutomationFixture(
				t, db, server.URL, "external_preflight_attempts", true, "retry",
			)
			testCase.prepare(t, db, fixture)
			if _, err := ProcessDue(db, time.Now(), 100); err != nil {
				t.Fatalf("process preflight failure: %v", err)
			}
			if calls.Load() != 0 {
				t.Fatalf("preflight failure made %d external calls", calls.Load())
			}
			var action model.EntityAutomationRunAction
			if err := db.First(&action, fixture.action.ID).Error; err != nil {
				t.Fatalf("reload preflight action: %v", err)
			}
			if action.Status != model.AutomationActionStatusFailed ||
				action.Attempts != 0 ||
				strings.TrimSpace(action.ErrorSummary) == "" {
				t.Fatalf("preflight action = %+v, want failed with zero attempts", action)
			}
			var run model.EntityAutomationRun
			if err := db.First(&run, fixture.run.ID).Error; err != nil {
				t.Fatalf("reload preflight run: %v", err)
			}
			if run.Status != model.AutomationRunStatusRetrying {
				t.Fatalf("preflight run status = %s, want retrying", run.Status)
			}
		})
	}
}

func TestUnsentActionAttemptRestoresAfterConcurrentRunCancelAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	fixture := seedExternalAutomationFixture(
		t, db, "http://127.0.0.1:1", "unsent_cancel_restore", true, "pause",
	)
	lease := time.Now().Add(time.Minute)
	if err := db.Model(&model.EntityAutomationRun{}).
		Where("id = ?", fixture.run.ID).
		Updates(map[string]any{
			"status":        model.AutomationRunStatusCanceled,
			"error_summary": "自动化已停用，计划已取消",
			"lease_until":   nil,
		}).Error; err != nil {
		t.Fatalf("cancel run: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRunAction{}).
		Where("id = ?", fixture.action.ID).
		Updates(map[string]any{
			"status":      model.AutomationActionStatusRunning,
			"attempts":    1,
			"lease_until": lease,
		}).Error; err != nil {
		t.Fatalf("pre-register unsent attempt: %v", err)
	}
	if err := restoreAutomationActionAttempt(
		db, fixture.run.ID, fixture.action.ID, 1,
		model.AutomationActionStatusPending, 0, nil,
	); err != nil {
		t.Fatalf("restore unsent attempt after cancel: %v", err)
	}
	var action model.EntityAutomationRunAction
	if err := db.First(&action, fixture.action.ID).Error; err != nil {
		t.Fatalf("reload restored action: %v", err)
	}
	if action.Status != model.AutomationActionStatusPending || action.Attempts != 0 ||
		action.LeaseUntil != nil {
		t.Fatalf("restored action = %+v, want pending/0/no lease", action)
	}
	if err := restoreAutomationActionAttempt(
		db, fixture.run.ID, fixture.action.ID, 1,
		model.AutomationActionStatusPending, 0, nil,
	); err == nil {
		t.Fatal("restoring a changed action attempt must report a conflict")
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, fixture.run.ID).Error; err != nil {
		t.Fatalf("reload canceled run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCanceled {
		t.Fatalf("run status after restore = %s, want canceled", run.Status)
	}
}

func TestDateFieldScheduleUsesUTCAndScanDoesNotDuplicateAgainstPostgres(t *testing.T) {
	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	defer func() {
		time.Local = previousLocal
	}()

	db := openAutomationTestDB(t)
	rollback := errors.New("rollback date field schedule test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("date_field_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationDateFieldEntity(
			t, tx, suffix, runner.ID, "datefield", false,
		)
		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name:          "日期字段提醒",
				TriggerType:   "date_reached",
				TriggerJSON:   map[string]any{"field": "deadline"},
				ConditionJSON: map[string]any{},
				Enabled:       true,
				RunAsUID:      runner.ID,
				FailurePolicy: "pause",
				Actions:       &emptyActions,
			},
		)
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(
			tx, source, fields, runner.ID, 0, true,
			map[string]any{"deadline": "2030-01-01"},
		)
		if err != nil {
			return err
		}
		expected := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		var run model.EntityAutomationRun
		if err := tx.Where(
			"automation_id = ? AND record_id = ?", automation.ID, recordID,
		).Take(&run).Error; err != nil {
			return err
		}
		if run.ScheduledFor == nil || !run.ScheduledFor.Equal(expected) {
			return fmt.Errorf("date scheduled_for = %v, want %v", run.ScheduledFor, expected)
		}
		if _, err := ProcessDue(tx, expected.Add(time.Hour), 100); err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusCompleted {
			return fmt.Errorf("date field run = %s (%s), want completed", run.Status, run.ErrorSummary)
		}
		if _, err := entity.EnqueueDateReachedAutomations(tx, expected.Add(time.Hour)); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("date field scan created %d runs, want 1", count)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("date field schedule test: %v", err)
	}
}

func TestHiddenDateTriggerFieldPausesAndRetriesAfterGrantAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback hidden date trigger test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("date_admin_%d", suffix),
			Nickname: "管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		runner := model.User{
			Username: fmt.Sprintf("date_runner_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationDateFieldEntity(
			t, tx, suffix, admin.ID, "datehidden", true,
		)
		role := model.Role{
			Name:   "日期字段执行角色",
			Code:   fmt.Sprintf("date_field_runner_%d", suffix),
			Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: runner.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: source.ID, RoleID: role.ID, CanView: true,
		}).Error; err != nil {
			return err
		}
		deadlineFieldID := int64(0)
		for _, field := range fields {
			if field.Field == "deadline" {
				deadlineFieldID = field.ID
				break
			}
		}
		fieldACL := model.EntityFieldAcl{
			EntityID: source.ID,
			RoleID:   role.ID,
			FieldID:  deadlineFieldID,
			Access:   entity.FieldAccessHidden,
		}
		if err := tx.Create(&fieldACL).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title:      "日期字段实体",
			Path:       "/app/entities/" + fmt.Sprint(source.ID),
			TargetType: model.MenuTargetTypeEntity,
			TargetID:   source.ID,
			Status:     1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: role.ID, MenuID: menu.ID,
		}).Error; err != nil {
			return err
		}
		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(
			tx, admin.ID, source.ID, 0, entity.EntityAutomationInput{
				Name:          "隐藏日期字段提醒",
				TriggerType:   "date_reached",
				TriggerJSON:   map[string]any{"field": "deadline"},
				ConditionJSON: map[string]any{},
				Enabled:       true,
				RunAsUID:      runner.ID,
				FailurePolicy: "pause",
				Actions:       &emptyActions,
			},
		)
		if err != nil {
			return err
		}
		recordID, err := entity.CreateRecord(
			tx, source, fields, admin.ID, 0, true,
			map[string]any{"deadline": "2030-01-01"},
		)
		if err != nil {
			return err
		}
		dueAt := time.Date(2030, 1, 1, 1, 0, 0, 0, time.UTC)
		if _, err := ProcessDue(tx, dueAt, 100); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where(
			"automation_id = ? AND record_id = ?", automation.ID, recordID,
		).Take(&run).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusPaused ||
			!strings.Contains(run.ErrorSummary, "无权读取日期触发字段") {
			return fmt.Errorf("hidden date field run = %+v", run)
		}
		if err := tx.Model(&model.EntityFieldAcl{}).
			Where("id = ?", fieldACL.ID).
			Update("access", entity.FieldAccessRead).Error; err != nil {
			return err
		}
		if _, err := RetryAutomationRun(
			tx, admin.ID, source.ID, automation.ID, run.ID,
		); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, dueAt, 100); err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusCompleted {
			return fmt.Errorf("date field run after grant = %s (%s)", run.Status, run.ErrorSummary)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("hidden date trigger test: %v", err)
	}
}

func seedAutomationDateFieldEntity(
	t *testing.T,
	tx *gorm.DB,
	suffix int64,
	uid int64,
	label string,
	fieldACLEnabled bool,
) (*model.Entity, []model.EntityField) {
	t.Helper()
	apiName := fmt.Sprintf("auto_%s_%d", label, suffix)
	if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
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
		note text NOT NULL DEFAULT '',
		deadline date
	)`, entity.EntityTableName(apiName))).Error; err != nil {
		t.Fatalf("create date field physical table: %v", err)
	}
	source := &model.Entity{
		Name:            "日期字段自动化" + label,
		APIName:         apiName,
		TitleField:      "note",
		AclMode:         model.AclModeAll,
		FieldAclEnabled: fieldACLEnabled,
		Status:          model.EntityStatusPublished,
		CreateUID:       uid,
		UpdateUID:       uid,
	}
	if err := tx.Create(source).Error; err != nil {
		t.Fatalf("create date field entity: %v", err)
	}
	fields := []model.EntityField{
		{
			EntityID: source.ID, Field: "note", Type: "input", Label: "备注",
			Status: model.FieldStatusEnabled,
		},
		{
			EntityID: source.ID, Field: "deadline", Type: "date", Label: "截止日期",
			Status: model.FieldStatusEnabled,
		},
	}
	if err := tx.Create(&fields).Error; err != nil {
		t.Fatalf("create date field definitions: %v", err)
	}
	return source, fields
}
