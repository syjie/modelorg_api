package workflow

import (
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func validateAdvancedNodeConfig(node FlowNodeDTO) error {
	prop := nodePropertyMap(node)
	switch node.Type {
	case model.FlowNodeTypeHandle:
		if !approvalNodeHasHandler(prop) {
			return fmt.Errorf("%w：办理节点未配置处理人", ErrNodeApproverRequired)
		}
		for _, field := range normalizeNodeToValue(prop["requiredFields"]) {
			if strings.TrimSpace(field) == "" {
				return fmt.Errorf("%w：办理节点必填字段配置不合法", ErrFlowJSONInvalid)
			}
		}
		return nil
	case model.FlowNodeTypeUpdate:
		config, err := flowUpdateActionConfig(prop)
		if err != nil {
			return err
		}
		if config.TargetEntityID <= 0 {
			return fmt.Errorf("%w：更新节点缺少目标实体", ErrFlowJSONInvalid)
		}
		if len(config.Mapping) == 0 {
			return fmt.Errorf("%w：更新节点至少需要一条字段映射", ErrFlowJSONInvalid)
		}
		if strings.TrimSpace(config.RecordRef) == "" {
			config.RecordRef = "current"
		}
		if config.RecordRef != "current" &&
			!strings.HasPrefix(config.RecordRef, "id:") &&
			!strings.HasPrefix(config.RecordRef, "field:") {
			return fmt.Errorf("%w：更新节点目标记录定位方式不受支持", ErrFlowJSONInvalid)
		}
		for _, mapping := range config.Mapping {
			if strings.TrimSpace(mapping.Target) == "" {
				return fmt.Errorf("%w：更新节点映射缺少目标字段", ErrFlowJSONInvalid)
			}
			switch mapping.Source.Kind {
			case "field", "system", "literal":
			default:
				return fmt.Errorf("%w：更新节点映射来源不受支持", ErrFlowJSONInvalid)
			}
			switch mapping.Missing {
			case "skip", "default", "error":
			default:
				return fmt.Errorf("%w：更新节点缺值策略不受支持", ErrFlowJSONInvalid)
			}
		}
		return nil
	case model.FlowNodeTypeFork, model.FlowNodeTypeJoin:
		return validateParallelNodeConfig(node)
	case model.FlowNodeTypeDelay:
		_, err := flowDelayActionConfig(prop)
		return err
	case model.FlowNodeTypeSubflow:
		_, err := flowSubflowActionConfig(prop)
		return err
	case model.FlowNodeTypeExternal:
		_, err := flowExternalRequestActionConfig(prop)
		return err
	default:
		return nil
	}
}

func flowUpdateActionConfig(prop map[string]any) (entity.AutomationActionConfig, error) {
	raw, exists := prop["updateConfig"]
	if !exists {
		raw = prop
	}
	configMap, ok := asMap(raw)
	if !ok {
		return entity.AutomationActionConfig{}, fmt.Errorf("%w：更新节点配置必须是对象", ErrFlowJSONInvalid)
	}
	config, err := entity.DecodeAutomationActionConfig(configMap)
	if err != nil {
		return entity.AutomationActionConfig{}, fmt.Errorf("%w：%v", ErrFlowJSONInvalid, err)
	}
	if strings.TrimSpace(config.RecordRef) == "" {
		config.RecordRef = "current"
	}
	return config, nil
}

func collectAdvancedFlowIssues(
	db *gorm.DB,
	sourceEntityID int64,
	nodes []map[string]any,
) []design.Issue {
	return collectAdvancedFlowIssuesForDefinition(
		db, 0, sourceEntityID, nodes,
	)
}

func collectAdvancedFlowIssuesForDefinition(
	db *gorm.DB,
	definitionID, sourceEntityID int64,
	nodes []map[string]any,
) []design.Issue {
	issues := make([]design.Issue, 0)
	source, err := entity.GetEntity(db, sourceEntityID)
	if err != nil {
		return issues
	}
	sourceFields := make(map[string]model.EntityField, len(source.Fields))
	for _, field := range source.Fields {
		sourceFields[field.Field] = field
	}
	for index, node := range nodes {
		id := flowNodeIDOf(node)
		nodeType := flowNodeTypeOf(node)
		prop := flowNodePropertyOf(node)
		switch nodeType {
		case FlowNodeTypeNumHandle:
			for fieldIndex, field := range normalizeNodeToValue(prop["requiredFields"]) {
				if _, exists := sourceFields[field]; !exists {
					issues = append(issues, design.Issue{
						Rule: "handle.required_field_invalid", Severity: design.SeverityError,
						Step: "flow", NodeID: id, Field: field,
						Path: fmt.Sprintf(
							"flow_json[%d].nodeProperty.requiredFields[%d]",
							index, fieldIndex,
						),
						Message: fmt.Sprintf("办理节点引用不存在的必填字段 %s", field),
					})
				}
			}
		case FlowNodeTypeNumUpdate:
			issues = append(issues, collectUpdateNodeIssues(
				db, source, sourceFields, node, id, prop, index,
			)...)
		case FlowNodeTypeNumDelay:
			issues = append(issues, collectDelayNodeIssues(
				node, id, prop, index,
			)...)
		case FlowNodeTypeNumSubflow:
			issues = append(issues, collectSubflowNodeIssues(
				db, definitionID, source, sourceFields, nodes,
				node, id, prop, index,
			)...)
		case FlowNodeTypeNumExternal:
			issues = append(issues, collectExternalRequestNodeIssues(
				db, sourceFields, nodes, node, id, prop, index,
			)...)
		}
	}
	if dtoNodes, err := flowNodeDTOsFromFlowJSON(nodes); err == nil {
		indexByKey := make(map[string]int, len(nodes))
		for index, node := range nodes {
			indexByKey[flowNodeIDOf(node)] = index
		}
		issues = append(
			issues,
			collectParallelDesignIssues(
				dtoNodes, sourceEntityID, indexByKey, source.Fields,
			)...,
		)
	}
	return issues
}

func collectDelayNodeIssues(
	_ map[string]any,
	nodeID string,
	prop map[string]any,
	index int,
) []design.Issue {
	if _, err := flowDelayActionConfig(prop); err != nil {
		return []design.Issue{{
			Rule: "delay.config_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.delayConfig", index),
			Message: err.Error(),
		}}
	}
	return nil
}

func collectSubflowNodeIssues(
	db *gorm.DB,
	definitionID int64,
	source *entity.EntityDetail,
	sourceFields map[string]model.EntityField,
	nodes []map[string]any,
	_ map[string]any,
	nodeID string,
	prop map[string]any,
	index int,
) []design.Issue {
	issues := make([]design.Issue, 0)
	config, err := flowSubflowActionConfig(prop)
	if err != nil {
		return append(issues, design.Issue{
			Rule: "subflow.config_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig", index),
			Message: err.Error(),
		})
	}
	if definitionID > 0 && config.FlowID == definitionID {
		issues = append(issues, design.Issue{
			Rule: "subflow.recursive", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig.flowId", index),
			Message: "子流程不能直接调用当前流程",
		})
	}
	var version model.FlowDesignVersion
	if err := db.Where(
		"id = ? AND flow_id = ?", config.FlowVersionID, config.FlowID,
	).First(&version).Error; err != nil {
		issues = append(issues, design.Issue{
			Rule: "subflow.version_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig.flowVersionId", index),
			Message: "子流程固定发布版本不存在或不属于所选流程",
		})
	} else if version.Source != model.FlowDesignVersionSourcePublish {
		issues = append(issues, design.Issue{
			Rule: "subflow.version_unpublished", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig.flowVersionId", index),
			Message: "子流程固定版本不是发布快照",
		})
	} else if version.Type != model.FlowKindApproval {
		issues = append(issues, design.Issue{
			Rule: "subflow.version_type_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.subflowConfig.flowVersionId", index,
			),
			Message: "子流程固定版本不是审批流程",
		})
	}
	targetFlow, targetErr := loadDefinitionByID(db, config.FlowID)
	if targetErr != nil {
		return append(issues, design.Issue{
			Rule: "subflow.flow_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig.flowId", index),
			Message: "子流程定义不存在",
		})
	}
	if targetFlow.Type == model.FlowKindNormal {
		issues = append(issues, design.Issue{
			Rule: "subflow.flow_type_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.subflowConfig.flowId", index,
			),
			Message: "普通流程不能作为同步等待的子流程目标",
		})
	}
	target, targetEntityErr := entity.GetEntity(db, targetFlow.EntityID)
	if targetEntityErr != nil {
		return append(issues, design.Issue{
			Rule: "subflow.entity_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.subflowConfig.flowId", index),
			Message: "子流程绑定实体不存在",
		})
	}
	targetFields := make(map[string]model.EntityField, len(target.Fields))
	for _, field := range target.Fields {
		targetFields[field.Field] = field
	}
	for mappingIndex, mapping := range config.InputMapping {
		path := fmt.Sprintf(
			"flow_json[%d].nodeProperty.subflowConfig.inputMapping[%d]",
			index, mappingIndex,
		)
		if field, exists := targetFields[mapping.Target]; !exists ||
			field.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule: "subflow.input_target_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: mapping.Target,
				Path:    path + ".target",
				Message: fmt.Sprintf("子流程输入目标字段 %s 不存在或已停用", mapping.Target),
			})
		}
		if mapping.Source.Kind == "field" {
			if field, exists := sourceFields[mapping.Source.Field]; !exists ||
				field.Status != model.FieldStatusEnabled {
				issues = append(issues, design.Issue{
					Rule: "subflow.input_source_invalid", Severity: design.SeverityError,
					Step: "flow", NodeID: nodeID, Field: mapping.Source.Field,
					Path:    path + ".source.field",
					Message: fmt.Sprintf("父流程输入来源字段 %s 不存在或已停用", mapping.Source.Field),
				})
			}
		}
	}
	for mappingIndex, mapping := range config.OutputMapping {
		path := fmt.Sprintf(
			"flow_json[%d].nodeProperty.subflowConfig.outputMapping[%d]",
			index, mappingIndex,
		)
		if field, exists := targetFields[mapping.Source]; !exists ||
			field.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule: "subflow.output_source_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: mapping.Source,
				Path:    path + ".source",
				Message: fmt.Sprintf("子流程输出来源字段 %s 不存在或已停用", mapping.Source),
			})
		}
		if field, exists := sourceFields[mapping.Target]; !exists ||
			field.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule: "subflow.output_target_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: mapping.Target,
				Path:    path + ".target",
				Message: fmt.Sprintf("父流程输出目标字段 %s 不存在或已停用", mapping.Target),
			})
		}
	}
	nodeIDs := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		nodeIDs[flowNodeIDOf(node)] = struct{}{}
	}
	startNodeID := ""
	for _, node := range nodes {
		if flowNodeTypeOf(node) == FlowNodeTypeNumStart {
			startNodeID = flowNodeIDOf(node)
			break
		}
	}
	for _, route := range []struct {
		name string
		id   string
	}{
		{name: "rejectNextNodeId", id: config.RejectRoute},
		{name: "closeNextNodeId", id: config.CloseRoute},
		{name: "timeoutNextNodeId", id: config.TimeoutRoute},
	} {
		if route.id == "" {
			continue
		}
		if _, exists := nodeIDs[route.id]; !exists || route.id == nodeID ||
			route.id == startNodeID {
			issues = append(issues, design.Issue{
				Rule: "subflow.route_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID,
				Path: fmt.Sprintf(
					"flow_json[%d].nodeProperty.subflowConfig.%s",
					index, route.name,
				),
				Message: fmt.Sprintf(
					"子流程失败走向节点 %s 不存在、指向自身或开始节点",
					route.id,
				),
			})
		}
	}
	_ = source
	return issues
}

func collectUpdateNodeIssues(
	db *gorm.DB,
	source *entity.EntityDetail,
	sourceFields map[string]model.EntityField,
	node map[string]any,
	nodeID string,
	prop map[string]any,
	index int,
) []design.Issue {
	issues := make([]design.Issue, 0)
	config, err := flowUpdateActionConfig(prop)
	if err != nil {
		return append(issues, design.Issue{
			Rule: "update.config_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig", index),
			Message: err.Error(),
		})
	}
	target, err := entity.GetEntity(db, config.TargetEntityID)
	if err != nil || target == nil {
		return append(issues, design.Issue{
			Rule: "update.target_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.target_entity_id", index),
			Message: "更新节点目标实体不存在",
		})
	}
	if target.Entity.Status != model.EntityStatusPublished {
		issues = append(issues, design.Issue{
			Rule: "update.target_unpublished", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.target_entity_id", index),
			Message: "更新节点目标实体尚未发布",
		})
	}
	targetFields := make(map[string]model.EntityField, len(target.Fields))
	for _, field := range target.Fields {
		targetFields[field.Field] = field
	}
	for mappingIndex, mapping := range config.Mapping {
		targetField, targetExists := targetFields[mapping.Target]
		if !targetExists {
			issues = append(issues, design.Issue{
				Rule: "update.mapping_target_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: mapping.Target,
				Path: fmt.Sprintf(
					"flow_json[%d].nodeProperty.updateConfig.mapping[%d].target",
					index, mappingIndex,
				),
				Message: fmt.Sprintf("更新映射引用了目标实体不存在字段 %s", mapping.Target),
			})
		} else {
			if targetField.Status != model.FieldStatusEnabled {
				issues = append(issues, design.Issue{
					Rule: "update.mapping_target_disabled", Severity: design.SeverityError,
					Step: "flow", NodeID: nodeID, Field: mapping.Target,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.updateConfig.mapping[%d].target",
						index, mappingIndex,
					),
					Message: fmt.Sprintf("更新映射引用了目标实体停用字段 %s", mapping.Target),
				})
			}
			if entity.IsComputedField(targetField) {
				issues = append(issues, design.Issue{
					Rule: "update.mapping_target_computed", Severity: design.SeverityError,
					Step: "flow", NodeID: nodeID, Field: mapping.Target,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.updateConfig.mapping[%d].target",
						index, mappingIndex,
					),
					Message: fmt.Sprintf("更新映射不能写入目标实体计算字段 %s", mapping.Target),
				})
			}
		}
		if mapping.Source.Kind == "field" {
			sourceField, sourceExists := sourceFields[mapping.Source.Field]
			if !sourceExists {
				issues = append(issues, design.Issue{
					Rule: "update.mapping_source_invalid", Severity: design.SeverityError,
					Step: "flow", NodeID: nodeID, Field: mapping.Source.Field,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.updateConfig.mapping[%d].source.field",
						index, mappingIndex,
					),
					Message: fmt.Sprintf("更新映射引用了来源实体不存在字段 %s", mapping.Source.Field),
				})
			} else if sourceField.Status != model.FieldStatusEnabled {
				issues = append(issues, design.Issue{
					Rule: "update.mapping_source_disabled", Severity: design.SeverityError,
					Step: "flow", NodeID: nodeID, Field: mapping.Source.Field,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.updateConfig.mapping[%d].source.field",
						index, mappingIndex,
					),
					Message: fmt.Sprintf("更新映射引用了来源实体停用字段 %s", mapping.Source.Field),
				})
			}
		}
	}
	recordRef := strings.TrimSpace(config.RecordRef)
	if recordRef == "" {
		recordRef = "current"
	}
	switch {
	case recordRef == "current":
		if config.TargetEntityID != source.Entity.ID {
			issues = append(issues, design.Issue{
				Rule: "update.record_ref_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID,
				Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.record_ref", index),
				Message: "更新其他实体时必须通过记录 ID 或字段定位目标记录",
			})
		}
	case strings.HasPrefix(recordRef, "id:"):
		if id, parseErr := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64); parseErr != nil || id <= 0 {
			issues = append(issues, design.Issue{
				Rule: "update.record_ref_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID,
				Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.record_ref", index),
				Message: "更新节点目标记录 ID 无效",
			})
		}
	case strings.HasPrefix(recordRef, "field:"):
		field := strings.TrimSpace(strings.TrimPrefix(recordRef, "field:"))
		sourceField, exists := sourceFields[field]
		if !exists {
			issues = append(issues, design.Issue{
				Rule: "update.record_ref_invalid", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: field,
				Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.record_ref", index),
				Message: "更新节点目标记录定位字段不存在",
			})
		} else if sourceField.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule: "update.record_ref_disabled", Severity: design.SeverityError,
				Step: "flow", NodeID: nodeID, Field: field,
				Path:    fmt.Sprintf("flow_json[%d].nodeProperty.updateConfig.record_ref", index),
				Message: "更新节点目标记录定位字段已停用",
			})
		}
	}
	_ = node
	return issues
}
