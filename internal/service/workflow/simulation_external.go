package workflow

import (
	"encoding/json"
	"errors"
	"fmt"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func (session *flowSimulationSession) applyExternalRequestPreview(
	node FlowNodeDTO,
	record map[string]any,
) (bool, error) {
	if session.externalPreviews == nil {
		session.externalPreviews = make(
			map[string]simulationExternalPreview,
		)
	}
	config, err := flowExternalRequestActionConfig(nodePropertyMap(node))
	if err != nil {
		session.stopExternalPreview(
			node, simulationExternalPreview{},
			FlowSimulationStopValidationFailed,
			"external.config_invalid",
			"flow_json.node["+node.NodeKey+"].nodeProperty.externalRequestConfig",
			err.Error(),
		)
		return false, nil
	}
	connection, operation, err := loadFlowExternalOperation(session.db, config)
	if err != nil {
		session.stopExternalPreview(
			node, simulationExternalPreview{},
			FlowSimulationStopValidationFailed,
			"external.operation_invalid",
			"flow_json.node["+node.NodeKey+"].nodeProperty.externalRequestConfig",
			err.Error(),
		)
		return false, nil
	}
	sourceFields := []model.EntityField{}
	if session.snapshot != nil && session.snapshot.entity != nil {
		sourceFields = session.snapshot.entity.Fields
	}
	request, _, err := entity.ResolveAutomationMappingsForFields(
		entity.AutomationActionConfig{Mapping: config.RequestMapping},
		record,
		entity.AutomationIdentity{
			UID: session.identity.UID, DeptID: session.identity.ApplicantDeptID,
			IsSuper: session.identity.IsSuper,
		},
		sourceFields,
	)
	if err != nil {
		session.stopExternalPreview(
			node, simulationExternalPreview{},
			FlowSimulationStopValidationFailed,
			"external.request_mapping_failed",
			"flow_json.node["+node.NodeKey+"].nodeProperty."+
				"externalRequestConfig.requestMapping",
			err.Error(),
		)
		return false, nil
	}
	sample := map[string]any(operation.SampleResponse)
	if sample == nil {
		sample = map[string]any{}
	}
	sampleCopy := map[string]any{}
	if encoded, encodeErr := json.Marshal(sample); encodeErr == nil {
		_ = json.Unmarshal(encoded, &sampleCopy)
	}
	values, err := resolveFlowExternalResponseValues(
		sample, config.ResponseMapping,
	)
	if err != nil {
		session.stopExternalPreview(
			node, simulationExternalPreview{},
			FlowSimulationStopValidationFailed,
			"external.response_mapping_failed",
			"flow_json.node["+node.NodeKey+"].nodeProperty."+
				"externalRequestConfig.responseMapping",
			err.Error(),
		)
		return false, nil
	}
	if len(values) > 0 && session.snapshot != nil &&
		session.snapshot.entity != nil {
		if err := entity.ValidateAutomationUpdateFields(
			session.db,
			session.snapshot.entity.Entity,
			session.snapshot.entity.Fields,
			session.identity.UID,
			session.identity.IsSuper,
			values,
		); err != nil {
			stopReason := FlowSimulationStopValidationFailed
			rule := "external.response_apply_failed"
			if errors.Is(err, entity.ErrNoPermission) {
				stopReason = FlowSimulationStopPermissionDenied
				rule = "external.response_permission_denied"
			}
			session.stopExternalPreview(
				node, simulationExternalPreview{},
				stopReason, rule,
				"flow_json.node["+node.NodeKey+"].nodeProperty."+
					"externalRequestConfig.responseMapping",
				err.Error(),
			)
			return false, nil
		}
	}
	for field, value := range values {
		record[field] = value
	}
	preview := FlowSimulationExternalPreview{
		ConnectionID: connection.ID, ConnectionName: connection.Name,
		OperationID: operation.ID, OperationName: operation.Name,
		Method: operation.Method, Path: operation.Path,
		TimeoutSeconds: config.TimeoutSecond, Idempotent: operation.Idempotent,
		Request: request, SampleResponse: sampleCopy, MappedFields: values,
	}
	session.externalPreviews[node.NodeKey] = simulationExternalPreview{
		Preview: preview,
	}
	return true, nil
}

func (session *flowSimulationSession) stopExternalPreview(
	node FlowNodeDTO,
	preview simulationExternalPreview,
	stopReason, rule, path, message string,
) {
	preview.StopReason = stopReason
	preview.Rule = rule
	preview.Path = path
	preview.Message = message
	session.externalPreviews[node.NodeKey] = preview
}

func (session *flowSimulationSession) enterSimulationExternalNode(
	node FlowNodeDTO,
) {
	decision, exists := session.externalPreviews[node.NodeKey]
	if !exists {
		session.addIssue(
			"external.preview_missing", "", node.NodeKey,
			"flow_json.node["+node.NodeKey+"].nodeProperty.externalRequestConfig",
			"外部请求节点缺少只读模拟结果",
		)
		session.stopReason = FlowSimulationStopValidationFailed
		session.activeNodeID = node.NodeKey
		return
	}
	status := FlowSimulationStepPassed
	reason := fmt.Sprintf(
		"使用 %s %s 的样例响应推演外部请求 #%d 和字段映射；不会真实外呼",
		decision.Preview.Method, decision.Preview.Path,
		decision.Preview.OperationID,
	)
	if decision.StopReason != "" {
		status = FlowSimulationStepUncertain
		reason = decision.Message
		session.addIssue(
			decision.Rule, "", node.NodeKey, decision.Path, decision.Message,
		)
		session.stopReason = decision.StopReason
		session.activeNodeID = node.NodeKey
	}
	session.appendStep(FlowSimulationStep{
		NodeID: node.NodeKey, NodeKey: node.NodeKey, NodeType: node.Type,
		Status: status, ActorIDs: []int64{session.identity.UID},
		FieldPermissions: []FlowSimulationFieldPermission{},
		ExternalRequest:  &decision.Preview,
		Reason:           reason,
	})
}
