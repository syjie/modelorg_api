package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

const (
	flowSimulationDefaultMaxSteps          = 200
	flowSimulationDefaultMaxEdges          = 400
	flowSimulationDefaultMaxDesignNodes    = 300
	flowSimulationDefaultMaxDurationMillis = 2000
	flowSimulationDefaultMaxResponseBytes  = 1 << 20
)

// SimulateFlow 在只读会话中按固定设计副本和动作序列重演流程。
func SimulateFlow(
	db *gorm.DB,
	actor Actor,
	definitionID int64,
	input FlowSimulationInput,
) (*FlowSimulationResult, error) {
	started := time.Now()
	session, validation, err := newFlowSimulationSession(db, actor, definitionID, input)
	if err != nil {
		return nil, err
	}
	result := &FlowSimulationResult{
		DesignRevision: input.ClientRevision,
		Identity:       session.identity,
		StartedAt:      session.fixedTime.Format(time.RFC3339),
		Validation:     validation,
		Steps:          []FlowSimulationStep{},
		Edges:          []FlowSimulationEdge{},
		RequiredInputs: []FlowSimulationRequiredInput{},
		Assumptions:    []FlowSimulationAssumption{},
		PreviewOnly:    true,
		Limits: FlowSimulationLimits{
			MaxSteps:          flowSimulationDefaultMaxSteps,
			MaxEdges:          flowSimulationDefaultMaxEdges,
			MaxDesignNodes:    flowSimulationDefaultMaxDesignNodes,
			MaxDurationMillis: flowSimulationDefaultMaxDurationMillis,
			MaxResponseBytes:  flowSimulationDefaultMaxResponseBytes,
		},
	}
	if !validation.Valid {
		session.stopReason = FlowSimulationStopValidationFailed
		session.requiredInputs = simulationValidationInputs(validation)
		return session.finalize(result, started)
	}
	if len(session.nodes) > flowSimulationDefaultMaxDesignNodes {
		return nil, fmt.Errorf("流程设计节点数超过模拟上限 %d", flowSimulationDefaultMaxDesignNodes)
	}
	if session.stopAt != "" && !session.hasStopNode(session.stopAt) {
		return nil, fmt.Errorf("stop_at 指定的节点不存在：%s", session.stopAt)
	}
	if err := session.run(input); err != nil {
		return nil, err
	}
	if err := session.enforceSimulationLimits(); err != nil {
		return nil, err
	}
	return session.finalize(result, started)
}

func simulationValidationInputs(validation design.Result) []FlowSimulationRequiredInput {
	inputs := make([]FlowSimulationRequiredInput, 0, len(validation.Issues))
	for _, issue := range validation.Issues {
		if issue.Severity != "error" {
			continue
		}
		inputs = append(inputs, FlowSimulationRequiredInput{
			Kind:    "design_fix",
			NodeID:  issue.NodeID,
			Field:   issue.Field,
			Message: issue.Message,
			FixPath: issue.Path,
		})
	}
	return inputs
}

func (session *flowSimulationSession) finalize(
	result *FlowSimulationResult,
	started time.Time,
) (*FlowSimulationResult, error) {
	result.Validation = session.validationResult()
	result.Steps = append([]FlowSimulationStep{}, session.steps...)
	result.Edges = append([]FlowSimulationEdge{}, session.edges...)
	result.ActiveNodeID = session.activeNodeID
	result.StopReason = session.stopReason
	result.RequiredInputs = append([]FlowSimulationRequiredInput{}, session.requiredInputs...)
	result.Assumptions = append([]FlowSimulationAssumption{}, session.assumptions...)
	result.ParallelRegions = session.simulationParallelRegions()
	result.Hypothetical = session.hypothetical
	result.ContextFingerprint = session.contextFingerprint
	result.Limits.StepsUsed = len(session.steps)
	result.Limits.EdgesUsed = len(session.edges)
	result.Limits.DurationMillis = time.Since(started).Milliseconds()
	payload, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	result.Limits.ResponseBytes = len(payload)
	payload, err = json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(payload) > result.Limits.MaxResponseBytes {
		return nil, fmt.Errorf(
			"流程模拟响应大小超过上限 %d 字节", result.Limits.MaxResponseBytes,
		)
	}
	return result, nil
}

func (session *flowSimulationSession) run(input FlowSimulationInput) error {
	if session.stopReason != "" {
		return nil
	}
	var startNode *FlowNodeDTO
	if len(session.nodes) > 0 {
		found, err := FindStartNode(session.nodes)
		if err != nil {
			session.addIssue("flow.start_invalid", "", "", "flow_json", err.Error())
			session.stopReason = FlowSimulationStopValidationFailed
			return nil
		}
		startNode = &found
	}
	if err := session.initializeRecord(startNode, input.Details); err != nil {
		return err
	}
	if session.stopReason != "" {
		return nil
	}
	if startNode != nil {
		stopped, stopErr := session.stopAtNode(*startNode)
		if stopErr != nil {
			return stopErr
		}
		if stopped {
			return nil
		}
	}
	if session.snapshot.definition.Type == model.FlowKindNormal {
		session.finishNormalFlow()
		if session.stopAt == "end" {
			_, stopErr := session.stopAtNode(FlowNodeDTO{
				NodeKey: "end", Name: "结束", Type: model.FlowNodeTypeEnd,
			})
			if stopErr != nil {
				return stopErr
			}
		}
		return nil
	}
	if len(session.nodes) == 0 || startNode == nil {
		session.stopReason = FlowSimulationStopValidationFailed
		return nil
	}
	plan, err := session.planFromStartWithTransitions()
	if err != nil {
		session.addIssue("flow.plan_failed", "", "", "flow_json", err.Error())
		session.stopReason = FlowSimulationStopValidationFailed
		return nil
	}
	if missing := session.missingConditionInputs(
		plan, startNode.NodeKey, input.FormData,
	); len(missing) > 0 {
		session.pausedPlan = &plan
		session.pausedMissing = missing
		session.stopForMissingConditionInputs(missing, nil)
		return session.applyActions(input.Actions)
	}
	if err := session.consumePlan(plan); err != nil {
		return err
	}
	return session.applyActions(input.Actions)
}

func (session *flowSimulationSession) initializeRecord(startNode *FlowNodeDTO, details []entity.MasterDetailChange) error {
	permissions, _, allowed, err := session.nodeFieldPermissions(startNode, "can_create")
	if err != nil {
		return err
	}
	session.appendStep(FlowSimulationStep{
		NodeID:           simulationNodeID(startNode),
		NodeKey:          simulationNodeKey(startNode),
		NodeType:         simulationNodeType(startNode, model.FlowNodeTypeStart),
		Status:           FlowSimulationStepCurrent,
		ActorIDs:         []int64{session.identity.UID},
		FieldPermissions: permissions,
		Reason:           "准备发起流程",
	})
	if !allowed {
		session.addIssue(
			"entity.permission_denied", "", simulationNodeID(startNode),
			"flow.start", "测试身份或当前操作者没有新增实体记录权限",
		)
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	policy, err := session.operationPolicy("can_create")
	if err != nil {
		return err
	}
	if !session.validateInputWhitelist(
		session.values, simulationNodeID(startNode), "form_data",
	) {
		return nil
	}
	if err := session.ensurePolicyAllowsPatch(policy, session.values, simulationNodeID(startNode)); err != nil {
		return err
	}
	lookupGuard := session.actorLookupReadGuard()
	if err := enforceMasterDetailNodePermissions(startNode, session.snapshot.entity, details); err != nil {
		return session.handleBusinessError(fmt.Errorf("%w：%v", entity.ErrNoPermission, err), "details.denied", simulationNodeID(startNode), "details")
	}
	sampled, err := entity.WithDetailSamples(session.db, session.snapshot.entity, policy, details,
		session.identity.UID, session.identity.ApplicantDeptID, session.identity.IsSuper,
		session.actor.UID, session.actor.IsSuper, session.fixedTime, lookupGuard)
	if err != nil {
		return session.handleBusinessError(err, "details.invalid", simulationNodeID(startNode), "details")
	}
	session.snapshot.entity = sampled
	evaluated, err := evaluateFormRulesForCreateDetailedWithPolicyAndGuard(
		session.db,
		session.normalizedForm,
		session.snapshot.entity,
		policy,
		session.identity.UID,
		session.identity.ApplicantDeptID,
		session.identity.IsSuper,
		session.values,
		startNode,
		lookupGuard,
	)
	if err != nil {
		return session.handleBusinessError(
			err, "form.create_evaluation_failed", simulationNodeID(startNode),
			"form_json.designer",
		)
	}
	prepared := session.prepareCreateValues(evaluated.Effective)
	evaluatedValues, err := entity.EvaluateEntityValuesWithLookupGuard(
		session.db,
		session.snapshot.entity,
		policy,
		prepared,
		session.identity.UID,
		session.identity.ApplicantDeptID,
		session.identity.IsSuper,
		nil,
		lookupGuard,
	)
	if err != nil {
		return session.handleBusinessError(
			err, "entity.create_evaluation_failed", simulationNodeID(startNode),
			"entity.fields",
		)
	}
	session.values = evaluatedValues
	session.addSystemValues()
	session.applySerialPlaceholders()
	principal := entity.SimulationActor{
		UID: session.identity.UID, DeptID: session.identity.ApplicantDeptID, IsSuper: session.identity.IsSuper,
	}
	if err := session.validateRecord(simulationNodeID(startNode), principal, policy, nil, nil); err != nil {
		return err
	}
	if session.validationResult().Counts["error"] > 0 {
		markLastSimulationStep(session.steps, FlowSimulationStepCurrent, "发起前校验未通过")
		session.stopReason = FlowSimulationStopValidationFailed
		session.activeNodeID = simulationNodeID(startNode)
	} else {
		markLastSimulationStep(session.steps, FlowSimulationStepPassed, "发起前校验完成")
	}
	return nil
}

func (session *flowSimulationSession) prepareCreateValues(input map[string]any) map[string]any {
	prepared := cloneFormMap(input)
	for _, field := range session.snapshot.entity.Fields {
		if field.Status != model.FieldStatusEnabled || field.Type == "masterDetail" {
			continue
		}
		if value, exists := prepared[field.Field]; exists && !simulationEmptyValue(value) {
			continue
		}
		if value := entity.ComputeDefaultAt(
			&field,
			session.identity.UID,
			session.identity.ApplicantDeptID,
			session.fixedTime,
		); value != nil {
			prepared[field.Field] = value
		}
	}
	return prepared
}

func (session *flowSimulationSession) addSystemValues() {
	session.values["submitter"] = session.identity.UID
	session.values["submitter_dept"] = session.identity.ApplicantDeptID
	session.values["submitter_post"] = nil
	session.values["owner"] = session.identity.UID
	session.values["owner_dept"] = session.identity.ApplicantDeptID
	session.values["__flow_entity_id"] = session.snapshot.entity.Entity.ID
	session.values["title"] = simulationTitleOf(
		session.values, session.snapshot.entity.Fields,
		session.snapshot.entity.Entity,
	)
}

func (session *flowSimulationSession) validateInputWhitelist(
	values map[string]any,
	nodeID string,
	path string,
) bool {
	fields := make(map[string]model.EntityField, len(session.snapshot.entity.Fields))
	for _, field := range session.snapshot.entity.Fields {
		if field.Status == model.FieldStatusEnabled {
			fields[field.Field] = field
		}
	}
	valid := true
	for field := range values {
		definition, exists := fields[field]
		if exists && !definition.IsSystem && !isSimulationSystemField(field) {
			continue
		}
		valid = false
		if exists {
			session.addIssue(
				"field.permission_denied", field, nodeID, path+"."+field,
				fmt.Sprintf("系统字段 %s 由模拟器维护，不能由模拟请求写入", field),
			)
		} else {
			session.addIssue(
				"field.unknown", field, nodeID, path+"."+field,
				fmt.Sprintf("字段 %s 不是当前实体的启用字段，不能由模拟请求写入", field),
			)
		}
	}
	if !valid {
		session.stopReason = FlowSimulationStopValidationFailed
	}
	return valid
}

func (session *flowSimulationSession) validateSystemFieldPatch(
	values map[string]any,
	nodeID string,
	path string,
) bool {
	valid := true
	for field := range values {
		if !isSimulationSystemField(field) {
			continue
		}
		valid = false
		session.addIssue(
			"field.permission_denied", field, nodeID, path+"."+field,
			fmt.Sprintf("系统字段 %s 由模拟器维护，不能通过动作写入", field),
		)
	}
	if !valid {
		session.stopReason = FlowSimulationStopPermissionDenied
	}
	return valid
}

func isSimulationSystemField(field string) bool {
	switch field {
	case "submitter", "submitter_dept", "submitter_post", "owner", "owner_dept", "title":
		return true
	default:
		return false
	}
}

func (session *flowSimulationSession) applySerialPlaceholders() {
	for _, field := range session.snapshot.entity.Fields {
		if field.Status != model.FieldStatusEnabled || field.Type != "serial" {
			continue
		}
		if simulationEmptyValue(session.values[field.Field]) {
			session.values[field.Field] = "模拟流水号"
		}
	}
}

func simulationTitleOf(
	values map[string]any,
	fields []model.EntityField,
	entityRow *model.Entity,
) string {
	if entityRow != nil && entityRow.TitleField != "" && entityRow.TitleField != "title" {
		if value, exists := values[entityRow.TitleField]; exists && !simulationEmptyValue(value) {
			return toStrValue(value)
		}
		if value := values["title"]; !simulationEmptyValue(value) {
			return toStrValue(value)
		}
		return ""
	}
	if value, exists := values["title"]; exists && !simulationEmptyValue(value) {
		return toStrValue(value)
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled || field.Type != "input" {
			continue
		}
		if value, exists := values[field.Field]; exists && !simulationEmptyValue(value) {
			return toStrValue(value)
		}
	}
	return ""
}

func simulationEmptyValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func (session *flowSimulationSession) validateRecord(
	nodeID string, principal entity.SimulationActor, policy entity.RuntimeFieldPolicy,
	oldValues map[string]any, changed map[string]bool,
) error {
	for _, field := range session.snapshot.entity.Fields {
		if field.Status != model.FieldStatusEnabled || field.Type == "masterDetail" {
			continue
		}
		value := session.values[field.Field]
		if err := entity.ValidateFieldValue(&field, value); err != nil {
			rule := "field.invalid"
			if strings.Contains(err.Error(), "必填") {
				rule = "field.required"
			}
			session.addIssue(rule, field.Field, nodeID, "form."+field.Field, err.Error())
		}
	}
	actor := entity.SimulationActor{UID: session.actor.UID, DeptID: session.actor.DeptID, IsSuper: session.actor.IsSuper}
	issues, err := entity.CheckSimulatedWrite(session.db, session.snapshot.entity, actor, principal, policy, oldValues, session.values, changed)
	if err != nil {
		return err
	}
	for _, issue := range issues {
		session.addIssue(issue.Rule, issue.Field, nodeID, issue.Path, issue.Message)
	}
	return nil
}

func (session *flowSimulationSession) handleBusinessError(
	err error,
	rule string,
	nodeID string,
	path string,
) error {
	if errors.Is(err, entity.ErrNoPermission) {
		session.addIssue("field.permission_denied", "", nodeID, path, err.Error())
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	if errors.Is(err, entity.ErrValidateFailed) {
		session.addIssue(rule, "", nodeID, path, err.Error())
		session.stopReason = FlowSimulationStopValidationFailed
		return nil
	}
	return err
}

func (session *flowSimulationSession) finishNormalFlow() {
	session.appendStep(FlowSimulationStep{
		NodeID:           "end",
		NodeKey:          "end",
		NodeType:         model.FlowNodeTypeEnd,
		Status:           FlowSimulationStepPassed,
		ActorIDs:         []int64{session.identity.UID},
		FieldPermissions: []FlowSimulationFieldPermission{},
		Reason:           "普通单提交校验通过并直接办结",
	})
	session.stopReason = FlowSimulationStopCompleted
}

func (session *flowSimulationSession) consumePlan(plan traversalPlan) error {
	for _, transition := range plan.Transitions {
		session.appendTransition(transition)
		if err := session.enforceSimulationLimits(); err != nil {
			return err
		}
		from := session.nodeByKey(transition.From)
		if from != nil && from.Type == model.FlowNodeTypeCondition {
			session.updateConditionStep(*from, transition)
		}
		if transition.To == "" {
			continue
		}
		to := session.nodeByKey(transition.To)
		if to == nil {
			session.addIssue(
				"flow.edge_target_missing", "", transition.From, "flow_json.nodeTo",
				fmt.Sprintf("节点 %s 指向不存在的节点 %s", transition.From, transition.To),
			)
			session.stopReason = FlowSimulationStopValidationFailed
			return nil
		}
		if to.NodeKey == session.stopAt {
			stopped, stopErr := session.stopAtNode(*to)
			if stopErr != nil {
				return stopErr
			}
			if stopped {
				return nil
			}
		}
		switch to.Type {
		case model.FlowNodeTypeCC:
			if session.stepForNode(to.NodeKey) >= 0 {
				continue
			}
			actorIDs, source, err := session.resolveNodeActors(to)
			if err != nil {
				if !simulationApproverBusinessError(err) {
					return err
				}
				source.Message = simulationApproverErrorMessage(err, to)
				session.appendStep(FlowSimulationStep{
					NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
					Status:   FlowSimulationStepUncertain,
					ActorIDs: []int64{}, ActorSource: &source,
					FieldPermissions: []FlowSimulationFieldPermission{},
					Reason:           source.Message,
				})
				session.addRequiredInput(FlowSimulationRequiredInput{
					Kind: "approver", NodeID: to.NodeKey, StepSeq: len(session.steps),
					Message: source.Message, FixPath: source.FixPath,
				})
				session.stopReason = FlowSimulationStopApproverUnresolved
				return nil
			}
			permissions, _, _, err := session.nodeFieldPermissions(to, "can_view")
			if err != nil {
				return err
			}
			session.appendStep(FlowSimulationStep{
				NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
				Status:   FlowSimulationStepPassed,
				ActorIDs: actorIDs, ActorSource: &source,
				FieldPermissions: permissions,
				Reason:           fmt.Sprintf("按%s解析抄送人", source.Label),
			})
		case model.FlowNodeTypeCondition:
			if session.stepForNode(to.NodeKey) < 0 {
				session.appendStep(FlowSimulationStep{
					NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
					Status:   FlowSimulationStepPassed,
					ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
					Reason: "按条件组顺序进入条件节点",
				})
			}
		case model.FlowNodeTypeApproval, model.FlowNodeTypeHandle:
			if session.stepForNode(to.NodeKey) >= 0 {
				continue
			}
			if err := session.enterApprovalNode(*to); err != nil {
				return err
			}
			return nil
		case model.FlowNodeTypeUpdate:
			decision, hasDecision := session.updatePreviews[to.NodeKey]
			targets := decision.Targets
			if len(targets) == 0 {
				if config, err := flowUpdateActionConfig(nodePropertyMap(*to)); err == nil {
					for _, mapping := range config.Mapping {
						targets = append(targets, mapping.Target)
					}
				}
			}
			status := FlowSimulationStepPassed
			reason := fmt.Sprintf(
				"只读模拟写入字段：%s；不会修改业务记录",
				strings.Join(targets, "、"),
			)
			if hasDecision && decision.TargetRecordID > 0 {
				reason = fmt.Sprintf(
					"拟更新实体 #%d 记录 #%d 字段：%s；不会修改业务记录",
					decision.TargetEntityID, decision.TargetRecordID,
					strings.Join(targets, "、"),
				)
				if decision.MutatesContext {
					reason += "；拟写值仅带入本次模拟上下文"
				}
			} else if hasDecision && decision.MutatesContext {
				reason = fmt.Sprintf(
					"拟更新当前模拟记录字段：%s；拟写值仅带入本次模拟上下文，不会修改业务记录",
					strings.Join(targets, "、"),
				)
			}
			if hasDecision && decision.StopReason != "" {
				status = FlowSimulationStepUncertain
				reason = decision.Message
			}
			session.appendStep(FlowSimulationStep{
				NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
				Status: status, ActorIDs: []int64{session.identity.UID},
				FieldPermissions: []FlowSimulationFieldPermission{},
				Reason:           reason,
			})
			if hasDecision && decision.StopReason != "" {
				session.addIssue(
					decision.Rule, "", to.NodeKey, decision.Path, decision.Message,
				)
				session.stopReason = decision.StopReason
				session.activeNodeID = to.NodeKey
				return nil
			}
		case model.FlowNodeTypeFork:
			return session.enterSimulationFork(*to, session.values)
		case model.FlowNodeTypeJoin:
			return session.arriveSimulationJoin(*to, session.values)
		case model.FlowNodeTypeDelay:
			config, err := flowDelayActionConfig(nodePropertyMap(*to))
			if err != nil {
				session.addIssue(
					"delay.config_invalid", "", to.NodeKey,
					"flow_json.nodeProperty.delayConfig", err.Error(),
				)
				session.stopReason = FlowSimulationStopValidationFailed
				session.activeNodeID = to.NodeKey
				return nil
			}
			dueAt, remaining, err := delayExecutionSchedule(
				config, session.fixedTime,
			)
			if err != nil {
				session.addIssue(
					"delay.schedule_invalid", "", to.NodeKey,
					"flow_json.nodeProperty.delayConfig", err.Error(),
				)
				session.stopReason = FlowSimulationStopValidationFailed
				session.activeNodeID = to.NodeKey
				return nil
			}
			reason := fmt.Sprintf(
				"模拟将在 %s 唤醒（剩余 %d 秒）；不等待真实时间",
				dueAt.Format(time.RFC3339), remaining,
			)
			session.appendStep(FlowSimulationStep{
				NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
				Status:   FlowSimulationStepCurrent,
				ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
				ScheduledAt: dueAt.Format(time.RFC3339), Reason: reason,
			})
			session.stopReason = FlowSimulationStopAwaitingTimer
			session.activeNodeID = to.NodeKey
			return nil
		case model.FlowNodeTypeSubflow:
			config, err := flowSubflowActionConfig(nodePropertyMap(*to))
			if err != nil {
				session.addIssue(
					"subflow.config_invalid", "", to.NodeKey,
					"flow_json.nodeProperty.subflowConfig", err.Error(),
				)
				session.stopReason = FlowSimulationStopValidationFailed
				session.activeNodeID = to.NodeKey
				return nil
			}
			session.appendStep(FlowSimulationStep{
				NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
				Status:   FlowSimulationStepCurrent,
				ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
				ChildFlowID: config.FlowID, ChildVersionID: config.FlowVersionID,
				Reason: fmt.Sprintf(
					"同步等待流程 #%d 的固定发布版本 #%d；模拟不创建真实子流程",
					config.FlowID, config.FlowVersionID,
				),
			})
			session.stopReason = FlowSimulationStopAwaitingSubflow
			session.activeNodeID = to.NodeKey
			return nil
		case model.FlowNodeTypeExternal:
			session.enterSimulationExternalNode(*to)
			if session.stopReason != "" {
				return nil
			}
		case model.FlowNodeTypeEnd:
			session.appendStep(FlowSimulationStep{
				NodeID: to.NodeKey, NodeKey: to.NodeKey, NodeType: to.Type,
				Status:   FlowSimulationStepPassed,
				ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
				Reason: "流程正常办结",
			})
			session.stopReason = FlowSimulationStopCompleted
			return nil
		}
	}
	if session.stopReason == "" && session.currentNode == nil {
		session.stopReason = FlowSimulationStopValidationFailed
	}
	return session.enforceSimulationLimits()
}

func (session *flowSimulationSession) enterApprovalNode(node FlowNodeDTO) error {
	permissions, _, _, err := session.nodeFieldPermissions(&node, "can_edit")
	if err != nil {
		return err
	}
	actorIDs, source, resolveErr := session.resolveNodeActors(&node)
	if resolveErr != nil {
		if !simulationApproverBusinessError(resolveErr) {
			return resolveErr
		}
		source.Message = simulationApproverErrorMessage(resolveErr, &node)
		session.appendStep(FlowSimulationStep{
			NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
			Status:   FlowSimulationStepUncertain,
			ActorIDs: []int64{}, ActorSource: &source,
			FieldPermissions: permissions,
			Reason:           source.Message,
		})
		session.addRequiredInput(FlowSimulationRequiredInput{
			Kind: "approver", NodeID: node.NodeKey, StepSeq: len(session.steps),
			Message: source.Message, FixPath: source.FixPath,
			Action: "approve", Multiple: len(actorIDs) > 1,
		})
		session.stopReason = FlowSimulationStopApproverUnresolved
		session.activeNodeID = node.NodeKey
		session.currentNode = &node
		session.pendingTasks = nil
		return nil
	}
	tasks := make([]flowSimulationPendingTask, 0, len(actorIDs))
	stepsTasks := make([]FlowSimulationTask, 0, len(actorIDs))
	for _, uid := range actorIDs {
		task := session.syntheticTask(node.NodeKey, uid)
		tasks = append(tasks, task)
		stepsTasks = append(stepsTasks, FlowSimulationTask{
			ID: task.ID, NodeID: node.NodeKey, AssigneeUID: task.AssigneeUID,
			Status: task.Status, Synthetic: true,
		})
	}
	var commonPermissions []FlowSimulationFieldPermission
	for index, uid := range actorIDs {
		principal, principalErr := session.principalForUser(uid)
		if principalErr != nil {
			if !simulationApproverBusinessError(principalErr) {
				return principalErr
			}
			source.Resolved = false
			source.Message = principalErr.Error()
			session.appendStep(FlowSimulationStep{
				NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
				Status:           FlowSimulationStepUncertain,
				ActorIDs:         actorIDs,
				ActorSource:      &source,
				FieldPermissions: permissions,
				Reason:           source.Message,
			})
			session.addRequiredInput(FlowSimulationRequiredInput{
				Kind: "approver", NodeID: node.NodeKey, StepSeq: len(session.steps),
				Message: source.Message, FixPath: source.FixPath,
				Action: "approve",
			})
			session.stopReason = FlowSimulationStopApproverUnresolved
			session.activeNodeID = node.NodeKey
			return nil
		}
		principalPermissions, _, _, permissionErr := session.nodeFieldPermissionsAs(
			principal, &node, "can_edit",
		)
		if permissionErr != nil {
			return permissionErr
		}
		if index == 0 {
			commonPermissions = principalPermissions
		} else {
			commonPermissions = intersectFlowSimulationPermissions(
				commonPermissions, principalPermissions,
			)
		}
	}
	if commonPermissions != nil {
		permissions = commonPermissions
	}
	session.pendingTasks = tasks
	session.currentNode = &node
	session.activeNodeID = node.NodeKey
	session.appendStep(FlowSimulationStep{
		NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
		Status:   FlowSimulationStepCurrent,
		ActorIDs: actorIDs, ActorSource: &source,
		FieldPermissions: permissions, Tasks: stepsTasks,
		Reason: fmt.Sprintf("按%s解析到 %d 位待办处理人", source.Label, len(actorIDs)),
	})
	if err := session.enforceSimulationLimits(); err != nil {
		return err
	}
	return nil
}

func (session *flowSimulationSession) syntheticTask(nodeID string, uid int64) flowSimulationPendingTask {
	return flowSimulationPendingTask{
		ID:          fmt.Sprintf("sim-v%d-%s-%d", session.version, nodeID, uid),
		NodeID:      nodeID,
		AssigneeUID: uid,
		Status:      "pending",
	}
}

func (session *flowSimulationSession) assumeApprover(
	action FlowSimulationAction,
) (string, error) {
	node := session.currentNode
	if node == nil || action.NodeID != node.NodeKey || action.AssigneeUID <= 0 {
		return "", nil
	}
	principal, err := session.principalForUser(action.AssigneeUID)
	if err != nil {
		if simulationApproverBusinessError(err) {
			session.setActionInvalid("显式假设的处理人不存在或已失效")
			return "", nil
		}
		return "", err
	}
	task := flowSimulationPendingTask{
		ID: fmt.Sprintf(
			"sim-assume-v%d-%s-%d",
			session.version, node.NodeKey, action.AssigneeUID,
		),
		NodeID: node.NodeKey, AssigneeUID: action.AssigneeUID, Status: "pending",
	}
	if action.TaskID != "" && action.TaskID != task.ID {
		session.setActionInvalid("假设动作的 task_id 与服务端假设任务不一致")
		return "", nil
	}
	permissions, _, _, err := session.nodeFieldPermissionsAs(
		principal, node, "can_edit",
	)
	if err != nil {
		return "", err
	}
	source := flowSimulationApproverSource(node)
	source.Resolved = false
	source.Message = "配置无法解析审批人，当前使用显式假设处理人"
	session.pendingTasks = []flowSimulationPendingTask{task}
	session.activeNodeID = node.NodeKey
	session.stopReason = ""
	session.hypothetical = true
	session.assumptions = append(session.assumptions, FlowSimulationAssumption{
		Code: "approver_assumed", NodeID: node.NodeKey, Sequence: len(session.steps),
		Message: fmt.Sprintf(
			"审批人解析失败，按显式假设使用用户 %d", action.AssigneeUID,
		),
	})
	index := session.stepForNode(node.NodeKey)
	if index >= 0 {
		session.steps[index].Status = FlowSimulationStepCurrent
		session.steps[index].ActorIDs = []int64{action.AssigneeUID}
		session.steps[index].ActorSource = &source
		session.steps[index].FieldPermissions = permissions
		session.steps[index].Tasks = []FlowSimulationTask{{
			ID: task.ID, NodeID: node.NodeKey, AssigneeUID: action.AssigneeUID,
			Status: task.Status, Synthetic: true,
		}}
		session.steps[index].Reason = source.Message
		session.steps[index].Assumption = true
	}
	return task.ID, nil
}

func (session *flowSimulationSession) applyActions(actions []FlowSimulationAction) error {
	actionableStop := session.stopReason == "" ||
		session.stopReason == FlowSimulationStopApproverUnresolved ||
		(session.stopReason == FlowSimulationStopAwaitingInput &&
			session.pausedPlan != nil)
	if !actionableStop {
		return nil
	}
	session.actionIndex = 0
	for idx := range actions {
		if err := session.enforceSimulationLimits(); err != nil {
			return err
		}
		session.actionIndex = idx
		action := actions[idx]
		if session.stopReason == FlowSimulationStopCompleted ||
			session.stopReason == FlowSimulationStopActionInvalid ||
			session.stopReason == FlowSimulationStopPermissionDenied ||
			session.stopReason == FlowSimulationStopValidationFailed {
			return nil
		}
		if session.stopReason == FlowSimulationStopAwaitingInput &&
			session.pausedPlan != nil {
			if !action.Assume || action.NodeID != session.activeNodeID ||
				(action.Type != "approve" && action.Type != "assume") {
				return nil
			}
			plan := *session.pausedPlan
			missing := append(
				[]simulationMissingConditionInput{}, session.pausedMissing...,
			)
			session.pausedPlan = nil
			session.pausedMissing = nil
			session.stopReason = ""
			session.activeNodeID = ""
			session.clearMissingConditionInputs(missing)
			if err := session.consumePlan(plan); err != nil {
				return err
			}
			if session.stopReason == FlowSimulationStopAt {
				return nil
			}
			session.recordConditionAssumptions(missing, &action)
			continue
		}
		if session.stopReason == FlowSimulationStopApproverUnresolved {
			if action.Type != "approve" || !action.Assume {
				return nil
			}
			taskID, err := session.assumeApprover(action)
			if err != nil {
				return err
			}
			if taskID == "" {
				return nil
			}
			action.TaskID = taskID
		}
		if session.stopReason == FlowSimulationStopRejected {
			if action.Type != "resubmit" {
				session.setActionInvalid("驳回后只能重提或结束模拟")
				return nil
			}
			if err := session.resubmit(action); err != nil {
				return err
			}
			if session.stopReason == FlowSimulationStopAwaitingInput &&
				session.pausedPlan != nil {
				continue
			}
			if session.stopReason != "" {
				return nil
			}
			continue
		}
		if session.currentNode == nil {
			session.setActionInvalid("当前没有可处理的审批节点")
			return nil
		}
		switch action.Type {
		case "approve":
			advanced, err := session.approve(action)
			if err != nil {
				return err
			}
			if session.stopReason != "" && session.stopReason != FlowSimulationStopRejected {
				return nil
			}
			if !advanced {
				continue
			}
			plan, err := session.planAfterNodeWithTransitions(action.NodeID)
			if err != nil {
				session.addIssue("flow.plan_failed", "", action.NodeID, "flow_json", err.Error())
				session.stopReason = FlowSimulationStopValidationFailed
				return nil
			}
			missing := session.missingConditionInputs(
				plan, action.NodeID, action.Data,
			)
			if len(missing) > 0 && !action.Assume {
				session.pausedPlan = &plan
				session.pausedMissing = append(
					[]simulationMissingConditionInput{}, missing...,
				)
				session.stopForMissingConditionInputs(missing, &action)
				continue
			}
			if err := session.consumePlan(plan); err != nil {
				return err
			}
			if session.stopReason == FlowSimulationStopAt {
				return nil
			}
			if len(missing) > 0 {
				session.recordConditionAssumptions(missing, &action)
			}
			if session.stopReason != "" &&
				session.stopReason != FlowSimulationStopApproverUnresolved {
				return nil
			}
		case "reject":
			if err := session.reject(action); err != nil {
				return err
			}
		default:
			session.setActionInvalid("不支持的模拟动作类型：" + action.Type)
			return nil
		}
	}
	if session.stopReason == "" {
		session.finishAwaitingAction()
	}
	return nil
}

func (session *flowSimulationSession) approve(action FlowSimulationAction) (bool, error) {
	task, ok, err := session.matchActionTask(action)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	node := session.currentNode
	principal, err := session.principalForUser(task.AssigneeUID)
	if err != nil {
		if errors.Is(err, ErrNoApproverResolved) {
			session.addRequiredInput(FlowSimulationRequiredInput{
				Kind: "approver", NodeID: node.NodeKey, StepSeq: len(session.steps),
				Message: err.Error(),
				FixPath: "flow_json.node[" + node.NodeKey + "].approver",
				Action:  "approve",
			})
			session.stopReason = FlowSimulationStopApproverUnresolved
			return false, nil
		}
		return false, err
	}
	permissions, _, _, err := session.nodeFieldPermissionsAs(
		principal, node, "can_edit",
	)
	if err != nil {
		return false, err
	}
	session.replaceCurrentStepPermissions(permissions)
	if err := session.applyApprovalPatchAs(
		principal, node, action.Data, action.Assume,
	); err != nil {
		return false, err
	}
	if session.stopReason != "" {
		return false, nil
	}
	if node.Type == model.FlowNodeTypeHandle {
		fieldByCode := make(
			map[string]model.EntityField,
			len(session.snapshot.entity.Fields),
		)
		for _, field := range session.snapshot.entity.Fields {
			fieldByCode[field.Field] = field
		}
		missing := false
		for _, field := range normalizeNodeToValue(
			nodePropertyMap(*node)["requiredFields"],
		) {
			definition, exists := fieldByCode[field]
			if exists && !entity.RecordFieldValueEmpty(session.values, &definition) {
				continue
			}
			message := fmt.Sprintf("办理节点要求填写字段 %s", field)
			session.addIssue(
				"handle.required_field_missing", field, node.NodeKey,
				"flow_json.node["+node.NodeKey+"].nodeProperty.requiredFields",
				message,
			)
			session.addRequiredInput(FlowSimulationRequiredInput{
				Kind: "field", NodeID: node.NodeKey,
				StepSeq: len(session.steps), Field: field,
				Message: message,
				FixPath: fmt.Sprintf(
					"actions[%d].data.%s", session.actionIndex, field,
				),
				Action: "approve",
			})
			missing = true
		}
		if missing {
			session.stopReason = FlowSimulationStopAwaitingInput
			return false, nil
		}
	}
	task.Status = "approved"
	session.updatePendingTask(task)
	remaining := 0
	for _, pending := range session.pendingTasks {
		if pending.Status == "pending" {
			remaining++
		}
	}
	explicit, countersign := nodeCountersignExplicit(*node)
	advance := remaining == 0 || (explicit && !countersign)
	if advance {
		for index := range session.pendingTasks {
			if session.pendingTasks[index].Status == "pending" {
				session.pendingTasks[index].Status = "waiting"
			}
		}
		actionText := "同意，节点审批完成"
		if node.Type == model.FlowNodeTypeHandle {
			actionText = "完成办理，节点处理完成"
		}
		session.refreshCurrentStep(
			FlowSimulationStepPassed,
			fmt.Sprintf("用户 %d %s", task.AssigneeUID, actionText),
		)
		session.pendingTasks = nil
		session.currentNode = nil
		session.activeNodeID = ""
		return true, nil
	}
	actionText := "同意"
	pendingText := "会签人待审批"
	if node.Type == model.FlowNodeTypeHandle {
		actionText = "完成"
		pendingText = "办理人待处理"
	}
	session.refreshCurrentStep(
		FlowSimulationStepCurrent,
		fmt.Sprintf(
			"用户 %d %s，仍有 %d 位%s",
			task.AssigneeUID, actionText, remaining, pendingText,
		),
	)
	return false, nil
}

func (session *flowSimulationSession) reject(action FlowSimulationAction) error {
	if session.currentNode == nil ||
		!nodeAllowsReject(session.nodes, session.currentNode.NodeKey) {
		session.setActionInvalid("当前节点不允许驳回")
		return nil
	}
	task, ok, err := session.matchActionTask(action)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	task.Status = "rejected"
	session.updatePendingTask(task)
	for index := range session.pendingTasks {
		if session.pendingTasks[index].Status == "pending" {
			session.pendingTasks[index].Status = "waiting"
		}
	}
	rejected := *task
	session.lastRejectTask = &rejected
	session.parallelRun = nil
	session.currentBranchID = ""
	session.stopReason = FlowSimulationStopRejected
	reason := strings.TrimSpace(action.Reason)
	if reason == "" {
		reason = strings.TrimSpace(action.Comment)
	}
	if reason == "" {
		reason = "未填写驳回原因"
	}
	session.refreshCurrentStep(
		FlowSimulationStepCurrent,
		fmt.Sprintf("用户 %d 驳回：%s", task.AssigneeUID, reason),
	)
	return nil
}

func (session *flowSimulationSession) resubmit(action FlowSimulationAction) error {
	if session.lastRejectTask == nil {
		session.setActionInvalid("没有可重提的驳回步骤")
		return nil
	}
	if strings.TrimSpace(action.NodeID) == "" ||
		strings.TrimSpace(action.TaskID) == "" {
		session.setActionInvalid("重提动作必须提供服务端推演出的 node_id 和 task_id")
		return nil
	}
	if action.NodeID != session.lastRejectTask.NodeID {
		session.setActionInvalid("重提动作与已驳回节点不一致")
		return nil
	}
	if action.TaskID != session.lastRejectTask.ID {
		session.setActionInvalid("重提动作与已驳回任务不一致")
		return nil
	}
	rejectedNodeID := session.lastRejectTask.NodeID
	session.currentNode = session.nodeByKey(rejectedNodeID)
	startNode, findErr := FindStartNode(session.nodes)
	if findErr != nil {
		session.setActionInvalid(findErr.Error())
		return nil
	}
	if err := session.applyApprovalPatch(&startNode, action.Data, action.Assume); err != nil {
		return err
	}
	if session.stopReason != "" {
		return nil
	}
	markStepForNode(session.steps, rejectedNodeID, FlowSimulationStepPassed, "已驳回，发起人完成修改并重提")
	session.version++
	session.round++
	session.lastRejectTask = nil
	session.pendingTasks = nil
	session.currentNode = nil
	session.parallelRun = nil
	session.currentBranchID = ""
	session.activeNodeID = ""
	session.stopReason = ""
	session.appendStep(FlowSimulationStep{
		NodeID: startNode.NodeKey, NodeKey: startNode.NodeKey, NodeType: startNode.Type,
		Status:           FlowSimulationStepPassed,
		ActorIDs:         []int64{session.identity.UID},
		FieldPermissions: []FlowSimulationFieldPermission{},
		Reason:           fmt.Sprintf("驳回后重提，模拟版本 v%d", session.version),
	})
	plan, err := session.planFromStartWithTransitions()
	if err != nil {
		session.addIssue("flow.plan_failed", "", startNode.NodeKey, "flow_json", err.Error())
		session.stopReason = FlowSimulationStopValidationFailed
		return nil
	}
	missing := session.missingConditionInputs(plan, startNode.NodeKey, action.Data)
	if len(missing) > 0 && !action.Assume {
		session.pausedPlan = &plan
		session.pausedMissing = append(
			[]simulationMissingConditionInput{}, missing...,
		)
		session.stopForMissingConditionInputs(missing, &action)
		return nil
	}
	if err := session.consumePlan(plan); err != nil {
		return err
	}
	if session.stopReason == FlowSimulationStopAt {
		return nil
	}
	if len(missing) > 0 {
		session.recordConditionAssumptions(missing, &action)
	}
	return nil
}

func (session *flowSimulationSession) matchActionTask(
	action FlowSimulationAction,
) (*flowSimulationPendingTask, bool, error) {
	if session.currentNode == nil || action.NodeID != session.currentNode.NodeKey {
		session.setActionInvalid("动作节点与服务端当前推演节点不一致")
		return nil, false, nil
	}
	if strings.TrimSpace(action.TaskID) == "" {
		session.setActionInvalid("动作缺少服务端推演出的 task_id")
		return nil, false, nil
	}
	var selected *flowSimulationPendingTask
	for index := range session.pendingTasks {
		task := &session.pendingTasks[index]
		if task.ID != action.TaskID || task.Status != "pending" {
			continue
		}
		if action.AssigneeUID > 0 && task.AssigneeUID != action.AssigneeUID {
			continue
		}
		selected = task
		break
	}
	if selected == nil {
		session.setActionInvalid("任务不属于当前待处理人或已不再待办")
		return nil, false, nil
	}
	return selected, true, nil
}

func (session *flowSimulationSession) applyApprovalPatch(
	node *FlowNodeDTO,
	patch map[string]any,
	assume bool,
) error {
	return session.applyApprovalPatchAs(
		session.applicantPrincipal(), node, patch, assume,
	)
}

func (session *flowSimulationSession) applyApprovalPatchAs(
	principal simulationPrincipal,
	node *FlowNodeDTO,
	patch map[string]any,
	assume bool,
) error {
	_ = assume
	if node == nil {
		session.setActionInvalid("当前节点不存在")
		return nil
	}
	if allowed, reason := session.principalCanAccessRecord(principal); !allowed {
		session.addIssue(
			"record.out_of_scope", "", node.NodeKey, "flow.node."+node.NodeKey,
			reason,
		)
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	viewAllowed, err := session.operationAllowedAs(principal, "can_view")
	if err != nil {
		return err
	}
	if !viewAllowed {
		session.addIssue(
			"entity.permission_denied", "", node.NodeKey, "flow.node."+node.NodeKey,
			"当前处理人或模拟操作者没有查看实体记录权限",
		)
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	if !session.validateInputWhitelist(
		patch, node.NodeKey,
		fmt.Sprintf("actions[%d].data", session.actionIndex),
	) {
		return nil
	}
	if !session.validateSystemFieldPatch(
		patch, node.NodeKey,
		fmt.Sprintf("actions[%d].data", session.actionIndex),
	) {
		return nil
	}
	if len(session.normalizedForm) > 0 &&
		!shouldEvaluateFormRulesForUpdate(session.normalizedForm, patch, session.values) {
		return nil
	}
	editAllowed, err := session.operationAllowedAs(principal, "can_edit")
	if err != nil {
		return err
	}
	if !editAllowed {
		session.addIssue(
			"entity.permission_denied", "", node.NodeKey, "flow.node."+node.NodeKey,
			"当前处理人或模拟操作者没有编辑实体记录权限",
		)
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	policy, err := session.operationPolicyAs(principal, "can_edit")
	if err != nil {
		return err
	}
	if err := session.ensurePolicyAllowsPatch(policy, patch, node.NodeKey); err != nil {
		return err
	}
	lookupGuard := session.actorLookupReadGuard()
	result, err := evaluateFormRulesForUpdateDetailedWithPolicyAndGuard(
		session.db,
		session.normalizedForm,
		session.snapshot.entity,
		policy,
		principal.UID,
		principal.DeptID,
		principal.IsSuper,
		session.values,
		patch,
		node,
		lookupGuard,
	)
	if err != nil {
		return session.handleBusinessError(
			err, "form.update_evaluation_failed", node.NodeKey,
			"form_json.designer",
		)
	}
	if err := enforceApprovalFieldPermissions(node, result.Effective); err != nil {
		session.addIssue(
			"field.permission_denied", "", node.NodeKey,
			"flow.node."+node.NodeKey+".fieldPrems", err.Error(),
		)
		session.stopReason = FlowSimulationStopPermissionDenied
		return nil
	}
	if err := session.ensurePolicyAllowsPatch(policy, result.Effective, node.NodeKey); err != nil {
		return err
	}
	if len(result.Effective) == 0 {
		return nil
	}
	merged := make(map[string]any, len(session.values)+len(result.Effective))
	for key, value := range session.values {
		merged[key] = value
	}
	changed := make(map[string]bool, len(result.Effective))
	for key, value := range result.Effective {
		merged[key] = value
		changed[key] = true
	}
	evaluated, err := entity.EvaluateEntityValuesWithLookupGuard(
		session.db,
		session.snapshot.entity,
		policy,
		merged,
		principal.UID,
		principal.DeptID,
		principal.IsSuper,
		changed,
		lookupGuard,
	)
	if err != nil {
		return session.handleBusinessError(
			err, "entity.update_evaluation_failed", node.NodeKey,
			"entity.fields",
		)
	}
	previous := session.values
	session.values = evaluated
	session.addSystemValues()
	writer := entity.SimulationActor{UID: principal.UID, DeptID: principal.DeptID, IsSuper: principal.IsSuper}
	if err := session.validateRecord(node.NodeKey, writer, policy, previous, changed); err != nil {
		return err
	}
	if session.validationResult().Counts["error"] > 0 {
		session.stopReason = FlowSimulationStopValidationFailed
		return nil
	}
	return nil
}

func (session *flowSimulationSession) ensurePolicyAllowsPatch(
	policy entity.RuntimeFieldPolicy,
	patch map[string]any,
	nodeID string,
) error {
	for field, value := range patch {
		if field == "title" || sameFormValue(session.values[field], value) {
			continue
		}
		if !policy.CanWrite(field) {
			session.addIssue(
				"field.permission_denied", field, nodeID, "form."+field,
				fmt.Sprintf("字段 %s 超出测试身份或当前操作者写权限", field),
			)
			session.stopReason = FlowSimulationStopPermissionDenied
			return nil
		}
	}
	return nil
}

func (session *flowSimulationSession) finishAwaitingAction() {
	if session.currentNode == nil {
		return
	}
	currentStep := session.stepForNode(session.currentNode.NodeKey)
	missing := false
	if currentStep >= 0 {
		fieldByCode := make(
			map[string]model.EntityField,
			len(session.snapshot.entity.Fields),
		)
		for _, field := range session.snapshot.entity.Fields {
			fieldByCode[field.Field] = field
		}
		for _, permission := range session.steps[currentStep].FieldPermissions {
			if !permission.Editable || !permission.Required {
				continue
			}
			empty := simulationEmptyValue(session.values[permission.Field])
			if definition, exists := fieldByCode[permission.Field]; exists {
				empty = entity.RecordFieldValueEmpty(
					session.values, &definition,
				)
			}
			if empty {
				missing = true
				session.addRequiredInput(FlowSimulationRequiredInput{
					Kind: "field", NodeID: session.currentNode.NodeKey,
					StepSeq: session.steps[currentStep].Seq,
					Field:   permission.Field,
					Message: fmt.Sprintf("字段“%s”为当前节点必填项", permission.Title),
					FixPath: "form." + permission.Field,
					Action:  "approve",
				})
			}
		}
	}
	if missing {
		session.stopReason = FlowSimulationStopAwaitingInput
		return
	}
	if len(session.pendingTasks) > 1 {
		session.addRequiredInput(FlowSimulationRequiredInput{
			Kind: "assignee", NodeID: session.currentNode.NodeKey,
			StepSeq: len(session.steps),
			Message: "该节点有多个候选处理人，请选择处理人后继续",
			FixPath: "actions.assignee_uid",
			Action:  "approve", Multiple: true,
		})
	}
	session.stopReason = FlowSimulationStopAwaitingAction
}

func (session *flowSimulationSession) setActionInvalid(message string) {
	session.addIssue(
		"simulation.action_invalid", "", simulationNodeID(session.currentNode),
		fmt.Sprintf("actions[%d]", session.actionIndex), message,
	)
	session.stopReason = FlowSimulationStopActionInvalid
}

func (session *flowSimulationSession) addRequiredInput(input FlowSimulationRequiredInput) {
	for _, existing := range session.requiredInputs {
		if existing.Kind == input.Kind && existing.NodeID == input.NodeID &&
			existing.Field == input.Field && existing.Message == input.Message {
			return
		}
	}
	session.requiredInputs = append(session.requiredInputs, input)
}

func (session *flowSimulationSession) appendStep(step FlowSimulationStep) {
	if session.limitError != nil {
		return
	}
	if len(session.steps) >= flowSimulationDefaultMaxSteps {
		session.limitError = fmt.Errorf(
			"流程模拟步骤数超过上限 %d", flowSimulationDefaultMaxSteps,
		)
		return
	}
	step.Round = session.round
	step.Seq = len(session.steps) + 1
	if step.BranchID == "" {
		step.BranchID = session.currentBranchID
	}
	if step.ActorIDs == nil {
		step.ActorIDs = []int64{}
	}
	if step.FieldPermissions == nil {
		step.FieldPermissions = []FlowSimulationFieldPermission{}
	}
	if step.ConditionTrace == nil {
		step.ConditionTrace = []FlowSimulationConditionGroupTrace{}
	}
	session.steps = append(session.steps, step)
}

func (session *flowSimulationSession) appendTransition(transition transitionTrace) {
	if session.limitError != nil {
		return
	}
	session.appendEdge(FlowSimulationEdge{
		From: transition.From, To: transition.To, NodeType: transition.NodeType,
		Groups:        simulationConditionTrace(transition.Groups),
		DefaultUsed:   transition.DefaultUsed,
		DefaultReason: transition.DefaultReason,
		Status:        FlowSimulationStepPassed,
	})
	if session.limitError != nil || transition.NodeType != model.FlowNodeTypeCondition {
		return
	}
	seen := map[string]bool{transition.To: true}
	for _, group := range transition.Groups {
		if group.Target == "" || seen[group.Target] {
			continue
		}
		seen[group.Target] = true
		session.appendEdge(FlowSimulationEdge{
			From: transition.From, To: group.Target,
			NodeType: model.FlowNodeTypeCondition,
			Status:   FlowSimulationStepNotTaken,
		})
		if session.limitError != nil {
			return
		}
	}
}

func (session *flowSimulationSession) appendEdge(edge FlowSimulationEdge) {
	if session.limitError != nil {
		return
	}
	if len(session.edges) >= flowSimulationDefaultMaxEdges {
		session.limitError = fmt.Errorf(
			"流程模拟分支边数超过上限 %d", flowSimulationDefaultMaxEdges,
		)
		return
	}
	if edge.BranchID == "" {
		edge.BranchID = session.currentBranchID
	}
	session.edges = append(session.edges, edge)
}

func (session *flowSimulationSession) enforceSimulationLimits() error {
	if session.limitError != nil {
		return session.limitError
	}
	if len(session.steps) > flowSimulationDefaultMaxSteps {
		return fmt.Errorf(
			"流程模拟步骤数超过上限 %d", flowSimulationDefaultMaxSteps,
		)
	}
	if len(session.edges) > flowSimulationDefaultMaxEdges {
		return fmt.Errorf(
			"流程模拟分支边数超过上限 %d", flowSimulationDefaultMaxEdges,
		)
	}
	if time.Since(session.startedAt) >
		time.Duration(flowSimulationDefaultMaxDurationMillis)*time.Millisecond {
		return fmt.Errorf(
			"流程模拟执行时间超过上限 %d 毫秒",
			flowSimulationDefaultMaxDurationMillis,
		)
	}
	return nil
}

func simulationConditionTrace(
	groups []conditionGroupTrace,
) []FlowSimulationConditionGroupTrace {
	result := make([]FlowSimulationConditionGroupTrace, 0, len(groups))
	for _, group := range groups {
		result = append(result, FlowSimulationConditionGroupTrace{
			GroupKey: group.GroupKey, Weight: group.Weight,
			Matched: group.Matched, Executed: group.Executed,
			Target: group.Target,
		})
	}
	return result
}

func (session *flowSimulationSession) updateConditionStep(
	node FlowNodeDTO,
	transition transitionTrace,
) {
	index := session.stepForNode(node.NodeKey)
	if index < 0 {
		session.appendStep(FlowSimulationStep{
			NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
			Status:   FlowSimulationStepPassed,
			ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
		})
		index = len(session.steps) - 1
	}
	session.steps[index].ConditionTrace = simulationConditionTrace(transition.Groups)
	session.steps[index].Status = FlowSimulationStepPassed
	if transition.To == "" {
		session.steps[index].Reason = transition.DefaultReason + "，没有可用出口"
		return
	}
	if transition.DefaultUsed {
		session.steps[index].Reason = fmt.Sprintf(
			"%s，进入默认出口 %s", transition.DefaultReason, transition.To,
		)
		return
	}
	session.steps[index].Reason = "命中条件组并进入节点 " + transition.To
}

func (session *flowSimulationSession) stepForNode(nodeID string) int {
	for index := len(session.steps) - 1; index >= 0; index-- {
		if session.steps[index].NodeID == nodeID &&
			session.steps[index].Round == session.round {
			return index
		}
	}
	return -1
}

func (session *flowSimulationSession) refreshCurrentStep(
	status string,
	reason string,
) {
	if session.currentNode == nil {
		return
	}
	index := session.stepForNode(session.currentNode.NodeKey)
	if index < 0 {
		return
	}
	session.steps[index].Status = status
	session.steps[index].Reason = reason
	tasks := make([]FlowSimulationTask, 0, len(session.pendingTasks))
	for _, task := range session.pendingTasks {
		tasks = append(tasks, FlowSimulationTask{
			ID: task.ID, NodeID: task.NodeID, AssigneeUID: task.AssigneeUID,
			Status: task.Status, Synthetic: true,
		})
	}
	session.steps[index].Tasks = tasks
}

func (session *flowSimulationSession) replaceCurrentStepPermissions(
	permissions []FlowSimulationFieldPermission,
) {
	if session.currentNode == nil {
		return
	}
	index := session.stepForNode(session.currentNode.NodeKey)
	if index >= 0 {
		session.steps[index].FieldPermissions = permissions
	}
}

func (session *flowSimulationSession) updatePendingTask(task *flowSimulationPendingTask) {
	for index := range session.pendingTasks {
		if session.pendingTasks[index].ID == task.ID {
			session.pendingTasks[index].Status = task.Status
			return
		}
	}
}

func (session *flowSimulationSession) nodeByKey(nodeKey string) *FlowNodeDTO {
	for index := range session.nodes {
		if session.nodes[index].NodeKey == nodeKey {
			return &session.nodes[index]
		}
	}
	return nil
}

func (session *flowSimulationSession) hasStopNode(nodeKey string) bool {
	key := strings.TrimSpace(nodeKey)
	if key == "" || key == "start" || key == "end" {
		return true
	}
	for index := range session.nodes {
		if session.nodes[index].NodeKey == key {
			return true
		}
	}
	return false
}

func (session *flowSimulationSession) stopAtNode(
	node FlowNodeDTO,
) (bool, error) {
	if session.stopAt == "" || node.NodeKey != session.stopAt {
		return false, nil
	}
	index := session.stepForNode(node.NodeKey)
	if index < 0 {
		operation := "can_view"
		if node.Type == model.FlowNodeTypeApproval {
			operation = "can_edit"
		}
		permissions, _, _, err := session.nodeFieldPermissions(&node, operation)
		if err != nil {
			return false, err
		}
		session.appendStep(FlowSimulationStep{
			NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
			Status: FlowSimulationStepCurrent, ActorIDs: []int64{},
			FieldPermissions: permissions,
			Reason:           "按 stop_at 在目标节点停止模拟",
		})
		index = session.stepForNode(node.NodeKey)
	} else {
		session.steps[index].Status = FlowSimulationStepCurrent
		session.steps[index].Reason = "按 stop_at 在目标节点停止模拟"
	}
	session.stopReason = FlowSimulationStopAt
	session.activeNodeID = node.NodeKey
	return true, nil
}

func markLastSimulationStep(
	steps []FlowSimulationStep,
	status string,
	reason string,
) {
	if len(steps) > 0 {
		steps[len(steps)-1].Status = status
		steps[len(steps)-1].Reason = reason
	}
}

func markStepForNode(
	steps []FlowSimulationStep,
	nodeID string,
	status string,
	reason string,
) {
	for index := len(steps) - 1; index >= 0; index-- {
		if steps[index].NodeID == nodeID {
			steps[index].Status = status
			steps[index].Reason = reason
			return
		}
	}
}

func simulationNodeID(node *FlowNodeDTO) string {
	if node == nil {
		return "start"
	}
	return node.NodeKey
}

func simulationNodeKey(node *FlowNodeDTO) string {
	if node == nil {
		return "start"
	}
	return node.NodeKey
}

func simulationNodeType(node *FlowNodeDTO, fallback string) string {
	if node == nil || strings.TrimSpace(node.Type) == "" {
		return fallback
	}
	return node.Type
}

func intersectFlowSimulationPermissions(
	left []FlowSimulationFieldPermission,
	right []FlowSimulationFieldPermission,
) []FlowSimulationFieldPermission {
	rightByField := make(map[string]FlowSimulationFieldPermission, len(right))
	for _, permission := range right {
		rightByField[permission.Field] = permission
	}
	result := make([]FlowSimulationFieldPermission, 0, len(left))
	for _, first := range left {
		second, exists := rightByField[first.Field]
		if !exists {
			continue
		}
		combined := first
		combined.Visible = first.Visible && second.Visible
		combined.Editable = first.Editable && second.Editable
		combined.Required = first.Required || second.Required
		switch {
		case !combined.Visible:
			combined.State = FieldStateHidden
		case combined.Editable:
			combined.State = FieldStateEdit
		default:
			combined.State = FieldStateRead
		}
		if !combined.Editable {
			combined.Reasons = append(
				append([]string{}, combined.Reasons...),
				"多个候选处理人的字段权限按交集展示",
			)
		}
		result = append(result, combined)
	}
	return result
}

type simulationMissingConditionInput struct {
	NodeID  string
	Field   string
	StepSeq int
}

func (session *flowSimulationSession) missingConditionInputs(
	plan traversalPlan,
	inputNodeKey string,
	provided map[string]any,
) []simulationMissingConditionInput {
	inputStep := session.stepForNode(inputNodeKey)
	if inputStep < 0 {
		for index := len(session.steps) - 1; index >= 0; index-- {
			if session.steps[index].Round == session.round {
				inputStep = index
				break
			}
		}
	}
	seen := make(map[string]struct{})
	missing := make([]simulationMissingConditionInput, 0)
	for _, transition := range plan.Transitions {
		node := session.nodeByKey(transition.From)
		if node == nil || node.Type != model.FlowNodeTypeCondition {
			continue
		}
		for _, field := range simulationConditionFields(*node) {
			editable, stepSeq := session.conditionFieldEditableAt(
				inputStep, field,
			)
			if !editable || !simulationEmptyValue(session.values[field]) {
				continue
			}
			_, supplied := provided[field]
			if supplied {
				continue
			}
			key := node.NodeKey + "\x00" + field
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			missing = append(missing, simulationMissingConditionInput{
				NodeID: node.NodeKey, Field: field, StepSeq: stepSeq,
			})
		}
	}
	return missing
}

func (session *flowSimulationSession) conditionFieldEditableAt(
	inputStep int,
	field string,
) (bool, int) {
	if inputStep >= len(session.steps) {
		inputStep = len(session.steps) - 1
	}
	for index := inputStep; index >= 0; index-- {
		step := session.steps[index]
		if step.Round != session.round {
			continue
		}
		matched := false
		editable := false
		for _, permission := range step.FieldPermissions {
			if permission.Field != field {
				continue
			}
			matched = true
			editable = permission.Editable
		}
		if matched {
			return editable, step.Seq
		}
	}
	return false, 0
}

func simulationConditionFields(node FlowNodeDTO) []string {
	seen := make(map[string]struct{})
	fields := make([]string, 0)
	add := func(field string) {
		field = strings.TrimSpace(field)
		if field == "" {
			return
		}
		if _, exists := seen[field]; exists {
			return
		}
		seen[field] = struct{}{}
		fields = append(fields, field)
	}
	if node.ConditionJSON != nil {
		add(node.ConditionJSON.Field)
	}
	prop := nodePropertyMap(node)
	for _, group := range normalizeGroupsSafe(prop["groupConditions"]) {
		items, _ := asSlice(group["conditionList"])
		for _, raw := range items {
			condition, ok := asMap(raw)
			if !ok {
				continue
			}
			add(firstString(condition, "field"))
		}
	}
	sort.Strings(fields)
	return fields
}

func (session *flowSimulationSession) stopForMissingConditionInputs(
	missing []simulationMissingConditionInput,
	action *FlowSimulationAction,
) {
	for _, item := range missing {
		path := "form_data." + item.Field
		if action != nil {
			path = fmt.Sprintf("actions[%d].data.%s", session.actionIndex, item.Field)
		}
		session.addRequiredInput(FlowSimulationRequiredInput{
			Kind: "field", NodeID: item.NodeID, StepSeq: item.StepSeq,
			Field:   item.Field,
			Message: "条件分支依赖该可编辑字段，但当前没有可继续判断的输入",
			FixPath: path,
			Action:  "assume_or_fill",
		})
	}
	if len(missing) == 0 {
		return
	}
	conditionNode := session.nodeByKey(missing[0].NodeID)
	if conditionNode != nil && session.stepForNode(conditionNode.NodeKey) < 0 {
		session.appendStep(FlowSimulationStep{
			NodeID: conditionNode.NodeKey, NodeKey: conditionNode.NodeKey,
			NodeType: conditionNode.Type, Status: FlowSimulationStepUncertain,
			ActorIDs: []int64{}, FieldPermissions: []FlowSimulationFieldPermission{},
			Reason: "缺少条件所需输入，未猜测分支方向",
		})
	}
	session.stopReason = FlowSimulationStopAwaitingInput
	session.activeNodeID = missing[0].NodeID
}

func (session *flowSimulationSession) recordConditionAssumptions(
	missing []simulationMissingConditionInput,
	action *FlowSimulationAction,
) {
	session.hypothetical = true
	nodeIDs := make(map[string]struct{})
	for _, item := range missing {
		session.assumptions = append(session.assumptions, FlowSimulationAssumption{
			Code: "condition_input_assumed", NodeID: item.NodeID,
			Sequence: item.StepSeq,
			Message: fmt.Sprintf(
				"显式假设字段 %s 保持当前空值继续判断条件", item.Field,
			),
		})
		nodeIDs[item.NodeID] = struct{}{}
	}
	for nodeID := range nodeIDs {
		index := session.stepForNode(nodeID)
		if index >= 0 {
			session.steps[index].Assumption = true
			session.steps[index].Reason += "；结果依赖显式假设"
		}
	}
	if action != nil {
		for index := range session.steps {
			if session.steps[index].NodeID == action.NodeID &&
				session.steps[index].Status == FlowSimulationStepPassed {
				session.steps[index].Assumption = true
			}
		}
	}
}

func (session *flowSimulationSession) clearMissingConditionInputs(
	missing []simulationMissingConditionInput,
) {
	if len(missing) == 0 || len(session.requiredInputs) == 0 {
		return
	}
	remove := make(map[string]struct{}, len(missing))
	for _, item := range missing {
		remove[item.NodeID+"\x00"+item.Field] = struct{}{}
	}
	kept := make([]FlowSimulationRequiredInput, 0, len(session.requiredInputs))
	for _, input := range session.requiredInputs {
		_, conditionInput := remove[input.NodeID+"\x00"+input.Field]
		if input.Kind == "field" && conditionInput {
			continue
		}
		kept = append(kept, input)
	}
	session.requiredInputs = kept
}

func sortedUniqueSimulationIDs(ids []int64) []int64 {
	unique := uniquePositiveIDs(ids)
	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })
	return unique
}
