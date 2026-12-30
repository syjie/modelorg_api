package workflow

import (
	"encoding/json"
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

func TestFlowNodePropertiesSanitizedAcrossLegacySaveReadAuditSnapshotAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback external node property sanitization test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_prop_admin_%d", suffix),
			Nickname: "节点属性安全管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "节点属性安全实体",
			fmt.Sprintf("external_prop_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, "http://127.0.0.1:18080", true, 2000,
			map[string]any{
				"result": map[string]any{"invoice_no": "SAMPLE-SECRET-CHECK"},
			},
		)
		externalNode := func(name, secret string) FlowNodeDTO {
			config := externalRequestTestConfig(
				connection.ID, operation.ID, "pause", "",
			)
			config["credential"] = secret
			config["requestBody"] = map[string]any{"raw": secret + "-request-body"}
			config["responseBody"] = map[string]any{"raw": secret + "-response-body"}
			return FlowNodeDTO{
				NodeKey: "external", Name: name,
				Type:        model.FlowNodeTypeExternal,
				NodeTypeNum: FlowNodeTypeNumExternal, Sort: 1,
				NodePropertyJSON: map[string]any{
					"credential":  secret,
					"requestBody": map[string]any{"raw": secret + "-top-request"},
					"responseBody": map[string]any{
						"raw": secret + "-top-response",
					},
					"fieldPrems": []any{map[string]any{
						"fieldId": "memo", "perm": "E",
						"credential": secret + "-permission",
					}},
					"externalRequestConfig": config,
				},
				EdgeJSON: map[string]any{
					"nodeTo":      []string{"review"},
					"credential":  secret + "-edge",
					"requestBody": secret + "-edge-body",
				},
			}
		}
		legacyNodes := []FlowNodeDTO{
			{
				NodeKey: "start", Name: "开始",
				Type:        model.FlowNodeTypeStart,
				NodeTypeNum: FlowNodeTypeNumStart, Sort: 0,
				EdgeJSON: map[string]any{"nodeTo": []string{"external"}},
			},
			externalNode("外部请求", "legacy-secret"),
			{
				NodeKey: "review", Name: "结果复核",
				Type:        model.FlowNodeTypeApproval,
				NodeTypeNum: FlowNodeTypeNumApproval, Sort: 2,
				ApproverType:    model.ApproverTypeUser,
				ApproverIDsJSON: []int64{admin.ID},
				NodePropertyJSON: map[string]any{
					"handlerType": 4,
					"assigneeList": []any{
						map[string]any{"type": 1, "targetId": admin.ID},
					},
				},
				EdgeJSON: map[string]any{"nodeTo": []string{"end"}},
			},
			{
				NodeKey: "end", Name: "结束",
				Type:        model.FlowNodeTypeEnd,
				NodeTypeNum: FlowNodeTypeNumEnd, Sort: 3,
			},
		}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "legacy 节点属性清洗流程",
			APIName:  fmt.Sprintf("external_prop_flow_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: detail.Entity.ID,
			Type:     model.FlowKindApproval,
			Nodes:    legacyNodes,
		})
		if err != nil {
			return err
		}
		flowID := created.Definition.ID
		secretValues := []string{
			"legacy-secret", "updated-secret",
			"-top-request", "-top-response",
			"-request-body", "-response-body",
			"-permission", "-edge", "-edge-body",
		}
		requireClean := func(label string, value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			text := string(raw)
			for _, secret := range secretValues {
				if strings.Contains(text, secret) {
					return fmt.Errorf("%s retained %q: %s", label, secret, text)
				}
			}
			return nil
		}
		checkStoredAndAudited := func(label string) error {
			var stored []model.FlowNode
			if err := tx.Where(
				"flow_id = ?", flowID,
			).Find(&stored).Error; err != nil {
				return err
			}
			if err := requireClean(label+" stored nodes", stored); err != nil {
				return err
			}
			var def model.FlowDefinition
			if err := tx.First(&def, flowID).Error; err != nil {
				return err
			}
			if err := requireClean(
				label+" definition flow_json", def.FlowJSON,
			); err != nil {
				return err
			}
			var logs []model.SystemLog
			if err := tx.Where(
				"table_name = ? AND pk_id = ?",
				model.FlowDefinition{}.TableName(), flowID,
			).Find(&logs).Error; err != nil {
				return err
			}
			return requireClean(label+" audit logs", logs)
		}
		if err := requireClean("create result nodes", created.Nodes); err != nil {
			return err
		}
		detailAfterCreate, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		if err := requireClean(
			"create detail nodes", detailAfterCreate.Nodes,
		); err != nil {
			return err
		}
		if err := requireClean(
			"create detail flow_json", detailAfterCreate.FlowJSON,
		); err != nil {
			return err
		}
		if err := checkStoredAndAudited("create"); err != nil {
			return err
		}

		updatedNodes := append([]FlowNodeDTO(nil), detailAfterCreate.Nodes...)
		for index := range updatedNodes {
			if updatedNodes[index].NodeKey == "external" {
				updatedNodes[index] = externalNode(
					"外部请求已更新", "updated-secret",
				)
			}
		}
		saved, err := SaveDefinitionNodes(
			tx, actor, flowID, updatedNodes,
		)
		if err != nil {
			return err
		}
		if err := requireClean("save nodes result", saved); err != nil {
			return err
		}
		detailAfterSave, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		if err := requireClean(
			"save detail nodes", detailAfterSave.Nodes,
		); err != nil {
			return err
		}
		if err := checkStoredAndAudited("save"); err != nil {
			return err
		}

		if _, err := PublishDefinition(tx, actor, flowID); err != nil {
			return err
		}
		instance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "snapshot-check"}},
		)
		if err != nil {
			return err
		}
		var storedInstance model.FlowInstance
		if err := tx.First(
			&storedInstance, instance.Instance.ID,
		).Error; err != nil {
			return err
		}
		if err := requireClean(
			"instance nodes snapshot", storedInstance.NodesSnapshotJSON,
		); err != nil {
			return err
		}
		if err := requireClean(
			"instance flow snapshot", storedInstance.FlowSnapshotJSON,
		); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external node property sanitization test: %v", err)
	}
}

func TestFlowExternalRequestAdvanceFailureRoutesWithoutUncertainAgainstPostgres(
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
		_, _ = writer.Write([]byte(`{"result":{"invoice_no":"INV-ROUTE"}}`))
	}))
	defer server.Close()
	rollback := errors.New("rollback external advance failure test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_advance_admin_%d", suffix),
			Nickname: "外部推进失败管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "外部推进失败实体",
			fmt.Sprintf("external_advance_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
				{Field: "member", Type: "member", Label: "审批人员", Sort: 3},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, server.URL, true, 2000,
			map[string]any{
				"result": map[string]any{"invoice_no": "SAMPLE"},
			},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "外部成功推进失败流程",
			fmt.Sprintf("external_advance_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{
					"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
					"nodeTo": []string{"external"},
				},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"review"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "route", "failed_end",
						),
					},
				},
				{
					"nodeId": "review", "nodeType": FlowNodeTypeNumApproval,
					"nodeName": "空人员字段审批",
					"nodeTo":   []string{"normal_end"},
					"nodeProperty": map[string]any{
						"handlerType":        6,
						"formMemberFieldIds": []any{"member"},
					},
				},
				{"nodeId": "normal_end", "nodeType": FlowNodeTypeNumEnd},
				{"nodeId": "failed_end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		instance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "route-on-advance"}},
		)
		if err != nil {
			return err
		}
		processed, err := ProcessFlowNodeExecutions(
			tx, time.Now(), 100,
		)
		if err != nil {
			return err
		}
		if processed < 1 || calls.Load() != 1 {
			return fmt.Errorf(
				"external advance processed=%d calls=%d",
				processed, calls.Load(),
			)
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
			!strings.Contains(execution.ErrorSummary, ErrNoApproverResolved.Error()) ||
			current.Status != model.FlowInstanceStatusApproved ||
			current.CurrentNodeKey != "failed_end" {
			return fmt.Errorf(
				"external advance execution=%+v instance=%+v",
				execution, current,
			)
		}
		if _, err := ProcessFlowNodeExecutions(
			tx, time.Now().Add(time.Minute), 100,
		); err != nil {
			return err
		}
		if calls.Load() != 1 {
			return fmt.Errorf(
				"external advance failure repeated call: calls=%d", calls.Load(),
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external advance failure test: %v", err)
	}
}

func TestFlowExternalRequestLateSuccessRespectsPausedUncertainAndCanceledStateAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback external late state test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_late_state_%d", suffix),
			Nickname: "外部迟到状态管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "外部迟到状态实体",
			fmt.Sprintf("external_late_state_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "说明", Sort: 1},
				{Field: "invoice_no", Type: "input", Label: "发票号", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		connection, operation := createExternalRequestTestOperation(
			t, tx, admin, "http://127.0.0.1:18081", true, 2000,
			map[string]any{
				"result": map[string]any{"invoice_no": "SAMPLE"},
			},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "外部迟到状态流程",
			fmt.Sprintf("external_late_state_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{
					"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
					"nodeTo": []string{"external"},
				},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"review"},
					"nodeProperty": map[string]any{
						"externalRequestConfig": externalRequestTestConfig(
							connection.ID, operation.ID, "pause", "",
						),
					},
				},
				advancedApprovalNode("review", "结果复核", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		createPrepared := func(memo string) (
			model.FlowInstance, model.FlowNodeExecution,
			FlowNodeDTO, flowExternalRequestConfig,
		) {
			created, err := CreateInstance(
				tx, actor, flowID,
				CreateInstanceInput{Data: map[string]any{"memo": memo}},
			)
			if err != nil {
				t.Fatalf("create late state instance: %v", err)
			}
			var execution model.FlowNodeExecution
			if err := tx.Where(
				"instance_id = ? AND node_type = ?",
				created.Instance.ID, model.FlowNodeTypeExternal,
			).First(&execution).Error; err != nil {
				t.Fatalf("load late state execution: %v", err)
			}
			lease := time.Now().Add(time.Minute)
			if err := tx.Model(&model.FlowNodeExecution{}).
				Where("id = ?", execution.ID).Updates(map[string]any{
				"status":      model.FlowNodeExecutionStatusRunning,
				"attempts":    1,
				"lease_until": lease,
			}).Error; err != nil {
				t.Fatalf("prepare late state execution: %v", err)
			}
			if err := tx.First(&execution, execution.ID).Error; err != nil {
				t.Fatalf("reload late state execution: %v", err)
			}
			var inst model.FlowInstance
			if err := tx.First(&inst, created.Instance.ID).Error; err != nil {
				t.Fatalf("load late state instance: %v", err)
			}
			nodes, err := loadInstanceNodesSnapshotTx(tx, &inst)
			if err != nil {
				t.Fatalf("load late state nodes: %v", err)
			}
			node, exists := flowNodeByKey(nodes, execution.NodeKey)
			if !exists {
				t.Fatalf("late state node %s missing", execution.NodeKey)
			}
			config, err := flowExternalRequestActionConfig(nodePropertyMap(node))
			if err != nil {
				t.Fatalf("late state config: %v", err)
			}
			return inst, execution, node, config
		}
		finalizeLate := func(
			inst model.FlowInstance,
			execution model.FlowNodeExecution,
			node FlowNodeDTO,
			config flowExternalRequestConfig,
		) error {
			return finalizeExternalSuccess(
				tx, externalExecutionSpec{
					ExecutionID: execution.ID,
					Attempt:     execution.Attempts,
					InstanceID:  inst.ID,
					BranchID:    execution.BranchID,
					Node:        node,
					Config:      config,
					Runner:      actor,
				},
				http.StatusOK,
				[]byte(`{"result":{"invoice_no":"LATE"}}`),
				time.Now(),
			)
		}
		requireNoWriteback := func(
			label string, inst model.FlowInstance, executionID int64,
			wantStatus, wantSummary string,
		) error {
			var execution model.FlowNodeExecution
			if err := tx.First(&execution, executionID).Error; err != nil {
				return err
			}
			if execution.Status != wantStatus ||
				!strings.Contains(execution.ResultSummary, wantSummary) {
				return fmt.Errorf(
					"%s execution=%+v, want status=%s summary=%q",
					label, execution, wantStatus, wantSummary,
				)
			}
			var current model.FlowInstance
			if err := tx.First(&current, inst.ID).Error; err != nil {
				return err
			}
			if current.CurrentNodeKey != "external" {
				return fmt.Errorf(
					"%s advanced stale branch to %s", label, current.CurrentNodeKey,
				)
			}
			record, err := entity.GetRecordForAutomation(
				tx, detail.Entity, detail.Fields, inst.RecordID,
				admin.ID, admin.DeptID, true,
			)
			if err != nil {
				return err
			}
			if record["invoice_no"] == "LATE" {
				return fmt.Errorf("%s wrote late response back: %v", label, record)
			}
			return nil
		}

		retryInst, retryExec, retryNode, retryConfig := createPrepared("late-retry")
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", retryExec.ID).Update("attempts", 2).Error; err != nil {
			return err
		}
		stale := externalExecutionSpec{
			ExecutionID: retryExec.ID, Attempt: retryExec.Attempts,
			InstanceID: retryInst.ID, BranchID: retryExec.BranchID,
			Node: retryNode, Config: retryConfig, Runner: actor,
		}
		for _, finish := range []func(*gorm.DB, externalExecutionSpec, error, time.Time) error{
			finalizeExternalDefiniteFailure, finalizeExternalUncertain,
		} {
			if err := finish(tx, stale, fmt.Errorf("stale attempt"), time.Now()); err != nil {
				return err
			}
		}
		if err := finalizeLate(retryInst, retryExec, retryNode, retryConfig); err != nil {
			return err
		}
		var currentAttempt model.FlowNodeExecution
		if err := tx.First(&currentAttempt, retryExec.ID).Error; err != nil {
			return err
		}
		if currentAttempt.LeaseUntil == nil || currentAttempt.ResultSummary != "" {
			return fmt.Errorf("stale callback changed retry lease or summary")
		}
		if err := requireNoWriteback(
			"retry", retryInst, retryExec.ID, model.FlowNodeExecutionStatusRunning, "",
		); err != nil {
			return err
		}

		pausedInst, pausedExec, pausedNode, pausedConfig := createPrepared(
			"late-paused",
		)
		if _, err := PauseInstance(
			tx, actor, pausedInst.ID,
			PauseInput{Reason: "等待人工确认"},
		); err != nil {
			return err
		}
		if err := finalizeLate(
			pausedInst, pausedExec, pausedNode, pausedConfig,
		); err != nil {
			return err
		}
		if err := requireNoWriteback(
			"paused", pausedInst, pausedExec.ID,
			model.FlowNodeExecutionStatusUncertain, "响应未写回",
		); err != nil {
			return err
		}

		uncertainInst, uncertainExec, uncertainNode, uncertainConfig :=
			createPrepared("late-uncertain")
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", uncertainExec.ID).Updates(map[string]any{
			"status":      model.FlowNodeExecutionStatusUncertain,
			"lease_until": nil,
		}).Error; err != nil {
			return err
		}
		if err := finalizeLate(
			uncertainInst, uncertainExec, uncertainNode, uncertainConfig,
		); err != nil {
			return err
		}
		if err := requireNoWriteback(
			"uncertain", uncertainInst, uncertainExec.ID,
			model.FlowNodeExecutionStatusUncertain, "响应未写回",
		); err != nil {
			return err
		}

		canceledInst, canceledExec, canceledNode, canceledConfig :=
			createPrepared("late-canceled")
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", canceledExec.ID).Updates(map[string]any{
			"status":      model.FlowNodeExecutionStatusCanceled,
			"lease_until": nil,
		}).Error; err != nil {
			return err
		}
		if err := finalizeLate(
			canceledInst, canceledExec, canceledNode, canceledConfig,
		); err != nil {
			return err
		}
		if err := requireNoWriteback(
			"canceled", canceledInst, canceledExec.ID,
			model.FlowNodeExecutionStatusCanceled, "响应未写回",
		); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external late state test: %v", err)
	}
}

func TestFlowExternalRequestPreCallFailureUsesRouteRecordAndLeasePrecedenceAgainstPostgres(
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
	rollback := errors.New("rollback external pre-call failure test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("external_precall_%d", suffix),
			Nickname: "外部调用前失败管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "外部调用前失败实体",
			fmt.Sprintf("external_precall_entity_%d", suffix),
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
				"result": map[string]any{"invoice_no": "SAMPLE"},
			},
		)
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "外部调用前失败流程",
			fmt.Sprintf("external_precall_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{
					"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
					"nodeTo": []string{"external"},
				},
				{
					"nodeId": "external", "nodeType": FlowNodeTypeNumExternal,
					"nodeTo": []string{"normal_review"},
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
				advancedApprovalNode(
					"normal_review", "正常结果复核", "normal_end", admin,
				),
				{"nodeId": "normal_end", "nodeType": FlowNodeTypeNumEnd},
				{"nodeId": "recover", "nodeType": FlowNodeTypeNumEnd},
				{"nodeId": "wrong", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		routedInstance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "route"}},
		)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", admin.ID).
			Update("status", model.UserStatusDisabled).Error; err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(tx, time.Now(), 100); err != nil {
			return err
		}
		var routed model.FlowInstance
		if err := tx.First(&routed, routedInstance.Instance.ID).Error; err != nil {
			return err
		}
		if routed.CurrentNodeKey != "recover" ||
			routed.Status != model.FlowInstanceStatusApproved ||
			calls.Load() != 0 {
			return fmt.Errorf(
				"pre-call failure route instance=%+v calls=%d",
				routed, calls.Load(),
			)
		}

		if err := tx.Model(&model.User{}).Where("id = ?", admin.ID).
			Update("status", model.UserStatusEnabled).Error; err != nil {
			return err
		}
		expiredInstance, err := CreateInstance(
			tx, actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "expired"}},
		)
		if err != nil {
			return err
		}
		var expiredExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			expiredInstance.Instance.ID, model.FlowNodeTypeExternal,
		).First(&expiredExecution).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", expiredExecution.ID).Updates(map[string]any{
			"status":      model.FlowNodeExecutionStatusRunning,
			"attempts":    1,
			"lease_until": time.Now().Add(-time.Minute),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", admin.ID).
			Update("status", model.UserStatusDisabled).Error; err != nil {
			return err
		}
		if _, err := ProcessFlowNodeExecutions(
			tx, time.Now(), 100,
		); err != nil {
			return err
		}
		var expired model.FlowNodeExecution
		var paused model.FlowInstance
		if err := tx.First(&expired, expiredExecution.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&paused, expiredInstance.Instance.ID).Error; err != nil {
			return err
		}
		if expired.Status != model.FlowNodeExecutionStatusUncertain ||
			!paused.Paused || paused.CurrentNodeKey != "external" ||
			calls.Load() != 0 {
			return fmt.Errorf(
				"expired lease precedence execution=%+v instance=%+v calls=%d",
				expired, paused, calls.Load(),
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external pre-call failure test: %v", err)
	}
}
