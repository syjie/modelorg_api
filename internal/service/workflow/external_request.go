package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/external"
)

const (
	maxFlowExternalTimeoutSeconds = 60
	defaultFlowExternalTimeout    = 5
)

type flowExternalResponseMapping struct {
	Source  string
	Target  string
	Missing string
	Default any
}

type flowExternalRequestConfig struct {
	ConnectionID    int64
	OperationID     int64
	TimeoutSecond   int
	RequestMapping  []entity.AutomationActionMapping
	ResponseMapping []flowExternalResponseMapping
	FailureMode     string
	FailureRoute    string
}

func (config flowExternalRequestConfig) failureRoute() string {
	if config.FailureMode == "route" {
		return config.FailureRoute
	}
	return ""
}

type flowExternalResultError struct {
	err error
}

func (failure *flowExternalResultError) Error() string {
	return failure.err.Error()
}

func (failure *flowExternalResultError) Unwrap() error {
	return failure.err
}

func externalResultFailure(err error) error {
	if err == nil {
		return nil
	}
	return &flowExternalResultError{err: err}
}

func isExternalResultFailure(err error) bool {
	var target *flowExternalResultError
	return errors.As(err, &target)
}

func flowExternalRequestActionConfig(
	prop map[string]any,
) (flowExternalRequestConfig, error) {
	raw := firstNonNilValue(
		prop["externalRequestConfig"], prop["external_request_config"],
	)
	configMap, ok := asMap(raw)
	if !ok {
		configMap = prop
	}
	config := flowExternalRequestConfig{
		TimeoutSecond: defaultFlowExternalTimeout,
		FailureMode: strings.ToLower(strings.TrimSpace(firstString(
			configMap, "failureMode", "failure_mode", "onFailureMode",
		))),
		FailureRoute: strings.TrimSpace(firstString(
			configMap, "failureNextNodeId", "failure_next_node_id", "onFailure",
		)),
	}
	if config.FailureMode == "" {
		config.FailureMode = "pause"
	}
	if config.FailureMode != "pause" && config.FailureMode != "route" {
		return config, fmt.Errorf(
			"%w：外部请求失败处理必须为 pause 或 route", ErrFlowJSONInvalid,
		)
	}
	if config.FailureMode == "route" && config.FailureRoute == "" {
		return config, fmt.Errorf(
			"%w：外部请求失败走向不能为空", ErrFlowJSONInvalid,
		)
	}
	if value, parsed := int64Of(firstNonNilValue(
		configMap["connectionId"], configMap["connection_id"],
	)); parsed {
		config.ConnectionID = value
	}
	if value, parsed := int64Of(firstNonNilValue(
		configMap["operationId"], configMap["operation_id"],
	)); parsed {
		config.OperationID = value
	}
	if config.ConnectionID <= 0 {
		return config, fmt.Errorf(
			"%w：外部请求节点未选择连接", ErrFlowJSONInvalid,
		)
	}
	if config.OperationID <= 0 {
		return config, fmt.Errorf(
			"%w：外部请求节点未选择操作", ErrFlowJSONInvalid,
		)
	}
	if timeoutRaw := firstNonNilValue(
		configMap["timeoutSeconds"], configMap["timeout_seconds"],
	); timeoutRaw != nil {
		timeout, parsed := int64Of(timeoutRaw)
		if !parsed {
			return config, fmt.Errorf(
				"%w：外部请求超时时间格式不正确", ErrFlowJSONInvalid,
			)
		}
		config.TimeoutSecond = int(timeout)
	}
	if config.TimeoutSecond < 1 ||
		config.TimeoutSecond > maxFlowExternalTimeoutSeconds {
		return config, fmt.Errorf(
			"%w：外部请求超时时间必须在 1 到 %d 秒之间",
			ErrFlowJSONInvalid, maxFlowExternalTimeoutSeconds,
		)
	}
	requestRaw := firstNonNilValue(
		configMap["requestMapping"], configMap["request_mapping"],
	)
	if requestRaw == nil {
		return config, fmt.Errorf(
			"%w：外部请求节点至少需要一条请求映射", ErrFlowJSONInvalid,
		)
	}
	requestConfig, err := entity.DecodeAutomationActionConfig(
		map[string]any{"mapping": requestRaw},
	)
	if err != nil {
		return config, fmt.Errorf(
			"%w：外部请求字段映射格式不正确", ErrFlowJSONInvalid,
		)
	}
	config.RequestMapping = requestConfig.Mapping
	if len(config.RequestMapping) == 0 {
		return config, fmt.Errorf(
			"%w：外部请求节点至少需要一条请求映射", ErrFlowJSONInvalid,
		)
	}
	requestTargets := make(map[string]struct{}, len(config.RequestMapping))
	for index := range config.RequestMapping {
		mapping := &config.RequestMapping[index]
		mapping.Target = strings.TrimSpace(mapping.Target)
		mapping.Missing = strings.ToLower(strings.TrimSpace(mapping.Missing))
		if mapping.Missing == "" {
			mapping.Missing = "error"
		}
		if mapping.Target == "" {
			return config, fmt.Errorf(
				"%w：外部请求第 %d 条映射缺少目标字段",
				ErrFlowJSONInvalid, index+1,
			)
		}
		if _, duplicate := requestTargets[mapping.Target]; duplicate {
			return config, fmt.Errorf(
				"%w：外部请求映射目标 %s 重复",
				ErrFlowJSONInvalid, mapping.Target,
			)
		}
		requestTargets[mapping.Target] = struct{}{}
		switch mapping.Source.Kind {
		case "field", "system", "literal":
		default:
			return config, fmt.Errorf(
				"%w：外部请求第 %d 条映射来源不受支持",
				ErrFlowJSONInvalid, index+1,
			)
		}
		switch mapping.Missing {
		case "error", "skip":
		case "default":
			if mapping.Default == nil {
				return config, fmt.Errorf(
					"%w：外部请求第 %d 条映射缺少默认值",
					ErrFlowJSONInvalid, index+1,
				)
			}
		default:
			return config, fmt.Errorf(
				"%w：外部请求第 %d 条映射缺值策略不受支持",
				ErrFlowJSONInvalid, index+1,
			)
		}
	}
	responseRaw := firstNonNilValue(
		configMap["responseMapping"], configMap["response_mapping"],
	)
	if responseRaw != nil {
		items, responseOK := asSlice(responseRaw)
		if !responseOK {
			return config, fmt.Errorf(
				"%w：外部响应映射必须是数组", ErrFlowJSONInvalid,
			)
		}
		responseTargets := make(map[string]struct{}, len(items))
		for index, item := range items {
			mappingMap, mappingOK := asMap(item)
			if !mappingOK {
				return config, fmt.Errorf(
					"%w：外部响应第 %d 条映射格式不正确",
					ErrFlowJSONInvalid, index+1,
				)
			}
			mapping := flowExternalResponseMapping{
				Source: strings.TrimSpace(firstString(mappingMap, "source")),
				Target: strings.TrimSpace(firstString(mappingMap, "target")),
				Missing: strings.ToLower(strings.TrimSpace(firstString(
					mappingMap, "missing",
				))),
				Default: mappingMap["default"],
			}
			if mapping.Missing == "" {
				mapping.Missing = "error"
			}
			if mapping.Source == "" || mapping.Target == "" {
				return config, fmt.Errorf(
					"%w：外部响应第 %d 条映射缺少来源或目标字段",
					ErrFlowJSONInvalid, index+1,
				)
			}
			if _, duplicate := responseTargets[mapping.Target]; duplicate {
				return config, fmt.Errorf(
					"%w：外部响应映射目标 %s 重复",
					ErrFlowJSONInvalid, mapping.Target,
				)
			}
			responseTargets[mapping.Target] = struct{}{}
			switch mapping.Missing {
			case "error", "skip":
			case "default":
				if mapping.Default == nil {
					return config, fmt.Errorf(
						"%w：外部响应第 %d 条映射缺少默认值",
						ErrFlowJSONInvalid, index+1,
					)
				}
			default:
				return config, fmt.Errorf(
					"%w：外部响应第 %d 条映射缺值策略不受支持",
					ErrFlowJSONInvalid, index+1,
				)
			}
			config.ResponseMapping = append(config.ResponseMapping, mapping)
		}
	}
	return config, nil
}

func normalizeFlowExternalRequestConfigValue(raw any) (map[string]any, error) {
	normalized := make(map[string]any)
	if raw == nil {
		return normalized, nil
	}
	configMap, ok := asMap(raw)
	if !ok {
		return nil, fmt.Errorf(
			"%w：外部请求配置必须是对象", ErrFlowJSONInvalid,
		)
	}
	for _, item := range []struct {
		key        string
		candidates []string
	}{
		{"connectionId", []string{"connectionId", "connection_id"}},
		{"operationId", []string{"operationId", "operation_id"}},
		{"timeoutSeconds", []string{"timeoutSeconds", "timeout_seconds"}},
		{
			"failureMode",
			[]string{"failureMode", "failure_mode", "onFailureMode"},
		},
		{
			"failureNextNodeId",
			[]string{
				"failureNextNodeId", "failure_next_node_id", "onFailure",
			},
		},
	} {
		for _, candidate := range item.candidates {
			value, exists := configMap[candidate]
			if !exists || value == nil {
				continue
			}
			normalized[item.key] = value
			break
		}
	}
	if requestRaw := firstNonNilValue(
		configMap["requestMapping"], configMap["request_mapping"],
	); requestRaw != nil {
		normalized["requestMapping"] = sanitizeExternalRequestMappings(
			requestRaw,
		)
	}
	if responseRaw := firstNonNilValue(
		configMap["responseMapping"], configMap["response_mapping"],
	); responseRaw != nil {
		normalized["responseMapping"] = sanitizeExternalResponseMappings(
			responseRaw,
		)
	}
	return normalized, nil
}

func sanitizeExternalRequestMappings(raw any) []any {
	items, ok := asSlice(raw)
	if !ok {
		return []any{}
	}
	cleanedItems := make([]any, 0, len(items))
	for _, item := range items {
		mappingMap, ok := asMap(item)
		if !ok {
			continue
		}
		cleaned := make(map[string]any)
		for _, key := range []string{"target", "type", "missing", "default"} {
			if value, exists := mappingMap[key]; exists {
				cleaned[key] = sanitizeSensitiveFlowNodePropertyValue(value)
			}
		}
		if rawSource, exists := mappingMap["source"]; exists {
			if sourceMap, ok := asMap(rawSource); ok {
				source := make(map[string]any)
				for _, key := range []string{"kind", "field", "name", "value"} {
					if value, exists := sourceMap[key]; exists {
						source[key] = sanitizeSensitiveFlowNodePropertyValue(value)
					}
				}
				cleaned["source"] = source
			}
		}
		cleanedItems = append(cleanedItems, cleaned)
	}
	return cleanedItems
}

func sanitizeExternalResponseMappings(raw any) []any {
	items, ok := asSlice(raw)
	if !ok {
		return []any{}
	}
	cleanedItems := make([]any, 0, len(items))
	for _, item := range items {
		mappingMap, ok := asMap(item)
		if !ok {
			continue
		}
		cleaned := make(map[string]any)
		for _, key := range []string{"source", "target", "missing", "default"} {
			if value, exists := mappingMap[key]; exists {
				cleaned[key] = sanitizeSensitiveFlowNodePropertyValue(value)
			}
		}
		cleanedItems = append(cleanedItems, cleaned)
	}
	return cleanedItems
}

func loadFlowExternalOperation(
	db *gorm.DB,
	config flowExternalRequestConfig,
) (model.ExternalConnection, model.ExternalOperation, error) {
	var connection model.ExternalConnection
	if err := db.First(&connection, config.ConnectionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return connection, model.ExternalOperation{}, fmt.Errorf(
				"外部连接不存在",
			)
		}
		return connection, model.ExternalOperation{}, err
	}
	if !connection.Enabled {
		return connection, model.ExternalOperation{}, fmt.Errorf(
			"外部连接未启用",
		)
	}
	var operation model.ExternalOperation
	if err := db.First(&operation, config.OperationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return connection, operation, fmt.Errorf("外部操作不存在")
		}
		return connection, operation, err
	}
	if operation.ConnectionID != connection.ID {
		return connection, operation, fmt.Errorf(
			"外部操作不属于所选连接",
		)
	}
	if !operation.Enabled {
		return connection, operation, fmt.Errorf("外部操作未启用")
	}
	return connection, operation, nil
}

func collectExternalRequestNodeIssues(
	db *gorm.DB,
	sourceFields map[string]model.EntityField,
	nodes []map[string]any,
	_ map[string]any,
	nodeID string,
	prop map[string]any,
	index int,
) []design.Issue {
	issues := make([]design.Issue, 0)
	config, err := flowExternalRequestActionConfig(prop)
	if err != nil {
		return append(issues, design.Issue{
			Rule: "external.config_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig",
				index,
			),
			Message: err.Error(),
		})
	}
	var connection model.ExternalConnection
	if err := db.First(&connection, config.ConnectionID).Error; err != nil {
		issues = append(issues, design.Issue{
			Rule: "external.connection_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig.connectionId",
				index,
			),
			Message: "外部请求连接不存在",
		})
	} else if !connection.Enabled {
		issues = append(issues, design.Issue{
			Rule: "external.connection_disabled", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig.connectionId",
				index,
			),
			Message: "外部请求连接未启用",
		})
	}
	var operation model.ExternalOperation
	if err := db.First(&operation, config.OperationID).Error; err != nil {
		issues = append(issues, design.Issue{
			Rule: "external.operation_invalid", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig.operationId",
				index,
			),
			Message: "外部请求操作不存在",
		})
	} else if operation.ConnectionID != config.ConnectionID {
		issues = append(issues, design.Issue{
			Rule:     "external.operation_connection_invalid",
			Severity: design.SeverityError,
			Step:     "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig.operationId",
				index,
			),
			Message: "外部请求操作不属于所选连接",
		})
	} else if !operation.Enabled {
		issues = append(issues, design.Issue{
			Rule: "external.operation_disabled", Severity: design.SeverityError,
			Step: "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig.operationId",
				index,
			),
			Message: "外部请求操作未启用",
		})
	}
	for mappingIndex, mapping := range config.RequestMapping {
		if mapping.Source.Kind != "field" {
			continue
		}
		field, exists := sourceFields[mapping.Source.Field]
		if !exists || field.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule:     "external.request_source_invalid",
				Severity: design.SeverityError,
				Step:     "flow", NodeID: nodeID, Field: mapping.Source.Field,
				Path: fmt.Sprintf(
					"flow_json[%d].nodeProperty.externalRequestConfig."+
						"requestMapping[%d].source.field",
					index, mappingIndex,
				),
				Message: fmt.Sprintf(
					"外部请求映射来源字段 %s 不存在或已停用",
					mapping.Source.Field,
				),
			})
		}
	}
	for mappingIndex, mapping := range config.ResponseMapping {
		field, exists := sourceFields[mapping.Target]
		if !exists || field.Status != model.FieldStatusEnabled {
			issues = append(issues, design.Issue{
				Rule:     "external.response_target_invalid",
				Severity: design.SeverityError,
				Step:     "flow", NodeID: nodeID, Field: mapping.Target,
				Path: fmt.Sprintf(
					"flow_json[%d].nodeProperty.externalRequestConfig."+
						"responseMapping[%d].target",
					index, mappingIndex,
				),
				Message: fmt.Sprintf(
					"外部响应映射目标字段 %s 不存在或已停用",
					mapping.Target,
				),
			})
		}
	}
	route := config.failureRoute()
	if route == "" {
		return issues
	}
	nodeIDs := make(map[string]struct{}, len(nodes))
	startNodeID := ""
	for _, node := range nodes {
		id := flowNodeIDOf(node)
		nodeIDs[id] = struct{}{}
		if flowNodeTypeOf(node) == FlowNodeTypeNumStart {
			startNodeID = id
		}
	}
	if _, exists := nodeIDs[route]; !exists ||
		route == nodeID || route == startNodeID {
		issues = append(issues, design.Issue{
			Rule:     "external.failure_route_invalid",
			Severity: design.SeverityError,
			Step:     "flow", NodeID: nodeID,
			Path: fmt.Sprintf(
				"flow_json[%d].nodeProperty.externalRequestConfig."+
					"failureNextNodeId",
				index,
			),
			Message: fmt.Sprintf(
				"外部请求失败走向节点 %s 不存在、指向自身或开始节点",
				route,
			),
		})
	}
	return issues
}

func resolveFlowExternalResponseValues(
	response map[string]any,
	mappings []flowExternalResponseMapping,
) (map[string]any, error) {
	values := make(map[string]any, len(mappings))
	for _, mapping := range mappings {
		value, exists := externalResponseValue(response, mapping.Source)
		if !exists || entity.AutomationValueEmpty(value) {
			switch mapping.Missing {
			case "skip":
				continue
			case "default":
				value = mapping.Default
			default:
				return nil, fmt.Errorf(
					"外部响应缺少字段 %s，不能写入 %s",
					mapping.Source, mapping.Target,
				)
			}
		}
		values[mapping.Target] = value
	}
	return values, nil
}

func externalResponseValue(response map[string]any, path string) (any, bool) {
	if value, exists := response[path]; exists {
		return value, true
	}
	var current any = response
	for _, segment := range strings.Split(path, ".") {
		switch typed := current.(type) {
		case map[string]any:
			value, exists := typed[segment]
			if !exists {
				return nil, false
			}
			current = value
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(typed) {
				return nil, false
			}
			current = typed[index]
		default:
			return nil, false
		}
	}
	return current, true
}

func waitAtExternalRequestNodeTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	_ map[string]any,
) error {
	_, err := flowExternalRequestActionConfig(nodePropertyMap(node))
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
	if execution.Status == model.FlowNodeExecutionStatusCompleted ||
		execution.Status == model.FlowNodeExecutionStatusUncertain ||
		execution.Status == model.FlowNodeExecutionStatusCanceled {
		return nil
	}
	return waitAtNonTaskNodeTx(tx, actor, inst, branch, node)
}

type externalExecutionSpec struct {
	ExecutionID    int64
	Attempt        int
	InstanceID     int64
	BranchID       int64
	Node           FlowNodeDTO
	Config         flowExternalRequestConfig
	Runner         Actor
	Payload        map[string]any
	IdempotencyKey string
}

func processExternalFlowExecution(
	db *gorm.DB,
	executionID int64,
	now time.Time,
) (bool, error) {
	spec, processed, err := claimExternalFlowExecution(db, executionID, now)
	if err != nil || processed || spec == nil {
		return processed, err
	}
	ctx := context.Background()
	cancel := func() {}
	if spec.Config.TimeoutSecond > 0 {
		ctx, cancel = context.WithTimeout(
			ctx, time.Duration(spec.Config.TimeoutSecond)*time.Second,
		)
	}
	statusCode, raw, callErr := external.CallApprovedWithIdempotencyKey(
		ctx, db, spec.Runner.UID,
		spec.Config.ConnectionID, spec.Config.OperationID,
		spec.Payload, spec.IdempotencyKey,
	)
	cancel()
	if callErr != nil {
		if errors.Is(callErr, external.ErrUncertain) {
			if err := finalizeExternalUncertain(
				db, *spec, callErr, now,
			); err != nil {
				return false, err
			}
			return true, nil
		}
		if err := finalizeExternalDefiniteFailure(
			db, *spec, callErr, now,
		); err != nil {
			return false, err
		}
		return true, nil
	}
	if finalizeErr := finalizeExternalSuccess(
		db, *spec, statusCode, raw, now,
	); finalizeErr != nil {
		if isExternalResultFailure(finalizeErr) {
			if err := finalizeExternalDefiniteFailure(
				db, *spec, finalizeErr, now,
			); err != nil {
				return false, err
			}
			return true, nil
		}
		if err := finalizeExternalUncertain(
			db, *spec,
			fmt.Errorf("外部请求已成功，但结果处理失败：%w", finalizeErr),
			now,
		); err != nil {
			return false, err
		}
	}
	return true, nil
}

func claimExternalFlowExecution(
	db *gorm.DB,
	executionID int64,
	now time.Time,
) (*externalExecutionSpec, bool, error) {
	var spec externalExecutionSpec
	processed := false
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, now)
		var candidate model.FlowNodeExecution
		if err := tx.Select("id", "instance_id").
			First(&candidate, executionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		inst, err := lockInstanceByID(tx, candidate.InstanceID)
		if err != nil {
			return err
		}
		if inst.Status != model.FlowInstanceStatusRunning || inst.Paused {
			return nil
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", executionID, inst.ID).
			First(&execution).Error; err != nil {
			return err
		}
		if execution.NodeType != model.FlowNodeTypeExternal {
			return nil
		}
		var branch model.FlowBranch
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", execution.BranchID, inst.ID).
			First(&branch).Error; err != nil {
			return err
		}
		if execution.Status == model.FlowNodeExecutionStatusRunning {
			if execution.LeaseUntil == nil || execution.LeaseUntil.After(now) {
				return nil
			}
			actor, actorErr := flowRuntimeActor(tx, inst)
			if actorErr != nil {
				actor = Actor{
					UID: inst.ApplicantUID, DeptID: inst.ApplicantDeptID,
					IsSuper: true,
				}
			}
			if err := finalizeExternalUncertainTx(
				tx, actor, inst, &branch, FlowNodeDTO{
					NodeKey: execution.NodeKey, Name: execution.NodeKey,
					Type:        model.FlowNodeTypeExternal,
					NodeTypeNum: FlowNodeTypeNumExternal,
				}, &execution,
				fmt.Errorf("外部请求执行租约已过期，结果不确定，请对账后重试"),
				now,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		if execution.Status != model.FlowNodeExecutionStatusPending {
			return nil
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
		if err != nil {
			return err
		}
		node, exists := flowNodeByKey(nodes, execution.NodeKey)
		if !exists || node.Type != model.FlowNodeTypeExternal {
			return fmt.Errorf(
				"%w：外部请求节点 %s 不存在",
				ErrNodeReferenceInvalid, execution.NodeKey,
			)
		}
		config, configErr := flowExternalRequestActionConfig(
			nodePropertyMap(node),
		)
		if configErr != nil {
			if err := pauseExternalExecutionTx(
				tx, Actor{UID: inst.ApplicantUID}, inst, &branch, node,
				&execution, configErr,
				model.FlowNodeExecutionStatusFailed,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		actor, actorErr := flowRuntimeActor(tx, inst)
		if actorErr != nil {
			fallback := Actor{
				UID: inst.ApplicantUID, DeptID: inst.ApplicantDeptID,
				IsSuper: true,
			}
			if err := failExternalBeforeCallTx(
				tx, fallback, inst, &branch, nodes, node,
				&execution, config, actorErr,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		detail, err := entity.GetEntity(tx, inst.EntityID)
		if err != nil {
			fallback := Actor{
				UID: inst.ApplicantUID, DeptID: inst.ApplicantDeptID,
				IsSuper: true,
			}
			if err := failExternalBeforeCallTx(
				tx, fallback, inst, &branch, nodes, node,
				&execution, config, err,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		record, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, inst.RecordID,
			actor.UID, actor.DeptID, actor.IsSuper,
		)
		if err != nil {
			if err := failExternalBeforeCallTx(
				tx, Actor{
					UID: inst.ApplicantUID, DeptID: inst.ApplicantDeptID,
					IsSuper: true,
				},
				inst, &branch, nodes, node, &execution, config, err,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		payload, _, mapErr := entity.ResolveAutomationMappingsForFields(
			entity.AutomationActionConfig{Mapping: config.RequestMapping},
			record,
			entity.AutomationIdentity{
				UID: actor.UID, DeptID: actor.DeptID, IsSuper: actor.IsSuper,
			},
			detail.Fields,
		)
		if mapErr != nil {
			if err := handleExternalDefiniteFailureTx(
				tx, actor, inst, &branch, nodes, node, &execution,
				config, record, mapErr,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		if _, _, operationErr := loadFlowExternalOperation(tx, config); operationErr != nil {
			if err := handleExternalDefiniteFailureTx(
				tx, actor, inst, &branch, nodes, node, &execution,
				config, record, operationErr,
			); err != nil {
				return err
			}
			processed = true
			return nil
		}
		leaseUntil := now.Add(
			time.Duration(config.TimeoutSecond+30) * time.Second,
		)
		oldStatus := execution.Status
		oldAttempts := execution.Attempts
		oldLease := execution.LeaseUntil
		oldError := execution.ErrorSummary
		oldFinish := execution.FinishTime
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).Updates(map[string]any{
			"status":        model.FlowNodeExecutionStatusRunning,
			"attempts":      gorm.Expr("attempts + 1"),
			"lease_until":   leaseUntil,
			"error_summary": "",
			"finish_time":   nil,
			"update_time":   now,
		}).Error; err != nil {
			return err
		}
		execution.Status = model.FlowNodeExecutionStatusRunning
		execution.Attempts++
		execution.LeaseUntil = &leaseUntil
		execution.ErrorSummary = ""
		execution.FinishTime = nil
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			actor.UID,
			[]fieldChange{
				fieldChangeOf("status", oldStatus, execution.Status),
				fieldChangeOf("attempts", oldAttempts, execution.Attempts),
				fieldChangeOf("lease_until", oldLease, leaseUntil),
				fieldChangeOf("error_summary", oldError, ""),
				fieldChangeOf("finish_time", oldFinish, nil),
			},
		); err != nil {
			return err
		}
		spec = externalExecutionSpec{
			ExecutionID:    execution.ID,
			Attempt:        execution.Attempts,
			InstanceID:     inst.ID,
			BranchID:       branch.ID,
			Node:           node,
			Config:         config,
			Runner:         actor,
			Payload:        payload,
			IdempotencyKey: execution.IdempotencyKey,
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &spec, processed, nil
}

func flowNodeByKey(nodes []FlowNodeDTO, nodeKey string) (FlowNodeDTO, bool) {
	for index := range nodes {
		if nodes[index].NodeKey == nodeKey {
			return nodes[index], true
		}
	}
	return FlowNodeDTO{}, false
}

func failExternalBeforeCallTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	nodes []FlowNodeDTO,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	config flowExternalRequestConfig,
	cause error,
) error {
	routeCause := cause
	var record map[string]any
	if config.failureRoute() != "" {
		var recordErr error
		record, recordErr = loadExternalFailureRecordTx(
			tx, inst, actor,
		)
		if recordErr != nil {
			routeCause = fmt.Errorf(
				"%w；失败路由记录读取失败：%v", cause, recordErr,
			)
		}
	}
	return handleExternalDefiniteFailureTx(
		tx, actor, inst, branch, nodes, node, execution,
		config, record, routeCause,
	)
}

func loadExternalFailureRecordTx(
	tx *gorm.DB,
	inst *model.FlowInstance,
	actor Actor,
) (map[string]any, error) {
	if inst == nil || inst.RecordID <= 0 {
		return nil, nil
	}
	detail, err := entity.GetEntity(tx, inst.EntityID)
	if err != nil {
		return nil, err
	}
	return entity.GetRecordForAutomation(
		tx, detail.Entity, detail.Fields, inst.RecordID,
		actor.UID, actor.DeptID, actor.IsSuper,
	)
}

func handleExternalDefiniteFailureTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	nodes []FlowNodeDTO,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	config flowExternalRequestConfig,
	record map[string]any,
	cause error,
) error {
	if route := config.failureRoute(); route != "" {
		if err := validateExternalFailureRouteTx(
			tx, branch, nodes, route,
		); err != nil {
			return pauseExternalExecutionTx(
				tx, actor, inst, branch, node, execution,
				fmt.Errorf("%w；%v", cause, err),
				model.FlowNodeExecutionStatusFailed,
			)
		}
		return completeExternalExecutionTx(
			tx, actor, inst, branch, nodes, node, execution, record,
			fmt.Sprintf("外部请求失败，按配置流转到 %s", route),
			cause.Error(), route,
		)
	}
	return pauseExternalExecutionTx(
		tx, actor, inst, branch, node, execution, cause,
		model.FlowNodeExecutionStatusFailed,
	)
}

func validateExternalFailureRouteTx(
	tx *gorm.DB,
	branch *model.FlowBranch,
	nodes []FlowNodeDTO,
	route string,
) error {
	if branch == nil || branch.ForkBatchID <= 0 || branch.BranchNo <= 0 {
		return nil
	}
	var batch model.FlowForkBatch
	if err := tx.Where(
		"id = ? AND instance_id = ?", branch.ForkBatchID, branch.InstanceID,
	).First(&batch).Error; err != nil {
		return fmt.Errorf("%w：并行批次 %d 不存在", ErrParallelStructureInvalid, branch.ForkBatchID)
	}
	region, err := parallelRegionForFork(nodes, batch.ForkNodeKey)
	if err != nil {
		return err
	}
	branchIndex := branch.BranchNo - 1
	if branchIndex < 0 || branchIndex >= len(region.BranchTargets) {
		return fmt.Errorf(
			"%w：分支 %d 的分支序号 %d 无效",
			ErrParallelStructureInvalid, branch.ID, branch.BranchNo,
		)
	}
	members := region.BranchNodes[branchIndex]
	if _, inside := members[branch.NodeKey]; !inside {
		return nil
	}
	if route == region.Join.NodeKey {
		return nil
	}
	if _, sameBranch := members[route]; sameBranch {
		return nil
	}
	return fmt.Errorf(
		"%w：节点 %s 的失败走向 %s 越出当前并行分支",
		ErrParallelStructureInvalid, branch.NodeKey, route,
	)
}

func finalizeExternalDefiniteFailure(
	db *gorm.DB,
	spec externalExecutionSpec,
	cause error,
	now time.Time,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, now)
		inst, err := lockInstanceByID(tx, spec.InstanceID)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			First(&execution, spec.ExecutionID).Error; err != nil {
			return err
		}
		if execution.Attempts != spec.Attempt ||
			execution.Status != model.FlowNodeExecutionStatusRunning ||
			inst.Status != model.FlowInstanceStatusRunning {
			return nil
		}
		var branch model.FlowBranch
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", spec.BranchID, inst.ID).
			First(&branch).Error; err != nil {
			return err
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
		if err != nil {
			return err
		}
		actor, err := flowRuntimeActor(tx, inst)
		if err != nil {
			actor = spec.Runner
		}
		var record map[string]any
		routeCause := cause
		if spec.Config.failureRoute() != "" {
			var recordErr error
			record, recordErr = loadExternalFailureRecordTx(
				tx, inst, actor,
			)
			if recordErr != nil {
				routeCause = fmt.Errorf(
					"%w；失败路由记录读取失败：%v", cause, recordErr,
				)
			}
		}
		return handleExternalDefiniteFailureTx(
			tx, actor, inst, &branch, nodes, spec.Node, &execution,
			spec.Config, record, routeCause,
		)
	})
}

func finalizeExternalUncertain(
	db *gorm.DB,
	spec externalExecutionSpec,
	cause error,
	now time.Time,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, now)
		inst, err := lockInstanceByID(tx, spec.InstanceID)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			First(&execution, spec.ExecutionID).Error; err != nil {
			return err
		}
		if execution.Attempts != spec.Attempt ||
			execution.Status != model.FlowNodeExecutionStatusRunning {
			return nil
		}
		var branch model.FlowBranch
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", spec.BranchID, inst.ID).
			First(&branch).Error; err != nil {
			return err
		}
		actor, err := flowRuntimeActor(tx, inst)
		if err != nil {
			actor = spec.Runner
		}
		return finalizeExternalUncertainTx(
			tx, actor, inst, &branch, spec.Node, &execution, cause, now,
		)
	})
}

func finalizeExternalUncertainTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	cause error,
	now time.Time,
) error {
	if inst.Status != model.FlowInstanceStatusRunning {
		return markExternalExecutionUncertainTx(
			tx, actor, inst, execution, cause, now,
		)
	}
	return pauseExternalExecutionTx(
		tx, actor, inst, branch, node, execution, cause,
		model.FlowNodeExecutionStatusUncertain,
	)
}

func markExternalExecutionUncertainTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	execution *model.FlowNodeExecution,
	cause error,
	now time.Time,
) error {
	oldStatus := execution.Status
	oldError := execution.ErrorSummary
	oldLease := execution.LeaseUntil
	oldFinish := execution.FinishTime
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"status":        model.FlowNodeExecutionStatusUncertain,
		"error_summary": cause.Error(),
		"lease_until":   nil,
		"finish_time":   now,
		"update_time":   now,
	}).Error; err != nil {
		return err
	}
	execution.Status = model.FlowNodeExecutionStatusUncertain
	execution.ErrorSummary = cause.Error()
	execution.LeaseUntil = nil
	execution.FinishTime = &now
	return auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID,
		actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldStatus, execution.Status),
			fieldChangeOf("error_summary", oldError, execution.ErrorSummary),
			fieldChangeOf("lease_until", oldLease, nil),
			fieldChangeOf("finish_time", oldFinish, now),
		},
	)
}

func pauseExternalExecutionTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	cause error,
	status string,
) error {
	if status == model.FlowNodeExecutionStatusUncertain &&
		execution.Status != model.FlowNodeExecutionStatusUncertain {
		oldStatus := execution.Status
		if err := tx.Model(&model.FlowNodeExecution{}).
			Where("id = ?", execution.ID).
			Updates(map[string]any{
				"status":      model.FlowNodeExecutionStatusUncertain,
				"update_time": apptime.FromDB(tx),
			}).Error; err != nil {
			return err
		}
		execution.Status = model.FlowNodeExecutionStatusUncertain
		if err := auditUpdateTx(
			tx, model.FlowNodeExecution{}.TableName(), execution.ID,
			actor.UID,
			[]fieldChange{
				fieldChangeOf(
					"status", oldStatus,
					model.FlowNodeExecutionStatusUncertain,
				),
			},
		); err != nil {
			return err
		}
	}
	if status == model.FlowNodeExecutionStatusCanceled &&
		execution.Status != model.FlowNodeExecutionStatusCanceled {
		if err := markExternalExecutionUncertainTx(
			tx, actor, inst, execution, cause, apptime.FromDB(tx),
		); err != nil {
			return err
		}
		return nil
	}
	_, _, err := pauseAdvancedNodeTx(
		tx, actor, inst, branch, node, execution, cause,
	)
	return err
}

func finalizeExternalSuccess(
	db *gorm.DB,
	spec externalExecutionSpec,
	statusCode int,
	raw []byte,
	now time.Time,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, now)
		inst, err := lockInstanceByID(tx, spec.InstanceID)
		if err != nil {
			return err
		}
		var execution model.FlowNodeExecution
		if err := tx.Clauses(lockForUpdate()).
			First(&execution, spec.ExecutionID).Error; err != nil {
			return err
		}
		if execution.Attempts != spec.Attempt ||
			execution.Status == model.FlowNodeExecutionStatusCompleted ||
			execution.Status == model.FlowNodeExecutionStatusPending {
			return nil
		}
		if execution.Status != model.FlowNodeExecutionStatusRunning {
			return preserveExternalLateSuccessTx(
				tx, spec.Runner, &execution, statusCode, now,
			)
		}
		if inst.Status != model.FlowInstanceStatusRunning {
			return stopExternalLateSuccessTx(
				tx, spec.Runner, &execution,
				model.FlowNodeExecutionStatusCanceled,
				statusCode, "流程已终止，响应未写回", now,
			)
		}
		var branch model.FlowBranch
		if err := tx.Clauses(lockForUpdate()).
			Where("id = ? AND instance_id = ?", spec.BranchID, inst.ID).
			First(&branch).Error; err != nil {
			return externalResultFailure(err)
		}
		if inst.Paused ||
			(branch.Status != model.FlowBranchStatusActive &&
				branch.Status != model.FlowBranchStatusWaiting) {
			nextStatus := model.FlowNodeExecutionStatusUncertain
			reason := "流程已暂停，响应未写回，需对账确认"
			if branch.Status == model.FlowBranchStatusCanceled ||
				inst.Status != model.FlowInstanceStatusRunning {
				nextStatus = model.FlowNodeExecutionStatusCanceled
				reason = "流程分支已终止，响应未写回"
			}
			return stopExternalLateSuccessTx(
				tx, spec.Runner, &execution, nextStatus,
				statusCode, reason, now,
			)
		}
		actor, err := flowRuntimeActor(tx, inst)
		if err != nil {
			return externalResultFailure(err)
		}
		detail, err := entity.GetEntity(tx, inst.EntityID)
		if err != nil {
			return externalResultFailure(err)
		}
		record, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, inst.RecordID,
			actor.UID, actor.DeptID, actor.IsSuper,
		)
		if err != nil {
			return externalResultFailure(err)
		}
		values := make(map[string]any)
		if len(spec.Config.ResponseMapping) > 0 {
			var response map[string]any
			if err := json.Unmarshal(raw, &response); err != nil {
				return externalResultFailure(
					fmt.Errorf("外部响应不是合法 JSON 对象"),
				)
			}
			values, err = resolveFlowExternalResponseValues(
				response, spec.Config.ResponseMapping,
			)
			if err != nil {
				return externalResultFailure(err)
			}
		}
		if len(values) > 0 {
			if err := entity.UpdateRecordByAutomation(
				tx, detail.Entity, detail.Fields,
				actor.UID, actor.DeptID, actor.IsSuper,
				inst.RecordID, values,
			); err != nil {
				return externalResultFailure(err)
			}
			record, err = entity.GetRecordForAutomation(
				tx, detail.Entity, detail.Fields, inst.RecordID,
				actor.UID, actor.DeptID, actor.IsSuper,
			)
			if err != nil {
				return externalResultFailure(err)
			}
		}
		if err := markExternalExecutionCompletedTx(
			tx, actor, inst, &execution,
			fmt.Sprintf(
				"外部请求成功 HTTP %d，已写回 %d 个字段",
				statusCode, len(values),
			),
			"", now,
		); err != nil {
			return externalResultFailure(err)
		}
		nodes, err := loadInstanceNodesSnapshotTx(tx, inst)
		if err != nil {
			return externalResultFailure(err)
		}
		if err := advanceAdvancedBranchTx(
			tx, actor, inst, nodes, &branch, record,
		); err != nil {
			return externalResultFailure(err)
		}
		return nil
	})
}

func preserveExternalLateSuccessTx(
	tx *gorm.DB,
	actor Actor,
	execution *model.FlowNodeExecution,
	statusCode int,
	now time.Time,
) error {
	summary := fmt.Sprintf(
		"外部请求成功 HTTP %d，流程已终止或进入人工处理，响应未写回",
		statusCode,
	)
	oldSummary := execution.ResultSummary
	oldLease := execution.LeaseUntil
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"result_summary": summary,
		"lease_until":    nil,
		"update_time":    now,
	}).Error; err != nil {
		return err
	}
	execution.ResultSummary = summary
	execution.LeaseUntil = nil
	execution.UpdateTime = now
	return auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID,
		actor.UID,
		[]fieldChange{
			fieldChangeOf("result_summary", oldSummary, summary),
			fieldChangeOf("lease_until", oldLease, nil),
		},
	)
}

func stopExternalLateSuccessTx(
	tx *gorm.DB,
	actor Actor,
	execution *model.FlowNodeExecution,
	nextStatus string,
	statusCode int,
	reason string,
	now time.Time,
) error {
	summary := fmt.Sprintf(
		"外部请求成功 HTTP %d，%s", statusCode, reason,
	)
	oldStatus := execution.Status
	oldSummary := execution.ResultSummary
	oldError := execution.ErrorSummary
	oldLease := execution.LeaseUntil
	oldFinish := execution.FinishTime
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"status":         nextStatus,
		"result_summary": summary,
		"error_summary":  reason,
		"lease_until":    nil,
		"finish_time":    now,
		"update_time":    now,
	}).Error; err != nil {
		return err
	}
	execution.Status = nextStatus
	execution.ResultSummary = summary
	execution.ErrorSummary = reason
	execution.LeaseUntil = nil
	execution.FinishTime = &now
	execution.UpdateTime = now
	return auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID,
		actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldStatus, nextStatus),
			fieldChangeOf("result_summary", oldSummary, summary),
			fieldChangeOf("error_summary", oldError, reason),
			fieldChangeOf("lease_until", oldLease, nil),
			fieldChangeOf("finish_time", oldFinish, now),
		},
	)
}

func completeExternalExecutionTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	branch *model.FlowBranch,
	nodes []FlowNodeDTO,
	node FlowNodeDTO,
	execution *model.FlowNodeExecution,
	record map[string]any,
	summary string,
	errorSummary string,
	nextRoute string,
) error {
	if err := markExternalExecutionCompletedTx(
		tx, actor, inst, execution, summary, errorSummary, apptime.FromDB(tx),
	); err != nil {
		return err
	}
	if nextRoute == "" {
		return nil
	}
	sorted := SortedNodes(nodes)
	indexByKey := make(map[string]int, len(sorted))
	for index := range sorted {
		indexByKey[sorted[index].NodeKey] = index
	}
	return advanceAdvancedBranchAtKeyTx(
		tx, actor, inst, sorted, indexByKey, branch, record, nextRoute,
	)
}

func markExternalExecutionCompletedTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	execution *model.FlowNodeExecution,
	summary string,
	errorSummary string,
	now time.Time,
) error {
	oldStatus := execution.Status
	oldSummary := execution.ResultSummary
	oldError := execution.ErrorSummary
	oldLease := execution.LeaseUntil
	oldFinish := execution.FinishTime
	if err := tx.Model(&model.FlowNodeExecution{}).
		Where("id = ?", execution.ID).Updates(map[string]any{
		"status":         model.FlowNodeExecutionStatusCompleted,
		"result_summary": summary,
		"error_summary":  errorSummary,
		"lease_until":    nil,
		"finish_time":    now,
		"update_time":    now,
	}).Error; err != nil {
		return err
	}
	execution.Status = model.FlowNodeExecutionStatusCompleted
	execution.ResultSummary = summary
	execution.ErrorSummary = errorSummary
	execution.LeaseUntil = nil
	execution.FinishTime = &now
	return auditUpdateTx(
		tx, model.FlowNodeExecution{}.TableName(), execution.ID,
		actor.UID,
		[]fieldChange{
			fieldChangeOf("status", oldStatus, execution.Status),
			fieldChangeOf("result_summary", oldSummary, summary),
			fieldChangeOf("error_summary", oldError, errorSummary),
			fieldChangeOf("lease_until", oldLease, nil),
			fieldChangeOf("finish_time", oldFinish, now),
		},
	)
}
