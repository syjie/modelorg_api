package workflow

import (
	"fmt"
	"strings"

	"modelorg-api/internal/design"
	"modelorg-api/internal/service/entity"
)

type flowDataNode struct {
	id        string
	index     int
	nodeType  int
	next      []string
	writes    map[string]bool
	reads     map[string]bool
	approvers map[string]bool
}

// collectFlowDataFlowIssues 对必填赋值、先读后写和审批人来源做保守的数据流分析。
func collectFlowDataFlowIssues(
	nodes []map[string]any,
	specs []FormFieldSpec,
	sourceEntityIDs ...int64,
) []design.Issue {
	var sourceEntityID int64
	if len(sourceEntityIDs) > 0 {
		sourceEntityID = sourceEntityIDs[0]
	}
	graph := make(map[string]flowDataNode, len(nodes))
	startIDs := make([]string, 0, 1)
	anyPermissionsDeclared := false
	allSpecFields := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if spec.Field != "" {
			allSpecFields[spec.Field] = true
		}
	}
	for index, raw := range nodes {
		id := flowNodeIDOf(raw)
		if id == "" {
			continue
		}
		nodeType := flowNodeTypeOf(raw)
		property, _ := asMap(raw["nodeProperty"])
		node := flowDataNode{
			id: id, index: index, nodeType: nodeType,
			writes:    editableFlowFields(property),
			reads:     flowReadFields(nodeType, property),
			approvers: flowApproverSourceFields(nodeType, property),
		}
		permissions, _ := asSlice(property["fieldPrems"])
		anyPermissionsDeclared = anyPermissionsDeclared || len(permissions) > 0
		if nodeType == FlowNodeTypeNumStart && len(permissions) == 0 {
			for field := range allSpecFields {
				node.writes[field] = true
			}
		}
		edges := append([]string{}, normalizeNodeToValue(raw["nodeTo"])...)
		for _, key := range []string{"defaultTransitionNodeId", "defaultTargetNodeId", "elseNodeId"} {
			if target := strings.TrimSpace(firstString(property, key)); target != "" {
				edges = append(edges, target)
			}
		}
		edges = append(edges, flowConditionTargets(property)...)
		node.next = uniqueStaticStrings(edges)
		if nodeType == FlowNodeTypeNumUpdate {
			collectCurrentRecordUpdateTargets(property, sourceEntityID, node.writes)
		} else if nodeType == FlowNodeTypeNumExternal ||
			nodeType == FlowNodeTypeNumSubflow {
			collectMappedTargets(property, node.writes)
		}
		graph[id] = node
		if nodeType == FlowNodeTypeNumStart {
			startIDs = append(startIDs, id)
		}
	}
	if len(startIDs) == 0 {
		return nil
	}
	required := make(map[string]bool)
	initialAssigned := make(map[string]bool)
	for _, spec := range specs {
		if spec.Field == "" {
			continue
		}
		if isTruthy(spec.Validate["required"]) || isTruthy(spec.Validate["require"]) {
			required[spec.Field] = true
		}
		source, hasSource := entity.NormalizeDefaultSource(spec.DefaultSource)
		switch {
		case hasSource && source == "":
			for _, key := range []string{"defaultValue", "default_value", "default"} {
				if value, exists := spec.Props[key]; exists && !isEmptyPreviewValue(value) {
					initialAssigned[spec.Field] = true
					break
				}
			}
		case hasSource && source != entity.DefaultSourceFixed:
			initialAssigned[spec.Field] = true
		case hasSource && source == entity.DefaultSourceFixed:
			if value, exists := entity.ResolveFixedDefaultValue(spec.Props); exists &&
				!isEmptyPreviewValue(value) {
				initialAssigned[spec.Field] = true
			}
		}
	}
	issues := make([]design.Issue, 0)
	unassignedPaths := make(map[string]int)
	completedPaths := 0
	var walk func(string, map[string]bool, map[string]bool)
	walk = func(id string, assigned, path map[string]bool) {
		node, exists := graph[id]
		if !exists || path[id] {
			return
		}
		for field := range node.reads {
			if !assigned[field] {
				issues = append(issues, design.Issue{
					Rule:     "flow.field_read_before_assignment",
					Severity: design.SeverityWarning,
					Step:     "flow",
					NodeID:   node.id,
					Field:    field,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.field.%s",
						node.index, field,
					),
					Message: fmt.Sprintf(
						"字段 %s 可能在赋值前被节点 %s 读取", field, node.id,
					),
					Suggestion: "确认发起或前置节点会写入该字段，或调整节点顺序",
				})
			}
		}
		for field := range node.approvers {
			if !assigned[field] {
				issues = append(issues, design.Issue{
					Rule:     "approver.depends_on_unfilled_field",
					Severity: design.SeverityWarning,
					Step:     "flow",
					NodeID:   node.id,
					Field:    field,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.assignee.%s",
						node.index, field,
					),
					Message: fmt.Sprintf(
						"审批人取决于尚未填写的数据 %s", field,
					),
					Suggestion: "确认该字段在进入节点前必有值，或改用固定处理人",
				})
			}
		}
		nextAssigned := cloneBoolMap(assigned)
		for field := range node.writes {
			nextAssigned[field] = true
		}
		if node.nodeType == FlowNodeTypeNumEnd {
			completedPaths++
			for field := range required {
				if !nextAssigned[field] {
					unassignedPaths[field]++
				}
			}
			return
		}
		if len(node.next) == 0 {
			return
		}
		nextPath := cloneBoolMap(path)
		nextPath[id] = true
		for _, target := range node.next {
			walk(target, nextAssigned, nextPath)
		}
	}
	for _, start := range startIDs {
		walk(start, cloneBoolMap(initialAssigned), map[string]bool{})
	}
	if completedPaths == 0 {
		return issues
	}
	if !anyPermissionsDeclared {
		return issues
	}
	for field := range required {
		if unassignedPaths[field] == 0 {
			continue
		}
		issues = append(issues, design.Issue{
			Rule:       "field.required_without_assignment",
			Severity:   design.SeverityError,
			Step:       "flow",
			Field:      field,
			Path:       "flow_json.field." + field + ".required_assignment",
			Message:    fmt.Sprintf("必填字段 %s 存在无法赋值的结束路径", field),
			Suggestion: "在发起或任一可达办理节点开放该字段编辑，或设置合法默认值",
		})
	}
	return issues
}

func editableFlowFields(property map[string]any) map[string]bool {
	result := map[string]bool{}
	permissions, _ := asSlice(property["fieldPrems"])
	for _, raw := range permissions {
		item, _ := asMap(raw)
		field := firstString(item, "fieldId", "field", "field_id")
		permission := strings.ToUpper(firstString(item, "perm", "permission"))
		if field != "" && (permission == "E" || permission == "EDIT") {
			result[field] = true
		}
	}
	return result
}

func flowReadFields(nodeType int, property map[string]any) map[string]bool {
	result := map[string]bool{}
	if nodeType == FlowNodeTypeNumCondition {
		collectReferencedFields(property["groupConditions"], "field", result)
	}
	collectReferencedFields(property, "sourceField", result)
	collectReferencedFields(property, "source_field", result)
	collectReferencedFields(property, "fromField", result)
	collectReferencedFields(property, "from_field", result)
	return result
}

func flowApproverSourceFields(nodeType int, property map[string]any) map[string]bool {
	result := map[string]bool{}
	if nodeType != FlowNodeTypeNumApproval &&
		nodeType != FlowNodeTypeNumHandle &&
		nodeType != FlowNodeTypeNumCC {
		return result
	}
	for _, key := range []string{
		"formMemberFieldIds", "form_member_field_ids",
		"formDeptFieldId", "form_dept_field_id",
		"formDeptFieldIds", "form_dept_field_ids",
		"formRoleFieldIds", "form_role_field_ids",
	} {
		collectReferencedFields(property[key], "", result)
	}
	return result
}

func flowConditionTargets(property map[string]any) []string {
	result := make([]string, 0)
	var visit func(any)
	visit = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, nested := range typed {
				if key == "targetNodeId" || key == "targetNodeKey" {
					if target := strings.TrimSpace(fmt.Sprint(nested)); target != "" && target != "<nil>" {
						result = append(result, target)
					}
				}
				visit(nested)
			}
		case []any:
			for _, item := range typed {
				visit(item)
			}
		}
	}
	visit(property["groupConditions"])
	return result
}

func collectReferencedFields(value any, key string, result map[string]bool) {
	switch typed := value.(type) {
	case string:
		if key == "" && strings.TrimSpace(typed) != "" {
			result[strings.TrimSpace(typed)] = true
		}
	case []any:
		for _, item := range typed {
			collectReferencedFields(item, key, result)
		}
	case []string:
		for _, item := range typed {
			collectReferencedFields(item, key, result)
		}
	case map[string]any:
		for nestedKey, nested := range typed {
			if key != "" && nestedKey == key {
				collectReferencedFields(nested, "", result)
				continue
			}
			if key != "" {
				collectReferencedFields(nested, key, result)
			}
		}
	}
}

func collectMappedTargets(value any, result map[string]bool) {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if key == "targetField" || key == "target_field" ||
				key == "toField" || key == "to_field" {
				if field := strings.TrimSpace(fmt.Sprint(nested)); field != "" && field != "<nil>" {
					result[field] = true
				}
				continue
			}
			collectMappedTargets(nested, result)
		}
	case []any:
		for _, item := range typed {
			collectMappedTargets(item, result)
		}
	}
}

func collectCurrentRecordUpdateTargets(
	property map[string]any,
	sourceEntityID int64,
	result map[string]bool,
) {
	raw, exists := property["updateConfig"]
	if !exists {
		raw = property
	}
	configMap, ok := asMap(raw)
	if !ok || sourceEntityID <= 0 {
		return
	}
	config, err := entity.DecodeAutomationActionConfig(configMap)
	if err != nil || config.TargetEntityID != sourceEntityID {
		return
	}
	recordRef := strings.TrimSpace(config.RecordRef)
	if recordRef != "" && recordRef != "current" {
		return
	}
	for _, mapping := range config.Mapping {
		target := strings.TrimSpace(mapping.Target)
		if target != "" {
			result[target] = true
		}
	}
}

func uniqueStaticStrings(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func cloneBoolMap(source map[string]bool) map[string]bool {
	result := make(map[string]bool, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}
