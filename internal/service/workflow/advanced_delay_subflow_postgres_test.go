package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
)

func createAdvancedTestEntity(
	tx *gorm.DB,
	admin model.User,
	name, apiName string,
	fields []entity.FieldInput,
) (*entity.EntityDetail, error) {
	created, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
		Name: name, APIName: apiName, AclMode: model.AclModeAll,
	})
	if err != nil {
		return nil, err
	}
	for _, field := range fields {
		if _, err := entity.AddField(
			tx, nil, admin.ID, created.ID, field,
		); err != nil {
			return nil, err
		}
	}
	if _, err := entity.PublishEntity(tx, tx, admin.ID, created.ID, false); err != nil {
		return nil, err
	}
	return entity.GetEntity(tx, created.ID)
}

func publishAdvancedTestFlow(
	tx *gorm.DB,
	admin model.User,
	name, apiName string,
	entityID int64,
	nodes JSONList,
) (int64, int64, error) {
	actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
	created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
		Name: name, APIName: apiName,
		FormMode: model.FlowFormModeReference,
		EntityID: entityID, Type: model.FlowKindApproval,
	})
	if err != nil {
		return 0, 0, err
	}
	flowID := created.Definition.ID
	if _, err := SaveDefinitionDesign(tx, actor, flowID, SaveDefinitionDesignInput{
		FlowJSON: nodes,
	}); err != nil {
		return 0, 0, err
	}
	if _, err := PublishDefinition(tx, actor, flowID); err != nil {
		return 0, 0, err
	}
	var version model.FlowDesignVersion
	if err := tx.Where(
		"flow_id = ? AND source = ?", flowID, model.FlowDesignVersionSourcePublish,
	).Order("version_no desc").First(&version).Error; err != nil {
		return 0, 0, err
	}
	return flowID, version.ID, nil
}

func advancedApprovalNode(
	nodeID, name, next string,
	admin model.User,
) map[string]any {
	return map[string]any{
		"nodeId": nodeID, "nodeType": FlowNodeTypeNumApproval,
		"nodeName": name, "nodeTo": []string{next},
		"nodeProperty": map[string]any{
			"handlerType": 4,
			"assigneeList": []any{
				map[string]any{"type": 1, "targetId": admin.ID},
			},
			"allowReject": true,
		},
	}
}

func TestDelayDurationAndAbsolutePauseResumeAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback delay runtime test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("delay_admin_%d", suffix),
			Nickname: "延时管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		detail, err := createAdvancedTestEntity(
			tx, admin, "延时实体", fmt.Sprintf("delay_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "延时流程", fmt.Sprintf("delay_flow_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"delay"}},
				{
					"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
					"nodeTo": []string{"approve"},
					"nodeProperty": map[string]any{"delayConfig": map[string]any{
						"timingMode": "duration", "durationSeconds": 30,
					}},
				},
				advancedApprovalNode("approve", "等待后审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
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
			FormData:    map[string]any{"memo": "simulation"},
		})
		if err != nil {
			return err
		}
		if simulation.StopReason != FlowSimulationStopAwaitingTimer ||
			simulation.ActiveNodeID != "delay" {
			return fmt.Errorf("delay simulation = %+v", simulation)
		}
		foundScheduledStep := false
		for _, step := range simulation.Steps {
			if step.NodeID == "delay" && step.ScheduledAt != "" {
				foundScheduledStep = true
			}
		}
		if !foundScheduledStep {
			return fmt.Errorf("delay simulation schedule missing: %+v", simulation.Steps)
		}
		var simulatedInstances int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("flow_id = ?", flowID).Count(&simulatedInstances).Error; err != nil {
			return err
		}
		if simulatedInstances != 0 {
			return fmt.Errorf("delay simulation created %d instances", simulatedInstances)
		}
		t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
		instance, err := CreateInstance(
			apptime.WithDB(tx, t0), actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "duration"}},
		)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			instance.Instance.ID, model.FlowNodeTypeDelay,
		).First(&execution).Error; err != nil {
			return err
		}
		if execution.Status != model.FlowNodeExecutionStatusWaiting ||
			execution.DueAt == nil ||
			execution.DueAt.Sub(t0) != 30*time.Second {
			return fmt.Errorf("delay schedule = %+v", execution)
		}
		if err := requireFlowAuditFields(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay wait",
			"status", "timing_mode", "remaining_seconds", "due_at",
		); err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", model.FlowNodeExecutionStatusPending, execution.Status},
			{"timing_mode", "", execution.TimingMode},
			{"remaining_seconds", int64(0), execution.RemainingSeconds},
			{"due_at", (*time.Time)(nil), execution.DueAt},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), execution.ID,
				"delay wait", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		if _, err := PauseInstance(
			apptime.WithDB(tx, t0.Add(10*time.Second)),
			actor, instance.Instance.ID,
			PauseInput{Reason: "验证冻结"},
		); err != nil {
			return err
		}
		if err := tx.First(&execution, execution.ID).Error; err != nil {
			return err
		}
		if execution.PauseStartedAt == nil ||
			execution.RemainingSeconds <= 0 ||
			execution.RemainingSeconds > 20 {
			return fmt.Errorf("paused duration execution = %+v", execution)
		}
		pausedAt := execution.PauseStartedAt
		if err := requireFlowAuditFields(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay pause",
			"remaining_seconds", "pause_started_at",
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay pause", "remaining_seconds", int64(30), execution.RemainingSeconds,
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay pause", "pause_started_at", (*time.Time)(nil), execution.PauseStartedAt,
		); err != nil {
			return err
		}
		queued, err := CreateInstance(
			apptime.WithDB(tx, t0.Add(10*time.Second)), actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "queued"}},
		)
		if err != nil {
			return err
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(time.Hour)), t0.Add(time.Hour), 1,
		); err != nil || processed != 1 {
			return fmt.Errorf(
				"paused candidate starved worker processed=%d err=%v",
				processed, err,
			)
		}
		var queuedExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			queued.Instance.ID, model.FlowNodeTypeDelay,
		).First(&queuedExecution).Error; err != nil {
			return err
		}
		if queuedExecution.Status != model.FlowNodeExecutionStatusCompleted {
			return fmt.Errorf("queued delay was not advanced: %+v", queuedExecution)
		}
		resumeAt := t0.Add(100 * time.Second)
		if _, err := ResumeInstance(
			apptime.WithDB(tx, resumeAt), actor, instance.Instance.ID,
		); err != nil {
			return err
		}
		if err := tx.First(&execution, execution.ID).Error; err != nil {
			return err
		}
		if execution.DueAt == nil || execution.DueAt.Sub(resumeAt) != 20*time.Second {
			return fmt.Errorf("resumed duration schedule = %+v", execution)
		}
		if err := requireFlowAuditFields(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay resume",
			"pause_started_at", "due_at",
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay resume", "pause_started_at", pausedAt, nil,
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay resume", "due_at", t0.Add(30*time.Second), execution.DueAt,
		); err != nil {
			return err
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, resumeAt.Add(19*time.Second)),
			resumeAt.Add(19*time.Second), 100,
		); err != nil || processed != 0 {
			return fmt.Errorf("early duration worker processed=%d err=%v", processed, err)
		}
		leaseUntil := resumeAt.Add(19 * time.Second).Add(time.Minute)
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).
			Update("lease_until", leaseUntil).Error; err != nil {
			return err
		}
		var completionBefore model.FlowNodeExecution
		if err := tx.First(&completionBefore, execution.ID).Error; err != nil {
			return err
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, resumeAt.Add(20*time.Second)),
			resumeAt.Add(20*time.Second), 100,
		); err != nil || processed != 1 {
			return fmt.Errorf("due duration worker processed=%d err=%v", processed, err)
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, resumeAt.Add(20*time.Second)),
			resumeAt.Add(20*time.Second), 100,
		); err != nil || processed != 0 {
			return fmt.Errorf(
				"duplicate duration wake processed=%d err=%v", processed, err,
			)
		}
		var tasks int64
		if err := tx.Model(&model.FlowTask{}).
			Where("instance_id = ? AND node_key = ?", instance.Instance.ID, "approve").
			Count(&tasks).Error; err != nil {
			return err
		}
		if tasks != 1 {
			return fmt.Errorf("delay approval tasks=%d", tasks)
		}
		if err := requireFlowAuditFields(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			"delay completion",
			"status", "result_summary", "lease_until", "finish_time",
		); err != nil {
			return err
		}
		var completionAfter model.FlowNodeExecution
		if err := tx.First(&completionAfter, execution.ID).Error; err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", completionBefore.Status, completionAfter.Status},
			{"result_summary", completionBefore.ResultSummary, completionAfter.ResultSummary},
			{"lease_until", completionBefore.LeaseUntil, completionAfter.LeaseUntil},
			{"finish_time", completionBefore.FinishTime, completionAfter.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), execution.ID,
				"delay completion", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}

		absoluteDue := t0.Add(120 * time.Second).Format(time.RFC3339)
		absoluteFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "绝对延时", fmt.Sprintf("absolute_flow_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"delay"}},
				{
					"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
					"nodeTo": []string{"approve"},
					"nodeProperty": map[string]any{"delayConfig": map[string]any{
						"timingMode": "absolute", "dueAt": absoluteDue,
					}},
				},
				advancedApprovalNode("approve", "到期审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		absolute, err := CreateInstance(
			apptime.WithDB(tx, t0), actor, absoluteFlowID,
			CreateInstanceInput{Data: map[string]any{"memo": "absolute"}},
		)
		if err != nil {
			return err
		}
		var absoluteExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			absolute.Instance.ID, model.FlowNodeTypeDelay,
		).First(&absoluteExecution).Error; err != nil {
			return err
		}
		originalDue := *absoluteExecution.DueAt
		if _, err := PauseInstance(
			apptime.WithDB(tx, t0.Add(10*time.Second)),
			actor, absolute.Instance.ID, PauseInput{Reason: "验证绝对时刻"},
		); err != nil {
			return err
		}
		if _, err := ResumeInstance(
			apptime.WithDB(tx, t0.Add(150*time.Second)),
			actor, absolute.Instance.ID,
		); err != nil {
			return err
		}
		if err := tx.First(&absoluteExecution, absoluteExecution.ID).Error; err != nil {
			return err
		}
		if absoluteExecution.DueAt == nil ||
			!absoluteExecution.DueAt.Equal(originalDue) {
			return fmt.Errorf("absolute due changed: %+v", absoluteExecution)
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(150*time.Second)),
			t0.Add(150*time.Second), 100,
		); err != nil || processed != 1 {
			return fmt.Errorf("expired absolute worker processed=%d err=%v", processed, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("delay runtime test: %v", err)
	}
}

func TestSubflowFixedVersionMappingsAndRoutesAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow runtime test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("subflow_admin_%d", suffix),
			Nickname: "子流程管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		childEntity, err := createAdvancedTestEntity(
			tx, admin, "子流程实体", fmt.Sprintf("subflow_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "memo", Type: "input", Label: "输入", Sort: 1},
				{Field: "result", Type: "input", Label: "结果", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		childFlowID, childVersionID, err := publishAdvancedTestFlow(
			tx, admin, "子流程", fmt.Sprintf("subflow_child_%d", suffix),
			childEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "子审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		if _, err := OfflineDefinition(tx, actor, childFlowID); err != nil {
			return err
		}
		if _, err := SaveDefinitionDesign(tx, actor, childFlowID, SaveDefinitionDesignInput{
			FlowJSON: JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "子审批新版本", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		}); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, childFlowID); err != nil {
			return err
		}

		parentEntity, err := createAdvancedTestEntity(
			tx, admin, "父流程实体", fmt.Sprintf("subflow_parent_entity_%d", suffix),
			[]entity.FieldInput{
				{Field: "seed", Type: "input", Label: "种子", Sort: 1},
				{Field: "summary", Type: "input", Label: "汇总", Sort: 2},
			},
		)
		if err != nil {
			return err
		}
		subflowNode := func(rejectRoute, closeRoute, timeoutRoute string, timeout int64) map[string]any {
			return map[string]any{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeName": "同步子流程", "nodeTo": []string{"after"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": childFlowID, "flowVersionId": childVersionID,
					"inputMapping": []any{map[string]any{
						"target":  "memo",
						"source":  map[string]any{"kind": "field", "field": "seed"},
						"missing": "error",
					}},
					"outputMapping": []any{map[string]any{
						"source": "result", "target": "summary", "missing": "error",
					}},
					"rejectNextNodeId":  rejectRoute,
					"closeNextNodeId":   closeRoute,
					"timeoutNextNodeId": timeoutRoute,
					"timeoutSeconds":    timeout,
				}},
			}
		}
		parentFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "父流程", fmt.Sprintf("subflow_parent_%d", suffix),
			parentEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				subflowNode("", "", "", 0),
				advancedApprovalNode("after", "父审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		parentDefinition, err := GetDefinitionDetail(tx, parentFlowID)
		if err != nil {
			return err
		}
		parentSimulation, err := SimulateFlow(tx, actor, parentFlowID, FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FormJSON: parentDefinition.FormJSON,
					FillJSON: parentDefinition.FillJSON,
					FlowJSON: parentDefinition.FlowJSON,
				},
				ClientRevision: 1,
			},
			IdentityUID: admin.ID,
			FormData:    map[string]any{"seed": "simulation"},
		})
		if err != nil {
			return err
		}
		if parentSimulation.StopReason != FlowSimulationStopAwaitingSubflow ||
			parentSimulation.ActiveNodeID != "subflow" {
			return fmt.Errorf("subflow simulation = %+v", parentSimulation)
		}
		foundSubflowStep := false
		for _, step := range parentSimulation.Steps {
			if step.NodeID == "subflow" &&
				step.ChildFlowID == childFlowID &&
				step.ChildVersionID == childVersionID {
				foundSubflowStep = true
			}
		}
		if !foundSubflowStep {
			return fmt.Errorf("subflow simulation identity missing: %+v", parentSimulation.Steps)
		}
		var simulatedChildren int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("parent_instance_id > 0").Count(&simulatedChildren).Error; err != nil {
			return err
		}
		if simulatedChildren != 0 {
			return fmt.Errorf("subflow simulation created %d children", simulatedChildren)
		}
		parent, err := CreateInstance(tx, actor, parentFlowID, CreateInstanceInput{
			Data: map[string]any{"seed": "来自父流程"},
		})
		if err != nil {
			return err
		}
		var child model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ? AND parent_execution_id > 0", parent.Instance.ID,
		).First(&child).Error; err != nil {
			return err
		}
		if child.FlowVersionID != childVersionID ||
			child.ParentInstanceID != parent.Instance.ID ||
			child.NestingDepth != 1 {
			return fmt.Errorf("child linkage = %+v", child)
		}
		childDetailResult, err := GetInstanceDetail(tx, actor, child.ID)
		if err != nil {
			return err
		}
		if childDetailResult.Instance.FlowVersionID != childVersionID ||
			childDetailResult.Instance.ParentInstanceID != parent.Instance.ID ||
			childDetailResult.Instance.ParentBranchID <= 0 ||
			childDetailResult.Instance.ParentExecutionID <= 0 ||
			childDetailResult.Instance.NestingDepth != 1 {
			return fmt.Errorf(
				"child detail contract = %+v",
				childDetailResult.Instance,
			)
		}
		var childExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			parent.Instance.ID, model.FlowNodeTypeSubflow,
		).First(&childExecution).Error; err != nil {
			return err
		}
		var initialAuditFields []string
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.FlowNodeExecution{}.TableName(),
				childExecution.ID, model.LogEventUpdate,
			).
			Pluck("field", &initialAuditFields).Error; err != nil {
			return err
		}
		for _, field := range []string{
			"status", "child_instance_id", "timing_mode",
		} {
			if !containsString(initialAuditFields, field) {
				return fmt.Errorf(
					"initial subflow audit missing %s: %v",
					field, initialAuditFields,
				)
			}
		}
		foundOldChildNode := false
		for _, node := range childDetailResult.Nodes {
			if node.NodeKey == "approve" {
				if node.Name != "子审批" {
					return fmt.Errorf(
						"fixed child version used newer node name %q",
						node.Name,
					)
				}
				foundOldChildNode = true
			}
		}
		if !foundOldChildNode {
			return fmt.Errorf(
				"fixed child version snapshot lost approve node: %+v",
				childDetailResult.Nodes,
			)
		}
		childRecord, err := entity.GetRecordForAutomation(
			tx, childEntity.Entity, childEntity.Fields, child.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if childRecord["memo"] != "来自父流程" {
			return fmt.Errorf("child input mapping = %+v", childRecord)
		}
		var childTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", child.ID, model.FlowTaskStatusPending,
		).First(&childTask).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", childExecution.ID).
			Update("lease_until", apptime.FromDB(tx).Add(time.Minute)).Error; err != nil {
			return err
		}
		var settlementBefore model.FlowNodeExecution
		if err := tx.First(&settlementBefore, childExecution.ID).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(
			tx, actor, child.ID, childTask.ID,
			ApproveInput{Fields: map[string]any{"result": "子流程结果"}},
		); err != nil {
			return err
		}
		parentRecord, err := entity.GetRecordForAutomation(
			tx, parentEntity.Entity, parentEntity.Fields, parent.Instance.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if parentRecord["summary"] != "子流程结果" {
			completedChildRecord, _ := entity.GetRecordForAutomation(
				tx, childEntity.Entity, childEntity.Fields, child.RecordID,
				admin.ID, admin.DeptID, true,
			)
			var parentExecution model.FlowNodeExecution
			_ = tx.Where(
				"instance_id = ? AND node_type = ?",
				parent.Instance.ID, model.FlowNodeTypeSubflow,
			).First(&parentExecution).Error
			var linkageChild model.FlowInstance
			_ = tx.First(&linkageChild, child.ID).Error
			return fmt.Errorf(
				"parent output mapping = %+v; child record = %+v; child = %+v; execution = %+v",
				parentRecord, completedChildRecord, linkageChild, parentExecution,
			)
		}
		var settlementAuditFields []string
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.FlowNodeExecution{}.TableName(),
				childExecution.ID, model.LogEventUpdate,
			).
			Pluck("field", &settlementAuditFields).Error; err != nil {
			return err
		}
		for _, field := range []string{
			"status", "result_summary", "lease_until", "finish_time",
		} {
			if !containsString(settlementAuditFields, field) {
				return fmt.Errorf(
					"subflow settlement audit missing %s: %v",
					field, settlementAuditFields,
				)
			}
		}
		var settlementAfter model.FlowNodeExecution
		if err := tx.First(&settlementAfter, childExecution.ID).Error; err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", settlementBefore.Status, settlementAfter.Status},
			{"result_summary", settlementBefore.ResultSummary, settlementAfter.ResultSummary},
			{"lease_until", settlementBefore.LeaseUntil, settlementAfter.LeaseUntil},
			{"finish_time", settlementBefore.FinishTime, settlementAfter.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), childExecution.ID,
				"subflow settlement", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		if err := tx.First(
			&child, child.ID,
		).Error; err != nil {
			return err
		}
		if child.Status != model.FlowInstanceStatusApproved {
			return fmt.Errorf("child status = %d", child.Status)
		}

		pausedSettlement, err := CreateInstance(tx, actor, parentFlowID, CreateInstanceInput{
			Data: map[string]any{"seed": "暂停期间完成"},
		})
		if err != nil {
			return err
		}
		var pausedChild model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ?", pausedSettlement.Instance.ID,
		).First(&pausedChild).Error; err != nil {
			return err
		}
		if _, err := PauseInstance(
			tx, actor, pausedSettlement.Instance.ID,
			PauseInput{Reason: "等待人工核对"},
		); err != nil {
			return err
		}
		var pausedChildTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", pausedChild.ID, model.FlowTaskStatusPending,
		).First(&pausedChildTask).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(
			tx, actor, pausedChild.ID, pausedChildTask.ID,
			ApproveInput{Fields: map[string]any{"result": "暂停结果"}},
		); err != nil {
			return err
		}
		var pausedParentBeforeResume model.FlowInstance
		if err := tx.First(
			&pausedParentBeforeResume, pausedSettlement.Instance.ID,
		).Error; err != nil {
			return err
		}
		if !pausedParentBeforeResume.Paused ||
			pausedParentBeforeResume.CurrentNodeKey != "subflow" {
			return fmt.Errorf(
				"paused parent advanced from child settlement: %+v",
				pausedParentBeforeResume,
			)
		}
		if _, err := ResumeInstance(
			tx, actor, pausedSettlement.Instance.ID,
		); err != nil {
			return err
		}
		var pausedParentAfterResume model.FlowInstance
		if err := tx.First(
			&pausedParentAfterResume, pausedSettlement.Instance.ID,
		).Error; err != nil {
			return err
		}
		parentAfterResumeRecord, err := entity.GetRecordForAutomation(
			tx, parentEntity.Entity, parentEntity.Fields,
			pausedParentAfterResume.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		if pausedParentAfterResume.Paused ||
			pausedParentAfterResume.CurrentNodeKey != "after" ||
			parentAfterResumeRecord["summary"] != "暂停结果" {
			return fmt.Errorf(
				"resumed parent did not settle child: instance=%+v record=%+v",
				pausedParentAfterResume, parentAfterResumeRecord,
			)
		}

		defaultReject, err := CreateInstance(tx, actor, parentFlowID, CreateInstanceInput{
			Data: map[string]any{"seed": "默认驳回"},
		})
		if err != nil {
			return err
		}
		var rejectChild model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ?", defaultReject.Instance.ID,
		).First(&rejectChild).Error; err != nil {
			return err
		}
		var rejectTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", rejectChild.ID, model.FlowTaskStatusPending,
		).First(&rejectTask).Error; err != nil {
			return err
		}
		if _, err := RejectTask(
			tx, actor, rejectChild.ID, rejectTask.ID, RejectInput{Comment: "退回"},
		); err != nil {
			return err
		}
		var pausedParent model.FlowInstance
		if err := tx.First(&pausedParent, defaultReject.Instance.ID).Error; err != nil {
			return err
		}
		if !pausedParent.Paused ||
			!strings.Contains(pausedParent.PauseReason, "未配置父流程走向") {
			return fmt.Errorf("default subflow failure did not pause: %+v", pausedParent)
		}
		var failedExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			pausedParent.ID, model.FlowNodeTypeSubflow,
		).First(&failedExecution).Error; err != nil {
			return err
		}
		auditLease := apptime.FromDB(tx).Add(time.Minute)
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", failedExecution.ID).
			Updates(map[string]any{
				"lease_until": auditLease,
				"finish_time": auditLease,
			}).Error; err != nil {
			return err
		}
		var retryBefore model.FlowNodeExecution
		if err := tx.First(&retryBefore, failedExecution.ID).Error; err != nil {
			return err
		}
		if _, err := RetryFlowNodeExecution(
			tx, actor, pausedParent.ID, failedExecution.ID,
			RetryNodeExecutionInput{},
		); err != nil {
			return err
		}
		var retryChildren []model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ?", pausedParent.ID,
		).Order("id asc").Find(&retryChildren).Error; err != nil {
			return err
		}
		if len(retryChildren) != 2 ||
			retryChildren[0].ID == retryChildren[1].ID {
			return fmt.Errorf("subflow retry children = %+v", retryChildren)
		}
		if err := tx.First(&pausedParent, pausedParent.ID).Error; err != nil {
			return err
		}
		if pausedParent.Paused {
			return fmt.Errorf("subflow retry left parent paused")
		}
		var retryAuditFields []string
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.FlowNodeExecution{}.TableName(),
				failedExecution.ID, model.LogEventUpdate,
			).
			Pluck("field", &retryAuditFields).Error; err != nil {
			return err
		}
		for _, field := range []string{
			"status", "error_summary", "lease_until", "finish_time",
			"reconciled_uid", "reconciled_time", "child_instance_id",
			"timing_mode", "round_no",
		} {
			if !containsString(retryAuditFields, field) {
				return fmt.Errorf(
					"subflow retry audit missing %s: %v",
					field, retryAuditFields,
				)
			}
		}
		var retryAfter model.FlowNodeExecution
		if err := tx.First(&retryAfter, failedExecution.ID).Error; err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", retryBefore.Status, model.FlowNodeExecutionStatusPending},
			{"status", model.FlowNodeExecutionStatusPending, retryAfter.Status},
			{"error_summary", retryBefore.ErrorSummary, ""},
			{"lease_until", retryBefore.LeaseUntil, nil},
			{"finish_time", retryBefore.FinishTime, nil},
			{"reconciled_uid", retryBefore.ReconciledUID, retryAfter.ReconciledUID},
			{"reconciled_time", retryBefore.ReconciledTime, retryAfter.ReconciledTime},
			{"child_instance_id", retryBefore.ChildInstanceID, int64(0)},
			{"timing_mode", retryBefore.TimingMode, ""},
			{"round_no", retryBefore.RoundNo, retryAfter.RoundNo},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), retryAfter.ID,
				"subflow retry", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}

		routedFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "超时路由父流程", fmt.Sprintf("subflow_timeout_parent_%d", suffix),
			parentEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				subflowNode("", "end", "after", 1),
				advancedApprovalNode("after", "超时后审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
		timed, err := CreateInstance(
			apptime.WithDB(tx, t0), actor, routedFlowID,
			CreateInstanceInput{Data: map[string]any{"seed": "超时"}},
		)
		if err != nil {
			return err
		}
		if processed, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(2*time.Second)), t0.Add(2*time.Second), 100,
		); err != nil || processed != 1 {
			return fmt.Errorf("timeout worker processed=%d err=%v", processed, err)
		}
		var routedParent model.FlowInstance
		if err := tx.First(&routedParent, timed.Instance.ID).Error; err != nil {
			return err
		}
		if routedParent.Status != model.FlowInstanceStatusRunning ||
			routedParent.CurrentNodeKey != "after" {
			return fmt.Errorf("timeout did not use timeout route: %+v", routedParent)
		}
		var timeoutChild model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ?", timed.Instance.ID,
		).First(&timeoutChild).Error; err != nil {
			return err
		}
		if timeoutChild.Status != model.FlowInstanceStatusClosed {
			return fmt.Errorf("timed out child status = %d", timeoutChild.Status)
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowInstance{}.TableName(), timeoutChild.ID,
			"subflow timeout child", "status",
			model.FlowInstanceStatusRunning, timeoutChild.Status,
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowInstance{}.TableName(), timeoutChild.ID,
			"subflow timeout child", "finish_time",
			(*time.Time)(nil), timeoutChild.FinishTime,
		); err != nil {
			return err
		}
		var timeoutExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			timed.Instance.ID, model.FlowNodeTypeSubflow,
		).First(&timeoutExecution).Error; err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", model.FlowNodeExecutionStatusWaiting, timeoutExecution.Status},
			{"finish_time", (*time.Time)(nil), timeoutExecution.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), timeoutExecution.ID,
				"subflow timeout settlement", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}

		canceling, err := CreateInstance(tx, actor, parentFlowID, CreateInstanceInput{
			Data: map[string]any{"seed": "撤回"},
		})
		if err != nil {
			return err
		}
		var cancelChild model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ?", canceling.Instance.ID,
		).First(&cancelChild).Error; err != nil {
			return err
		}
		if _, err := WithdrawInstance(
			tx, actor, canceling.Instance.ID, WithdrawInput{Comment: "撤回"},
		); err != nil {
			return err
		}
		if err := tx.First(&cancelChild, cancelChild.ID).Error; err != nil {
			return err
		}
		if cancelChild.Status != model.FlowInstanceStatusClosed {
			return fmt.Errorf("withdraw did not cancel child: %+v", cancelChild)
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowInstance{}.TableName(), cancelChild.ID,
			"subflow withdraw child", "status",
			model.FlowInstanceStatusRunning, cancelChild.Status,
		); err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowInstance{}.TableName(), cancelChild.ID,
			"subflow withdraw child", "finish_time",
			(*time.Time)(nil), cancelChild.FinishTime,
		); err != nil {
			return err
		}
		var withdrawExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			canceling.Instance.ID, model.FlowNodeTypeSubflow,
		).First(&withdrawExecution).Error; err != nil {
			return err
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", model.FlowNodeExecutionStatusWaiting, withdrawExecution.Status},
			{"finish_time", (*time.Time)(nil), withdrawExecution.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), withdrawExecution.ID,
				"subflow withdraw cancellation", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		var canceledTasks int64
		if err := tx.Model(&model.FlowTask{}).Where(
			"instance_id = ? AND status NOT IN ?", cancelChild.ID,
			[]int{model.FlowTaskStatusCanceled, model.FlowTaskStatusApproved},
		).Count(&canceledTasks).Error; err != nil {
			return err
		}
		if canceledTasks != 0 {
			return fmt.Errorf("canceled child still has %d open tasks", canceledTasks)
		}
		var canceledChildTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?",
			cancelChild.ID, model.FlowTaskStatusCanceled,
		).First(&canceledChildTask).Error; err != nil {
			return err
		}
		if err := tx.First(
			&canceledChildTask, canceledChildTask.ID,
		).Error; err != nil {
			return err
		}
		if err := requireFlowAuditTransition(
			tx, model.FlowTask{}.TableName(), canceledChildTask.ID,
			"subflow withdraw task", "status",
			model.FlowTaskStatusPending, canceledChildTask.Status,
		); err != nil {
			return err
		}
		if _, err := ApproveTask(
			tx, actor, cancelChild.ID, canceledChildTask.ID,
			ApproveInput{Fields: map[string]any{"result": "迟到结果"}},
		); err == nil {
			return fmt.Errorf("late child approval succeeded after parent withdrawal")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow runtime test: %v", err)
	}
}

func TestWorkerIsolatesFailedExecutionAndContinuesLaterCandidates(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback worker failure isolation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("worker_admin_%d", suffix),
			Nickname: "扫描失败隔离", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		entityDetail, err := createAdvancedTestEntity(
			tx, admin, "扫描隔离实体", fmt.Sprintf("worker_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		flowID, _, err := publishAdvancedTestFlow(
			tx, admin, "扫描隔离流程", fmt.Sprintf("worker_flow_%d", suffix),
			entityDetail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"delay"}},
				{
					"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
					"nodeTo": []string{"approve"},
					"nodeProperty": map[string]any{"delayConfig": map[string]any{
						"timingMode": "duration", "durationSeconds": 10,
					}},
				},
				advancedApprovalNode("approve", "后续审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		broken := model.FlowInstance{
			FlowID: flowID, EntityID: entityDetail.Entity.ID,
			Title: "损坏候选", Status: model.FlowInstanceStatusRunning,
			ApplicantUID: admin.ID, Version: 1,
		}
		if err := tx.Create(&broken).Error; err != nil {
			return err
		}
		brokenExecution := model.FlowNodeExecution{
			InstanceID: broken.ID, BranchID: 0,
			NodeKey: "missing", NodeType: model.FlowNodeTypeDelay,
			RoundNo: 1, Status: model.FlowNodeExecutionStatusPending,
			IdempotencyKey: fmt.Sprintf("worker-broken-%d", suffix),
		}
		if err := tx.Create(&brokenExecution).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", brokenExecution.ID).
			Updates(map[string]any{
				"lease_until":   apptime.FromDB(tx).Add(time.Minute),
				"error_summary": "旧错误",
			}).Error; err != nil {
			return err
		}
		var failureBefore model.FlowNodeExecution
		if err := tx.First(&failureBefore, brokenExecution.ID).Error; err != nil {
			return err
		}
		var failureInstanceBefore model.FlowInstance
		if err := tx.First(&failureInstanceBefore, broken.ID).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
		valid, err := CreateInstance(
			apptime.WithDB(tx, t0), actor, flowID,
			CreateInstanceInput{Data: map[string]any{"memo": "valid"}},
		)
		if err != nil {
			return err
		}
		processed, firstErr := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(11*time.Second)),
			t0.Add(11*time.Second), 1,
		)
		if firstErr == nil || processed != 0 {
			return fmt.Errorf(
				"broken candidate processed=%d err=%v", processed, firstErr,
			)
		}
		if err := tx.First(&brokenExecution, brokenExecution.ID).Error; err != nil {
			return err
		}
		if brokenExecution.Status != model.FlowNodeExecutionStatusFailed {
			return fmt.Errorf("broken execution = %+v", brokenExecution)
		}
		if err := tx.First(&broken, broken.ID).Error; err != nil {
			return err
		}
		if !broken.Paused || !strings.Contains(broken.PauseReason, "missing") {
			return fmt.Errorf("broken instance was not paused: %+v", broken)
		}
		var failureAuditFields []string
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.FlowNodeExecution{}.TableName(),
				brokenExecution.ID, model.LogEventUpdate,
			).
			Pluck("field", &failureAuditFields).Error; err != nil {
			return err
		}
		for _, field := range []string{
			"status", "error_summary", "lease_until", "finish_time",
		} {
			if !containsString(failureAuditFields, field) {
				return fmt.Errorf(
					"worker failure audit missing %s: %v",
					field, failureAuditFields,
				)
			}
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"status", failureBefore.Status, brokenExecution.Status},
			{"error_summary", failureBefore.ErrorSummary, brokenExecution.ErrorSummary},
			{"lease_until", failureBefore.LeaseUntil, brokenExecution.LeaseUntil},
			{"finish_time", failureBefore.FinishTime, brokenExecution.FinishTime},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowNodeExecution{}.TableName(), brokenExecution.ID,
				"worker failure", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		var failureInstanceAudit []string
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.FlowInstance{}.TableName(),
				broken.ID, model.LogEventUpdate,
			).
			Pluck("field", &failureInstanceAudit).Error; err != nil {
			return err
		}
		for _, field := range []string{
			"current_node_key", "paused", "pause_reason", "paused_at",
		} {
			if !containsString(failureInstanceAudit, field) {
				return fmt.Errorf(
					"worker paused-instance audit missing %s: %v",
					field, failureInstanceAudit,
				)
			}
		}
		for _, transition := range []struct {
			field    string
			oldValue any
			newValue any
		}{
			{"current_node_key", failureInstanceBefore.CurrentNodeKey, broken.CurrentNodeKey},
			{"paused", failureInstanceBefore.Paused, broken.Paused},
			{"pause_reason", failureInstanceBefore.PauseReason, broken.PauseReason},
			{"paused_at", failureInstanceBefore.PausedAt, broken.PausedAt},
		} {
			if err := requireFlowAuditTransition(
				tx, model.FlowInstance{}.TableName(), broken.ID,
				"worker failure instance", transition.field,
				transition.oldValue, transition.newValue,
			); err != nil {
				return err
			}
		}
		processed, secondErr := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(11*time.Second)),
			t0.Add(11*time.Second), 1,
		)
		if secondErr != nil || processed != 1 {
			return fmt.Errorf(
				"later candidate processed=%d err=%v", processed, secondErr,
			)
		}
		var validExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			valid.Instance.ID, model.FlowNodeTypeDelay,
		).First(&validExecution).Error; err != nil {
			return err
		}
		if validExecution.Status != model.FlowNodeExecutionStatusCompleted {
			return fmt.Errorf("valid execution = %+v", validExecution)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("worker failure isolation test: %v", err)
	}
}

func TestSubflowRecursionDepthAndTimeoutRouteConfigAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow guard test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("subflow_guard_%d", suffix),
			Nickname: "子流程校验", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		root := model.FlowInstance{
			FlowID: 101, Title: "root", Status: model.FlowInstanceStatusRunning,
			ApplicantUID: admin.ID, Version: 1,
		}
		if err := tx.Create(&root).Error; err != nil {
			return err
		}
		child := model.FlowInstance{
			FlowID: 202, ParentInstanceID: root.ID, NestingDepth: 1,
			Title: "child", Status: model.FlowInstanceStatusRunning,
			ApplicantUID: admin.ID, Version: 1,
		}
		if err := tx.Create(&child).Error; err != nil {
			return err
		}
		if err := validateSubflowDepthAndRecursion(tx, &root, 101); err == nil ||
			!strings.Contains(err.Error(), "递归") {
			return fmt.Errorf("direct recursion was not rejected: %v", err)
		}
		if err := validateSubflowDepthAndRecursion(tx, &child, 101); err == nil ||
			!strings.Contains(err.Error(), "递归") {
			return fmt.Errorf("indirect recursion was not rejected: %v", err)
		}
		deep := model.FlowInstance{
			FlowID: 303, NestingDepth: maxFlowSubflowDepth,
			Title: "deep", Status: model.FlowInstanceStatusRunning,
			ApplicantUID: admin.ID, Version: 1,
		}
		if err := tx.Create(&deep).Error; err != nil {
			return err
		}
		if err := validateSubflowDepthAndRecursion(tx, &deep, 404); err == nil ||
			!strings.Contains(err.Error(), "嵌套深度") {
			return fmt.Errorf("depth limit was not enforced: %v", err)
		}

		config, err := flowSubflowActionConfig(map[string]any{
			"subflowConfig": map[string]any{
				"flowId": 1, "flowVersionId": 2,
				"closeNextNodeId": "close", "timeoutNextNodeId": "timeout",
			},
		})
		if err != nil {
			return err
		}
		if config.failureRoute(model.FlowInstanceStatusClosed) != "close" ||
			config.TimeoutRoute != "timeout" {
			return fmt.Errorf("subflow failure routes = %+v", config)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow guard test: %v", err)
	}
}

func TestSubflowCreationFailureRollsBackAndDelayFailureKeepsScheduleAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow creation failure test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("subflow_failure_admin_%d", suffix),
			Nickname: "子流程失败验收", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		roleWithoutUsers := model.Role{
			Name: "无启用审批人的角色", Code: fmt.Sprintf("empty_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(&roleWithoutUsers).Error; err != nil {
			return err
		}
		childEntity, err := createAdvancedTestEntity(
			tx, admin, "失败子流程实体", fmt.Sprintf("subflow_failure_child_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		childApproval := map[string]any{
			"nodeId": "approve", "nodeType": FlowNodeTypeNumApproval,
			"nodeName": "无法解析的审批", "nodeTo": []string{"end"},
			"nodeProperty": map[string]any{
				"handlerType": 4,
				"assigneeList": []any{map[string]any{
					"type": 2, "targetId": roleWithoutUsers.ID,
				}},
			},
		}
		childFlowID, childVersionID, err := publishAdvancedTestFlow(
			tx, admin, "失败子流程", fmt.Sprintf("subflow_failure_child_flow_%d", suffix),
			childEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				childApproval,
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		parentEntity, err := createAdvancedTestEntity(
			tx, admin, "失败父流程实体", fmt.Sprintf("subflow_failure_parent_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		parentFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "失败父流程", fmt.Sprintf("subflow_failure_parent_flow_%d", suffix),
			parentEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeName": "创建失败子流程", "nodeTo": []string{"after"},
					"nodeProperty": map[string]any{"subflowConfig": map[string]any{
						"flowId": childFlowID, "flowVersionId": childVersionID,
					}},
				},
				advancedApprovalNode("after", "后续审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		failed, err := CreateInstance(tx, actor, parentFlowID, CreateInstanceInput{
			Data: map[string]any{"memo": "创建失败"},
		})
		if err != nil {
			return err
		}
		var orphanCount int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("parent_instance_id = ?", failed.Instance.ID).
			Count(&orphanCount).Error; err != nil {
			return err
		}
		if orphanCount != 0 {
			return fmt.Errorf("failed child creation committed %d instances", orphanCount)
		}
		var orphanRecords int64
		if err := tx.Table(entity.EntityTableName(childEntity.Entity.APIName)).
			Count(&orphanRecords).Error; err != nil {
			return err
		}
		if orphanRecords != 0 {
			return fmt.Errorf("failed child creation committed %d records", orphanRecords)
		}
		var failedExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			failed.Instance.ID, model.FlowNodeTypeSubflow,
		).First(&failedExecution).Error; err != nil {
			return err
		}
		if failedExecution.Status != model.FlowNodeExecutionStatusFailed ||
			failedExecution.ChildInstanceID != 0 {
			return fmt.Errorf("failed subflow execution linkage = %+v", failedExecution)
		}
		var failedParent model.FlowInstance
		if err := tx.First(&failedParent, failed.Instance.ID).Error; err != nil {
			return err
		}
		if !failedParent.Paused {
			return fmt.Errorf("failed child creation did not pause parent")
		}

		delayFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "延时失败流程", fmt.Sprintf("delay_failure_flow_%d", suffix),
			childEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"delay"}},
				{
					"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
					"nodeName": "等待后审批", "nodeTo": []string{"approve"},
					"nodeProperty": map[string]any{"delayConfig": map[string]any{
						"timingMode": "duration", "durationSeconds": 30,
					}},
				},
				childApproval,
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
		delayed, err := CreateInstance(
			apptime.WithDB(tx, t0), actor, delayFlowID,
			CreateInstanceInput{Data: map[string]any{"memo": "重试计时"}},
		)
		if err != nil {
			return err
		}
		if _, workerErr := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, t0.Add(30*time.Second)),
			t0.Add(30*time.Second), 100,
		); workerErr == nil {
			return fmt.Errorf("expected approver failure while processing due delay")
		}
		var delayExecution model.FlowNodeExecution
		if err := tx.Where(
			"instance_id = ? AND node_type = ?",
			delayed.Instance.ID, model.FlowNodeTypeDelay,
		).First(&delayExecution).Error; err != nil {
			return err
		}
		if delayExecution.Status != model.FlowNodeExecutionStatusFailed ||
			delayExecution.PauseStartedAt == nil {
			return fmt.Errorf("failed delay did not freeze timer: %+v", delayExecution)
		}
		if delayExecution.RemainingSeconds != 0 {
			return fmt.Errorf(
				"expired delay failure remaining = %d, want 0",
				delayExecution.RemainingSeconds,
			)
		}
		if err := tx.Create(&model.UserRole{
			UserID: admin.ID, RoleID: roleWithoutUsers.ID,
		}).Error; err != nil {
			return err
		}
		retryAt := t0.Add(40 * time.Second)
		if _, err := RetryFlowNodeExecution(
			apptime.WithDB(tx, retryAt), actor,
			delayed.Instance.ID, delayExecution.ID, RetryNodeExecutionInput{},
		); err != nil {
			return err
		}
		if err := tx.First(&delayExecution, delayExecution.ID).Error; err != nil {
			return err
		}
		if delayExecution.DueAt == nil ||
			delayExecution.DueAt.After(retryAt.Add(2*time.Second)) {
			return fmt.Errorf(
				"retried failed delay restarted full duration: %+v retry_at=%v",
				delayExecution, retryAt,
			)
		}
		if _, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, delayExecution.DueAt.Add(time.Second)),
			delayExecution.DueAt.Add(time.Second), 100,
		); err != nil {
			return err
		}
		if err := tx.First(&delayExecution, delayExecution.ID).Error; err != nil {
			return err
		}
		if delayExecution.DueAt == nil {
			return fmt.Errorf("retried delay lost its schedule: %+v", delayExecution)
		}
		if _, err := ProcessFlowNodeExecutions(
			apptime.WithDB(tx, delayExecution.DueAt.Add(time.Second)),
			delayExecution.DueAt.Add(time.Second), 100,
		); err != nil {
			return err
		}
		var retriedTasks int64
		if err := tx.Model(&model.FlowTask{}).
			Where(
				"instance_id = ? AND node_key = ? AND status = ?",
				delayed.Instance.ID, "approve", model.FlowTaskStatusPending,
			).
			Count(&retriedTasks).Error; err != nil {
			return err
		}
		if retriedTasks != 1 {
			var delayedInstance model.FlowInstance
			_ = tx.First(&delayedInstance, delayed.Instance.ID).Error
			_ = tx.First(&delayExecution, delayExecution.ID).Error
			return fmt.Errorf(
				"retried delay created %d approval tasks; instance=%+v execution=%+v",
				retriedTasks, delayedInstance, delayExecution,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow creation and delay failure test: %v", err)
	}
}

func TestNestedSubflowsAndRejectCloseRoutesAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback nested subflow route test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("nested_subflow_admin_%d", suffix),
			Nickname: "嵌套子流程验收", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "嵌套流程实体", fmt.Sprintf("nested_subflow_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		leafFlowID, leafVersionID, err := publishAdvancedTestFlow(
			tx, admin, "末级子流程", fmt.Sprintf("nested_leaf_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "末级审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		subflowConfig := func(flowID, versionID int64, rejectRoute, closeRoute string) map[string]any {
			return map[string]any{"subflowConfig": map[string]any{
				"flowId": flowID, "flowVersionId": versionID,
				"rejectNextNodeId": rejectRoute,
				"closeNextNodeId":  closeRoute,
			}}
		}
		middleFlowID, middleVersionID, err := publishAdvancedTestFlow(
			tx, admin, "中间子流程", fmt.Sprintf("nested_middle_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeName": "调用末级流程", "nodeTo": []string{"after"},
					"nodeProperty": subflowConfig(leafFlowID, leafVersionID, "", ""),
				},
				advancedApprovalNode("after", "中间流程审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		rootFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "根流程", fmt.Sprintf("nested_root_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeName": "调用中间流程", "nodeTo": []string{"after"},
					"nodeProperty": subflowConfig(middleFlowID, middleVersionID, "", ""),
				},
				advancedApprovalNode("after", "根流程审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		root, err := CreateInstance(tx, actor, rootFlowID, CreateInstanceInput{
			Data: map[string]any{"memo": "三层嵌套"},
		})
		if err != nil {
			return err
		}
		var middle model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ? AND flow_id = ?",
			root.Instance.ID, middleFlowID,
		).First(&middle).Error; err != nil {
			return err
		}
		var leaf model.FlowInstance
		if err := tx.Where(
			"parent_instance_id = ? AND flow_id = ?",
			middle.ID, leafFlowID,
		).First(&leaf).Error; err != nil {
			return err
		}
		if leaf.NestingDepth != 2 {
			return fmt.Errorf("leaf nesting depth = %d, want 2", leaf.NestingDepth)
		}
		var leafTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", leaf.ID, model.FlowTaskStatusPending,
		).First(&leafTask).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(tx, actor, leaf.ID, leafTask.ID, ApproveInput{}); err != nil {
			return err
		}
		var middleTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", middle.ID, model.FlowTaskStatusPending,
		).First(&middleTask).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(tx, actor, middle.ID, middleTask.ID, ApproveInput{}); err != nil {
			return err
		}
		var rootTask model.FlowTask
		if err := tx.Where(
			"instance_id = ? AND status = ?", root.Instance.ID, model.FlowTaskStatusPending,
		).First(&rootTask).Error; err != nil {
			return err
		}
		if _, err := ApproveTask(tx, actor, root.Instance.ID, rootTask.ID, ApproveInput{}); err != nil {
			return err
		}
		for label, instanceID := range map[string]int64{
			"root": root.Instance.ID, "middle": middle.ID, "leaf": leaf.ID,
		} {
			var saved model.FlowInstance
			if err := tx.First(&saved, instanceID).Error; err != nil {
				return err
			}
			if saved.Status != model.FlowInstanceStatusApproved {
				return fmt.Errorf(
					"%s nested instance status = %d, want approved",
					label, saved.Status,
				)
			}
		}

		for routeIndex, routeCase := range []struct {
			name     string
			reject   string
			close    string
			closeRun bool
		}{
			{name: "驳回走向", reject: "after"},
			{name: "关闭走向", close: "after", closeRun: true},
		} {
			routedFlowID, _, err := publishAdvancedTestFlow(
				tx, admin, routeCase.name,
				fmt.Sprintf("subflow_route_%d_%d", suffix, routeIndex),
				detail.Entity.ID,
				JSONList{
					{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
					{
						"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
						"nodeName": routeCase.name, "nodeTo": []string{"after"},
						"nodeProperty": subflowConfig(
							leafFlowID, leafVersionID,
							routeCase.reject, routeCase.close,
						),
					},
					advancedApprovalNode("after", "异常后的审批", "end", admin),
					{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
				},
			)
			if err != nil {
				return err
			}
			parent, err := CreateInstance(tx, actor, routedFlowID, CreateInstanceInput{
				Data: map[string]any{"memo": routeCase.name},
			})
			if err != nil {
				return err
			}
			var child model.FlowInstance
			if err := tx.Where(
				"parent_instance_id = ?", parent.Instance.ID,
			).First(&child).Error; err != nil {
				return err
			}
			if routeCase.closeRun {
				if _, err := CloseInstance(
					tx, actor, child.ID, CloseInput{Reason: "关闭子流程"},
				); err != nil {
					return err
				}
			} else {
				var task model.FlowTask
				if err := tx.Where(
					"instance_id = ? AND status = ?",
					child.ID, model.FlowTaskStatusPending,
				).First(&task).Error; err != nil {
					return err
				}
				if _, err := RejectTask(
					tx, actor, child.ID, task.ID, RejectInput{Comment: "驳回子流程"},
				); err != nil {
					return err
				}
			}
			var routedParent model.FlowInstance
			if err := tx.First(&routedParent, parent.Instance.ID).Error; err != nil {
				return err
			}
			if routedParent.Status != model.FlowInstanceStatusRunning ||
				routedParent.CurrentNodeKey != "after" {
				return fmt.Errorf(
					"%s parent route = %+v",
					routeCase.name, routedParent,
				)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("nested subflow route test: %v", err)
	}
}

func TestParentChildLockOrderAvoidsDeadlockAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	suffix := time.Now().UnixNano()
	parent := model.FlowInstance{
		FlowID: 900001, Title: fmt.Sprintf("lock_parent_%d", suffix),
		Status: model.FlowInstanceStatusRunning, ApplicantUID: 1, Version: 1,
	}
	if err := db.Create(&parent).Error; err != nil {
		t.Fatalf("create lock parent: %v", err)
	}
	child := model.FlowInstance{
		FlowID: 900002, ParentInstanceID: parent.ID, NestingDepth: 1,
		Title:  fmt.Sprintf("lock_child_%d", suffix),
		Status: model.FlowInstanceStatusRunning, ApplicantUID: 1, Version: 1,
	}
	if err := db.Create(&child).Error; err != nil {
		t.Fatalf("create lock child: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Delete(&model.FlowInstance{}, child.ID).Error
		_ = db.Delete(&model.FlowInstance{}, parent.ID).Error
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parentLocked := make(chan struct{})
	childStarted := make(chan struct{})
	parentErr := make(chan error, 1)
	childErr := make(chan error, 1)
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		parentErr <- db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := lockInstanceByID(tx, parent.ID); err != nil {
				return err
			}
			close(parentLocked)
			<-childStarted
			select {
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
			return tx.Model(&model.FlowInstance{}).
				Where("id = ?", child.ID).
				Update("paused", true).Error
		})
	}()
	go func() {
		defer wait.Done()
		<-parentLocked
		close(childStarted)
		childErr <- db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := lockInstanceByID(tx, child.ID); err != nil {
				return err
			}
			var lockedParent model.FlowInstance
			return tx.Clauses(lockForUpdate()).
				First(&lockedParent, parent.ID).Error
		})
	}()
	wait.Wait()
	if err := <-parentErr; err != nil {
		t.Fatalf("parent cancellation lock: %v", err)
	}
	if err := <-childErr; err != nil {
		t.Fatalf("child settlement lock: %v", err)
	}
}

func TestSubflowPublishRejectsNormalTargetAndStartRouteAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow validation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("subflow_validation_admin_%d", suffix),
			Nickname: "子流程发布校验", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		source, err := createAdvancedTestEntity(
			tx, admin, "校验父实体", fmt.Sprintf("subflow_validation_source_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		normal, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "普通单目标", APIName: fmt.Sprintf("normal_target_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: source.Entity.ID, Type: model.FlowKindNormal,
		})
		if err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, normal.Definition.ID); err != nil {
			return err
		}
		var normalVersion model.FlowDesignVersion
		if err := tx.Where(
			"flow_id = ? AND source = ?", normal.Definition.ID,
			model.FlowDesignVersionSourcePublish,
		).Order("version_no desc").First(&normalVersion).Error; err != nil {
			return err
		}
		approvalFlowID, approvalVersionID, err := publishAdvancedTestFlow(
			tx, admin, "合法审批子流程", fmt.Sprintf("valid_child_%d", suffix),
			source.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "子审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		normalNodes := []map[string]any{{
			"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
			"nodeName": "普通单子流程", "nodeTo": []string{"end"},
			"nodeProperty": map[string]any{"subflowConfig": map[string]any{
				"flowId": normal.Definition.ID, "flowVersionId": normalVersion.ID,
			}},
		}}
		normalIssues := collectAdvancedFlowIssues(tx, source.Entity.ID, normalNodes)
		if !containsIssueRule(normalIssues, "subflow.flow_type_invalid") {
			return fmt.Errorf(
				"normal target was not blocked by publish issues: %+v",
				normalIssues,
			)
		}
		routeNodes := []map[string]any{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []string{"subflow"},
			},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeName": "异常走向", "nodeTo": []string{"end"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": approvalFlowID, "flowVersionId": approvalVersionID,
					"timeoutNextNodeId": "start",
				}},
			},
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		}
		routeIssues := collectAdvancedFlowIssues(tx, source.Entity.ID, routeNodes)
		if !containsIssueRule(routeIssues, "subflow.route_invalid") {
			return fmt.Errorf(
				"start route was not blocked by publish issues: %+v",
				routeIssues,
			)
		}
		if err := validateFlowJSONForPublish(
			routeNodes, map[string]string{"memo": "input"},
		); err == nil {
			return fmt.Errorf("subflow route to start passed graph validation")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow publish validation test: %v", err)
	}
}

func containsIssueRule(issues []design.Issue, rule string) bool {
	for _, issue := range issues {
		if issue.Rule == rule {
			return true
		}
	}
	return false
}
