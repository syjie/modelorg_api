package workflow

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

const (
	// EntityFlowMissingHidden 表示流程字段对应的实体字段被字段策略隐藏。
	EntityFlowMissingHidden = "hidden_by_field_policy"
	// EntityFlowMissingNoValue 表示流程字段对应的实体字段可见，但样例没有可见值。
	EntityFlowMissingNoValue = "no_visible_value"
	// EntityFlowMissingEntityField 表示流程字段没有同名字段可承接实体样例。
	EntityFlowMissingEntityField = "missing_entity_field"
	// EntityFlowMissingSimulationDenied 表示实体模拟未获允许，不能提供可信可见样例。
	EntityFlowMissingSimulationDenied = "entity_simulation_denied"
	// EntityFlowUnmappedNotInForm 表示实体字段有可见值，但流程表单未使用该字段。
	EntityFlowUnmappedNotInForm = "not_in_flow_form"
)

const (
	// EntityFlowAffectedCondition 表示字段用于条件节点分支判断。
	EntityFlowAffectedCondition = "condition"
	// EntityFlowAffectedFieldPermission 表示字段受节点级字段权限控制。
	EntityFlowAffectedFieldPermission = "field_permission"
)

// EntityFlowSimulationCandidate 是引用实体且当前操作者有权限验证的一项流程。
type EntityFlowSimulationCandidate struct {
	FlowID      int64     `json:"flow_id"`
	Name        string    `json:"name"`
	APIName     string    `json:"api_name"`
	FormMode    string    `json:"form_mode"`
	Status      int       `json:"status"`
	Version     int       `json:"version"`
	Type        int       `json:"type"`
	Description string    `json:"description"`
	UpdateTime  time.Time `json:"update_time"`
}

// EntityFlowSimulationCandidates 是实体可选择的关联流程列表。
type EntityFlowSimulationCandidates struct {
	EntityID int64                           `json:"entity_id"`
	Total    int                             `json:"total"`
	List     []EntityFlowSimulationCandidate `json:"list"`
}

// EntityFlowSimulationMappingInput 复用实体模拟输入，并可指定当前点击的实体字段。
type EntityFlowSimulationMappingInput struct {
	entity.EntitySimulationInput
	Field string `json:"field"`
}

// EntityFlowMappedField 表示一项已从实体可见样例带入流程表单的字段映射。
type EntityFlowMappedField struct {
	EntityField string `json:"entity_field"`
	EntityTitle string `json:"entity_title"`
	FlowField   string `json:"flow_field"`
	FlowTitle   string `json:"flow_title"`
}

// EntityFlowMissingMapping 表示流程字段未能获得实体样例值及其原因。
type EntityFlowMissingMapping struct {
	FlowField   string `json:"flow_field"`
	FlowTitle   string `json:"flow_title"`
	EntityField string `json:"entity_field,omitempty"`
	Reason      string `json:"reason"`
	Message     string `json:"message"`
}

// EntityFlowUnmappedField 表示实体可见样例字段未被当前流程表单使用。
type EntityFlowUnmappedField struct {
	EntityField string `json:"entity_field"`
	EntityTitle string `json:"entity_title"`
	Reason      string `json:"reason"`
	Message     string `json:"message"`
}

// EntityFlowAffectedPath 定位受字段影响的流程条件和节点字段权限。
type EntityFlowAffectedPath struct {
	Field         string   `json:"field"`
	Kind          string   `json:"kind"`
	NodeID        string   `json:"node_id"`
	NodeName      string   `json:"node_name"`
	NodeType      string   `json:"node_type"`
	Permissions   []string `json:"permissions,omitempty"`
	BranchTargets []string `json:"branch_targets,omitempty"`
	PathNodeIDs   []string `json:"path_node_ids"`
}

// EntityFlowSimulationMappingResult 是实体样例到流程模拟的只读映射诊断。
type EntityFlowSimulationMappingResult struct {
	EntityID        int64                      `json:"entity_id"`
	FlowID          int64                      `json:"flow_id"`
	FlowName        string                     `json:"flow_name"`
	FlowStatus      int                        `json:"flow_status"`
	FlowVersion     int                        `json:"flow_version"`
	FormMode        string                     `json:"form_mode"`
	Identity        entity.SimulationIdentity  `json:"identity"`
	FixedTime       string                     `json:"fixed_time"`
	FocusField      string                     `json:"focus_field,omitempty"`
	EntityAllowed   bool                       `json:"entity_allowed"`
	FormData        map[string]any             `json:"form_data"`
	MappedFields    []EntityFlowMappedField    `json:"mapped_fields"`
	MissingMappings []EntityFlowMissingMapping `json:"missing_mappings"`
	UnmappedFields  []EntityFlowUnmappedField  `json:"unmapped_entity_fields"`
	AffectedPaths   []EntityFlowAffectedPath   `json:"affected_paths"`
	PreviewOnly     bool                       `json:"preview_only"`
}

type entityFlowMappingData struct {
	formData       map[string]any
	mapped         []EntityFlowMappedField
	missing        []EntityFlowMissingMapping
	unmapped       []EntityFlowUnmappedField
	missingByField map[string]bool
}

// ListEntityFlowSimulationCandidates 返回引用该实体的流程；普通用户只看到运行态已授权的已发布流程。
func ListEntityFlowSimulationCandidates(
	db *gorm.DB,
	actor Actor,
	entityID int64,
) (*EntityFlowSimulationCandidates, error) {
	allowedIDs, restricted, err := system.RuntimeFlowAccessIDs(
		db, system.Actor{UID: actor.UID, IsSuper: actor.IsSuper},
	)
	if err != nil {
		return nil, err
	}
	if restricted && len(allowedIDs) == 0 {
		return &EntityFlowSimulationCandidates{
			EntityID: entityID, Total: 0, List: []EntityFlowSimulationCandidate{},
		}, nil
	}
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if restricted && detail.Entity.Status != model.EntityStatusPublished {
		return &EntityFlowSimulationCandidates{
			EntityID: entityID, Total: 0, List: []EntityFlowSimulationCandidate{},
		}, nil
	}
	query := db.Where("entity_id = ?", entityID)
	if restricted {
		query = query.Where("id IN ? AND status = ?", allowedIDs, model.FlowStatusPublished)
	}
	var definitions []model.FlowDefinition
	if err := query.
		Select(
			"id", "name", "api_name", "form_mode", "entity_id", "status",
			"version", "type", "description", "update_time",
		).
		Order("update_time DESC, id DESC").
		Find(&definitions).Error; err != nil {
		return nil, err
	}
	list := make([]EntityFlowSimulationCandidate, 0, len(definitions))
	for _, definition := range definitions {
		list = append(list, EntityFlowSimulationCandidate{
			FlowID:      definition.ID,
			Name:        definition.Name,
			APIName:     definition.APIName,
			FormMode:    definition.FormMode,
			Status:      definition.Status,
			Version:     definition.Version,
			Type:        definition.Type,
			Description: definition.Description,
			UpdateTime:  definition.UpdateTime,
		})
	}
	return &EntityFlowSimulationCandidates{
		EntityID: entityID, Total: len(list), List: list,
	}, nil
}

// MapEntitySimulationToFlow 将实体只读模拟中的可见样例映射为流程模拟表单并诊断受影响路径。
func MapEntitySimulationToFlow(
	db *gorm.DB,
	actor Actor,
	entityID int64,
	flowID int64,
	input EntityFlowSimulationMappingInput,
) (*EntityFlowSimulationMappingResult, error) {
	if !actor.IsSuper {
		if err := system.CheckRuntimeFlowAccess(
			db, system.Actor{UID: actor.UID, IsSuper: actor.IsSuper}, flowID,
		); err != nil {
			return nil, err
		}
	}
	definition, err := loadDefinitionByID(db, flowID)
	if err != nil {
		return nil, err
	}
	if definition.EntityID != entityID {
		return nil, fmt.Errorf("流程 %d 未引用实体 %d", flowID, entityID)
	}
	simulation, err := entity.SimulateEntity(
		db,
		entity.SimulationActor{UID: actor.UID, DeptID: actor.DeptID, IsSuper: actor.IsSuper},
		entityID,
		input.EntitySimulationInput,
	)
	if err != nil {
		return nil, err
	}
	detail, err := GetDefinitionDetail(db, flowID)
	if err != nil {
		return nil, err
	}
	focusField := strings.TrimSpace(input.Field)
	data, err := buildEntityFlowMappingData(detail.FormJSON, simulation, focusField)
	if err != nil {
		return nil, err
	}
	affectedFields := make(map[string]bool)
	if focusField != "" {
		affectedFields[focusField] = true
	}
	for field := range data.missingByField {
		affectedFields[field] = true
	}
	result := &EntityFlowSimulationMappingResult{
		EntityID:        entityID,
		FlowID:          flowID,
		FlowName:        definition.Name,
		FlowStatus:      definition.Status,
		FlowVersion:     definition.Version,
		FormMode:        definition.FormMode,
		Identity:        simulation.Identity,
		FixedTime:       simulation.FixedTime,
		FocusField:      focusField,
		EntityAllowed:   simulation.Allowed,
		FormData:        data.formData,
		MappedFields:    data.mapped,
		MissingMappings: data.missing,
		UnmappedFields:  data.unmapped,
		PreviewOnly:     true,
	}
	result.AffectedPaths, err = entityFlowAffectedPaths(detail.FlowJSON, affectedFields)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func buildEntityFlowMappingData(
	form any,
	simulation *entity.EntitySimulationResult,
	focusField string,
) (*entityFlowMappingData, error) {
	specs, _, err := collectFormFields(form)
	if err != nil {
		return nil, err
	}
	entityFields := make(map[string]entity.SimulationField, len(simulation.Fields))
	entityOrder := make([]string, 0, len(simulation.Fields))
	for _, field := range simulation.Fields {
		entityFields[field.Field] = field
		entityOrder = append(entityOrder, field.Field)
	}
	if focusField != "" {
		if _, exists := entityFields[focusField]; !exists {
			return nil, entity.ErrFieldNotFound
		}
	}
	formFields := make(map[string]bool, len(specs))
	data := &entityFlowMappingData{
		formData:       map[string]any{},
		mapped:         []EntityFlowMappedField{},
		missing:        []EntityFlowMissingMapping{},
		unmapped:       []EntityFlowUnmappedField{},
		missingByField: map[string]bool{},
	}
	for _, spec := range specs {
		if systemFlowFields[spec.Field] {
			continue
		}
		formFields[spec.Field] = true
		field, exists := entityFields[spec.Field]
		if !exists {
			data.addMissing(EntityFlowMissingMapping{
				FlowField: spec.Field, FlowTitle: spec.Title,
				Reason:  EntityFlowMissingEntityField,
				Message: "流程字段没有同名字段承接实体可见样例",
			})
			continue
		}
		if !simulation.Allowed {
			data.addMissing(EntityFlowMissingMapping{
				FlowField: spec.Field, FlowTitle: spec.Title,
				EntityField: field.Field,
				Reason:      EntityFlowMissingSimulationDenied,
				Message:     "实体模拟未获允许，无法提供可信的可见样例",
			})
			continue
		}
		if !field.Visible {
			data.addMissing(EntityFlowMissingMapping{
				FlowField: spec.Field, FlowTitle: spec.Title,
				EntityField: field.Field,
				Reason:      EntityFlowMissingHidden,
				Message:     "实体字段受字段策略保护，未将样例带入流程模拟",
			})
			continue
		}
		value, hasValue := entitySimulationVisibleValue(field)
		if !hasValue {
			data.addMissing(EntityFlowMissingMapping{
				FlowField: spec.Field, FlowTitle: spec.Title,
				EntityField: field.Field,
				Reason:      EntityFlowMissingNoValue,
				Message:     "实体字段可见，但当前样例没有可供流程模拟的值",
			})
			continue
		}
		data.formData[spec.Field] = value
		data.mapped = append(data.mapped, EntityFlowMappedField{
			EntityField: field.Field, EntityTitle: field.Title,
			FlowField: spec.Field, FlowTitle: spec.Title,
		})
	}
	for _, fieldName := range entityOrder {
		field := entityFields[fieldName]
		if formFields[fieldName] || !field.Visible {
			continue
		}
		if _, hasValue := entitySimulationVisibleValue(field); !hasValue {
			continue
		}
		data.unmapped = append(data.unmapped, EntityFlowUnmappedField{
			EntityField: field.Field, EntityTitle: field.Title,
			Reason:  EntityFlowUnmappedNotInForm,
			Message: "实体字段有可见样例，但当前流程表单未配置同名字段",
		})
	}
	return data, nil
}

func (data *entityFlowMappingData) addMissing(item EntityFlowMissingMapping) {
	data.missing = append(data.missing, item)
	data.missingByField[item.FlowField] = true
}

func entitySimulationVisibleValue(field entity.SimulationField) (any, bool) {
	if !field.Visible {
		return nil, false
	}
	if field.Final != nil {
		return field.Final, true
	}
	if field.HasInput && field.Input != nil {
		return field.Input, true
	}
	return nil, false
}

func entityFlowAffectedPaths(
	flowJSON []map[string]any,
	fields map[string]bool,
) ([]EntityFlowAffectedPath, error) {
	if len(fields) == 0 {
		return []EntityFlowAffectedPath{}, nil
	}
	nodes, err := normalizeFlowJSON(flowJSON)
	if err != nil {
		return nil, err
	}
	adjacency := entityFlowAdjacency(nodes)
	result := make([]EntityFlowAffectedPath, 0)
	for _, node := range nodes {
		nodeID := flowNodeIDOf(node)
		if nodeID == "" {
			continue
		}
		nodeType := nodeTypeStringFromNum(flowNodeTypeOf(node))
		nodeName := firstString(node, "nodeName", "name")
		property := flowNodePropertyOf(node)
		conditionFields := entityFlowConditionFields(property)
		if len(conditionFields) > 0 {
			targets := flowNodeOutgoingTargets(node)
			for _, field := range conditionFields {
				if !fields[field] {
					continue
				}
				result = append(result, EntityFlowAffectedPath{
					Field: field, Kind: EntityFlowAffectedCondition,
					NodeID: nodeID, NodeName: nodeName, NodeType: nodeType,
					BranchTargets: append([]string{}, targets...),
					PathNodeIDs:   entityFlowPathFromStart(nodes, adjacency, nodeID),
				})
			}
		}
		for _, permission := range entityFlowFieldPermissions(property) {
			if !fields[permission.field] {
				continue
			}
			result = append(result, EntityFlowAffectedPath{
				Field: permission.field, Kind: EntityFlowAffectedFieldPermission,
				NodeID: nodeID, NodeName: nodeName, NodeType: nodeType,
				Permissions: append([]string{}, permission.permissions...),
				PathNodeIDs: entityFlowPathFromStart(nodes, adjacency, nodeID),
			})
		}
	}
	return result, nil
}

func entityFlowConditionFields(property map[string]any) []string {
	seen := map[string]bool{}
	fields := make([]string, 0)
	addList := func(raw any) {
		for _, item := range normalizeGroupsSafe(raw) {
			field := firstString(item, "field", "key", "columnDbName")
			if field != "" && !seen[field] {
				seen[field] = true
				fields = append(fields, field)
			}
		}
	}
	for _, group := range normalizeGroupsSafe(property["groupConditions"]) {
		addList(group["conditionList"])
	}
	addList(property["conditionList"])
	for _, key := range []string{"condition_json", "condition"} {
		if condition, ok := asMap(property[key]); ok {
			field := firstString(condition, "field", "key", "columnDbName")
			if field != "" && !seen[field] {
				seen[field] = true
				fields = append(fields, field)
			}
		}
	}
	sort.Strings(fields)
	return fields
}

type entityFlowFieldPermission struct {
	field       string
	permissions []string
}

func entityFlowFieldPermissions(property map[string]any) []entityFlowFieldPermission {
	byField := map[string]map[string]bool{}
	for _, item := range normalizeGroupsSafe(property["fieldPrems"]) {
		field := firstString(item, "fieldId", "field_id", "field")
		if field == "" {
			continue
		}
		if byField[field] == nil {
			byField[field] = map[string]bool{}
		}
		if permission := firstString(item, "perm", "permission"); permission != "" {
			byField[field][permission] = true
		}
	}
	fields := make([]string, 0, len(byField))
	for field := range byField {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	result := make([]entityFlowFieldPermission, 0, len(fields))
	for _, field := range fields {
		permissions := make([]string, 0, len(byField[field]))
		for permission := range byField[field] {
			permissions = append(permissions, permission)
		}
		sort.Strings(permissions)
		result = append(result, entityFlowFieldPermission{
			field: field, permissions: permissions,
		})
	}
	return result
}

func entityFlowAdjacency(nodes []map[string]any) map[string][]string {
	adjacency := make(map[string][]string, len(nodes))
	for _, node := range nodes {
		nodeID := flowNodeIDOf(node)
		if nodeID == "" {
			continue
		}
		adjacency[nodeID] = flowNodeOutgoingTargets(node)
	}
	return adjacency
}

func entityFlowPathFromStart(
	nodes []map[string]any,
	adjacency map[string][]string,
	target string,
) []string {
	start := ""
	for _, node := range nodes {
		if flowNodeTypeOf(node) == FlowNodeTypeNumStart {
			start = flowNodeIDOf(node)
			break
		}
	}
	if start == "" || target == "" {
		return []string{}
	}
	queue := []string{start}
	parent := map[string]string{start: ""}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current == target {
			path := make([]string, 0)
			for nodeID := target; nodeID != ""; nodeID = parent[nodeID] {
				path = append(path, nodeID)
			}
			for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
				path[left], path[right] = path[right], path[left]
			}
			return path
		}
		for _, next := range adjacency[current] {
			if _, visited := parent[next]; visited {
				continue
			}
			parent[next] = current
			queue = append(queue, next)
		}
	}
	return []string{}
}
