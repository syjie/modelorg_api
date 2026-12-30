package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func createExternalRequestTestOperation(
	t *testing.T,
	tx *gorm.DB,
	admin model.User,
	serverURL string,
	idempotent bool,
	timeoutMs int,
	sample map[string]any,
) (model.ExternalConnection, model.ExternalOperation) {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	connection := model.ExternalConnection{
		Name:    fmt.Sprintf("flow_external_%d", time.Now().UnixNano()),
		BaseURL: serverURL, AllowedHosts: []string{parsed.Hostname()},
		CredentialRef: "env:FLOW_EXTERNAL_TEST_TOKEN",
		AuthHeader:    "X-Flow-Token",
		Enabled:       true, CreateUID: admin.ID, UpdateUID: admin.ID,
	}
	if err := tx.Create(&connection).Error; err != nil {
		t.Fatalf("create external connection: %v", err)
	}
	operation := model.ExternalOperation{
		ConnectionID: connection.ID,
		Name:         fmt.Sprintf("sync_%d", time.Now().UnixNano()),
		Method:       http.MethodPost,
		Path:         "/sync", TimeoutMs: timeoutMs,
		Idempotent:     idempotent,
		SampleResponse: model.JSONObject(sample),
		Enabled:        true,
		CreateUID:      admin.ID, UpdateUID: admin.ID,
	}
	if err := tx.Create(&operation).Error; err != nil {
		t.Fatalf("create external operation: %v", err)
	}
	return connection, operation
}

func externalRequestTestConfig(
	connectionID, operationID int64,
	failureMode string,
	failureRoute string,
) map[string]any {
	config := map[string]any{
		"connectionId":   connectionID,
		"operationId":    operationID,
		"timeoutSeconds": 3,
		"requestMapping": []any{
			map[string]any{
				"source": map[string]any{"kind": "field", "field": "memo"},
				"target": "payload", "missing": "error",
			},
		},
		"responseMapping": []any{
			map[string]any{
				"source": "result.invoice_no",
				"target": "invoice_no", "missing": "error",
			},
		},
		"failureMode": failureMode,
	}
	if failureRoute != "" {
		config["failureNextNodeId"] = failureRoute
	}
	return config
}

func TestFlowExternalRequestSimulationSuccessAndWritebackAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	var calls atomic.Int32
	requestBodies := make(chan map[string]any, 4)
	idempotencyKeys := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		request *http.Request,
	) {
		calls.Add(1)
		raw, _ := io.ReadAll(request.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		requestBodies <- body
		idempotencyKeys <- request.Header.Get("Idempotency-Key")
		if request.Header.Get("X-Flow-Token") != "Bearer external-secret" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"INV-001"},"secret":"not-persisted"}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external request success test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_admin_%d", suffix),
			Nickname: "外部请求管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "外部请求实体",
			fmt.Sprintf("external_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, true, 2000,
			map[string]any{
				"result": map[string]any{"invoice_no": "SAMPLE-001"},
			},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "外部请求流程",
			fmt.Sprintf("external_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"review"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "pause", "",
						),
					},
				},
				advancedApprovalNode("review", "外部结果复核", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		definition, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		simulation, err := SimulateFlow(tx, actor, flowID, FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: definition.FormJSON,
					FillJSON: definition.FillJSON,
					FlowJSON: definition.FlowJSON,
				},
				ClientRevision: 1,
			},
			IdentityUID: admin.ID,
			FormData:    map[string]any{"memo": "simulation-request"},
		})
		if err != nil {
			return err
		}
		if simulation.StopReason != FlowSimulationStopAwaitingAction {
			return fmt.Errorf("external simulation stop = %+v", simulation)
		}
		var preview *FlowSimulationExternalPreview
		for index := range simulation.Steps {
			if simulation.Steps[index].ExternalRequest != nil {
				preview = simulation.Steps[index].ExternalRequest
				break
			}
		}
		if preview == nil ||
			preview.Request["payload"] != "simulation-request" ||
			preview.MappedFields["invoice_no"] != "SAMPLE-001" ||
			preview.SampleResponse["result"] == nil {
			return fmt.Errorf("external simulation preview = %+v", preview)
		}
		if calls.Load() != 0 {
			return fmt.Errorf(
				"external simulation made %d real calls", calls.Load(),
			)
		}
		instance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "live-request"}},
		)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			instance.Instance.ID, model.FlowNodeTypeExternal,
		).First(&execution).Error; err != nil {
			return err
		}
		if _, err := PauseInstance(tx, actor, instance.Instance.ID, PauseInput{Reason: "人工暂停"}); err != nil {
			return err
		}
		if _, err := RetryFlowNodeExecution(tx, actor, instance.Instance.ID, execution.ID, RetryNodeExecutionInput{}); !errors.Is(err, ErrStateConflict) {
			return fmt.Errorf("pending external retry error = %v, want conflict", err)
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil || calls.Load() != 0 {
			return fmt.Errorf("paused external calls = %d, error = %v", calls.Load(), err)
		}
		if _, err := ResumeInstance(tx, actor, instance.Instance.ID); err != nil {
			return err
		}
		processed, err := ProcessFlowNodeExecutions(tx, time.Now(), 100)
		if err != nil {
			return err
		}
		if processed != 0 || calls.Load() != 1 {
			return fmt.Errorf(
				"external processed=%d calls=%d", processed, calls.Load(),
			)
		}
		body := <-requestBodies
		if body["payload"] != "live-request" {
			return fmt.Errorf("external request body = %+v", body)
		}
		if key := <-idempotencyKeys; key != execution.IdempotencyKey {
			return fmt.Errorf(
				"external idempotency key = %q, want %q",
				key, execution.IdempotencyKey,
			)
		}
		var completed model.FlowNodeExecution
		if err := tx.First(&completed, execution.ID).Error; err != nil {
			return err
		}
		if completed.Status != model.FlowNodeExecutionStatusCompleted ||
			completed.Attempts != 1 || completed.LeaseUntil != nil ||
			!strings.Contains(completed.ResultSummary, "HTTP 200") ||
			strings.Contains(completed.ResultSummary, "not-persisted") ||
			strings.Contains(completed.ErrorSummary, "not-persisted") {
			return fmt.Errorf("completed external execution = %+v", completed)
		}
		var waiting model.FlowInstance
		if err := tx.First(&waiting, instance.Instance.ID).Error; err != nil {
			return err
		}
		if waiting.Status != model.FlowInstanceStatusRunning ||
			waiting.CurrentNodeKey != "review" {
			return fmt.Errorf("external request instance = %+v", waiting)
		}
		record, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, instance.Instance.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if record["invoice_no"] != "INV-001" {
			return fmt.Errorf("external response writeback = %+v", record)
		}
		var reviewTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND node_key = ? AND status = ?",
			instance.Instance.ID, "review", model.FlowTaskStatusPending,
		).First(&reviewTask).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(
			tx, actor, instance.Instance.ID, reviewTask.ID,
			ApproveInput{Comment: "复核完成"},
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"external success", "status",
			model.FlowNodeExecutionStatusRunning,
			model.FlowNodeExecutionStatusCompleted,
		); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external request success test: %v", err)
	}
}

func TestFlowExternalRequestUncertainReconcileBeforeRetryAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	var calls atomic.Int32
	keys := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		request *http.Request,
	) {
		call := calls.Add(1)
		keys <- request.Header.Get("Idempotency-Key")
		writer.Header().Set("Content-Type", "application/json")
		if call == 1 {
			writer.WriteHeader(http.StatusInternalServerError)
			_, _ = writer.Write([]byte(`{"error":"temporary"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"INV-RETRY"}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external uncertain test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_uncertain_%d", suffix),
			Nickname: "对账管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "对账实体",
			fmt.Sprintf("external_uncertain_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, false, 2000,
			map[string]any{
				"result": map[string]any{"invoice_no": "SAMPLE"},
			},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "不确定对账流程",
			fmt.Sprintf("external_uncertain_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"review"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "pause", "",
						),
					},
				},
				advancedApprovalNode("review", "重试结果复核", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		instance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "uncertain"}},
		)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			instance.Instance.ID, model.FlowNodeTypeExternal,
		).First(&execution).Error; err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var uncertain model.FlowNodeExecution
		var paused model.FlowInstance
		if err := tx.First(&uncertain, execution.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&paused, instance.Instance.ID).Error; err != nil {
			return err
		}
		if uncertain.Status != model.FlowNodeExecutionStatusUncertain ||
			!paused.Paused || !strings.Contains(uncertain.ErrorSummary, "HTTP 500") {
			return fmt.Errorf(
				"external uncertain execution=%+v instance=%+v",
				uncertain, paused,
			)
		}
		if _, err := RetryFlowNodeExecution(
			tx, actor, instance.Instance.ID, execution.ID,
			RetryNodeExecutionInput{},
		); err == nil {
			return fmt.Errorf("uncertain external retry passed without reconciliation")
		}
		firstKey := <-keys
		if _, err := RetryFlowNodeExecution(
			tx, actor, instance.Instance.ID, execution.ID,
			RetryNodeExecutionInput{
				ConfirmUncertain:   true,
				ReconciliationNote: "已核对外部系统首单失败，可安全重试",
				Resolution:         "retry",
			},
		); err != nil {
			return err
		}
		secondKey := <-keys
		if firstKey == "" || firstKey != secondKey || calls.Load() != 2 {
			return fmt.Errorf(
				"external retry keys first=%q second=%q calls=%d",
				firstKey, secondKey, calls.Load(),
			)
		}
		var completed model.FlowNodeExecution
		if err := tx.First(&completed, execution.ID).Error; err != nil {
			return err
		}
		if completed.Status != model.FlowNodeExecutionStatusCompleted ||
			completed.ReconciledUID != admin.ID ||
			completed.ReconciliationNote == "" {
			return fmt.Errorf("reconciled external execution = %+v", completed)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external uncertain test: %v", err)
	}
}

func TestFlowExternalRequestFailureRouteLeaseAndCancellationAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		_ *http.Request,
	) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"SHOULD-NOT-CALL"}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external failure route test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_failure_%d", suffix),
			Nickname: "失败路由管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "失败路由实体",
			fmt.Sprintf("external_failure_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, true, 2000,
			map[string]any{"result": map[string]any{"invoice_no": "SAMPLE"}},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "失败路由流程",
			fmt.Sprintf("external_failure_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"end"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "route", "recover",
						),
					},
				},
				advancedApprovalNode("recover", "失败恢复审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.ExternalOperation{}).
			Where("id = ?", operation.ID).Update("enabled", false).Error; err != nil {
			return err
		}
		failedRoute, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "route"}},
		)
		if err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var routed model.FlowInstance
		var routedExecution model.FlowNodeExecution
		if err := tx.First(&routed, failedRoute.Instance.ID).Error; err != nil {
			return err
		}
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			failedRoute.Instance.ID, model.FlowNodeTypeExternal,
		).First(&routedExecution).Error; err != nil {
			return err
		}
		if routed.Status != model.FlowInstanceStatusRunning ||
			routed.Paused || routed.CurrentNodeKey != "recover" ||
			routedExecution.Status != model.FlowNodeExecutionStatusCompleted ||
			!strings.Contains(routedExecution.ErrorSummary, "未启用") ||
			calls.Load() != 0 {
			return fmt.Errorf(
				"external failure route instance=%+v execution=%+v calls=%d",
				routed, routedExecution, calls.Load(),
			)
		}
		if err := tx.Model(&model.ExternalOperation{}).
			Where("id = ?", operation.ID).Update("enabled", true).Error; err != nil {
			return err
		}
		expired, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "expired"}},
		)
		if err != nil {
			return err
		}
		var expiredExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			expired.Instance.ID, model.FlowNodeTypeExternal,
		).First(&expiredExecution).Error; err != nil {
			return err
		}
		lease := time.Now().Add(-time.Minute)
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", expiredExecution.ID).Updates(map[string]any{
			"status":      model.FlowNodeExecutionStatusRunning,
			"attempts":    1,
			"lease_until": lease,
		}).Error; err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var recovered model.FlowNodeExecution
		var expiredInstance model.FlowInstance
		if err := tx.First(&recovered, expiredExecution.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&expiredInstance, expired.Instance.ID).Error; err != nil {
			return err
		}
		if recovered.Status != model.FlowNodeExecutionStatusUncertain ||
			!expiredInstance.Paused ||
			!strings.Contains(recovered.ErrorSummary, "租约") ||
			calls.Load() != 0 {
			return fmt.Errorf(
				"expired external lease execution=%+v instance=%+v calls=%d",
				recovered, expiredInstance, calls.Load(),
			)
		}
		canceled, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "canceled"}},
		)
		if err != nil {
			return err
		}
		if _, err := WithdrawInstance(
			tx, actor, canceled.Instance.ID,
			WithdrawInput{Comment: "终止外部请求"},
		); err != nil {
			return err
		}
		var canceledExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			canceled.Instance.ID, model.FlowNodeTypeExternal,
		).First(&canceledExecution).Error; err != nil {
			return err
		}
		if canceledExecution.Status != model.FlowNodeExecutionStatusCanceled ||
			calls.Load() != 0 {
			return fmt.Errorf(
				"canceled external execution = %+v calls=%d",
				canceledExecution, calls.Load(),
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external failure route test: %v", err)
	}
}

func TestFlowExternalRequestPublishValidationAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		_ *http.Request,
	) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"SAMPLE"}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external validation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_validate_%d", suffix),
			Nickname: "外部校验管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		detail, err := createAdvancedTestEntity(
			tx, admin, "外部校验实体",
			fmt.Sprintf("external_validate_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, true, 2000,
			map[string]any{"result": map[string]any{"invoice_no": "SAMPLE"}},
		)
		if err := tx.Model(&model.ExternalOperation{}).
			Where("id = ?", operation.ID).Update("enabled", false).Error; err != nil {
			return err
		}
		if _, _, err := publishAdvancedTestFlow(
			tx, admin, "禁用操作流程",
			fmt.Sprintf("external_disabled_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"end"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "pause", "",
						),
					},
				},
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		); err == nil || !strings.Contains(err.Error(), "未启用") {
			return fmt.Errorf("disabled external operation publish error = %v", err)
		}
		if err := tx.Model(&model.ExternalOperation{}).
			Where("id = ?", operation.ID).Update("enabled", true).Error; err != nil {
			return err
		}
		approver := model.User{
			Username: fmt.Sprintf("external_parallel_%d", suffix),
			Nickname: "并行审批人", Status: model.UserStatusEnabled,
		}
		if err := tx.Create(&approver).Error; err != nil {
			return err
		}
		permission := map[string]any{
			"handlerType": 4,
			"assigneeList": []any{
				map[string]any{"type": 1, "targetId": approver.ID},
			},
			"fieldPrems": []any{
				map[string]any{"fieldId": "invoice_no", "perm": "E"},
			},
		}
		if _, _, err := publishAdvancedTestFlow(
			tx, admin, "外部并行冲突流程",
			fmt.Sprintf("external_parallel_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"fork"}},
				{
					"nodeId": "fork", "nodeType": FlowNodeTypeNumFork,
					"nodeTo": []string{"external", "approve"},
					"nodeProperty": map[string]any{
						"joinMode": "all", "requiredCount": 2, "joinNodeId": "join",
					},
				},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"join"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "pause", "",
						),
					},
				},
				{
					"nodeId": "approve", "nodeType": FlowNodeTypeNumApproval,
					"nodeTo": []string{"join"}, "nodeProperty": permission,
				},
				{
					"nodeId": "join", "nodeType": FlowNodeTypeNumJoin,
					"nodeTo": []string{"end"},
					"nodeProperty": map[string]any{
						"joinMode": "all", "requiredCount": 2, "forkNodeId": "fork",
					},
				},
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		); err == nil || !strings.Contains(err.Error(), "field:invoice_no") {
			return fmt.Errorf("external parallel conflict publish error = %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external publish validation test: %v", err)
	}
}

func TestFlowExternalRequestTimeoutAndLateSuccessAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		_ *http.Request,
	) {
		calls.Add(1)
		time.Sleep(1500 * time.Millisecond)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"LATE"}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external timeout test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_timeout_%d", suffix),
			Nickname: "超时管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "超时实体",
			fmt.Sprintf("external_timeout_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, false, 5000,
			map[string]any{"result": map[string]any{"invoice_no": "SAMPLE"}},
		)
		config := externalRequestTestConfig(
			connection.ID, operation.ID, "pause", "",
		)
		config["timeoutSeconds"] = 1
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "超时流程",
			fmt.Sprintf("external_timeout_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"review"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": config,
					},
				},
				advancedApprovalNode("review", "结果复核", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		timedOut, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "timeout"}},
		)
		if err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var timeoutExecution model.FlowNodeExecution
		var timeoutInstance model.FlowInstance
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			timedOut.Instance.ID, model.FlowNodeTypeExternal,
		).First(&timeoutExecution).Error; err != nil {
			return err
		}
		if err := tx.First(&timeoutInstance, timedOut.Instance.ID).Error; err != nil {
			return err
		}
		if timeoutExecution.Status != model.FlowNodeExecutionStatusUncertain ||
			!timeoutInstance.Paused ||
			!strings.Contains(timeoutExecution.ErrorSummary, "不确定") ||
			calls.Load() != 1 {
			return fmt.Errorf(
				"timed out external execution=%+v instance=%+v calls=%d",
				timeoutExecution, timeoutInstance, calls.Load(),
			)
		}

		late, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "late"}},
		)
		if err != nil {
			return err
		}
		var lateExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			late.Instance.ID, model.FlowNodeTypeExternal,
		).First(&lateExecution).Error; err != nil {
			return err
		}
		lease := time.Now().Add(time.Minute)
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", lateExecution.ID).Updates(map[string]any{
			"status":      model.FlowNodeExecutionStatusRunning,
			"attempts":    1,
			"lease_until": lease,
		}).Error; err != nil {
			return err
		}
		if _, err := WithdrawInstance(
			tx, actor, late.Instance.ID,
			WithdrawInput{Comment: "撤回后不再接受外部响应"},
		); err != nil {
			return err
		}
		var canceledExecution model.FlowNodeExecution
		var canceledInstance model.FlowInstance
		if err := tx.First(&canceledExecution, lateExecution.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&canceledInstance, late.Instance.ID).Error; err != nil {
			return err
		}
		if canceledExecution.Status != model.FlowNodeExecutionStatusCanceled ||
			canceledInstance.Status == model.FlowInstanceStatusRunning {
			return fmt.Errorf(
				"canceled late execution=%+v instance=%+v",
				canceledExecution, canceledInstance,
			)
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, &canceledInstance)
		if err != nil {
			return err
		}
		node, exists := flowNodeByKey(nodes, canceledExecution.NodeKey)
		if !exists {
			return fmt.Errorf("late external node %s not found", canceledExecution.NodeKey)
		}
		lateConfig, err := flowExternalRequestActionConfig(nodePropertyMap(node))
		if err != nil {
			return err
		}
		spec := externalExecutionSpec{
			ExecutionID:    canceledExecution.ID,
			Attempt:        canceledExecution.Attempts,
			InstanceID:     canceledInstance.ID,
			BranchID:       canceledExecution.BranchID,
			Node:           node,
			Config:         lateConfig,
			Runner:         actor,
			IdempotencyKey: canceledExecution.IdempotencyKey,
		}
		if err := finalizeExternalSuccess(
			tx, spec, http.StatusOK,
			[]byte(`{"result":{"invoice_no":"LATE"}}`),
			time.Now(),
		); err != nil {
			return err
		}
		var lateFinished model.FlowNodeExecution
		var lateFinishedInstance model.FlowInstance
		if err := tx.First(&lateFinished, lateExecution.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&lateFinishedInstance, late.Instance.ID).Error; err != nil {
			return err
		}
		if lateFinished.Status != model.FlowNodeExecutionStatusCanceled ||
			!strings.Contains(lateFinished.ResultSummary, "响应未写回") ||
			lateFinishedInstance.Status == model.FlowInstanceStatusRunning {
			return fmt.Errorf(
				"late success execution=%+v instance=%+v",
				lateFinished, lateFinishedInstance,
			)
		}
		record, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, lateFinishedInstance.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if record["invoice_no"] == "LATE" {
			return fmt.Errorf("late external response was written back: %v", record["invoice_no"])
		}
		var auditLogs int64
		if err := tx.Model(&model.SystemLog{}).Where(
			"table_name = ? AND pk_id = ? AND field = ? AND new_value LIKE ?",
			model.FlowNodeExecution{}.TableName(), lateExecution.ID,
			"result_summary", "%响应未写回%",
		).Count(&auditLogs).Error; err != nil {
			return err
		}
		if auditLogs == 0 {
			return fmt.Errorf("late external success missing result summary audit")
		}
		var reopenedAudits int64
		if err := tx.Model(&model.SystemLog{}).Where(
			"table_name = ? AND pk_id = ? AND field = ? AND new_value = ?",
			model.FlowNodeExecution{}.TableName(), lateExecution.ID,
			"status", model.FlowNodeExecutionStatusCompleted,
		).Count(&reopenedAudits).Error; err != nil {
			return err
		}
		if reopenedAudits > 0 {
			return fmt.Errorf("late external success overwrote canceled execution status")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external timeout test: %v", err)
	}
}

func TestFlowExternalRequestResponseFailureRoutesWithRecordAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	t.Setenv("FLOW_EXTERNAL_TEST_TOKEN", "Bearer external-secret")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		_ *http.Request,
	) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"result":{}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external response failure route test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_response_%d", suffix),
			Nickname: "响应失败管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "响应失败路由实体",
			fmt.Sprintf("external_response_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, true, 2000,
			map[string]any{"result": map[string]any{"invoice_no": "SAMPLE"}},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "响应失败路由流程",
			fmt.Sprintf("external_response_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"external"}},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"end"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "route", "check",
						),
					},
				},
				{
					"nodeId": "check", "nodeType": FlowNodeTypeNumCondition,
					"nodeTo": []string{"recover", "wrong"},
					"nodeProperty": map[string]any{
						"defaultTransitionNodeId": "wrong",
						"groupConditions": []any{map[string]any{
							"groupId": "recover", "weight": 0,
							"condRelation": true, "targetNodeId": "recover",
							"conditionList": []any{map[string]any{
								"field": "memo", "op": "eq", "value": "route",
							}},
						}},
					},
				},
				advancedApprovalNode("recover", "失败恢复审批", "end", admin),
				advancedApprovalNode("wrong", "错误分支审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		instance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "route"}},
		)
		if err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			instance.Instance.ID, model.FlowNodeTypeExternal,
		).First(&execution).Error; err != nil {
			return err
		}
		var current model.FlowInstance
		if err := tx.First(&current, instance.Instance.ID).Error; err != nil {
			return err
		}
		if execution.Status != model.FlowNodeExecutionStatusCompleted ||
			!strings.Contains(execution.ErrorSummary, "invoice_no") ||
			current.Paused ||
			current.CurrentNodeKey != "recover" ||
			calls.Load() != 1 {
			return fmt.Errorf(
				"external response failure route execution=%+v instance=%+v calls=%d",
				execution, current, calls.Load(),
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external response failure route test: %v", err)
	}
}
