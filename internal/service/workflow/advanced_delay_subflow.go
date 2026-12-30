package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
)

const maxFlowSubflowDepth = 5

type flowDelayConfig struct {
	TimingMode      string
	DurationSeconds int64
	DueAt           string
}

type flowSubflowOutputMapping struct {
	Source  string `json:"source"`
	Target  string `json:"target"`
	Missing string `json:"missing"`
	Default any    `json:"default,omitempty"`
}

type flowSubflowConfig struct {
	FlowID         int64
	FlowVersionID  int64
	InputMapping   []entity.AutomationActionMapping
	OutputMapping  []flowSubflowOutputMapping
	RejectRoute    string
	CloseRoute     string
	TimeoutRoute   string
	TimeoutSeconds int64
}

func flowDelayActionConfig(prop map[string]any) (flowDelayConfig, error) {
	raw, exists := prop["delayConfig"]
	if !exists {
		raw, exists = prop["delay_config"]
	}
	configMap, ok := asMap(raw)
	if !ok {
		configMap = prop
	}
	config := flowDelayConfig{
		TimingMode: strings.ToLower(strings.TrimSpace(firstString(
			configMap, "timingMode", "timing_mode",
		))),
		DueAt: strings.TrimSpace(firstString(configMap, "dueAt", "due_at")),
	}
	if value, ok := int64Of(firstNonNilValue(
		configMap["durationSeconds"], configMap["duration_seconds"],
	)); ok {
		config.DurationSeconds = value
	}
	switch config.TimingMode {
	case "duration":
		if config.DurationSeconds <= 0 {
			return config, fmt.Errorf("%w：延时节点时长必须大于 0 秒", ErrFlowJSONInvalid)
		}
	case "absolute":
		if config.DueAt == "" {
			return config, fmt.Errorf("%w：延时节点缺少指定时刻", ErrFlowJSONInvalid)
		}
		if _, err := time.Parse(time.RFC3339, config.DueAt); err != nil {
			return config, fmt.Errorf("%w：延时节点指定时刻必须为 RFC3339 格式", ErrFlowJSONInvalid)
		}
	default:
		return config, fmt.Errorf("%w：延时节点计时方式必须为 duration 或 absolute", ErrFlowJSONInvalid)
	}
	return config, nil
}

func firstNonNilValue(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func flowSubflowActionConfig(prop map[string]any) (flowSubflowConfig, error) {
	raw, exists := prop["subflowConfig"]
	if !exists {
		raw, exists = prop["subflow_config"]
	}
	configMap, ok := asMap(raw)
	if !ok {
		configMap = prop
	}
	config := flowSubflowConfig{
		RejectRoute: strings.TrimSpace(firstString(
			configMap, "rejectNextNodeId", "onReject", "reject_next_node_id", "on_reject",
		)),
		CloseRoute: strings.TrimSpace(firstString(
			configMap, "closeNextNodeId", "onClose", "close_next_node_id", "on_close",
		)),
		TimeoutRoute: strings.TrimSpace(firstString(
			configMap, "timeoutNextNodeId", "onTimeout", "timeout_next_node_id", "on_timeout",
		)),
	}
	if value, ok := int64Of(firstNonNilValue(configMap["flowId"], configMap["flow_id"])); ok {
		config.FlowID = value
	}
	if value, ok := int64Of(firstNonNilValue(
		configMap["flowVersionId"], configMap["flow_version_id"],
	)); ok {
		config.FlowVersionID = value
	}
	if value, ok := int64Of(firstNonNilValue(
		configMap["timeoutSeconds"], configMap["timeout_seconds"],
	)); ok {
		config.TimeoutSeconds = value
	}
	if config.FlowID <= 0 {
		return config, fmt.Errorf("%w：子流程节点未选择流程", ErrFlowJSONInvalid)
	}
	if config.FlowVersionID <= 0 {
		return config, fmt.Errorf("%w：子流程节点未选择固定发布版本", ErrFlowJSONInvalid)
	}
	if config.TimeoutSeconds < 0 {
		return config, fmt.Errorf("%w：子流程超时时间不能小于 0", ErrFlowJSONInvalid)
	}
	inputRaw := firstNonNilValue(
		configMap["inputMapping"], configMap["input_mapping"],
	)
	if inputRaw != nil {
		inputMap, inputOK := asMap(map[string]any{"mapping": inputRaw})
		if !inputOK {
			return config, fmt.Errorf("%w：子流程输入映射格式不正确", ErrFlowJSONInvalid)
		}
		inputConfig, err := entity.DecodeAutomationActionConfig(inputMap)
		if err != nil {
			return config, fmt.Errorf("%w：子流程输入映射格式不正确", ErrFlowJSONInvalid)
		}
		config.InputMapping = inputConfig.Mapping
	}
	outputRaw := firstNonNilValue(
		configMap["outputMapping"], configMap["output_mapping"],
	)
	if outputRaw != nil {
		items, outputOK := asSlice(outputRaw)
		if !outputOK {
			return config, fmt.Errorf("%w：子流程输出映射必须是数组", ErrFlowJSONInvalid)
		}
		for index, item := range items {
			mappingMap, mappingOK := asMap(item)
			if !mappingOK {
				return config, fmt.Errorf(
					"%w：子流程第 %d 条输出映射格式不正确",
					ErrFlowJSONInvalid, index+1,
				)
			}
			mapping := flowSubflowOutputMapping{
				Source:  strings.TrimSpace(firstString(mappingMap, "source")),
				Target:  strings.TrimSpace(firstString(mappingMap, "target")),
				Missing: strings.TrimSpace(firstString(mappingMap, "missing")),
				Default: mappingMap["default"],
			}
			if mapping.Source == "" || mapping.Target == "" {
				return config, fmt.Errorf(
					"%w：子流程第 %d 条输出映射缺少来源或目标字段",
					ErrFlowJSONInvalid, index+1,
				)
			}
			if mapping.Missing == "" {
				mapping.Missing = "error"
			}
			switch mapping.Missing {
			case "error", "skip", "default":
			default:
				return config, fmt.Errorf(
					"%w：子流程第 %d 条输出映射缺值策略不受支持",
					ErrFlowJSONInvalid, index+1,
				)
			}
			config.OutputMapping = append(config.OutputMapping, mapping)
		}
	}
	for _, mapping := range config.InputMapping {
		if strings.TrimSpace(mapping.Target) == "" {
			return config, fmt.Errorf("%w：子流程输入映射缺少目标字段", ErrFlowJSONInvalid)
		}
		switch mapping.Source.Kind {
		case "field", "system", "literal":
		default:
			return config, fmt.Errorf("%w：子流程输入映射来源不受支持", ErrFlowJSONInvalid)
		}
		switch mapping.Missing {
		case "", "error", "skip", "default":
		default:
			return config, fmt.Errorf("%w：子流程输入映射缺值策略不受支持", ErrFlowJSONInvalid)
		}
	}
	return config, nil
}

func (config flowSubflowConfig) failureRoute(status int) string {
	switch status {
	case model.FlowInstanceStatusRejected:
		return config.RejectRoute
	case model.FlowInstanceStatusClosed:
		return config.CloseRoute
	default:
		return ""
	}
}

func waitAtDelayNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
) error {
	config, err := flowDelayActionConfig(nodePropertyMap(node))
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, inst, branch, node, nil, err,
		)
		return pauseErr
	}
	execution, _, err := flowNodeExecutionTx(
		tx, actor.UID, inst.ID, branch.ID, node.NodeKey, node.Type, inst.Version,
	)
	if err != nil {
		return err
	}
	if execution.Status == model.FlowNodeExecutionStatusCompleted {
		return nil
	}
	now := apptime.FromDB(tx)
	dueAt, remaining, err := delayExecutionScheduleForExecution(
		config, execution, now,
	)
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, inst, branch, node, &execution, err,
		)
		return pauseErr
	}
	if execution.Status != model.FlowNodeExecutionStatusWaiting ||
		execution.ChildInstanceID != 0 || execution.DueAt == nil {
		oldStatus := execution.Status
		oldTiming := execution.TimingMode
		oldRemaining := execution.RemainingSeconds
		oldPauseStarted := execution.PauseStartedAt
		oldError := execution.ErrorSummary
		oldFinish := execution.FinishTime
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).UpdateColumns(map[string]any{
			"status":            model.FlowNodeExecutionStatusWaiting,
			"due_at":            dueAt,
			"remaining_seconds": remaining,
			"timing_mode":       config.TimingMode,
			"pause_started_at":  nil,
			"error_summary":     "",
			"finish_time":       nil,
			"update_time":       now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
			[]fieldChange{
				fieldChangeOf("status", oldStatus, model.FlowNodeExecutionStatusWaiting),
				fieldChangeOf("timing_mode", oldTiming, config.TimingMode),
				fieldChangeOf("remaining_seconds", oldRemaining, remaining),
				fieldChangeOf("due_at", execution.DueAt, dueAt),
				fieldChangeOf("pause_started_at", oldPauseStarted, nil),
				fieldChangeOf("error_summary", oldError, ""),
				fieldChangeOf("finish_time", oldFinish, nil),
			},
		); err != nil {
			return err
		}
	}
	return waitAtNonTaskNodeTx(tx, actor, inst, branch, node)
}

func delayExecutionScheduleForExecution(
	config flowDelayConfig,
	execution model.FlowNodeExecution,
	now time.Time,
) (time.Time, int64, error) {
	canResume := execution.Status == model.FlowNodeExecutionStatusPending &&
		execution.TimingMode != "" && execution.DueAt != nil
	if !canResume {
		return delayExecutionSchedule(config, now)
	}
	switch execution.TimingMode {
	case "duration":
		remaining := execution.RemainingSeconds
		if remaining < 0 {
			remaining = 0
		}
		return now.Add(time.Duration(remaining) * time.Second), remaining, nil
	case "absolute":
		dueAt := *execution.DueAt
		remaining := int64(0)
		if dueAt.After(now) {
			remaining = int64(
				(dueAt.Sub(now) + time.Second - 1) / time.Second,
			)
		}
		return dueAt, remaining, nil
	default:
		return time.Time{}, 0, fmt.Errorf(
			"未知延时计时方式 %s", execution.TimingMode,
		)
	}
}

func delayExecutionSchedule(
	config flowDelayConfig,
	now time.Time,
) (time.Time, int64, error) {
	switch config.TimingMode {
	case "duration":
		return now.Add(time.Duration(config.DurationSeconds) * time.Second),
			config.DurationSeconds, nil
	case "absolute":
		dueAt, err := time.Parse(time.RFC3339, config.DueAt)
		if err != nil {
			return time.Time{}, 0, err
		}
		remaining := int64(0)
		if dueAt.After(now) {
			duration := dueAt.Sub(now)
			remaining = int64((duration + time.Second - 1) / time.Second)
		}
		return dueAt, remaining, nil
	default:
		return time.Time{}, 0, fmt.Errorf("未知延时计时方式 %s", config.TimingMode)
	}
}

func waitAtNonTaskNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
) error {
	now := apptime.FromDB(tx)
	oldBranchStatus := branch.Status
	oldBranchNode := branch.NodeKey
	oldBranchArrived := branch.ArrivedAt
	branch.Status = model.FlowBranchStatusWaiting
	branch.NodeKey = node.NodeKey
	branch.ArrivedAt = &now
	if err := tx.Model(&model.FlowBranch{}).Where("id = ?", branch.ID).Updates(map[string]any{
		"status": branch.Status, "node_key": branch.NodeKey,
		"arrived_at": now, "update_time": now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(
		tx, model.FlowBranch{}.TableName(), branch.ID, actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldBranchStatus, branch.Status),
			fieldChangeOf("node_key", oldBranchNode, branch.NodeKey),
			fieldChangeOf("arrived_at", oldBranchArrived, now),
		},
	); err != nil {
		return err
	}
	oldNode := inst.CurrentNodeKey
	inst.CurrentNodeKey = node.NodeKey
	if err := tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Updates(map[string]any{
		"current_node_key": node.NodeKey,
		"update_time":      now,
	}).Error; err != nil {
		return err
	}
	return auditUpdateTx(
		tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID,
		[]fieldChange{fieldChangeOf("current_node_key", oldNode, node.NodeKey)},
	)
}

func waitAtSubflowNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	parentRecord map[string]any,
	parentFields []model.EntityField,
) error {
	config, err := flowSubflowActionConfig(nodePropertyMap(node))
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, inst, branch, node, nil, err,
		)
		return pauseErr
	}
	execution, _, err := flowNodeExecutionTx(
		tx, actor.UID, inst.ID, branch.ID, node.NodeKey, node.Type, inst.Version,
	)
	if err != nil {
		return err
	}
	if execution.Status == model.FlowNodeExecutionStatusCompleted {
		return nil
	}
	if execution.ChildInstanceID <= 0 {
		var childID int64
		err := tx.Transaction(func(childTx *gorm.DB) error {
			var createErr error
			childID, createErr = createSubflowChildInstanceTx(
				childTx, actor, inst, branch, execution, node, config,
				parentRecord, parentFields,
			)
			return createErr
		})
		if err != nil {
			_, _, pauseErr := pauseAdvancedNodeTx(
				tx, actor, inst, branch, node, &execution, err,
			)
			return pauseErr
		}
		now := apptime.FromDB(tx)
		var dueAt *time.Time
		if config.TimeoutSeconds > 0 {
			value := now.Add(time.Duration(config.TimeoutSeconds) * time.Second)
			dueAt = &value
		}
		oldStatus := execution.Status
		oldChildID := execution.ChildInstanceID
		oldDueAt := execution.DueAt
		oldRemaining := execution.RemainingSeconds
		oldTiming := execution.TimingMode
		oldPauseStarted := execution.PauseStartedAt
		oldError := execution.ErrorSummary
		oldFinish := execution.FinishTime
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(map[string]any{
			"status":            model.FlowNodeExecutionStatusWaiting,
			"child_instance_id": childID,
			"due_at":            dueAt,
			"remaining_seconds": config.TimeoutSeconds,
			"timing_mode":       "subflow",
			"pause_started_at":  nil,
			"error_summary":     "",
			"finish_time":       nil,
			"update_time":       now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
			[]fieldChange{
				fieldChangeOf("status", oldStatus, model.FlowNodeExecutionStatusWaiting),
				fieldChangeOf("child_instance_id", oldChildID, childID),
				fieldChangeOf("due_at", oldDueAt, dueAt),
				fieldChangeOf("remaining_seconds", oldRemaining, config.TimeoutSeconds),
				fieldChangeOf("timing_mode", oldTiming, "subflow"),
				fieldChangeOf("pause_started_at", oldPauseStarted, nil),
				fieldChangeOf("error_summary", oldError, ""),
				fieldChangeOf("finish_time", oldFinish, nil),
			},
		); err != nil {
			return err
		}
		execution.Status = model.FlowNodeExecutionStatusWaiting
		execution.ChildInstanceID = childID
		execution.DueAt = dueAt
		execution.RemainingSeconds = config.TimeoutSeconds
		execution.TimingMode = "subflow"
		execution.PauseStartedAt = nil
		execution.ErrorSummary = ""
		execution.FinishTime = nil
	}
	if err := waitAtNonTaskNodeTx(tx, actor, inst, branch, node); err != nil {
		return err
	}
	return settleSubflowExecutionTx(
		tx, actor, inst, branch, execution, node, apptime.FromDB(tx),
	)
}

func createSubflowChildInstanceTx(
	tx *gorm.DB,
	actor Actor,
	parent *model.FlowInstance,
	parentBranch *model.FlowBranch,
	execution model.FlowNodeExecution,
	node FlowNodeDTO,
	config flowSubflowConfig,
	parentRecord map[string]any,
	parentFields []model.EntityField,
) (int64, error) {
	if err := validateSubflowDepthAndRecursion(
		tx, parent, config.FlowID,
	); err != nil {
		return 0, err
	}
	var version model.FlowDesignVersion
	if err := tx.Where(
		"id = ? AND flow_id = ?", config.FlowVersionID, config.FlowID,
	).First(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, fmt.Errorf("子流程固定发布版本不存在")
		}
		return 0, err
	}
	if version.Source != model.FlowDesignVersionSourcePublish {
		return 0, fmt.Errorf("子流程固定版本不是已发布版本")
	}
	if version.Type != model.FlowKindApproval {
		return 0, fmt.Errorf("子流程固定版本不是审批流程")
	}
	childDef, err := loadDefinitionByID(tx, config.FlowID)
	if err != nil {
		return 0, err
	}
	normalizedFlow, err := normalizeFlowJSON(version.FlowJSON)
	if err != nil {
		return 0, err
	}
	childNodes, err := flowNodeDTOsFromFlowJSON(normalizedFlow)
	if err != nil {
		return 0, err
	}
	if len(childNodes) == 0 {
		childNodes, err = loadFlowNodes(tx, config.FlowID)
		if err != nil {
			return 0, err
		}
	}
	childDefinition := *childDef
	childDefinition.Type = version.Type
	childDefinition.FormJSON = nonNilMap(version.FormJSON)
	childDefinition.FillJSON = nonNilMap(version.FillJSON)
	childDefinition.FlowJSON = nonNilFlowJSON(normalizedFlow)
	childEntity, err := entity.GetEntity(tx, childDef.EntityID)
	if err != nil {
		return 0, err
	}
	childSnapshot, err := buildInstanceSnapshot(
		&childDefinition, childNodes, childEntity,
	)
	if err != nil {
		return 0, err
	}
	childRuntimeNodes := childNodes
	if snapshotNodes, snapshotErr := snapshotMapsToNodes(
		childSnapshot.Nodes,
	); snapshotErr == nil && len(snapshotNodes) > 0 {
		childRuntimeNodes = snapshotNodes
	}
	runner, err := flowRuntimeActor(tx, parent)
	if err != nil {
		return 0, err
	}
	inputConfig := entity.AutomationActionConfig{Mapping: config.InputMapping}
	values, _, err := entity.ResolveAutomationMappingsForFields(
		inputConfig, parentRecord,
		entity.AutomationIdentity{
			UID: runner.UID, DeptID: runner.DeptID, IsSuper: runner.IsSuper,
		},
		parentFields,
	)
	if err != nil {
		return 0, err
	}
	var startNode *FlowNodeDTO
	if childDefinition.Type != model.FlowKindNormal {
		start, findErr := FindStartNode(childRuntimeNodes)
		if findErr != nil {
			return 0, findErr
		}
		startNode = &start
	}
	values, err = evaluateFormRulesForCreate(
		tx, childSnapshot.Form, childEntity,
		runner.UID, runner.DeptID, runner.IsSuper, values, startNode,
	)
	if err != nil {
		return 0, err
	}
	recordID, err := entity.CreateRecord(
		tx, childEntity.Entity, childEntity.Fields,
		runner.UID, runner.DeptID, runner.IsSuper, values,
	)
	if err != nil {
		return 0, err
	}
	childRecord, err := entity.GetRecordForAutomation(
		tx, childEntity.Entity, childEntity.Fields, recordID,
		runner.UID, runner.DeptID, runner.IsSuper,
	)
	if err != nil {
		return 0, err
	}
	title := strings.TrimSpace(toStrValue(childRecord["title"]))
	if title == "" {
		title = strings.TrimSpace(toStrValue(values["title"]))
	}
	if title == "" {
		title = childDefinition.Name
	}
	child := model.FlowInstance{
		FlowID:            childDef.ID,
		FlowVersionID:     version.ID,
		EntityID:          childDef.EntityID,
		RecordID:          recordID,
		ParentInstanceID:  parent.ID,
		ParentBranchID:    parentBranch.ID,
		ParentExecutionID: execution.ID,
		NestingDepth:      parent.NestingDepth + 1,
		Title:             truncateRunes(title, 255),
		Status:            model.FlowInstanceStatusDraft,
		ApplicantUID:      runner.UID,
		ApplicantDeptID:   runner.DeptID,
		Version:           1,
	}
	applyInstanceSnapshot(&child, childSnapshot)
	if err := tx.Create(&child).Error; err != nil {
		return 0, err
	}
	if err := auditAddTx(
		tx, model.FlowInstance{}.TableName(), child.ID, actor.UID,
		"parent_instance_id", fmt.Sprintf("%d", parent.ID),
	); err != nil {
		return 0, err
	}
	if childDefinition.Type == model.FlowKindNormal {
		if err := completeNormalFlowTx(
			tx, runner, &child, "submit", "submit", "",
		); err != nil {
			return 0, err
		}
		return child.ID, nil
	}
	if err := startFlowTx(
		tx, runner, &child, childRuntimeNodes, childRecord,
		"submit", "submit", "",
	); err != nil {
		return 0, err
	}
	return child.ID, nil
}

func validateSubflowDepthAndRecursion(
	tx *gorm.DB,
	parent *model.FlowInstance,
	childFlowID int64,
) error {
	if parent.NestingDepth+1 > maxFlowSubflowDepth {
		return fmt.Errorf("子流程嵌套深度超过上限 %d", maxFlowSubflowDepth)
	}
	current := parent
	for current != nil {
		if current.FlowID == childFlowID {
			return fmt.Errorf("子流程调用形成递归：流程 #%d 已在调用链中", childFlowID)
		}
		if current.ParentInstanceID <= 0 {
			break
		}
		var ancestor model.FlowInstance
		if err := tx.Select("id", "flow_id", "parent_instance_id", "nesting_depth").
			First(&ancestor, current.ParentInstanceID).Error; err != nil {
			return err
		}
		current = &ancestor
	}
	return nil
}

func settleSubflowExecutionTx(
	tx *gorm.DB,
	actor Actor,
	parent *model.FlowInstance,
	branch *model.FlowBranch,
	execution model.FlowNodeExecution,
	node FlowNodeDTO,
	now time.Time,
) error {
	if execution.Status != model.FlowNodeExecutionStatusWaiting ||
		execution.ChildInstanceID <= 0 {
		return nil
	}
	var child model.FlowInstance
	if err := tx.First(&child, execution.ChildInstanceID).Error; err != nil {
		return err
	}
	outcome := child.Status
	timedOut := false
	if outcome == model.FlowInstanceStatusRunning &&
		execution.DueAt != nil && !execution.DueAt.After(now) {
		outcome = model.FlowInstanceStatusClosed
		timedOut = true
		if err := closeTimedOutSubflowChildTx(tx, actor, &child); err != nil {
			return err
		}
	}
	switch outcome {
	case model.FlowInstanceStatusApproved,
		model.FlowInstanceStatusRejected,
		model.FlowInstanceStatusClosed:
	default:
		return nil
	}
	config, err := flowSubflowActionConfig(nodePropertyMap(node))
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, parent, branch, node, &execution, err,
		)
		return pauseErr
	}
	runner, err := flowRuntimeActor(tx, parent)
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, parent, branch, node, &execution, err,
		)
		return pauseErr
	}
	parentDetail, err := entity.GetEntity(tx, parent.EntityID)
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, parent, branch, node, &execution, err,
		)
		return pauseErr
	}
	parentRecord, err := entity.GetRecordForAutomation(
		tx, parentDetail.Entity, parentDetail.Fields, parent.RecordID,
		runner.UID, runner.DeptID, runner.IsSuper,
	)
	if err != nil {
		_, _, pauseErr := pauseAdvancedNodeTx(
			tx, actor, parent, branch, node, &execution, err,
		)
		return pauseErr
	}
	if outcome == model.FlowInstanceStatusApproved {
		if err := applySubflowOutputMappingsTx(
			tx, &child, parent, parentDetail, parentRecord, config,
			runner,
		); err != nil {
			_, _, pauseErr := pauseAdvancedNodeTx(
				tx, actor, parent, branch, node, &execution, err,
			)
			return pauseErr
		}
		parentRecord, err = entity.GetRecordForAutomation(
			tx, parentDetail.Entity, parentDetail.Fields, parent.RecordID,
			runner.UID, runner.DeptID, runner.IsSuper,
		)
		if err != nil {
			return err
		}
		return completeSubflowExecutionTx(
			tx, actor, parent, branch, &execution, node, parentRecord,
			fmt.Sprintf("子流程 #%d 已完成", child.ID), "",
		)
	}
	route := config.failureRoute(outcome)
	if timedOut {
		route = config.TimeoutRoute
	}
	if route != "" {
		return completeSubflowExecutionTx(
			tx, actor, parent, branch, &execution, node, parentRecord,
			fmt.Sprintf("子流程 #%d 状态 %d，按配置流转", child.ID, outcome),
			route,
		)
	}
	cause := fmt.Errorf(
		"子流程 #%d %s，未配置父流程走向，已暂停等待处理",
		child.ID, flowInstanceOutcomeLabel(outcome),
	)
	_, _, pauseErr := pauseAdvancedNodeTx(
		tx, actor, parent, branch, node, &execution, cause,
	)
	return pauseErr
}

func flowInstanceOutcomeLabel(status int) string {
	switch status {
	case model.FlowInstanceStatusRejected:
		return "已驳回"
	case model.FlowInstanceStatusClosed:
		return "已关闭或超时"
	default:
		return "未完成"
	}
}

func applySubflowOutputMappingsTx(
	tx *gorm.DB,
	child *model.FlowInstance,
	parent *model.FlowInstance,
	parentDetail *entity.EntityDetail,
	_ map[string]any,
	config flowSubflowConfig,
	runner Actor,
) error {
	if len(config.OutputMapping) == 0 {
		return nil
	}
	childDetail, err := entity.GetEntity(tx, child.EntityID)
	if err != nil {
		return err
	}
	childRecord, err := entity.GetRecordForAutomation(
		tx, childDetail.Entity, childDetail.Fields, child.RecordID,
		runner.UID, runner.DeptID, runner.IsSuper,
	)
	if err != nil {
		return err
	}
	childFields := make(map[string]model.EntityField, len(childDetail.Fields))
	for _, field := range childDetail.Fields {
		childFields[field.Field] = field
	}
	values, err := resolveSubflowOutputValues(
		childRecord, childFields, config.OutputMapping,
	)
	if err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	return entity.UpdateRecordByAutomation(
		tx, parentDetail.Entity, parentDetail.Fields,
		runner.UID, runner.DeptID, runner.IsSuper, parent.RecordID, values,
	)
}

func resolveSubflowOutputValues(
	childRecord map[string]any,
	childFields map[string]model.EntityField,
	mappings []flowSubflowOutputMapping,
) (map[string]any, error) {
	values := make(map[string]any, len(mappings))
	for _, mapping := range mappings {
		value, exists := childRecord[mapping.Source]
		if !exists {
			value, exists = childRecord[mapping.Source+"_id"]
		}
		if exists {
			if definition, ok := childFields[mapping.Source]; ok &&
				entity.RecordFieldValueEmpty(childRecord, &definition) {
				exists = false
			} else if entity.AutomationValueEmpty(value) {
				exists = false
			}
		}
		if !exists {
			switch mapping.Missing {
			case "skip":
				continue
			case "default":
				value = mapping.Default
			default:
				return nil, fmt.Errorf(
					"子流程输出字段 %s 缺值，不能写入父流程字段 %s",
					mapping.Source, mapping.Target,
				)
			}
		}
		values[mapping.Target] = value
	}
	return values, nil
}

func completeSubflowExecutionTx(
	tx *gorm.DB,
	actor Actor,
	parent *model.FlowInstance,
	branch *model.FlowBranch,
	execution *model.FlowNodeExecution,
	node FlowNodeDTO,
	parentRecord map[string]any,
	summary string,
	nextRoute string,
) error {
	now := apptime.FromDB(tx)
	oldStatus := execution.Status
	oldResult := execution.ResultSummary
	oldError := execution.ErrorSummary
	oldFinish := execution.FinishTime
	oldLease := execution.LeaseUntil
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"status":         model.FlowNodeExecutionStatusCompleted,
		"result_summary": summary,
		"error_summary":  "",
		"lease_until":    nil,
		"finish_time":    now,
		"update_time":    now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldStatus, model.FlowNodeExecutionStatusCompleted),
			fieldChangeOf("result_summary", oldResult, summary),
			fieldChangeOf("error_summary", oldError, ""),
			fieldChangeOf("lease_until", oldLease, nil),
			fieldChangeOf("finish_time", oldFinish, now),
		},
	); err != nil {
		return err
	}
	execution.Status = model.FlowNodeExecutionStatusCompleted
	execution.ResultSummary = summary
	execution.ErrorSummary = ""
	execution.LeaseUntil = nil
	execution.FinishTime = &now
	if nextRoute != "" {
		nodes, err := loadInstanceNodesSnapshotTx(tx, parent)
		if err != nil {
			return err
		}
		sorted := SortedNodes(nodes)
		indexByKey := make(map[string]int, len(sorted))
		for index := range sorted {
			indexByKey[sorted[index].NodeKey] = index
		}
		return advanceAdvancedBranchAtKeyTx(
			tx, actor, parent, sorted, indexByKey, branch,
			parentRecord, nextRoute,
		)
	}
	branch.NodeKey = node.NodeKey
	nodes, err := loadInstanceNodesSnapshotTx(tx, parent)
	if err != nil {
		return err
	}
	return advanceAdvancedBranchTx(tx, actor, parent, nodes, branch, parentRecord)
}

func closeTimedOutSubflowChildTx(
	tx *gorm.DB,
	actor Actor,
	child *model.FlowInstance,
) error {
	if child.Status != model.FlowInstanceStatusRunning &&
		child.Status != model.FlowInstanceStatusRejected {
		return nil
	}
	if err := cancelInstanceRuntimeTx(tx, actor, child, true); err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	oldStatus := child.Status
	oldFinish := child.FinishTime
	oldPaused := child.Paused
	oldPauseReason := child.PauseReason
	oldPausedAt := child.PausedAt
	child.Status = model.FlowInstanceStatusClosed
	child.FinishTime = &now
	child.Paused = false
	child.PauseReason = ""
	child.PausedAt = nil
	if err := updateInstanceTx(
		tx, child, actor, map[string]any{
			"status":       model.FlowInstanceStatusClosed,
			"finish_time":  now,
			"paused":       false,
			"pause_reason": "",
			"paused_at":    nil,
		},
		[]fieldChange{
			fieldChangeOf("status", oldStatus, model.FlowInstanceStatusClosed),
			fieldChangeOf("finish_time", oldFinish, now),
			fieldChangeOf("paused", oldPaused, false),
			fieldChangeOf("pause_reason", oldPauseReason, ""),
			fieldChangeOf("paused_at", oldPausedAt, nil),
		},
	); err != nil {
		return err
	}
	if err := appendLogTx(
		tx, child.ID, "timeout", child.CurrentNodeKey, actor.UID,
		"子流程等待超时，已关闭",
	); err != nil {
		return err
	}
	return writeInstanceWritebackTx(tx, child, model.FlowCommentActionClose)
}

func cancelSubflowChildForParentTx(
	tx *gorm.DB,
	actor Actor,
	child *model.FlowInstance,
	executionID int64,
) error {
	if child.ParentExecutionID != executionID ||
		(child.Status != model.FlowInstanceStatusRunning &&
			child.Status != model.FlowInstanceStatusRejected) {
		return nil
	}
	if err := cancelInstanceRuntimeTx(tx, actor, child, true); err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	oldStatus := child.Status
	oldFinish := child.FinishTime
	oldPaused := child.Paused
	oldPauseReason := child.PauseReason
	oldPausedAt := child.PausedAt
	child.Status = model.FlowInstanceStatusClosed
	child.FinishTime = &now
	child.Paused = false
	child.PauseReason = ""
	child.PausedAt = nil
	if err := updateInstanceTx(
		tx, child, actor, map[string]any{
			"status":       model.FlowInstanceStatusClosed,
			"finish_time":  now,
			"paused":       false,
			"pause_reason": "",
			"paused_at":    nil,
		},
		[]fieldChange{
			fieldChangeOf("status", oldStatus, model.FlowInstanceStatusClosed),
			fieldChangeOf("finish_time", oldFinish, now),
			fieldChangeOf("paused", oldPaused, false),
			fieldChangeOf("pause_reason", oldPauseReason, ""),
			fieldChangeOf("paused_at", oldPausedAt, nil),
		},
	); err != nil {
		return err
	}
	return appendLogTx(
		tx, child.ID, model.FlowCommentActionClose,
		child.CurrentNodeKey, actor.UID, "父流程终止，子流程同步取消",
	)
}

func completeDueDelayExecutionTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	execution *model.FlowNodeExecution,
	node FlowNodeDTO,
	record map[string]any,
) error {
	now := apptime.FromDB(tx)
	summary := "已到达指定时刻"
	if execution.TimingMode == "duration" {
		summary = fmt.Sprintf("已等待 %d 秒", execution.RemainingSeconds)
	}
	oldStatus := execution.Status
	oldError := execution.ErrorSummary
	oldLease := execution.LeaseUntil
	oldFinish := execution.FinishTime
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"status":         model.FlowNodeExecutionStatusCompleted,
		"result_summary": summary,
		"error_summary":  "",
		"lease_until":    nil,
		"finish_time":    now,
		"update_time":    now,
	}).Error; err != nil {
		return err
	}
	if err := auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldStatus, model.FlowNodeExecutionStatusCompleted),
			fieldChangeOf("result_summary", execution.ResultSummary, summary),
			fieldChangeOf("error_summary", oldError, ""),
			fieldChangeOf("lease_until", oldLease, nil),
			fieldChangeOf("finish_time", oldFinish, now),
		},
	); err != nil {
		return err
	}
	execution.Status = model.FlowNodeExecutionStatusCompleted
	execution.ResultSummary = summary
	branch.NodeKey = node.NodeKey
	nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
	if err != nil {
		return err
	}
	return advanceAdvancedBranchTx(tx, actor, inst, nodes, branch, record)
}

func pauseWaitingDelayTimersTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	now time.Time,
) error {
	var executions []model.FlowNodeExecution
	if err := tx.Where(
		"instance_id = ? AND node_type = ? AND status = ? AND pause_started_at IS NULL",
		inst.ID, model.FlowNodeTypeDelay, model.FlowNodeExecutionStatusWaiting,
	).Find(&executions).Error; err != nil {
		return err
	}
	for index := range executions {
		execution := executions[index]
		remaining := execution.RemainingSeconds
		if execution.TimingMode == "duration" && execution.DueAt != nil {
			duration := execution.DueAt.Sub(now)
			if duration < 0 {
				duration = 0
			}
			remaining = int64((duration + time.Second - 1) / time.Second)
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(map[string]any{
			"remaining_seconds": remaining,
			"pause_started_at":  now,
			"update_time":       now,
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
			[]fieldChange{
				fieldChangeOf("remaining_seconds", execution.RemainingSeconds, remaining),
				fieldChangeOf("pause_started_at", execution.PauseStartedAt, now),
			},
		); err != nil {
			return err
		}
	}
	return nil
}

func resumeWaitingDelayTimersTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	now time.Time,
) error {
	var executions []model.FlowNodeExecution
	if err := tx.Where(
		"instance_id = ? AND node_type = ? AND status = ? AND pause_started_at IS NOT NULL",
		inst.ID, model.FlowNodeTypeDelay, model.FlowNodeExecutionStatusWaiting,
	).Find(&executions).Error; err != nil {
		return err
	}
	for index := range executions {
		execution := executions[index]
		updates := map[string]any{
			"pause_started_at": nil,
			"update_time":      now,
		}
		changes := []fieldChange{
			fieldChangeOf("pause_started_at", execution.PauseStartedAt, nil),
		}
		if execution.TimingMode == "duration" {
			remaining := execution.RemainingSeconds
			if remaining < 0 {
				remaining = 0
			}
			dueAt := now.Add(time.Duration(remaining) * time.Second)
			updates["due_at"] = dueAt
			changes = append(changes, fieldChangeOf("due_at", execution.DueAt, dueAt))
		}
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID, actor.UID,
			changes,
		); err != nil {
			return err
		}
	}
	return nil
}

func settleParentSubflowForTerminalChildTx(
	tx *gorm.DB,
	actor Actor,
	child *model.FlowInstance,
) error {
	if child.ParentInstanceID <= 0 || child.ParentExecutionID <= 0 {
		return nil
	}
	var parent model.FlowInstance
	if err := tx.Clauses(lockForUpdate()).First(&parent, child.ParentInstanceID).Error; err != nil {
		return err
	}
	if parent.Status != model.FlowInstanceStatusRunning || parent.Paused {
		return nil
	}
	var execution model.FlowNodeExecution
	if err := tx.Clauses(lockForUpdate()).
		Where("id = ? AND instance_id = ?", child.ParentExecutionID, parent.ID).
		First(&execution).Error; err != nil {
		return err
	}
	var branch model.FlowBranch
	if err := tx.Clauses(lockForUpdate()).
		Where("id = ? AND instance_id = ?", execution.BranchID, parent.ID).
		First(&branch).Error; err != nil {
		return err
	}
	nodes, err := loadInstanceNodesSnapshotTx(tx, &parent)
	if err != nil {
		return err
	}
	var node *FlowNodeDTO
	for index := range nodes {
		if nodes[index].NodeKey == execution.NodeKey {
			node = &nodes[index]
			break
		}
	}
	if node == nil {
		return fmt.Errorf("%w：子流程节点 %s 不存在", ErrNodeReferenceInvalid, execution.NodeKey)
	}
	return settleSubflowExecutionTx(
		tx, actor, &parent, &branch, execution, *node,
		apptime.FromDB(tx),
	)
}
