package automation

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestUncertainExternalAutomationRequiresReconciliationBeforeManualRetryAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	fixture := seedExternalAutomationFixture(
		t, db, server.URL, "reconcile_uncertain", true, "pause",
	)
	completed := model.EntityAutomationRunAction{
		RunID:          fixture.run.ID,
		AutomationID:   fixture.run.AutomationID,
		Seq:            2,
		ActionType:     model.AutomationActionSendMessage,
		ConfigJSON:     model.JSONObject{"mapping": []any{}},
		IdempotencyKey: fmt.Sprintf("reconcile_completed_%d", time.Now().UnixNano()),
		Status:         model.AutomationActionStatusCompleted,
		Attempts:       1,
		ResultSummary:  "此前已完成",
	}
	if err := db.Create(&completed).Error; err != nil {
		t.Fatalf("create completed action: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", fixture.run.ID).Updates(map[string]any{
		"status":        model.AutomationRunStatusPaused,
		"error_summary": "第 1 个动作结果不确定，请对账并人工确认后重试",
	}).Error; err != nil {
		t.Fatalf("pause run: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRunAction{}).Where("id = ?", fixture.action.ID).Updates(map[string]any{
		"status":        model.AutomationActionStatusUncertain,
		"attempts":      1,
		"error_summary": "外部结果不确定",
	}).Error; err != nil {
		t.Fatalf("mark action uncertain: %v", err)
	}

	if _, err := RetryAutomationRun(
		db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
	); !errors.Is(err, ErrAutomationRunNeedsReconciliation) {
		t.Fatalf("retry uncertain run without confirmation: %v", err)
	}
	if _, err := RetryAutomationRunWithInput(
		db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
		RetryAutomationRunInput{ConfirmUncertain: true, ReconciliationNote: "  "},
	); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("retry uncertain run without note: %v", err)
	}
	assertActionStatus(t, db, fixture.action.ID, model.AutomationActionStatusUncertain)
	assertActionStatus(t, db, completed.ID, model.AutomationActionStatusCompleted)
	if calls.Load() != 0 {
		t.Fatalf("rejected retries made %d external calls", calls.Load())
	}

	const note = "已核对外部系统无成功记录，确认补执行一次"
	view, err := RetryAutomationRunWithInput(
		db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
		RetryAutomationRunInput{ConfirmUncertain: true, ReconciliationNote: note},
	)
	if err != nil {
		t.Fatalf("reconcile and retry run: %v", err)
	}
	if view.Status != model.AutomationRunStatusPending {
		t.Fatalf("run after reconciliation = %s, want pending", view.Status)
	}
	var retried model.EntityAutomationRunAction
	if err := db.First(&retried, fixture.action.ID).Error; err != nil {
		t.Fatalf("reload retried action: %v", err)
	}
	if retried.Status != model.AutomationActionStatusPending ||
		retried.ReconciledUID != fixture.runner.ID ||
		retried.ReconciledTime == nil ||
		retried.ReconciliationNote != note {
		t.Fatalf("reconciled action = %+v", retried)
	}
	assertActionStatus(t, db, completed.ID, model.AutomationActionStatusCompleted)
	var auditLogs []model.SystemLog
	if err := db.Where(
		"table_name = ? AND pk_id = ? AND field IN ?",
		model.EntityAutomationRunAction{}.TableName(),
		fixture.action.ID,
		[]string{"reconciled", "reconciliation_note"},
	).Find(&auditLogs).Error; err != nil {
		t.Fatalf("load reconciliation audit: %v", err)
	}
	if len(auditLogs) != 2 {
		t.Fatalf("reconciliation audit entries = %+v, want 2", auditLogs)
	}
	for _, entry := range auditLogs {
		if entry.NewValue == note {
			t.Fatalf("audit leaked reconciliation note: %+v", entry)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("reconciling did not request immediate execution, calls = %d", calls.Load())
	}

	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("process manually retried run: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("manual retry made %d external calls, want 1", calls.Load())
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, fixture.run.ID).Error; err != nil {
		t.Fatalf("reload retried run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCompleted {
		t.Fatalf("retried run status = %s, want completed", run.Status)
	}
	assertActionStatus(t, db, fixture.action.ID, model.AutomationActionStatusCompleted)
	assertActionStatus(t, db, completed.ID, model.AutomationActionStatusCompleted)
}

func TestRunningExternalActionRetryRequiresReconciliationAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	fixture := seedExternalAutomationFixture(
		t, db, "http://127.0.0.1:1", "reconcile_running", true, "pause",
	)
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", fixture.run.ID).Updates(map[string]any{
		"status":        model.AutomationRunStatusPaused,
		"error_summary": "外部请求已成功但执行结果落库失败",
	}).Error; err != nil {
		t.Fatalf("pause run with running action: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRunAction{}).Where("id = ?", fixture.action.ID).Updates(map[string]any{
		"status":        model.AutomationActionStatusRunning,
		"attempts":      1,
		"error_summary": "外部请求结果尚未结算",
	}).Error; err != nil {
		t.Fatalf("leave external action running: %v", err)
	}
	if _, err := RetryAutomationRun(
		db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
	); !errors.Is(err, ErrAutomationRunNeedsReconciliation) {
		t.Fatalf("retry running external action without confirmation: %v", err)
	}
	assertActionStatus(t, db, fixture.action.ID, model.AutomationActionStatusRunning)
}

func TestCanceledUncertainExternalActionKeepsReconciliationEntryAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	for _, testCase := range []struct {
		name           string
		resolution     string
		expectedStatus string
	}{
		{name: "external completed", resolution: "completed", expectedStatus: model.AutomationActionStatusCompleted},
		{name: "external not executed", resolution: "retry", expectedStatus: model.AutomationActionStatusSkipped},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := seedExternalAutomationFixture(
				t, db, "http://127.0.0.1:1", "canceled_reconcile", false, "pause",
			)
			if err := db.Model(&model.EntityAutomationRunAction{}).
				Where("id = ?", fixture.action.ID).
				Updates(map[string]any{
					"status":        model.AutomationActionStatusUncertain,
					"attempts":      1,
					"error_summary": "外部结果不确定",
					"finish_time":   time.Now(),
				}).Error; err != nil {
				t.Fatalf("mark action uncertain: %v", err)
			}
			if err := db.Model(&model.EntityAutomationRun{}).
				Where("id = ?", fixture.run.ID).
				Updates(map[string]any{
					"status":        model.AutomationRunStatusPaused,
					"error_summary": "外部结果不确定，请人工确认",
				}).Error; err != nil {
				t.Fatalf("pause uncertain run: %v", err)
			}
			var automation model.EntityAutomation
			if err := db.First(&automation, fixture.run.AutomationID).Error; err != nil {
				t.Fatalf("load automation: %v", err)
			}
			if _, err := entity.SaveEntityAutomation(
				db, fixture.runner.ID, fixture.run.EntityID, automation.ID,
				entity.EntityAutomationInput{
					Name: automation.Name, TriggerType: automation.TriggerType,
					TriggerJSON: automation.TriggerJSON, ConditionJSON: automation.ConditionJSON,
					Enabled: false, RunAsUID: automation.RunAsUID, FailurePolicy: automation.FailurePolicy,
					ExpectedVersion: automation.Version,
				},
			); err != nil {
				t.Fatalf("disable automation and cancel plan: %v", err)
			}
			var canceled model.EntityAutomationRun
			if err := db.First(&canceled, fixture.run.ID).Error; err != nil {
				t.Fatalf("load canceled run: %v", err)
			}
			if canceled.Status != model.AutomationRunStatusCanceled {
				t.Fatalf("run status after disable = %s, want canceled", canceled.Status)
			}
			view, err := RetryAutomationRunWithInput(
				db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
				RetryAutomationRunInput{
					ConfirmUncertain: true, ReconciliationNote: "人工核对外部系统结果", Resolution: testCase.resolution,
				},
			)
			if err != nil {
				t.Fatalf("reconcile canceled run: %v", err)
			}
			if view.Status != model.AutomationRunStatusCanceled {
				t.Fatalf("reconciled run status = %s, want canceled", view.Status)
			}
			if len(view.Actions) != 1 || view.Actions[0].Status != testCase.expectedStatus ||
				view.Actions[0].ReconciliationNote != "人工核对外部系统结果" ||
				view.Actions[0].ReconciledTime == nil {
				t.Fatalf("reconciled actions = %+v", view.Actions)
			}
		})
	}
}

func TestReconciledCompletedExternalActionContinuesWithoutRecallAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	fixture := seedExternalAutomationFixture(
		t, db, server.URL, "reconcile_completed", true, "pause",
	)
	if err := db.Model(&model.EntityAutomationRun{}).Where("id = ?", fixture.run.ID).Updates(map[string]any{
		"status":        model.AutomationRunStatusPaused,
		"error_summary": "外部结果不确定，请对账后人工确认",
	}).Error; err != nil {
		t.Fatalf("pause uncertain run: %v", err)
	}
	if err := db.Model(&model.EntityAutomationRunAction{}).Where("id = ?", fixture.action.ID).Updates(map[string]any{
		"status":        model.AutomationActionStatusUncertain,
		"attempts":      1,
		"error_summary": "外部结果不确定",
	}).Error; err != nil {
		t.Fatalf("mark action uncertain: %v", err)
	}
	const note = "已核对外部系统成功记录，确认无需重复调用"
	if _, err := RetryAutomationRunWithInput(
		db, fixture.runner.ID, fixture.run.EntityID, fixture.run.AutomationID, fixture.run.ID,
		RetryAutomationRunInput{
			ConfirmUncertain: true, ReconciliationNote: note, Resolution: "completed",
		},
	); err != nil {
		t.Fatalf("confirm completed external action: %v", err)
	}
	var action model.EntityAutomationRunAction
	if err := db.First(&action, fixture.action.ID).Error; err != nil {
		t.Fatalf("reload completed action: %v", err)
	}
	if action.Status != model.AutomationActionStatusCompleted ||
		action.ReconciliationNote != note ||
		action.ReconciledUID != fixture.runner.ID ||
		action.ResultSummary != "人工对账确认已完成" {
		t.Fatalf("reconciled completed action = %+v", action)
	}
	if _, err := ProcessDue(db, time.Now(), 10); err != nil {
		t.Fatalf("continue reconciled run: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("confirmed completed action made %d external calls, want 0", calls.Load())
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, fixture.run.ID).Error; err != nil {
		t.Fatalf("reload reconciled run: %v", err)
	}
	if run.Status != model.AutomationRunStatusCompleted {
		t.Fatalf("reconciled run status = %s, want completed", run.Status)
	}
}

func TestAutomationSimulationUsesTriggerChangedFieldsAndRedactsByFieldPolicyAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	suffix := time.Now().UnixNano()
	restricted := model.User{
		Username: fmt.Sprintf("simulation_restricted_%d", suffix),
		Nickname: "受限账号",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&restricted).Error; err != nil {
		t.Fatalf("create restricted actor: %v", err)
	}
	super := model.User{
		Username: fmt.Sprintf("simulation_super_%d", suffix),
		Nickname: "超级管理员",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&super).Error; err != nil {
		t.Fatalf("create super actor: %v", err)
	}
	runner := model.User{
		Username: fmt.Sprintf("simulation_runner_%d", suffix),
		Nickname: "试运行执行人",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&runner).Error; err != nil {
		t.Fatalf("create simulation runner: %v", err)
	}
	source, fields := seedAutomationEntity(t, db, suffix, restricted.ID, "simulationpolicy")
	if err := db.Model(&model.Entity{}).Where("id = ?", source.ID).
		Update("field_acl_enabled", true).Error; err != nil {
		t.Fatalf("enable field policy: %v", err)
	}
	role := model.Role{
		Name: "试运行菜单角色", Code: fmt.Sprintf("simulation_policy_%d", suffix), Status: 1,
	}
	if err := db.Create(&role).Error; err != nil {
		t.Fatalf("create simulation role: %v", err)
	}
	menu := model.Menu{
		Title: "试运行实体", Path: "/app/entities/" + fmt.Sprint(source.ID),
		TargetType: model.MenuTargetTypeEntity, TargetID: source.ID, Status: 1,
	}
	if err := db.Create(&menu).Error; err != nil {
		t.Fatalf("create simulation menu: %v", err)
	}
	if err := db.Create(&model.UserRole{UserID: runner.ID, RoleID: role.ID}).Error; err != nil {
		t.Fatalf("grant simulation role: %v", err)
	}
	if err := db.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
		t.Fatalf("grant simulation menu: %v", err)
	}
	fieldGrant := model.EntityFieldAcl{
		EntityID: source.ID, RoleID: role.ID, FieldID: fields[0].ID, Access: entity.FieldAccessRead,
	}
	if err := db.Create(&fieldGrant).Error; err != nil {
		t.Fatalf("grant simulation amount field: %v", err)
	}
	actions := []entity.EntityAutomationActionInput{{
		ActionType: model.AutomationActionUpdateRecord,
		Config: map[string]any{
			"target_entity_id": source.ID,
			"record_ref":       "current",
			"mapping": []any{map[string]any{
				"source":  map[string]any{"kind": "field", "field": "amount"},
				"target":  "amount",
				"type":    "number",
				"missing": "error",
			}},
		},
	}}
	automation, err := entity.SaveEntityAutomation(
		db, restricted.ID, source.ID, 0, entity.EntityAutomationInput{
			Name: "试运行权限", TriggerType: "field_change",
			TriggerJSON: map[string]any{"fields": []any{"state"}},
			ConditionJSON: map[string]any{
				"field": "amount", "op": "gt", "value": 100,
			},
			Enabled: true, RunAsUID: runner.ID,
			FailurePolicy: "pause", Actions: &actions,
		},
	)
	if err != nil {
		t.Fatalf("save simulation automation: %v", err)
	}
	t.Cleanup(func() {
		cleanupAutomationFixture(
			t, db, restricted.ID, []int64{source.ID}, automation.ID,
			[]string{entity.EntityTableName(source.APIName)},
		)
		db.Where("user_id = ?", runner.ID).Delete(&model.UserRole{})
		db.Where("role_id = ?", role.ID).Delete(&model.RoleMenu{})
		db.Where("role_id = ?", role.ID).Delete(&model.EntityFieldAcl{})
		db.Where("id IN ?", []int64{runner.ID, super.ID}).Delete(&model.User{})
		db.Where("id = ?", role.ID).Delete(&model.Role{})
		db.Where("id = ?", menu.ID).Delete(&model.Menu{})
	})
	sample := map[string]any{"amount": 123, "state": "open"}
	restrictedResult, err := SimulateEntityAutomation(
		db, restricted.ID, source.ID, automation.ID,
		SimulationInput{Sample: sample},
	)
	if err != nil {
		t.Fatalf("simulate with restricted actor: %v", err)
	}
	if !restrictedResult.Matched {
		t.Fatal("restricted simulation should evaluate with the execution identity's readable fields")
	}
	if len(restrictedResult.ChangedFields) != 0 {
		t.Fatalf("restricted simulation changed fields = %v, want none", restrictedResult.ChangedFields)
	}
	if len(restrictedResult.Actions) != 1 ||
		len(restrictedResult.Actions[0].Mappings) != 1 ||
		!restrictedResult.Actions[0].Mappings[0].Redacted ||
		restrictedResult.Actions[0].Mappings[0].Value != nil {
		t.Fatalf("restricted simulation actions = %+v", restrictedResult.Actions)
	}
	superResult, err := SimulateEntityAutomation(
		db, super.ID, source.ID, automation.ID,
		SimulationInput{Sample: sample},
	)
	if err != nil {
		t.Fatalf("simulate with super actor: %v", err)
	}
	if !superResult.Matched {
		t.Fatal("super simulation should evaluate with the execution identity's readable fields")
	}
	if len(superResult.ChangedFields) != 1 || superResult.ChangedFields[0] != "state" {
		t.Fatalf("simulation changed fields = %v, want trigger field state", superResult.ChangedFields)
	}
	if len(superResult.Actions) != 1 ||
		len(superResult.Actions[0].Mappings) != 1 ||
		superResult.Actions[0].Mappings[0].Redacted ||
		superResult.Actions[0].Mappings[0].Value != 123 {
		t.Fatalf("super simulation mappings = %+v", superResult.Actions)
	}
	if err := db.Model(&model.EntityFieldAcl{}).Where(
		"entity_id = ? AND role_id = ? AND field_id = ?",
		source.ID, role.ID, fields[0].ID,
	).Update("access", entity.FieldAccessHidden).Error; err != nil {
		t.Fatalf("hide execution amount field: %v", err)
	}
	filtered, err := SimulateEntityAutomation(
		db, super.ID, source.ID, automation.ID, SimulationInput{Sample: sample},
	)
	if err != nil {
		t.Fatalf("simulate with hidden execution field: %v", err)
	}
	if filtered.Matched {
		t.Fatal("sample simulation matched using a field hidden from the execution identity")
	}
	entityACL := model.EntityAcl{
		EntityID: source.ID, RoleID: role.ID, CanView: false,
	}
	if err := db.Create(&entityACL).Error; err != nil {
		t.Fatalf("create denied entity ACL: %v", err)
	}
	if _, err := SimulateEntityAutomation(
		db, super.ID, source.ID, automation.ID, SimulationInput{Sample: sample},
	); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("sample simulation with denied entity ACL error = %v", err)
	}
	if err := db.Delete(&entityACL).Error; err != nil {
		t.Fatalf("delete denied entity ACL: %v", err)
	}
	if err := db.Model(&model.User{}).Where("id = ?", runner.ID).
		Update("status", model.UserStatusDisabled).Error; err != nil {
		t.Fatalf("disable simulation runner: %v", err)
	}
	if _, err := SimulateEntityAutomation(
		db, super.ID, source.ID, automation.ID, SimulationInput{Sample: sample},
	); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("disabled execution identity simulation error = %v", err)
	}
}

func TestAutomationSimulationUsesExecutionIdentityForRecordValuesAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback simulation identity test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		super := model.User{
			Username: fmt.Sprintf("simulation_identity_super_%d", suffix),
			Nickname: "超级管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&super).Error; err != nil {
			return err
		}
		runner := model.User{
			Username: fmt.Sprintf("simulation_identity_runner_%d", suffix),
			Nickname: "受限执行人",
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, super.ID, "simulation_identity")
		if err := tx.Model(&model.Entity{}).Where("id = ?", source.ID).
			Update("field_acl_enabled", true).Error; err != nil {
			return err
		}
		role := model.Role{
			Name: "自动化试运行菜单角色", Code: fmt.Sprintf("simulation_identity_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title: "自动化试运行实体", Path: "/app/entities/" + fmt.Sprint(source.ID),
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
		recordID, err := entity.CreateRecord(tx, source, fields, super.ID, 0, true, map[string]any{
			"amount": 123,
			"state":  "open",
			"note":   "试运行身份记录",
		})
		if err != nil {
			return err
		}
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": source.ID,
				"record_ref":       "current",
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "field", "field": "amount"},
					"target":  "amount",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, super.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "试运行执行身份", TriggerType: "field_change",
				TriggerJSON: map[string]any{"fields": []any{"state"}},
				ConditionJSON: map[string]any{
					"field": "amount", "op": "gt", "value": 100,
				},
				Enabled: true, RunAsUID: runner.ID,
				FailurePolicy: "pause", Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		result, err := SimulateEntityAutomation(
			tx, super.ID, source.ID, automation.ID, SimulationInput{RecordID: recordID},
		)
		if err != nil {
			return err
		}
		if result.Matched {
			return fmt.Errorf("simulation matched using fields hidden from execution identity")
		}
		var updateTime time.Time
		if err := tx.Table(entity.EntityTableName(source.APIName)).
			Select("update_time").Where("id = ?", recordID).Scan(&updateTime).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(
			tx, source, fields, super.ID, 0, true, recordID,
			map[string]any{"state": "closed"}, updateTime,
		); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now(), 1000); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		if run.Status != model.AutomationRunStatusSkipped || run.ConditionMatched {
			return fmt.Errorf("runtime result = %s/%v, want skipped/not matched", run.Status, run.ConditionMatched)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("simulation execution identity test: %v", err)
	}
}

func TestAutomationSampleSimulationNormalizesLookupAliasesAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback lookup sample test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("lookup_sample_%d", suffix),
			Nickname: "样例执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "lookup_sample")
		if err := tx.Exec(
			"ALTER TABLE " + entity.EntityTableName(source.APIName) +
				" ADD COLUMN target_ref_id bigint NOT NULL DEFAULT 0",
		).Error; err != nil {
			return err
		}
		lookup := model.EntityField{
			EntityID: source.ID, Field: "target_ref", Type: "lookup",
			Label: "关联目标", Status: model.FieldStatusEnabled,
		}
		if err := tx.Create(&lookup).Error; err != nil {
			return err
		}
		fields = append(fields, lookup)
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": source.ID,
				"record_ref":       "current",
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "field", "field": "target_ref"},
					"target":  "target_ref",
					"type":    "lookup",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "关联样例", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{
					"field": "target_ref", "op": "eq", "value": 5,
				},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		for _, sample := range []map[string]any{
			{"target_ref_id": 5},
			{"target_ref": 5},
		} {
			result, err := SimulateEntityAutomation(
				tx, runner.ID, source.ID, automation.ID,
				SimulationInput{Sample: sample},
			)
			if err != nil {
				return err
			}
			if !result.Matched || len(result.Actions) != 1 ||
				len(result.Actions[0].Mappings) != 1 ||
				result.Actions[0].Mappings[0].Value != int64(5) {
				return fmt.Errorf("lookup sample %v result = %+v", sample, result)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("lookup sample simulation test: %v", err)
	}
}

func TestAutomationDateConditionMatchesSampleRecordAndRuntimeAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback date condition consistency test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("date_condition_%d", suffix),
			Nickname: "日期执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "date_condition")
		emptyActions := []entity.EntityAutomationActionInput{}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "日期条件一致性", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{
					"field": "due", "op": "eq", "value": "2026-01-01T00:00:00Z",
				},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &emptyActions,
			},
		)
		if err != nil {
			return err
		}
		sample, err := SimulateEntityAutomation(
			tx, runner.ID, source.ID, automation.ID,
			SimulationInput{Sample: map[string]any{"due": "2026-01-01T00:00:00Z"}},
		)
		if err != nil || !sample.Matched {
			return fmt.Errorf("sample date condition = %+v, %v", sample, err)
		}
		recordID, err := entity.CreateRecord(
			tx, source, fields, runner.ID, 0, false,
			map[string]any{
				"note": "日期条件", "due": time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
			},
		)
		if err != nil {
			return err
		}
		recordSimulation, err := SimulateEntityAutomation(
			tx, runner.ID, source.ID, automation.ID,
			SimulationInput{RecordID: recordID},
		)
		if err != nil || !recordSimulation.Matched {
			return fmt.Errorf("record date condition = %+v, %v", recordSimulation, err)
		}
		if _, err := ProcessDue(tx, time.Now().Add(time.Minute), 1000); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ? AND record_id = ?", automation.ID, recordID).
			Take(&run).Error; err != nil {
			return err
		}
		if !run.ConditionMatched || run.Status != model.AutomationRunStatusCompleted {
			return fmt.Errorf("runtime date condition run = %+v", run)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("date condition consistency test: %v", err)
	}
}

func TestAutomationRunActionKeepsIntendedTargetWhenExecutionFailsAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback action target test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("action_target_runner_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "action_target_source")
		target, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "action_target_target")
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionCreateRecord,
			Config: map[string]any{
				"target_entity_id": target.ID,
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "literal", "value": 1},
					"target":  "total",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "失败动作目标", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", target.ID).
			Update("status", model.EntityStatusDraft).Error; err != nil {
			return err
		}
		if _, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"amount": 1,
			"note":   "失败目标记录",
		}); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Order("seq asc").Take(&action).Error; err != nil {
			return err
		}
		if action.TargetEntityID != target.ID {
			return fmt.Errorf("queued target entity = %d, want %d", action.TargetEntityID, target.ID)
		}
		if _, err := ProcessDue(tx, time.Now(), 1000); err != nil {
			return err
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusFailed ||
			run.Status != model.AutomationRunStatusPaused ||
			action.TargetEntityID != target.ID {
			return fmt.Errorf("failed action target = %+v, run = %s", action, run.Status)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("automation action target test: %v", err)
	}
}

func TestAutomationFieldTargetRecordSnapshotDoesNotDriftAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback field target test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		super := model.User{
			Username: fmt.Sprintf("field_target_super_%d", suffix),
			Nickname: "超级管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&super).Error; err != nil {
			return err
		}
		runner := model.User{
			Username: fmt.Sprintf("field_target_runner_%d", suffix),
			Nickname: "受限执行人",
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, super.ID, "field_target_source")
		target, targetFields := seedAutomationEntity(t, tx, suffix, super.ID, "field_target_target")
		role := model.Role{
			Name: "字段目标来源角色", Code: fmt.Sprintf("field_target_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title: "字段目标来源实体", Path: "/app/entities/" + fmt.Sprint(source.ID),
			TargetType: model.MenuTargetTypeEntity, TargetID: source.ID, Status: 1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		targetMenu := model.Menu{
			Title: "字段目标实体", Path: "/app/entities/" + fmt.Sprint(target.ID),
			TargetType: model.MenuTargetTypeEntity, TargetID: target.ID, Status: 1,
		}
		if err := tx.Create(&targetMenu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{UserID: runner.ID, RoleID: role.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: role.ID, MenuID: targetMenu.ID}).Error; err != nil {
			return err
		}
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": target.ID,
				"record_ref":       "field:total",
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "literal", "value": 1},
					"target":  "total",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, super.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "字段定位失败目标", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		targetAID, err := entity.CreateRecord(tx, target, targetFields, super.ID, 0, true, map[string]any{
			"note":  "目标 A",
			"total": 2,
		})
		if err != nil {
			return err
		}
		targetBID, err := entity.CreateRecord(tx, target, targetFields, super.ID, 0, true, map[string]any{
			"note":  "目标 B",
			"total": 3,
		})
		if err != nil {
			return err
		}
		sourceID, err := entity.CreateRecord(tx, source, fields, super.ID, 0, true, map[string]any{
			"amount": 1,
			"note":   "字段定位来源记录",
			"total":  targetAID,
		})
		if err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Order("seq asc").Take(&action).Error; err != nil {
			return err
		}
		if action.TargetEntityID != target.ID || action.TargetRecordID != targetAID {
			return fmt.Errorf(
				"queued target = %d/%d, want %d/%d",
				action.TargetEntityID, action.TargetRecordID, target.ID, targetAID,
			)
		}
		var updateTime time.Time
		if err := tx.Table(entity.EntityTableName(source.APIName)).
			Select("update_time").Where("id = ?", sourceID).Scan(&updateTime).Error; err != nil {
			return err
		}
		if err := entity.UpdateRecord(
			tx, source, fields, super.ID, 0, true, sourceID,
			map[string]any{"total": targetBID}, updateTime,
		); err != nil {
			return err
		}
		if err := entity.DeleteRecord(
			tx, target, super.ID, 0, true, targetAID,
		); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now(), 1000); err != nil {
			return err
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&run, run.ID).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusFailed ||
			run.Status != model.AutomationRunStatusPaused ||
			action.TargetEntityID != target.ID ||
			action.TargetRecordID != targetAID {
			return fmt.Errorf("failed field target action = %+v, run = %s", action, run.Status)
		}
		targetB, err := entity.GetRecord(
			tx, target, targetFields, nil, targetBID, super.ID, 0, true,
		)
		if err != nil {
			return err
		}
		if total, ok := toInt64(targetB["total"]); !ok || total != 3 {
			return fmt.Errorf("target B total = %v, want unchanged 3", targetB["total"])
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("automation field target test: %v", err)
	}
}

func TestNonExternalFailureRetryPersistsAttemptsAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback retry attempts test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("retry_attempts_runner_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "retry_attempts_source")
		target, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "retry_attempts_target")
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionCreateRecord,
			Config: map[string]any{
				"target_entity_id": target.ID,
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "literal", "value": 1},
					"target":  "total",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "重试次数", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "retry",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", target.ID).
			Update("status", model.EntityStatusDraft).Error; err != nil {
			return err
		}
		if _, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"note": "重试来源",
		}); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
			return err
		}
		base := time.Now().Add(time.Minute)
		for expected := 1; expected <= 3; expected++ {
			if _, err := ProcessDue(tx, base.Add(time.Duration(expected)*time.Minute), 1000); err != nil {
				return err
			}
			if err := tx.First(&action, action.ID).Error; err != nil {
				return err
			}
			if err := tx.First(&run, run.ID).Error; err != nil {
				return err
			}
			expectedRunStatus := model.AutomationRunStatusRetrying
			if expected == 3 {
				expectedRunStatus = model.AutomationRunStatusPaused
			}
			if action.Attempts != expected || action.Status != model.AutomationActionStatusFailed ||
				run.Status != expectedRunStatus {
				return fmt.Errorf(
					"attempt %d action = %s/%d, run = %s",
					expected, action.Status, action.Attempts, run.Status,
				)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("retry attempts test: %v", err)
	}
}

func TestAutomationFieldTargetRejectsFractionalRecordIDAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback fractional target test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("fractional_target_runner_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, fields := seedAutomationEntity(t, tx, suffix, runner.ID, "fractional_target_source")
		target, targetFields := seedAutomationEntity(t, tx, suffix, runner.ID, "fractional_target_target")
		firstTargetID, err := entity.CreateRecord(tx, target, targetFields, runner.ID, 0, true, map[string]any{
			"note": "第一个目标", "total": 7,
		})
		if err != nil {
			return err
		}
		secondTargetID, err := entity.CreateRecord(tx, target, targetFields, runner.ID, 0, true, map[string]any{
			"note": "第二个目标", "total": 8,
		})
		if err != nil {
			return err
		}
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": target.ID,
				"record_ref":       "field:total",
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "literal", "value": 1},
					"target":  "total",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "小数目标", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "retry",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		sourceRecordID, err := entity.CreateRecord(tx, source, fields, runner.ID, 0, false, map[string]any{
			"note":  "小数目标来源",
			"total": 2.5,
		})
		if err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		sourceRow, err := entity.GetRecord(
			tx, source, fields, nil, sourceRecordID,
			runner.ID, 0, true,
		)
		if err != nil {
			return err
		}
		if err := entity.UpdateRecord(
			tx, source, fields, runner.ID, 0, true, sourceRecordID,
			map[string]any{"total": firstTargetID}, sourceRow["update_time"],
		); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now().Add(time.Minute), 1000); err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusFailed ||
			action.TargetRecordID != 0 ||
			action.Attempts != 1 ||
			!action.TargetLocked ||
			!strings.Contains(action.ErrorSummary, "目标记录为空或无法定位") {
			return fmt.Errorf("first fractional target action = %+v", action)
		}
		var retryRun model.EntityAutomationRun
		if err := tx.First(&retryRun, run.ID).Error; err != nil {
			return err
		}
		if retryRun.Status != model.AutomationRunStatusRetrying || retryRun.NextRunTime == nil {
			return fmt.Errorf("first fractional target run = %+v, want retrying", retryRun)
		}
		sourceRow, err = entity.GetRecord(
			tx, source, fields, nil, sourceRecordID,
			runner.ID, 0, true,
		)
		if err != nil {
			return err
		}
		if err := entity.UpdateRecord(
			tx, source, fields, runner.ID, 0, true, sourceRecordID,
			map[string]any{"total": secondTargetID}, sourceRow["update_time"],
		); err != nil {
			return err
		}
		if _, err := ProcessDue(tx, time.Now().Add(10*time.Minute), 1000); err != nil {
			return err
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusFailed ||
			action.TargetRecordID != 0 ||
			action.Attempts != 2 ||
			!strings.Contains(action.ErrorSummary, "目标记录为空或无法定位") {
			if err := tx.First(&retryRun, run.ID).Error; err != nil {
				return err
			}
			return fmt.Errorf("retried fractional target action = %+v; run = %+v", action, retryRun)
		}
		for targetID, want := range map[int64]string{firstTargetID: "7.00", secondTargetID: "8.00"} {
			var total string
			if err := tx.Table(entity.EntityTableName(target.APIName)).
				Select("COALESCE(total::text, '')").Where("id = ?", targetID).Scan(&total).Error; err != nil {
				return err
			}
			if total != want {
				return fmt.Errorf("locked empty target %d total = %q, want %q", targetID, total, want)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("fractional target test: %v", err)
	}
}

func TestAutomationFieldTargetSnapshotHonorsExecutionFieldPolicyAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback hidden target test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("hidden_target_admin_%d", suffix),
			Nickname: "管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		runner := model.User{
			Username: fmt.Sprintf("hidden_target_runner_%d", suffix),
			Nickname: "受限执行人",
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, sourceFields := seedAutomationEntity(t, tx, suffix, admin.ID, "hidden_target_source")
		target, targetFields := seedAutomationEntity(t, tx, suffix, admin.ID, "hidden_target_target")
		if err := tx.Model(&model.Entity{}).Where("id = ?", source.ID).
			Update("field_acl_enabled", true).Error; err != nil {
			return err
		}
		role := model.Role{
			Name: "隐藏定位字段角色", Code: fmt.Sprintf("hidden_target_%d", suffix), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title: "隐藏定位字段实体", Path: "/app/entities/" + fmt.Sprint(source.ID),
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
		targetRecordID, err := entity.CreateRecord(
			tx, target, targetFields, admin.ID, 0, true,
			map[string]any{"note": "不可绕过目标", "total": 7},
		)
		if err != nil {
			return err
		}
		actions := []entity.EntityAutomationActionInput{{
			ActionType: model.AutomationActionUpdateRecord,
			Config: map[string]any{
				"target_entity_id": target.ID,
				"record_ref":       "field:total",
				"mapping": []any{map[string]any{
					"source":  map[string]any{"kind": "literal", "value": 1},
					"target":  "total",
					"type":    "number",
					"missing": "error",
				}},
			},
		}}
		automation, err := entity.SaveEntityAutomation(
			tx, admin.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "隐藏定位字段", TriggerType: "after_create",
				TriggerJSON: map[string]any{}, ConditionJSON: map[string]any{},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
				Actions: &actions,
			},
		)
		if err != nil {
			return err
		}
		if _, err := entity.CreateRecord(
			tx, source, sourceFields, admin.ID, 0, true,
			map[string]any{"note": "受限定位来源", "total": targetRecordID},
		); err != nil {
			return err
		}
		var run model.EntityAutomationRun
		if err := tx.Where("automation_id = ?", automation.ID).Order("id desc").Take(&run).Error; err != nil {
			return err
		}
		var action model.EntityAutomationRunAction
		if err := tx.Where("run_id = ?", run.ID).Take(&action).Error; err != nil {
			return err
		}
		if action.TargetRecordID != 0 || !action.TargetLocked {
			return fmt.Errorf("hidden locator snapshot = record %d locked %t, want 0/true",
				action.TargetRecordID, action.TargetLocked)
		}
		if _, err := ProcessDue(tx, time.Now().Add(time.Minute), 1000); err != nil {
			return err
		}
		if err := tx.First(&action, action.ID).Error; err != nil {
			return err
		}
		if action.Status != model.AutomationActionStatusFailed ||
			action.TargetRecordID != 0 ||
			!strings.Contains(action.ErrorSummary, "目标记录为空或无法定位") {
			return fmt.Errorf("hidden locator action = %+v", action)
		}
		var total string
		if err := tx.Table(entity.EntityTableName(target.APIName)).
			Select("COALESCE(total::text, '')").Where("id = ?", targetRecordID).Scan(&total).Error; err != nil {
			return err
		}
		if total != "7.00" {
			return fmt.Errorf("hidden locator updated target total = %q, want 7.00", total)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("hidden locator target test: %v", err)
	}
}

func TestExternalPreconditionFailureRestoresUnsentActionAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	var calls atomic.Int32
	var runnerID atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			if err := db.Model(&model.User{}).Where("id = ?", runnerID.Load()).
				Update("status", model.UserStatusDisabled).Error; err != nil {
				http.Error(writer, "disable runner failed", http.StatusInternalServerError)
				return
			}
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	fixture := seedExternalAutomationFixture(
		t, db, server.URL, "external_precondition_restore", true, "pause",
	)
	runnerID.Store(fixture.runner.ID)
	second := model.EntityAutomationRunAction{
		RunID:          fixture.run.ID,
		AutomationID:   fixture.run.AutomationID,
		Seq:            2,
		ActionType:     model.AutomationActionCallConnection,
		ConfigJSON:     fixture.action.ConfigJSON,
		IdempotencyKey: fmt.Sprintf("external_restore_second_%d", time.Now().UnixNano()),
		Status:         model.AutomationActionStatusPending,
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("create second external action: %v", err)
	}
	if _, err := ProcessDue(db, time.Now().Add(time.Minute), 1000); err != nil {
		t.Fatalf("process external precondition run: %v", err)
	}
	if err := db.First(&second, second.ID).Error; err != nil {
		t.Fatalf("reload second external action: %v", err)
	}
	var run model.EntityAutomationRun
	if err := db.First(&run, fixture.run.ID).Error; err != nil {
		t.Fatalf("reload external precondition run: %v", err)
	}
	if calls.Load() != 1 ||
		second.Status != model.AutomationActionStatusPending ||
		second.Attempts != 0 ||
		run.Status != model.AutomationRunStatusPaused {
		t.Fatalf(
			"second action = %s/%d, calls = %d, run = %s",
			second.Status, second.Attempts, calls.Load(), run.Status,
		)
	}
}

func TestAutomationSimulationFillsMissingColumnDefaultsAgainstPostgres(t *testing.T) {
	db := openAutomationTestDB(t)
	rollback := errors.New("rollback sample defaults test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		runner := model.User{
			Username: fmt.Sprintf("sample_defaults_runner_%d", suffix),
			Nickname: "执行人",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&runner).Error; err != nil {
			return err
		}
		source, _ := seedAutomationEntity(t, tx, suffix, runner.ID, "sample_defaults")
		automation, err := entity.SaveEntityAutomation(
			tx, runner.ID, source.ID, 0, entity.EntityAutomationInput{
				Name: "空样例默认值", TriggerType: "field_change",
				TriggerJSON: map[string]any{"fields": []any{"state"}},
				ConditionJSON: map[string]any{
					"field": "note", "op": "ne", "value": "",
				},
				Enabled: true, RunAsUID: runner.ID, FailurePolicy: "pause",
			},
		)
		if err != nil {
			return err
		}
		result, err := SimulateEntityAutomation(
			tx, runner.ID, source.ID, automation.ID, SimulationInput{Sample: map[string]any{}},
		)
		if err != nil {
			return err
		}
		if result.Matched {
			return fmt.Errorf("empty sample matched note != empty string")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("sample defaults test: %v", err)
	}
}

func assertActionStatus(t *testing.T, db *gorm.DB, actionID int64, expected string) {
	t.Helper()
	var action model.EntityAutomationRunAction
	if err := db.First(&action, actionID).Error; err != nil {
		t.Fatalf("load action %d: %v", actionID, err)
	}
	if action.Status != expected {
		t.Fatalf("action %d status = %s, want %s", actionID, action.Status, expected)
	}
}
