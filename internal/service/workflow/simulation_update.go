package workflow

import (
	"errors"
	"fmt"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"
)

func (session *flowSimulationSession) planFromStartWithTransitions() (traversalPlan, error) {
	return planFromStartWithTransitionsUsing(
		session.nodes, session.values, session.applyFlowPreview,
	)
}

func (session *flowSimulationSession) planAfterNodeWithTransitions(
	fromNodeKey string,
) (traversalPlan, error) {
	return planAfterNodeWithTransitionsUsing(
		session.nodes, fromNodeKey, session.values, session.applyFlowPreview,
	)
}

func (session *flowSimulationSession) applyFlowPreview(
	node FlowNodeDTO,
	record map[string]any,
) (bool, error) {
	if node.Type == model.FlowNodeTypeExternal {
		return session.applyExternalRequestPreview(node, record)
	}
	return session.applyFlowUpdatePreview(node, record)
}

func (session *flowSimulationSession) applyFlowUpdatePreview(
	node FlowNodeDTO,
	record map[string]any,
) (bool, error) {
	if session.updatePreviews == nil {
		session.updatePreviews = make(map[string]simulationUpdatePreview)
	}
	config, err := flowUpdateActionConfig(nodePropertyMap(node))
	if err != nil {
		session.stopUpdatePreview(
			node, simulationUpdatePreview{},
			FlowSimulationStopValidationFailed,
			"update.config_invalid", "flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig",
			err.Error(),
		)
		return false, nil
	}
	decision := simulationUpdatePreview{
		TargetEntityID: config.TargetEntityID,
		Targets:        make([]string, 0, len(config.Mapping)),
	}
	for _, mapping := range config.Mapping {
		decision.Targets = append(decision.Targets, mapping.Target)
	}

	sourceEntityID, sourceErr := flowRecordID(record["__flow_entity_id"])
	if sourceErr != nil {
		session.stopUpdatePreview(
			node, decision, FlowSimulationStopValidationFailed,
			"update.target_missing",
			"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig",
			"模拟记录缺少来源实体信息，无法验证更新目标",
		)
		return false, nil
	}
	sourceRecordID := int64(0)
	if value, exists := record["id"]; exists {
		if parsed, parseErr := flowRecordID(value); parseErr == nil {
			sourceRecordID = parsed
		}
	}
	currentTarget := config.RecordRef == "" || config.RecordRef == "current"
	targetRecordID := sourceRecordID
	if currentTarget {
		if config.TargetEntityID != sourceEntityID {
			session.stopUpdatePreview(
				node, decision, FlowSimulationStopValidationFailed,
				"update.target_missing",
				"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.record_ref",
				"更新其他实体时必须定位目标记录",
			)
			return false, nil
		}
	} else {
		var targetErr error
		targetRecordID, targetErr = resolveFlowUpdateRecordID(
			&model.FlowInstance{
				EntityID: sourceEntityID,
				RecordID: sourceRecordID,
			},
			record,
			config.TargetEntityID,
			config.RecordRef,
		)
		if targetErr != nil || targetRecordID <= 0 {
			message := "目标记录为空或无法定位"
			if targetErr != nil {
				message = targetErr.Error()
			}
			session.stopUpdatePreview(
				node, decision, FlowSimulationStopValidationFailed,
				"update.target_missing",
				"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.record_ref",
				message,
			)
			return false, nil
		}
	}
	decision.TargetRecordID = targetRecordID

	target, err := entity.GetEntity(session.db, config.TargetEntityID)
	if err != nil {
		session.stopUpdatePreview(
			node, decision, FlowSimulationStopValidationFailed,
			"update.target_entity_invalid",
			"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.target_entity_id",
			err.Error(),
		)
		return false, nil
	}
	runtimeActor := system.Actor{
		UID: session.identity.UID, IsSuper: session.identity.IsSuper,
	}
	if err := system.CheckRuntimeEntityAccess(session.db, runtimeActor, target.Entity.ID); err != nil {
		session.stopUpdatePreview(
			node, decision, FlowSimulationStopPermissionDenied,
			"update.permission_denied",
			"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.target_entity_id",
			fmt.Sprintf("执行身份无权更新目标实体：%v", err),
		)
		return false, nil
	}
	var sourceFields []model.EntityField
	if session.snapshot != nil && session.snapshot.entity != nil {
		sourceFields = session.snapshot.entity.Fields
	}
	values, _, err := entity.ResolveAutomationMappingsForFields(
		config,
		record,
		entity.AutomationIdentity{
			UID: session.identity.UID, DeptID: session.identity.ApplicantDeptID,
			IsSuper: session.identity.IsSuper,
		},
		sourceFields,
	)
	if err != nil {
		session.stopUpdatePreview(
			node, decision, FlowSimulationStopValidationFailed,
			"update.mapping_failed",
			"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.mapping",
			err.Error(),
		)
		return false, nil
	}
	if currentTarget {
		err = entity.ValidateAutomationUpdateFields(
			session.db, target.Entity, target.Fields,
			session.identity.UID, session.identity.IsSuper, values,
		)
	} else {
		err = entity.ValidateAutomationUpdate(
			session.db, target.Entity, target.Fields,
			session.identity.UID, session.identity.ApplicantDeptID,
			session.identity.IsSuper, targetRecordID, values,
		)
	}
	if err != nil {
		stopReason := FlowSimulationStopValidationFailed
		rule := "update.apply_failed"
		if errors.Is(err, entity.ErrNoPermission) ||
			errors.Is(err, entity.ErrRecordNotFound) ||
			errors.Is(err, system.ErrRuntimeForbidden) {
			stopReason = FlowSimulationStopPermissionDenied
			rule = "update.permission_denied"
		}
		session.stopUpdatePreview(
			node, decision, stopReason, rule,
			"flow_json.node["+node.NodeKey+"].nodeProperty.updateConfig.mapping",
			err.Error(),
		)
		return false, nil
	}
	if currentTarget {
		for field, value := range values {
			record[field] = value
		}
		decision.MutatesContext = true
	}
	session.updatePreviews[node.NodeKey] = decision
	return true, nil
}

func (session *flowSimulationSession) stopUpdatePreview(
	node FlowNodeDTO,
	decision simulationUpdatePreview,
	stopReason string,
	rule string,
	path string,
	message string,
) {
	decision.StopReason = stopReason
	decision.Rule = rule
	decision.Path = path
	decision.Message = message
	if session.updatePreviews == nil {
		session.updatePreviews = make(map[string]simulationUpdatePreview)
	}
	session.updatePreviews[node.NodeKey] = decision
}
