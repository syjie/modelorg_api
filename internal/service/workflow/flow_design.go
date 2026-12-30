package workflow

import (
	"fmt"
	"sort"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
)

// 流程设计节点数值类型（与参考项目前端一致）。
const (
	FlowNodeTypeNumStart     = 1
	FlowNodeTypeNumCondition = 3
	FlowNodeTypeNumApproval  = 4
	FlowNodeTypeNumCC        = 6
	FlowNodeTypeNumHandle    = 8
	FlowNodeTypeNumUpdate    = 9
	FlowNodeTypeNumFork      = 10
	FlowNodeTypeNumJoin      = 11
	FlowNodeTypeNumDelay     = 12
	FlowNodeTypeNumSubflow   = 13
	FlowNodeTypeNumExternal  = 14
	FlowNodeTypeNumEnd       = 99
)

var flowNodeTypeNumToName = map[int]string{
	FlowNodeTypeNumStart:     model.FlowNodeTypeStart,
	FlowNodeTypeNumCondition: model.FlowNodeTypeCondition,
	FlowNodeTypeNumApproval:  model.FlowNodeTypeApproval,
	FlowNodeTypeNumCC:        model.FlowNodeTypeCC,
	FlowNodeTypeNumHandle:    model.FlowNodeTypeHandle,
	FlowNodeTypeNumUpdate:    model.FlowNodeTypeUpdate,
	FlowNodeTypeNumFork:      model.FlowNodeTypeFork,
	FlowNodeTypeNumJoin:      model.FlowNodeTypeJoin,
	FlowNodeTypeNumDelay:     model.FlowNodeTypeDelay,
	FlowNodeTypeNumSubflow:   model.FlowNodeTypeSubflow,
	FlowNodeTypeNumExternal:  model.FlowNodeTypeExternal,
	FlowNodeTypeNumEnd:       model.FlowNodeTypeEnd,
}

var flowNodeTypeNameToNum = map[string]int{
	model.FlowNodeTypeStart:     FlowNodeTypeNumStart,
	model.FlowNodeTypeCondition: FlowNodeTypeNumCondition,
	model.FlowNodeTypeApproval:  FlowNodeTypeNumApproval,
	model.FlowNodeTypeCC:        FlowNodeTypeNumCC,
	"copy":                      FlowNodeTypeNumCC,
	"copyer":                    FlowNodeTypeNumCC,
	model.FlowNodeTypeHandle:    FlowNodeTypeNumHandle,
	model.FlowNodeTypeUpdate:    FlowNodeTypeNumUpdate,
	model.FlowNodeTypeFork:      FlowNodeTypeNumFork,
	model.FlowNodeTypeJoin:      FlowNodeTypeNumJoin,
	model.FlowNodeTypeDelay:     FlowNodeTypeNumDelay,
	model.FlowNodeTypeSubflow:   FlowNodeTypeNumSubflow,
	model.FlowNodeTypeExternal:  FlowNodeTypeNumExternal,
	model.FlowNodeTypeEnd:       FlowNodeTypeNumEnd,
}

var conditionOpAliases = map[string]string{
	"eq": "eq", "=": "eq", "equal": "eq",
	"ne": "neq", "neq": "neq", "!=": "neq", "<>": "neq", "not_equal": "neq",
	"gt": "gt", ">": "gt",
	"gte": "gte", ">=": "gte",
	"lt": "lt", "<": "lt",
	"lte": "lte", "<=": "lte",
	"contains": "contains", "包含": "contains",
	"not_contains": "not_contains", "不包含": "not_contains",
	"in": "in", "属于": "in",
	"empty": "empty", "为空": "empty",
	"not_empty": "not_empty", "不为空": "not_empty",
}

func normalizeNodeTypeValue(v any) (int, error) {
	if num, ok := intOf(v); ok {
		return validateNumericNodeType(num)
	}
	if s, ok := stringOf(v); ok {
		if num, ok := intOf(s); ok {
			return validateNumericNodeType(num)
		}
		if num, ok := flowNodeTypeNameToNum[strings.ToLower(s)]; ok {
			return num, nil
		}
	}
	return 0, fmt.Errorf("%w：%v", ErrNodeTypeInvalid, v)
}

func validateNumericNodeType(num int) (int, error) {
	if _, ok := flowNodeTypeNumToName[num]; ok {
		return num, nil
	}
	if num == 2 || num == 5 || num == 7 {
		return 0, fmt.Errorf("%w：nodeType=%d", ErrNodeTypeUnsupported, num)
	}
	return 0, fmt.Errorf("%w：nodeType=%d", ErrNodeTypeInvalid, num)
}

func nodeTypeStringFromNum(num int) string {
	if name, ok := flowNodeTypeNumToName[num]; ok {
		return name
	}
	return ""
}

func nodeTypeNumFromString(typ string) int {
	if num, ok := flowNodeTypeNameToNum[strings.ToLower(strings.TrimSpace(typ))]; ok {
		return num
	}
	return 0
}

func normalizeNodeToValue(v any) []string {
	var items []any
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			items = []any{x}
		}
	case []string:
		items = make([]any, len(x))
		for i := range x {
			items[i] = x[i]
		}
	default:
		items, _ = asSlice(v)
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		s := strings.TrimSpace(fmt.Sprintf("%v", item))
		if s == "" || s == "<nil>" {
			continue
		}
		if _, exists := seen[s]; exists {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func normalizeNodePropertyValue(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	if text, ok := v.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" || text == "null" {
			return map[string]any{}, nil
		}
		var obj map[string]any
		if err := jsoncodec.Unmarshal([]byte(text), &obj); err != nil {
			return nil, fmt.Errorf("%w：nodeProperty 不是合法 JSON 对象", ErrFlowJSONInvalid)
		}
		return obj, nil
	}
	if m, ok := asMap(v); ok {
		return cloneJSONValue(m).(map[string]any), nil
	}
	return nil, fmt.Errorf("%w：nodeProperty 必须是对象", ErrFlowJSONInvalid)
}

func normalizeFlowAssigneeList(v any) ([]map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil, fmt.Errorf("%w：assigneeList 必须是数组", ErrFlowJSONInvalid)
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：assigneeList 项必须是对象", ErrFlowJSONInvalid)
		}
		typ := 1
		if rawType, exists := m["type"]; exists && rawType != nil {
			n, ok := intOf(rawType)
			if !ok || (n != 1 && n != 2 && n != 4) {
				return nil, fmt.Errorf("%w：assigneeList.type 只能是 1/2/4", ErrFlowJSONInvalid)
			}
			typ = n
		}
		target, ok := int64Of(firstNonNil(m["targetId"], m["target_id"], m["id"]))
		if !ok || target <= 0 {
			return nil, fmt.Errorf("%w：assigneeList.targetId 必须是正整数", ErrFlowJSONInvalid)
		}
		normalized := cloneJSONValue(m).(map[string]any)
		normalized["type"] = typ
		normalized["targetId"] = target
		if name := firstString(m, "name", "label", "userName"); name != "" {
			normalized["name"] = name
		}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizeFlowDeptList(v any) ([]map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil, fmt.Errorf("%w：customDepts 必须是数组", ErrFlowJSONInvalid)
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := asMap(item); ok {
			deptID, ok := int64Of(firstNonNil(m["deptId"], m["dept_id"], m["id"], m["targetId"]))
			if !ok || deptID <= 0 {
				return nil, fmt.Errorf("%w：customDepts.deptId 必须是正整数", ErrFlowJSONInvalid)
			}
			normalized := cloneJSONValue(m).(map[string]any)
			normalized["deptId"] = deptID
			if name := firstString(m, "name", "label"); name != "" {
				normalized["name"] = name
			}
			out = append(out, normalized)
			continue
		}
		if deptID, ok := int64Of(item); ok && deptID > 0 {
			out = append(out, map[string]any{"deptId": deptID})
			continue
		}
		return nil, fmt.Errorf("%w：customDepts 项不合法", ErrFlowJSONInvalid)
	}
	return out, nil
}

func normalizeFieldPermissions(v any, nodeTypeNum int) ([]map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil, fmt.Errorf("%w：fieldPrems 必须是数组", ErrFlowJSONInvalid)
	}
	defaultPerm := "R"
	if nodeTypeNum == FlowNodeTypeNumStart {
		defaultPerm = "E"
	}
	out := make([]map[string]any, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：fieldPrems 项必须是对象", ErrFlowJSONInvalid)
		}
		fieldID := firstString(m, "fieldId", "field", "fieldKey")
		if fieldID == "" {
			return nil, fmt.Errorf("%w：fieldPrems.fieldId 不能为空", ErrFlowJSONInvalid)
		}
		if _, exists := seen[fieldID]; exists {
			return nil, fmt.Errorf("%w：fieldPrems 字段 %s 重复", ErrFlowJSONInvalid, fieldID)
		}
		seen[fieldID] = struct{}{}
		perm := strings.ToUpper(firstString(m, "perm"))
		if perm == "" {
			if hidden, ok := boolOf(m["hidden"]); ok && hidden {
				perm = "H"
			} else if editable, ok := boolOf(m["editable"]); ok {
				if editable {
					perm = "E"
				} else {
					perm = "R"
				}
			} else {
				perm = defaultPerm
			}
		}
		if perm != "E" && perm != "R" && perm != "H" {
			return nil, fmt.Errorf("%w：字段 %s 权限只能是 E/R/H", ErrFlowJSONInvalid, fieldID)
		}
		normalized := cloneJSONValue(m).(map[string]any)
		normalized["fieldId"] = fieldID
		normalized["perm"] = perm
		normalized["hidden"] = perm == "H"
		normalized["editable"] = perm == "E"
		allowCreate, hasAllowCreate := boolOf(m["allowCreate"])
		if !hasAllowCreate {
			allowCreate, hasAllowCreate = boolOf(m["allow_create"])
		}
		delete(normalized, "allow_create")
		if hasAllowCreate {
			normalized["allowCreate"] = allowCreate
		} else {
			delete(normalized, "allowCreate")
		}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizeConditionOp(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if op, ok := conditionOpAliases[s]; ok {
		return op, true
	}
	if op, ok := conditionOpAliases[strings.ToLower(s)]; ok {
		return op, true
	}
	return "", false
}

func normalizeConditionList(v any) ([]map[string]any, error) {
	if v == nil {
		return []map[string]any{}, nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil, fmt.Errorf("%w：conditionList 必须是数组", ErrFlowJSONInvalid)
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：conditionList 项必须是对象", ErrFlowJSONInvalid)
		}
		field := firstString(m, "field", "key", "columnDbName")
		if field == "" {
			return nil, fmt.Errorf("%w：条件缺少 field", ErrFlowJSONInvalid)
		}
		opRaw := firstString(m, "op", "optType")
		op, ok := normalizeConditionOp(opRaw)
		if !ok {
			return nil, fmt.Errorf("%w：条件字段 %s 的运算符不合法 (%s)", ErrFlowJSONInvalid, field, opRaw)
		}
		normalized := cloneJSONValue(m).(map[string]any)
		normalized["field"] = field
		normalized["op"] = op
		value := firstNonNil(m["value"], m["zdy1"])
		if value != nil {
			normalized["value"] = cloneJSONValue(value)
		}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizeConditionGroups(v any, nodeTo []string) ([]map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil, fmt.Errorf("%w：groupConditions 必须是数组", ErrFlowJSONInvalid)
	}
	out := make([]map[string]any, 0, len(items))
	for i, item := range items {
		m, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：groupConditions 项必须是对象", ErrFlowJSONInvalid)
		}
		normalized := cloneJSONValue(m).(map[string]any)
		groupID := firstString(m, "groupId", "group_id")
		if groupID == "" {
			groupID = fmt.Sprintf("group_%d", i+1)
		}
		normalized["groupId"] = groupID
		if name := firstString(m, "groupName", "group_name"); name != "" {
			normalized["groupName"] = name
		}
		target := firstString(m, "targetNodeId", "target_node_id")
		if target != "" {
			normalized["targetNodeId"] = target
		}
		if raw, exists := normalized["lineShape"]; exists {
			if raw == nil {
				delete(normalized, "lineShape")
			} else {
				shape, err := normalizeFlowLineShapeValue(raw)
				if err != nil {
					return nil, fmt.Errorf("%w：条件组 %s %v", ErrFlowJSONInvalid, groupID, err)
				}
				normalized["lineShape"] = shape
			}
		}
		weight := 0
		if raw, exists := m["weight"]; exists && raw != nil {
			n, ok := intOf(raw)
			if !ok || n < 0 {
				return nil, fmt.Errorf("%w：条件组 %s 的 weight 必须是非负整数", ErrFlowJSONInvalid, groupID)
			}
			weight = n
		}
		normalized["weight"] = weight
		relation := true
		if raw, exists := m["condRelation"]; exists && raw != nil {
			if b, ok := boolOf(raw); ok {
				relation = b
			} else if s, ok := stringOf(raw); ok {
				switch strings.ToLower(s) {
				case "and", "true":
					relation = true
				case "or", "false":
					relation = false
				default:
					return nil, fmt.Errorf("%w：条件组 %s 的 condRelation 不合法", ErrFlowJSONInvalid, groupID)
				}
			}
		}
		normalized["condRelation"] = relation
		conditions, err := normalizeConditionList(m["conditionList"])
		if err != nil {
			return nil, err
		}
		normalized["conditionList"] = conditions
		out = append(out, normalized)
	}
	_ = nodeTo
	return out, nil
}

func normalizeFlowLineShapeValue(value any) (string, error) {
	shape, ok := stringOf(value)
	if !ok {
		return "", fmt.Errorf("连线形状必须是 curve 或 straight")
	}
	switch strings.TrimSpace(strings.ToLower(shape)) {
	case "curve":
		return "curve", nil
	case "straight":
		return "straight", nil
	default:
		return "", fmt.Errorf("连线形状只能是 curve 或 straight")
	}
}

func normalizeFlowNodeProperty(nodeTypeNum int, prop map[string]any, nodeTo []string) (map[string]any, error) {
	out := sanitizeSensitiveFlowNodePropertyMap(prop)
	for _, key := range []string{"transitionLineShape", "defaultTransitionLineShape"} {
		if raw, exists := out[key]; exists {
			if raw == nil {
				delete(out, key)
				continue
			}
			shape, err := normalizeFlowLineShapeValue(raw)
			if err != nil {
				return nil, fmt.Errorf("%w：%s %v", ErrFlowJSONInvalid, key, err)
			}
			out[key] = shape
		}
	}
	if perms, exists := out["fieldPrems"]; exists {
		normalized, err := normalizeFieldPermissions(perms, nodeTypeNum)
		if err != nil {
			return nil, err
		}
		out["fieldPrems"] = normalized
	}
	switch nodeTypeNum {
	case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
		if raw, exists := out["handlerType"]; exists && raw != nil {
			handlerType, ok := intOf(raw)
			if !ok || (handlerType != 1 && handlerType != 2 && handlerType != 3 && handlerType != 4 && handlerType != 6) {
				return nil, fmt.Errorf("%w：handlerType 只能是 1/2/3/4/6", ErrFlowJSONInvalid)
			}
			out["handlerType"] = handlerType
		}
		if raw, exists := out["deptSourceType"]; exists && raw != nil {
			sourceType, ok := intOf(raw)
			if !ok || sourceType < 1 || sourceType > 4 {
				return nil, fmt.Errorf("%w：deptSourceType 只能是 1/2/3/4", ErrFlowJSONInvalid)
			}
			out["deptSourceType"] = sourceType
		}
		list, err := normalizeFlowAssigneeList(out["assigneeList"])
		if err != nil {
			return nil, err
		}
		legacyList, err := normalizeFlowAssigneeList(out["handlerTagRoleList"])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 && len(legacyList) > 0 {
			list = legacyList
		}
		if len(list) > 0 {
			out["assigneeList"] = list
		} else if _, exists := out["assigneeList"]; exists {
			out["assigneeList"] = []map[string]any{}
		}
		if len(legacyList) > 0 {
			out["handlerTagRoleList"] = legacyList
		}
		depts, err := normalizeFlowDeptList(firstNonNil(out["customDepts"], out["deptList"]))
		if err != nil {
			return nil, err
		}
		if len(depts) == 0 {
			for _, item := range list {
				if typ, _ := intOf(item["type"]); typ == 4 {
					if id, ok := int64Of(item["targetId"]); ok && id > 0 {
						depts = append(depts, map[string]any{"deptId": id, "name": firstString(item, "name")})
					}
				}
			}
		}
		if len(depts) > 0 {
			out["customDepts"] = depts
		}
		if v := firstString(out, "formDeptFieldId", "form_dept_field_id"); v != "" {
			out["formDeptFieldId"] = v
		}
		if raw, exists := out["formMemberFieldIds"]; exists && raw != nil {
			out["formMemberFieldIds"] = normalizeNodeToValue(raw)
		}
		if raw, exists := out["enableCountersign"]; exists && raw != nil {
			b, ok := boolOf(raw)
			if !ok {
				return nil, fmt.Errorf("%w：enableCountersign 必须是布尔值", ErrFlowJSONInvalid)
			}
			out["enableCountersign"] = b
		}
		timeoutRaw, hasTimeout := out["timeoutHours"]
		if !hasTimeout {
			timeoutRaw, hasTimeout = out["timeout_hours"]
		}
		if hasTimeout && timeoutRaw != nil {
			hours, ok := intOf(timeoutRaw)
			if !ok || hours < 0 {
				return nil, fmt.Errorf("%w：timeoutHours 必须是非负整数", ErrFlowJSONInvalid)
			}
			out["timeoutHours"] = hours
			delete(out, "timeout_hours")
		}
		allowRaw := firstNonNil(out["allowReject"], out["allow_reject"])
		if allowRaw != nil {
			b, ok := boolOf(allowRaw)
			if !ok {
				return nil, fmt.Errorf("%w：allowReject 必须是布尔值", ErrFlowJSONInvalid)
			}
			out["allowReject"] = b
			delete(out, "allow_reject")
		}
		if copyers, err := normalizeFlowAssigneeList(out["copyerAssigneeList"]); err != nil {
			return nil, err
		} else if len(copyers) > 0 {
			out["copyerAssigneeList"] = copyers
		}
	case FlowNodeTypeNumCondition:
		groups, err := normalizeConditionGroups(out["groupConditions"], nodeTo)
		if err != nil {
			return nil, err
		}
		if len(groups) == 0 {
			if rawList, exists := out["conditionList"]; exists && rawList != nil {
				conditions, err := normalizeConditionList(rawList)
				if err != nil {
					return nil, err
				}
				if len(conditions) > 0 {
					target := ""
					if len(nodeTo) > 0 {
						target = nodeTo[0]
					}
					groups = []map[string]any{{
						"groupId":       "group_1",
						"weight":        0,
						"condRelation":  true,
						"targetNodeId":  target,
						"conditionList": conditions,
					}}
					if firstString(out, "defaultTransitionNodeId", "elseNodeId", "defaultNodeId") == "" && len(nodeTo) > 1 {
						out["defaultTransitionNodeId"] = nodeTo[1]
					}
				}
			}
		}
		if len(groups) > 0 {
			out["groupConditions"] = groups
		}
		if v := firstString(out, "defaultTransitionNodeId", "elseNodeId", "defaultNodeId"); v != "" {
			out["defaultTransitionNodeId"] = v
		}
	case FlowNodeTypeNumCC:
		// 抄送节点同时兼容 assigneeList 与 copyerAssigneeList。
		for _, key := range []string{"assigneeList", "copyerAssigneeList"} {
			if raw, exists := out[key]; exists && raw != nil {
				list, err := normalizeFlowAssigneeList(raw)
				if err != nil {
					return nil, err
				}
				out[key] = list
			}
		}
	case FlowNodeTypeNumExternal:
		cleaned, err := sanitizeExternalFlowNodeProperty(out)
		if err != nil {
			return nil, err
		}
		out = cleaned
	}
	return out, nil
}

func sanitizeFlowNodeProperty(nodeTypeNum int, prop map[string]any) (map[string]any, error) {
	if prop == nil {
		return nil, nil
	}
	if nodeTypeNum == FlowNodeTypeNumExternal {
		return sanitizeExternalFlowNodeProperty(prop)
	}
	return sanitizeSensitiveFlowNodePropertyMap(prop), nil
}

func sanitizeExternalFlowNodeProperty(prop map[string]any) (map[string]any, error) {
	rawConfig := firstNonNilValue(
		prop["externalRequestConfig"], prop["external_request_config"],
	)
	normalizedConfig, err := normalizeFlowExternalRequestConfigValue(rawConfig)
	if err != nil {
		return nil, err
	}
	cleaned := make(map[string]any)
	for _, key := range []string{
		"fieldPrems", "transitionLineShape", "defaultTransitionLineShape",
	} {
		if value, exists := prop[key]; exists {
			cleaned[key] = sanitizeSensitiveFlowNodePropertyValue(value)
		}
	}
	if rawConfig != nil {
		cleaned["externalRequestConfig"] = normalizedConfig
	}
	return cleaned, nil
}

func sanitizeSensitiveFlowNodePropertyMap(prop map[string]any) map[string]any {
	cleaned := make(map[string]any, len(prop))
	for key, value := range prop {
		if sensitiveFlowNodePropertyKey(key) {
			continue
		}
		cleaned[key] = sanitizeSensitiveFlowNodePropertyValue(value)
	}
	return cleaned
}

func sanitizeSensitiveFlowNodePropertyValue(value any) any {
	switch typed := cloneJSONValue(value).(type) {
	case map[string]any:
		return sanitizeSensitiveFlowNodePropertyMap(typed)
	case []any:
		for index := range typed {
			typed[index] = sanitizeSensitiveFlowNodePropertyValue(typed[index])
		}
		return typed
	case []map[string]any:
		for index := range typed {
			typed[index] = sanitizeSensitiveFlowNodePropertyMap(typed[index])
		}
		return typed
	default:
		return typed
	}
}

func sensitiveFlowNodePropertyKey(key string) bool {
	normalized := strings.NewReplacer(
		"_", "", "-", "", " ", "",
	).Replace(strings.ToLower(strings.TrimSpace(key)))
	for _, marker := range []string{
		"credential", "password", "passwd", "secret", "token",
		"authorization", "apikey",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	switch normalized {
	case "requestbody", "responsebody", "rawbody", "headers", "header", "payload", "body":
		return true
	default:
		return false
	}
}

// normalizeFlowJSON 归一化 flow_json：数字/字符串节点类型、nodeTo、nodeProperty、自动补结束节点。
func normalizeFlowJSON(raw any) ([]map[string]any, error) {
	if raw == nil {
		return []map[string]any{}, nil
	}
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return []map[string]any{}, nil
		}
		var decoded any
		if err := jsoncodec.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, fmt.Errorf("%w：flow_json 不是合法 JSON", ErrFlowJSONInvalid)
		}
		raw = decoded
	}
	var items []any
	switch x := raw.(type) {
	case []any:
		items = x
	case []map[string]any:
		items = make([]any, len(x))
		for i := range x {
			items[i] = x[i]
		}
	case JSONList:
		items = make([]any, len(x))
		for i := range x {
			items[i] = x[i]
		}
	case model.JSONArray:
		items = make([]any, len(x))
		for i := range x {
			items[i] = x[i]
		}
	default:
		return nil, fmt.Errorf("%w：flow_json 必须是数组", ErrFlowJSONInvalid)
	}
	out := make([]map[string]any, 0, len(items)+1)
	ids := make(map[string]struct{}, len(items))
	hasEnd := false
	for index, item := range items {
		rawNode, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：第 %d 个节点不是对象", ErrFlowJSONInvalid, index+1)
		}
		node := sanitizeSensitiveFlowNodePropertyMap(rawNode)
		nodeID := firstString(node, "nodeId", "nodeKey")
		if nodeID == "" {
			return nil, fmt.Errorf("%w：第 %d 个节点缺少 nodeId", ErrFlowJSONInvalid, index+1)
		}
		if len([]rune(nodeID)) > 64 {
			return nil, fmt.Errorf("%w：节点 %s 的 nodeId 超过 64 个字符", ErrFlowJSONInvalid, nodeID)
		}
		if _, exists := ids[nodeID]; exists {
			return nil, fmt.Errorf("%w：%s", ErrNodeKeyDuplicate, nodeID)
		}
		ids[nodeID] = struct{}{}
		node["nodeId"] = nodeID
		nodeTypeNum, err := normalizeNodeTypeValue(firstNonNil(node["nodeType"], node["type"]))
		if err != nil {
			return nil, fmt.Errorf("节点 %s：%w", nodeID, err)
		}
		node["nodeType"] = nodeTypeNum
		name := firstString(node, "nodeName", "name")
		if name == "" {
			name = nodeID
		}
		if len([]rune(name)) > 128 {
			return nil, fmt.Errorf("%w：%s", ErrNodeNameTooLong, nodeID)
		}
		node["nodeName"] = name
		nodeTo := normalizeNodeToValue(node["nodeTo"])
		if len(nodeTo) > 0 {
			node["nodeTo"] = nodeTo
		} else if _, exists := node["nodeTo"]; exists {
			node["nodeTo"] = []string{}
		}
		prop, err := normalizeNodePropertyValue(node["nodeProperty"])
		if err != nil {
			return nil, fmt.Errorf("节点 %s：%w", nodeID, err)
		}
		prop, err = normalizeFlowNodeProperty(nodeTypeNum, prop, nodeTo)
		if err != nil {
			return nil, fmt.Errorf("节点 %s：%w", nodeID, err)
		}
		if len(prop) > 0 {
			node["nodeProperty"] = prop
		} else {
			delete(node, "nodeProperty")
		}
		if nodeTypeNum == FlowNodeTypeNumCondition {
			if targets := conditionGroupTargets(prop); len(targets) > 0 {
				node["nodeTo"] = targets
			}
		}
		if nodeTypeNum == FlowNodeTypeNumEnd {
			hasEnd = true
		}
		out = append(out, node)
	}
	if !hasEnd {
		endID := "end"
		if _, exists := ids[endID]; exists {
			for i := 1; ; i++ {
				candidate := fmt.Sprintf("end_auto_%d", i)
				if _, exists := ids[candidate]; !exists {
					endID = candidate
					break
				}
			}
		}
		out = append(out, map[string]any{
			"nodeId":   endID,
			"nodeType": FlowNodeTypeNumEnd,
			"nodeName": "结束",
		})
		for i := 0; i < len(out)-1; i++ {
			node := out[i]
			nodeTypeNum, _ := intOf(node["nodeType"])
			if nodeTypeNum == FlowNodeTypeNumEnd {
				continue
			}
			if nodeTypeNum == FlowNodeTypeNumCondition {
				prop, _ := asMap(node["nodeProperty"])
				if prop == nil {
					prop = map[string]any{}
				}
				if firstString(prop, "defaultTransitionNodeId") == "" {
					prop["defaultTransitionNodeId"] = endID
					node["nodeProperty"] = prop
					targets := normalizeNodeToValue(node["nodeTo"])
					targets = append(targets, endID)
					node["nodeTo"] = normalizeNodeToValue(targets)
				} else if targets := conditionGroupTargets(prop); len(targets) > 0 {
					node["nodeTo"] = targets
				}
				continue
			}
			if len(normalizeNodeToValue(node["nodeTo"])) == 0 {
				node["nodeTo"] = []string{endID}
			}
		}
	}
	return out, nil
}

func nodeHasFieldReference(fields map[string]string, field string) bool {
	if strings.TrimSpace(field) == "" {
		return false
	}
	if systemFlowFields[field] || field == "submitter" || field == "submitter_dept" || field == "submitter_post" {
		return true
	}
	_, ok := fields[field]
	return ok
}

func normalizeConditionOpValid(op string) bool {
	switch op {
	case "eq", "neq", "gt", "gte", "lt", "lte", "contains", "not_contains", "in", "empty", "not_empty":
		return true
	default:
		return false
	}
}

func conditionValueMissing(value any) bool {
	if value == nil {
		return true
	}
	switch x := value.(type) {
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	case []int64:
		return len(x) == 0
	default:
		return false
	}
}

func validateConditionListItems(fields map[string]string, items []map[string]any, nodeID string, publish bool) error {
	for _, item := range items {
		field := firstString(item, "field", "key", "columnDbName")
		if field == "" && publish {
			return fmt.Errorf("%w：节点 %s 存在未选择字段的条件", ErrNodeConditionInvalid, nodeID)
		}
		if field != "" && !nodeHasFieldReference(fields, field) {
			return fmt.Errorf("%w：节点 %s 条件引用了不存在的字段 %s", ErrFlowJSONInvalid, nodeID, field)
		}
		op := firstString(item, "op")
		if op == "" {
			if publish {
				return fmt.Errorf("%w：节点 %s 存在未配置运算符的条件", ErrNodeConditionInvalid, nodeID)
			}
			continue
		}
		if !normalizeConditionOpValid(op) {
			return fmt.Errorf("%w：节点 %s 条件运算符不合法 (%s)", ErrFlowJSONInvalid, nodeID, op)
		}
		value := firstNonNil(item["value"], item["zdy1"])
		if publish && op != "empty" && op != "not_empty" && conditionValueMissing(value) {
			return fmt.Errorf("%w：节点 %s 条件 %s 缺少比较值", ErrNodeConditionInvalid, nodeID, field)
		}
		if publish && op == "in" {
			if _, ok := asSlice(value); !ok {
				return fmt.Errorf("%w：节点 %s 条件 %s 的 in 值必须是数组", ErrNodeConditionInvalid, nodeID, field)
			}
		}
	}
	return nil
}

func flowNodeIDOf(node map[string]any) string {
	return firstString(node, "nodeId", "node_key")
}

func flowNodeTypeOf(node map[string]any) int {
	typ, _ := intOf(firstNonNil(node["nodeType"], node["type"]))
	return typ
}

func flowNodePropertyOf(node map[string]any) map[string]any {
	prop, _ := asMap(node["nodeProperty"])
	if prop == nil {
		return map[string]any{}
	}
	return prop
}

func flowNodeRef(node map[string]any) FlowValidationNode {
	nodeType := flowNodeTypeOf(node)
	var typ any = nodeType
	if nodeType == 0 {
		typ = firstString(node, "nodeType", "type")
	}
	return FlowValidationNode{
		NodeID:   flowNodeIDOf(node),
		NodeName: firstString(node, "nodeName", "name"),
		NodeType: typ,
	}
}

func flowNodeRefFromDTO(node FlowNodeDTO) FlowValidationNode {
	nodeType := node.NodeTypeNum
	if nodeType == 0 {
		nodeType = nodeTypeNumFromString(node.Type)
	}
	return FlowValidationNode{
		NodeID:   strings.TrimSpace(node.NodeKey),
		NodeName: strings.TrimSpace(node.Name),
		NodeType: nodeType,
	}
}

func flowNodeOutgoingTargets(node map[string]any) []string {
	if flowNodeTypeOf(node) == FlowNodeTypeNumCondition {
		prop := flowNodePropertyOf(node)
		targets := conditionGroupTargets(prop)
		if len(targets) > 0 {
			return targets
		}
	}
	targets := append([]string{}, normalizeNodeToValue(node["nodeTo"])...)
	if flowNodeTypeOf(node) == FlowNodeTypeNumSubflow {
		prop := flowNodePropertyOf(node)
		configMap, _ := asMap(firstNonNilValue(
			prop["subflowConfig"], prop["subflow_config"],
		))
		for _, key := range []string{
			"rejectNextNodeId", "onReject", "reject_next_node_id", "on_reject",
			"closeNextNodeId", "onClose", "close_next_node_id", "on_close",
			"timeoutNextNodeId", "onTimeout", "timeout_next_node_id", "on_timeout",
		} {
			if target := strings.TrimSpace(firstString(configMap, key)); target != "" {
				targets = append(targets, target)
			}
		}
	}
	if flowNodeTypeOf(node) == FlowNodeTypeNumExternal {
		prop := flowNodePropertyOf(node)
		if config, err := flowExternalRequestActionConfig(prop); err == nil {
			if target := config.failureRoute(); target != "" {
				targets = append(targets, target)
			}
		}
	}
	return normalizeNodeToValue(targets)
}

func validateApprovalNodeProperty(
	prop map[string]any,
	fieldTypes map[string]string,
	nodeID string,
	publish bool,
) error {
	handlerType, hasHandlerType := intOf(prop["handlerType"])
	if hasHandlerType {
		switch handlerType {
		case 1, 2, 3, 4, 6:
		default:
			return fmt.Errorf("%w：节点 %s handlerType 不合法", ErrFlowJSONInvalid, nodeID)
		}
	}
	deptSourceType := 1
	if raw, exists := prop["deptSourceType"]; exists && raw != nil {
		n, ok := intOf(raw)
		if !ok || n < 1 || n > 4 {
			return fmt.Errorf("%w：节点 %s deptSourceType 不合法", ErrFlowJSONInvalid, nodeID)
		}
		deptSourceType = n
	}
	if !hasHandlerType {
		if legacy := firstString(prop, "approver_type"); legacy != "" {
			if publish {
				if !validApproverTypes[legacy] {
					return fmt.Errorf("%w：节点 %s approver_type 不合法", ErrNodeApproverTypeInvalid, nodeID)
				}
				if legacy == model.ApproverTypeUser || legacy == model.ApproverTypeRole || legacy == model.ApproverTypeDeptLeader {
					ids := parseIDList(firstNonNil(prop["approver_ids_json"], prop["approver_role_ids"], prop["approver_dept_ids"]))
					if len(ids) == 0 {
						return fmt.Errorf("%w：节点 %s 未配置审批人", ErrNodeApproverRequired, nodeID)
					}
				}
			}
			return nil
		}
		if len(normalizeAssigneeSafe(prop["assigneeList"])) > 0 || len(normalizeAssigneeSafe(prop["handlerTagRoleList"])) > 0 {
			handlerType = 4
			hasHandlerType = true
		}
	}

	if hasHandlerType && handlerType == 2 && deptSourceType == 3 {
		fieldID := firstString(prop, "formDeptFieldId")
		if fieldID != "" {
			if fieldTypes[fieldID] != "department" {
				return fmt.Errorf("%w：节点 %s 引用的表单字段 %s 不是部门控件", ErrFlowJSONInvalid, nodeID, fieldID)
			}
		} else if publish {
			return fmt.Errorf("%w：节点 %s 未选择表单部门字段", ErrNodeApproverRequired, nodeID)
		}
	}
	if hasHandlerType && handlerType == 6 {
		fieldIDs := normalizeNodeToValue(prop["formMemberFieldIds"])
		for _, fieldID := range fieldIDs {
			if fieldTypes[fieldID] != "member" {
				return fmt.Errorf("%w：节点 %s 引用的表单字段 %s 不是人员控件", ErrFlowJSONInvalid, nodeID, fieldID)
			}
		}
		if publish && len(fieldIDs) == 0 {
			return fmt.Errorf("%w：节点 %s 未选择表单人员字段", ErrNodeApproverRequired, nodeID)
		}
	}
	if !publish {
		return nil
	}
	if !hasHandlerType {
		return fmt.Errorf("%w：节点 %s 缺少审批人配置", ErrNodeApproverRequired, nodeID)
	}
	assignees := normalizeAssigneeSafe(prop["assigneeList"])
	if len(assignees) == 0 {
		assignees = normalizeAssigneeSafe(prop["handlerTagRoleList"])
	}
	switch handlerType {
	case 1:
		return nil
	case 2:
		switch deptSourceType {
		case 1, 4:
			return nil
		case 2:
			depts, err := normalizeFlowDeptList(firstNonNil(prop["customDepts"], prop["deptList"]))
			if err != nil {
				return err
			}
			if len(depts) == 0 {
				for _, item := range assignees {
					if typ, _ := intOf(item["type"]); typ == 4 {
						depts = append(depts, item)
					}
				}
			}
			if len(depts) == 0 {
				return fmt.Errorf("%w：节点 %s 未选择指定部门", ErrNodeApproverRequired, nodeID)
			}
		case 3:
			if firstString(prop, "formDeptFieldId") == "" {
				return fmt.Errorf("%w：节点 %s 未选择表单部门字段", ErrNodeApproverRequired, nodeID)
			}
		}
		return nil
	case 3, 4:
		if len(assignees) == 0 {
			return fmt.Errorf("%w：节点 %s 未配置审批人", ErrNodeApproverRequired, nodeID)
		}
		return nil
	case 6:
		if len(normalizeNodeToValue(prop["formMemberFieldIds"])) == 0 {
			return fmt.Errorf("%w：节点 %s 未选择表单人员字段", ErrNodeApproverRequired, nodeID)
		}
		return nil
	default:
		return fmt.Errorf("%w：节点 %s 审批人类型不合法", ErrFlowJSONInvalid, nodeID)
	}
}

func validateCCNodeProperty(prop map[string]any, nodeID string, publish bool) error {
	assignees := normalizeAssigneeSafe(prop["assigneeList"])
	if len(assignees) == 0 {
		assignees = normalizeAssigneeSafe(prop["copyerAssigneeList"])
	}
	if publish && len(assignees) == 0 {
		return fmt.Errorf("%w：节点 %s 未配置抄送对象", ErrNodeApproverRequired, nodeID)
	}
	return nil
}

// validateFlowJSON 校验流程节点保存所需的节点结构、引用、字段权限与条件字段。
func validateFlowJSON(nodes []map[string]any, formFields map[string]string) error {
	return validateFlowJSONWithMode(nodes, formFields, false)
}

// validateFlowJSONForPublish 校验发布态完整流程：条件分支、审批人、可达性与无环。
func validateFlowJSONForPublish(nodes []map[string]any, formFields map[string]string) error {
	return validateFlowJSONWithMode(nodes, formFields, true)
}

func validateFlowJSONWithMode(nodes []map[string]any, formFields map[string]string, publish bool) error {
	if len(nodes) == 0 {
		return fmt.Errorf("%w：流程节点不能为空", ErrFlowJSONInvalid)
	}
	byID := make(map[string]map[string]any, len(nodes))
	startCount, approvalCount, endCount := 0, 0, 0
	for index, node := range nodes {
		id := flowNodeIDOf(node)
		if id == "" {
			return fmt.Errorf("%w：第 %d 个节点缺少 nodeId", ErrFlowJSONInvalid, index+1)
		}
		if _, exists := byID[id]; exists {
			return newFlowValidationError(
				fmt.Errorf("%w：%s", ErrNodeKeyDuplicate, id),
				"duplicate_node",
				flowNodeRef(node),
			)
		}
		nodeTypeVal := firstNonNil(node["nodeType"], node["type"])
		if nodeTypeVal == nil {
			return newFlowValidationError(
				fmt.Errorf("%w：节点 %s 缺少 nodeType", ErrFlowJSONInvalid, id),
				"node_type_invalid",
				flowNodeRef(node),
			)
		}
		typ, err := normalizeNodeTypeValue(nodeTypeVal)
		if err != nil {
			return newFlowValidationError(
				fmt.Errorf("节点 %s：%w", id, err),
				"node_type_invalid",
				flowNodeRef(node),
			)
		}
		byID[id] = node
		switch typ {
		case FlowNodeTypeNumStart:
			startCount++
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
			approvalCount++
		case FlowNodeTypeNumEnd:
			endCount++
		}
	}
	if startCount == 0 {
		return ErrFlowMissingStart
	}
	if startCount > 1 {
		return ErrFlowMultipleStarts
	}
	if publish {
		if approvalCount == 0 {
			return ErrFlowMissingApproval
		}
		if endCount == 0 {
			return ErrFlowMissingEnd
		}
	}
	for _, node := range nodes {
		nodeID := flowNodeIDOf(node)
		nodeType := flowNodeTypeOf(node)
		prop := flowNodePropertyOf(node)
		ref := flowNodeRef(node)
		for _, target := range normalizeNodeToValue(node["nodeTo"]) {
			if _, exists := byID[target]; !exists {
				missing := FlowValidationNode{NodeID: target}
				if targetNode, ok := byID[target]; ok {
					missing = flowNodeRef(targetNode)
				}
				return newFlowValidationError(
					fmt.Errorf("%w：节点 %s 指向不存在的节点 %s", ErrNodeReferenceInvalid, nodeID, target),
					"invalid_edge",
					ref,
					missing,
				)
			}
		}
		if rawPerms, exists := prop["fieldPrems"]; exists && rawPerms != nil {
			items, ok := asSlice(rawPerms)
			if !ok {
				return newFlowValidationError(
					fmt.Errorf("%w：节点 %s fieldPrems 必须是数组", ErrFlowJSONInvalid, nodeID),
					"field_permission",
					ref,
				)
			}
			for _, item := range items {
				perm, ok := asMap(item)
				if !ok {
					return newFlowValidationError(
						fmt.Errorf("%w：节点 %s 字段权限项不合法", ErrFlowJSONInvalid, nodeID),
						"field_permission",
						ref,
					)
				}
				fieldID := firstString(perm, "fieldId", "field", "fieldKey")
				if !nodeHasFieldReference(formFields, fieldID) {
					return newFlowValidationError(
						fmt.Errorf("%w：节点 %s 字段权限引用了不存在的字段 %s", ErrFlowJSONInvalid, nodeID, fieldID),
						"field_permission",
						ref,
					)
				}
				permValue := strings.ToUpper(firstString(perm, "perm"))
				if permValue != "E" && permValue != "R" && permValue != "H" {
					return newFlowValidationError(
						fmt.Errorf("%w：节点 %s 字段 %s 权限不合法", ErrFlowJSONInvalid, nodeID, fieldID),
						"field_permission",
						ref,
					)
				}
			}
		}
		switch nodeType {
		case FlowNodeTypeNumCondition:
			groups, hasGroups := asSlice(prop["groupConditions"])
			if publish && (!hasGroups || len(groups) == 0) {
				return newFlowValidationError(
					fmt.Errorf("%w：条件节点 %s 至少需要一个条件组", ErrNodeConditionInvalid, nodeID),
					"condition_config",
					ref,
				)
			}
			for _, groupRaw := range groups {
				group, ok := asMap(groupRaw)
				if !ok {
					return newFlowValidationError(
						fmt.Errorf("%w：条件节点 %s 的条件组不合法", ErrFlowJSONInvalid, nodeID),
						"condition_config",
						ref,
					)
				}
				target := firstString(group, "targetNodeId")
				if target != "" {
					if _, exists := byID[target]; !exists {
						return newFlowValidationError(
							fmt.Errorf("%w：条件节点 %s 的分支目标 %s 不存在", ErrNodeReferenceInvalid, nodeID, target),
							"invalid_edge",
							ref,
							FlowValidationNode{NodeID: target},
						)
					}
				} else if publish {
					return newFlowValidationError(
						fmt.Errorf("%w：条件节点 %s 存在未配置流转目标的条件组", ErrNodeConditionInvalid, nodeID),
						"condition_config",
						ref,
					)
				}
				if weight, exists := group["weight"]; exists {
					if n, ok := intOf(weight); !ok || n < 0 {
						return newFlowValidationError(
							fmt.Errorf("%w：条件节点 %s 的 weight 必须是非负整数", ErrFlowJSONInvalid, nodeID),
							"condition_config",
							ref,
						)
					}
				}
				conditions, hasConditions := asSlice(group["conditionList"])
				if publish && (!hasConditions || len(conditions) == 0) {
					return newFlowValidationError(
						fmt.Errorf("%w：条件节点 %s 的条件组至少需要一个条件", ErrNodeConditionInvalid, nodeID),
						"condition_config",
						ref,
					)
				}
				if hasConditions {
					normalized := make([]map[string]any, 0, len(conditions))
					for _, item := range conditions {
						m, ok := asMap(item)
						if !ok {
							return newFlowValidationError(
								fmt.Errorf("%w：条件节点 %s 的条件项不合法", ErrFlowJSONInvalid, nodeID),
								"condition_config",
								ref,
							)
						}
						normalized = append(normalized, m)
					}
					if err := validateConditionListItems(formFields, normalized, nodeID, publish); err != nil {
						return newFlowValidationError(err, "condition_config", ref)
					}
				}
			}
			defaultTarget := firstString(prop, "defaultTransitionNodeId")
			if defaultTarget != "" {
				if _, exists := byID[defaultTarget]; !exists {
					return newFlowValidationError(
						fmt.Errorf("%w：条件节点 %s 的默认分支 %s 不存在", ErrNodeReferenceInvalid, nodeID, defaultTarget),
						"invalid_edge",
						ref,
						FlowValidationNode{NodeID: defaultTarget},
					)
				}
			} else if publish {
				return newFlowValidationError(
					fmt.Errorf("%w：条件节点 %s 未配置默认流转目标", ErrNodeConditionInvalid, nodeID),
					"condition_config",
					ref,
				)
			}
			if rawList, exists := prop["conditionList"]; exists && rawList != nil {
				if conditions, ok := asSlice(rawList); ok {
					normalized := make([]map[string]any, 0, len(conditions))
					for _, item := range conditions {
						if m, ok := asMap(item); ok {
							normalized = append(normalized, m)
						}
					}
					if err := validateConditionListItems(formFields, normalized, nodeID, publish); err != nil {
						return newFlowValidationError(err, "condition_config", ref)
					}
				}
			}
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
			if err := validateApprovalNodeProperty(prop, formFields, nodeID, publish); err != nil {
				return newFlowValidationError(err, "approval_config", ref)
			}
		case FlowNodeTypeNumCC:
			if err := validateCCNodeProperty(prop, nodeID, publish); err != nil {
				return newFlowValidationError(err, "approval_config", ref)
			}
		}
	}
	if !publish {
		return nil
	}

	for _, node := range nodes {
		id := flowNodeIDOf(node)
		if flowNodeTypeOf(node) == FlowNodeTypeNumEnd {
			continue
		}
		if len(flowNodeOutgoingTargets(node)) == 0 {
			return newFlowValidationError(
				fmt.Errorf("%w：节点 %s 没有后续节点", ErrFlowJSONInvalid, id),
				"invalid_edge",
				flowNodeRef(node),
			)
		}
	}

	startID := ""
	indexByID := make(map[string]int, len(nodes))
	for i, node := range nodes {
		id := flowNodeIDOf(node)
		indexByID[id] = i
		if flowNodeTypeOf(node) == FlowNodeTypeNumStart {
			startID = id
		}
	}
	reachable := make(map[string]bool, len(nodes))
	queue := []string{startID}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if reachable[current] {
			continue
		}
		reachable[current] = true
		idx, exists := indexByID[current]
		if !exists {
			continue
		}
		for _, target := range flowNodeOutgoingTargets(nodes[idx]) {
			if !reachable[target] {
				queue = append(queue, target)
			}
		}
	}
	unreachable := make([]FlowValidationNode, 0)
	unreachableNames := make([]string, 0)
	for _, node := range nodes {
		id := flowNodeIDOf(node)
		if !reachable[id] {
			unreachable = append(unreachable, flowNodeRef(node))
			name := firstString(node, "nodeName", "name")
			if name == "" {
				name = id
			}
			unreachableNames = append(unreachableNames, name)
		}
	}
	if len(unreachable) > 0 {
		return newFlowValidationError(
			fmt.Errorf("%w：存在无法从开始节点到达的节点：%s", ErrFlowJSONInvalid, strings.Join(unreachableNames, "、")),
			"unreachable",
			unreachable...,
		)
	}

	state := make(map[string]int, len(nodes))
	stack := make([]string, 0, len(nodes))
	cyclePath := make([]string, 0)
	var findCycle func(string) bool
	findCycle = func(id string) bool {
		switch state[id] {
		case 1:
			startIndex := 0
			for i, item := range stack {
				if item == id {
					startIndex = i
					break
				}
			}
			cyclePath = append(append([]string{}, stack[startIndex:]...), id)
			return true
		case 2:
			return false
		}
		state[id] = 1
		stack = append(stack, id)
		idx, exists := indexByID[id]
		if exists {
			for _, target := range flowNodeOutgoingTargets(nodes[idx]) {
				if _, ok := indexByID[target]; ok && findCycle(target) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		return false
	}
	for _, node := range nodes {
		if findCycle(flowNodeIDOf(node)) {
			cycleNodes := make([]FlowValidationNode, 0, len(cyclePath))
			labels := make([]string, 0, len(cyclePath))
			for _, id := range cyclePath {
				cycleNode, ok := byID[id]
				if !ok {
					continue
				}
				cycleNodes = append(cycleNodes, flowNodeRef(cycleNode))
				label := firstString(cycleNode, "nodeName", "name")
				if label == "" {
					label = id
				}
				labels = append(labels, label)
			}
			return newFlowValidationError(
				fmt.Errorf("%w：流程存在环路：%s", ErrFlowLoop, strings.Join(labels, " → ")),
				"cycle",
				cycleNodes...,
			)
		}
	}
	if dtoNodes, err := flowNodeDTOsFromFlowJSON(nodes); err == nil {
		if err := validateParallelFlowGraph(dtoNodes); err != nil {
			return newFlowValidationError(err, "parallel_structure", flowNodeRefs(nodes)...)
		}
	}
	return nil
}

func flowNodeRefs(nodes []map[string]any) []FlowValidationNode {
	refs := make([]FlowValidationNode, 0, len(nodes))
	for _, node := range nodes {
		refs = append(refs, flowNodeRef(node))
	}
	return refs
}

func approverConfigFromProperty(prop map[string]any, allowEmpty bool) (string, []int64) {
	if legacy := firstString(prop, "approver_type"); legacy != "" {
		ids := parseIDList(firstNonNil(prop["approver_ids_json"], prop["approver_role_ids"], prop["approver_dept_ids"]))
		return legacy, ids
	}
	handlerType, hasHandlerType := intOf(prop["handlerType"])
	if !hasHandlerType {
		if len(normalizeAssigneeSafe(prop["assigneeList"])) > 0 {
			handlerType = 4
		} else {
			handlerType = 2
		}
	}
	switch handlerType {
	case 1:
		return model.ApproverTypeInitiator, nil
	case 2:
		sourceType := 1
		if n, ok := intOf(prop["deptSourceType"]); ok && n >= 1 && n <= 4 {
			sourceType = n
		}
		if sourceType == 2 {
			if depts, _ := asSlice(prop["customDepts"]); len(depts) > 0 {
				if first, ok := asMap(depts[0]); ok {
					if id, ok := int64Of(firstNonNil(first["deptId"], first["dept_id"], first["id"])); ok && id > 0 {
						return model.ApproverTypeDeptLeader, []int64{id}
					}
				}
			}
			for _, item := range normalizeAssigneeSafe(prop["assigneeList"]) {
				if typ, _ := intOf(item["type"]); typ == 4 {
					if id, ok := int64Of(item["targetId"]); ok && id > 0 {
						return model.ApproverTypeDeptLeader, []int64{id}
					}
				}
			}
			return model.ApproverTypeDeptLeader, nil
		}
		if sourceType == 1 || sourceType == 3 || sourceType == 4 {
			return model.ApproverTypeInitiatorDeptLeader, nil
		}
	case 3, 4:
		list := normalizeAssigneeSafe(prop["assigneeList"])
		if len(list) == 0 {
			list = normalizeAssigneeSafe(prop["handlerTagRoleList"])
		}
		var users, roles, depts []int64
		for _, item := range list {
			target, ok := int64Of(item["targetId"])
			if !ok || target <= 0 {
				continue
			}
			switch typ, _ := intOf(item["type"]); typ {
			case 1:
				users = append(users, target)
			case 2:
				roles = append(roles, target)
			case 4:
				depts = append(depts, target)
			}
		}
		users = uniquePositiveIDs(users)
		roles = uniquePositiveIDs(roles)
		depts = uniquePositiveIDs(depts)
		if len(users) > 0 {
			return model.ApproverTypeUser, users
		}
		if len(roles) > 0 {
			return model.ApproverTypeRole, roles
		}
		if len(depts) > 0 {
			return model.ApproverTypeDeptLeader, []int64{depts[0]}
		}
		return model.ApproverTypeUser, nil
	case 6:
		return model.ApproverTypeUser, nil
	}
	if allowEmpty {
		return model.ApproverTypeUser, nil
	}
	return model.ApproverTypeInitiatorDeptLeader, nil
}

func normalizeAssigneeSafe(v any) []map[string]any {
	if v == nil {
		return nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := asMap(item); ok {
			out = append(out, m)
		}
	}
	return out
}

func conditionListFromProperty(prop map[string]any) []map[string]any {
	groups := normalizeGroupsSafe(prop["groupConditions"])
	sort.SliceStable(groups, func(i, j int) bool {
		wi, _ := intOf(groups[i]["weight"])
		wj, _ := intOf(groups[j]["weight"])
		return wi < wj
	})
	for _, group := range groups {
		if conditions := normalizeAssigneeSafe(group["conditionList"]); len(conditions) > 0 {
			return conditions
		}
	}
	return normalizeAssigneeSafe(prop["conditionList"])
}

func normalizeGroupsSafe(v any) []map[string]any {
	if v == nil {
		return nil
	}
	items, ok := asSlice(v)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := asMap(item); ok {
			out = append(out, m)
		}
	}
	return out
}

func conditionFromMap(item map[string]any) *NodeCondition {
	field := firstString(item, "field", "key", "columnDbName")
	opRaw := firstString(item, "op", "optType")
	op, ok := normalizeConditionOp(opRaw)
	if !ok {
		op = opRaw
	}
	return &NodeCondition{
		Field: field,
		Op:    op,
		Value: firstNonNil(item["value"], item["zdy1"]),
	}
}

func edgeMapFromNode(node map[string]any) map[string]any {
	edge := map[string]any{}
	if to := normalizeNodeToValue(node["nodeTo"]); len(to) > 0 {
		edge["nodeTo"] = to
	}
	for _, key := range []string{"nodeEdgeTypes", "nodeEdgeConfigs", "nodeEndConfig", "nodeFrom"} {
		if v, exists := node[key]; exists {
			edge[key] = cloneJSONValue(v)
		}
	}
	if len(edge) == 0 {
		return nil
	}
	return edge
}

func nodeSettingsFromProperty(prop map[string]any, nodeTypeNum int, nodeTo []string) *NodeSettings {
	settings := NodeSettings{}
	changed := false
	if raw := firstNonNil(prop["timeoutHours"], prop["timeout_hours"]); raw != nil {
		if hours, ok := intOf(raw); ok {
			settings.TimeoutHours = hours
			changed = true
		}
	}
	if raw := firstNonNil(prop["allowReject"], prop["allow_reject"]); raw != nil {
		if b, ok := boolOf(raw); ok {
			settings.AllowReject = &b
			changed = true
		}
	}
	if nodeTypeNum == FlowNodeTypeNumCondition {
		groups := normalizeGroupsSafe(prop["groupConditions"])
		sort.SliceStable(groups, func(i, j int) bool {
			wi, _ := intOf(groups[i]["weight"])
			wj, _ := intOf(groups[j]["weight"])
			return wi < wj
		})
		for _, group := range groups {
			if target := firstString(group, "targetNodeId"); target != "" {
				settings.NextNodeKey = target
				changed = true
				break
			}
		}
		if settings.NextNodeKey == "" && len(nodeTo) > 0 {
			settings.NextNodeKey = nodeTo[0]
			changed = true
		}
		if target := firstString(prop, "defaultTransitionNodeId"); target != "" {
			settings.ElseNodeKey = target
			changed = true
		} else if len(nodeTo) > 1 {
			settings.ElseNodeKey = nodeTo[1]
			changed = true
		}
	} else if len(nodeTo) > 0 {
		settings.NextNodeKey = nodeTo[0]
		changed = true
	}
	if !changed {
		return nil
	}
	return &settings
}

// flowNodeDTOsFromFlowJSON 把设计态 flow_json 转成运行态节点列表。
func flowNodeDTOsFromFlowJSON(nodes []map[string]any) ([]FlowNodeDTO, error) {
	out := make([]FlowNodeDTO, 0, len(nodes))
	for index, node := range nodes {
		nodeID := firstString(node, "nodeId")
		nodeTypeNum, ok := intOf(node["nodeType"])
		if !ok {
			return nil, fmt.Errorf("%w：节点 %s 缺少 nodeType", ErrFlowJSONInvalid, nodeID)
		}
		nodeType := nodeTypeStringFromNum(nodeTypeNum)
		if nodeType == "" {
			return nil, fmt.Errorf("%w：节点 %s nodeType=%d", ErrNodeTypeInvalid, nodeID, nodeTypeNum)
		}
		prop, _ := asMap(node["nodeProperty"])
		prop, _ = normalizeFlowNodeProperty(nodeTypeNum, prop, normalizeNodeToValue(node["nodeTo"]))
		if prop == nil {
			prop = map[string]any{}
		}
		nodeTo := normalizeNodeToValue(node["nodeTo"])
		dto := FlowNodeDTO{
			NodeKey:          nodeID,
			Name:             firstString(node, "nodeName"),
			Type:             nodeType,
			NodeTypeNum:      nodeTypeNum,
			Sort:             index,
			NodePropertyJSON: prop,
			EdgeJSON:         edgeMapFromNode(node),
		}
		if dto.Name == "" {
			dto.Name = nodeID
		}
		switch nodeTypeNum {
		case FlowNodeTypeNumStart:
			// 发起节点无审批人配置。
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
			dto.ApproverType, dto.ApproverIDsJSON = approverConfigFromProperty(prop, true)
		case FlowNodeTypeNumCC:
			ccProp := cloneJSONValue(prop).(map[string]any)
			if _, exists := ccProp["assigneeList"]; !exists {
				if copyers, exists := ccProp["copyerAssigneeList"]; exists {
					ccProp["assigneeList"] = copyers
				}
			}
			dto.ApproverType, dto.ApproverIDsJSON = approverConfigFromProperty(ccProp, true)
		case FlowNodeTypeNumCondition:
			conditions := conditionListFromProperty(prop)
			if len(conditions) > 0 {
				dto.ConditionJSON = conditionFromMap(conditions[0])
			}
			if legacy, ok := asMap(prop["condition_json"]); ok && len(legacy) > 0 {
				dto.ConditionJSON = conditionFromMap(legacy)
			}
		}
		dto.SettingsJSON = nodeSettingsFromProperty(prop, nodeTypeNum, nodeTo)
		out = append(out, dto)
	}
	return out, nil
}

func flowNodePropertyToMap(prop map[string]any) map[string]any {
	if len(prop) == 0 {
		return map[string]any{}
	}
	return cloneJSONValue(prop).(map[string]any)
}

func fillApproverProperties(prop map[string]any, node FlowNodeDTO) {
	nodeTypeNum := node.NodeTypeNum
	if nodeTypeNum <= 0 {
		nodeTypeNum = nodeTypeNumFromString(node.Type)
	}
	applyApproverConfigForOutput(prop, node, nodeTypeNum)
}

func conditionGroupTargets(prop map[string]any) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	groups := normalizeGroupsSafe(prop["groupConditions"])
	sort.SliceStable(groups, func(i, j int) bool {
		wi, _ := intOf(groups[i]["weight"])
		wj, _ := intOf(groups[j]["weight"])
		return wi < wj
	})
	for _, group := range groups {
		add(firstString(group, "targetNodeId"))
	}
	add(firstString(prop, "defaultTransitionNodeId"))
	return out
}

// flowJSONFromNodes 由运行态节点合成设计态 flow_json（旧接口/旧数据兼容）。
func flowJSONFromNodes(nodes []FlowNodeDTO) []map[string]any {
	sorted := SortedNodes(nodes)
	nextByIndex := func(index int) string {
		if index+1 < len(sorted) {
			return sorted[index+1].NodeKey
		}
		return ""
	}
	out := make([]map[string]any, 0, len(sorted)+1)
	hasEnd := false
	for index, node := range sorted {
		nodeTypeNum := node.NodeTypeNum
		if nodeTypeNum <= 0 {
			nodeTypeNum = nodeTypeNumFromString(node.Type)
		}
		if nodeTypeNum <= 0 {
			continue
		}
		prop := flowNodePropertyToMap(node.NodePropertyJSON)
		edge := flowNodePropertyToMap(node.EdgeJSON)
		to := normalizeNodeToValue(firstNonNil(edge["nodeTo"]))
		settings := settingsOf(node)
		fallbackNext := nextByIndex(index)
		if nodeTypeNum == FlowNodeTypeNumFork {
			if len(to) == 0 && strings.TrimSpace(settings.NextNodeKey) != "" {
				to = []string{strings.TrimSpace(settings.NextNodeKey)}
			}
		} else if nodeTypeNum != FlowNodeTypeNumCondition {
			if strings.TrimSpace(settings.NextNodeKey) != "" {
				to = []string{strings.TrimSpace(settings.NextNodeKey)}
			} else if len(to) == 0 && fallbackNext != "" {
				to = []string{fallbackNext}
			}
		} else if len(to) == 0 && len(conditionGroupTargets(prop)) == 0 {
			if settings.NextNodeKey != "" {
				to = append(to, settings.NextNodeKey)
			} else if fallbackNext != "" {
				to = []string{fallbackNext}
			}
		}
		to = normalizeNodeToValue(to)
		dto := map[string]any{
			"nodeId":   node.NodeKey,
			"nodeType": nodeTypeNum,
			"nodeName": node.Name,
		}
		if len(to) > 0 {
			dto["nodeTo"] = to
		}
		for _, key := range []string{"nodeEdgeTypes", "nodeEdgeConfigs", "nodeEndConfig", "nodeFrom"} {
			if v, exists := edge[key]; exists {
				dto[key] = cloneJSONValue(v)
			}
		}
		switch nodeTypeNum {
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle, FlowNodeTypeNumCC:
			applyApproverConfigForOutput(prop, node, nodeTypeNum)
		}
		if nodeTypeNum == FlowNodeTypeNumApproval || nodeTypeNum == FlowNodeTypeNumHandle {
			if settings.TimeoutHours > 0 {
				prop["timeoutHours"] = settings.TimeoutHours
				delete(prop, "timeout_hours")
			}
			if settings.AllowReject != nil {
				prop["allowReject"] = *settings.AllowReject
				delete(prop, "allow_reject")
			}
		}
		if nodeTypeNum == FlowNodeTypeNumCondition {
			edgeBranch := ""
			if len(to) > 0 && settings.NextNodeKey == "" {
				edgeBranch = to[0]
			}
			syncedTargets := flowConditionPropsForOutput(prop, node, settings, edgeBranch, fallbackNext)
			if len(syncedTargets) > 0 {
				to = syncedTargets
			}
			if len(to) > 0 {
				dto["nodeTo"] = to
			} else {
				delete(dto, "nodeTo")
			}
		}
		if len(prop) > 0 {
			dto["nodeProperty"] = prop
		}
		if nodeTypeNum == FlowNodeTypeNumEnd {
			hasEnd = true
		}
		out = append(out, dto)
	}
	if !hasEnd {
		ids := make(map[string]struct{}, len(out))
		for _, node := range out {
			ids[firstString(node, "nodeId")] = struct{}{}
		}
		endID := "end"
		if _, exists := ids[endID]; exists {
			for i := 1; ; i++ {
				candidate := fmt.Sprintf("end_auto_%d", i)
				if _, exists := ids[candidate]; !exists {
					endID = candidate
					break
				}
			}
		}
		for _, node := range out {
			nodeTypeNum, _ := intOf(node["nodeType"])
			if nodeTypeNum == FlowNodeTypeNumEnd {
				continue
			}
			targets := normalizeNodeToValue(node["nodeTo"])
			if nodeTypeNum == FlowNodeTypeNumCondition {
				prop := flowNodePropertyToMap(firstMap(node["nodeProperty"]))
				if firstString(prop, "defaultTransitionNodeId") == "" {
					prop["defaultTransitionNodeId"] = endID
					node["nodeProperty"] = prop
					targets = normalizeNodeToValue(append(targets, endID))
					node["nodeTo"] = targets
				}
				continue
			}
			if len(targets) == 0 {
				node["nodeTo"] = []string{endID}
			}
		}
		out = append(out, map[string]any{"nodeId": endID, "nodeType": FlowNodeTypeNumEnd, "nodeName": "结束"})
	}
	return out
}

func firstMap(v any) map[string]any {
	if m, ok := asMap(v); ok {
		return m
	}
	return map[string]any{}
}

func normalizeConditionOpForOutput(op string) string {
	if normalized, ok := normalizeConditionOp(op); ok {
		return normalized
	}
	return strings.TrimSpace(op)
}

// effectiveFlowJSON 返回流程设计态 flow_json：优先落库值，否则由运行节点合成。
func effectiveFlowJSON(def *model.FlowDefinition, nodes []FlowNodeDTO) []map[string]any {
	if def != nil && def.Type == model.FlowKindNormal {
		if len(def.FlowJSON) > 0 {
			if normalized, err := normalizeFlowJSON(def.FlowJSON); err == nil {
				return normalized
			}
		}
		return []map[string]any{}
	}
	if def != nil && len(def.FlowJSON) > 0 {
		if normalized, err := normalizeFlowJSON(def.FlowJSON); err == nil {
			return normalized
		}
	}
	return normalizeFlowJSONForOutput(flowJSONFromNodes(nodes))
}

func normalizeFlowJSONForOutput(raw []map[string]any) []map[string]any {
	normalized, err := normalizeFlowJSON(raw)
	if err != nil {
		fallback := make([]map[string]any, len(raw))
		for index := range raw {
			fallback[index] = sanitizeSensitiveFlowNodePropertyMap(raw[index])
		}
		return fallback
	}
	return normalized
}

// FlowFieldPermission 节点字段权限的标准输出结构。
type FlowFieldPermission struct {
	FieldID     string `json:"fieldId"`
	FieldName   string `json:"fieldName,omitempty"`
	Perm        string `json:"perm"`
	Hidden      bool   `json:"hidden"`
	Editable    bool   `json:"editable"`
	AllowCreate bool   `json:"allowCreate,omitempty"`
}

func nodeFieldPermissionMap(node FlowNodeDTO) map[string]string {
	out := make(map[string]string)
	if len(node.NodePropertyJSON) == 0 {
		return out
	}
	raw, ok := node.NodePropertyJSON["fieldPrems"]
	if !ok || raw == nil {
		return out
	}
	items, ok := asSlice(raw)
	if !ok {
		return out
	}
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			continue
		}
		fieldID := firstString(m, "fieldId", "field", "fieldKey")
		if fieldID == "" {
			continue
		}
		perm := strings.ToUpper(firstString(m, "perm"))
		if perm == "" {
			if hidden, ok := boolOf(m["hidden"]); ok && hidden {
				perm = "H"
			} else if editable, ok := boolOf(m["editable"]); ok && editable {
				perm = "E"
			} else {
				perm = "R"
			}
		}
		out[fieldID] = perm
	}
	return out
}

func enforceApprovalFieldPermissions(node *FlowNodeDTO, fields map[string]any) error {
	if node == nil || len(fields) == 0 {
		return nil
	}
	perms := nodeFieldPermissionMap(*node)
	if len(perms) == 0 {
		return nil
	}
	for field := range fields {
		perm, exists := perms[field]
		if !exists {
			perm = "R"
		}
		if perm != "E" {
			return fmt.Errorf("%w：%s（%s）", ErrFieldPermissionDenied, field, perm)
		}
	}
	return nil
}

func nodeCountersignExplicit(node FlowNodeDTO) (bool, bool) {
	if len(node.NodePropertyJSON) == 0 {
		return false, false
	}
	raw, exists := node.NodePropertyJSON["enableCountersign"]
	if !exists || raw == nil {
		return false, false
	}
	b, ok := boolOf(raw)
	if !ok {
		return false, false
	}
	return b, true
}

func nodeEdgeTargets(node FlowNodeDTO) []string {
	if len(node.EdgeJSON) == 0 {
		return nil
	}
	return normalizeNodeToValue(node.EdgeJSON["nodeTo"])
}

func nodePropertyMap(node FlowNodeDTO) map[string]any {
	if len(node.NodePropertyJSON) == 0 {
		return nil
	}
	return node.NodePropertyJSON
}

// evaluateConditionGroup 按条件组布尔关系求值。
func evaluateConditionGroup(group map[string]any, record map[string]any) (bool, error) {
	items, ok := asSlice(group["conditionList"])
	if !ok || len(items) == 0 {
		return false, nil
	}
	relation := true
	if b, ok := boolOf(group["condRelation"]); ok {
		relation = b
	}
	for _, item := range items {
		m, ok := asMap(item)
		if !ok {
			continue
		}
		cond := conditionFromMap(m)
		matched, err := EvaluateCondition(cond, record)
		if err != nil {
			return false, err
		}
		if relation && !matched {
			return false, nil
		}
		if !relation && matched {
			return true, nil
		}
	}
	return relation, nil
}

func evaluateConditionGroups(prop map[string]any, record map[string]any, nodeKey string) (string, bool, error) {
	target, handled, _, _, err := evaluateConditionGroupsDetailed(prop, record, nodeKey)
	return target, handled, err
}

type conditionGroupTrace struct {
	GroupKey string
	Weight   int
	Matched  bool
	Executed bool
	Target   string
}

func evaluateConditionGroupsDetailed(
	prop map[string]any,
	record map[string]any,
	nodeKey string,
) (string, bool, []conditionGroupTrace, string, error) {
	groups := normalizeGroupsSafe(prop["groupConditions"])
	if len(groups) == 0 {
		return "", false, nil, "", nil
	}
	sort.SliceStable(groups, func(i, j int) bool {
		wi, _ := intOf(groups[i]["weight"])
		wj, _ := intOf(groups[j]["weight"])
		return wi < wj
	})
	trace := make([]conditionGroupTrace, len(groups))
	for index, group := range groups {
		weight, _ := intOf(group["weight"])
		groupKey := firstString(group, "id", "groupId", "groupKey", "key")
		if groupKey == "" {
			groupKey = fmt.Sprintf("group_%d", index+1)
		}
		trace[index] = conditionGroupTrace{GroupKey: groupKey, Weight: weight}
	}
	for index, group := range groups {
		if index > 0 && trace[index-1].Matched {
			continue
		}
		item := trace[index]
		item.Executed = true
		trace[index] = item
		matched, err := evaluateConditionGroup(group, record)
		if err != nil {
			return "", true, trace, "", fmt.Errorf("节点 %s 条件判断失败：%w", nodeKey, err)
		}
		item.Matched = matched
		if matched {
			target := firstString(group, "targetNodeId")
			if target == "" {
				return "", true, trace, "", fmt.Errorf(
					"%w：条件节点 %s 命中分组缺少 targetNodeId",
					ErrNodeConditionInvalid, nodeKey,
				)
			}
			item.Target = target
			trace[index] = item
			return target, true, trace, "", nil
		}
		trace[index] = item
	}
	return "", true, trace, "所有条件组均未命中", nil
}

func conditionGroupsDefaultTarget(
	prop map[string]any,
	settings NodeSettings,
	sorted []FlowNodeDTO,
	index int,
) string {
	if fallback := firstString(prop, "defaultTransitionNodeId"); fallback != "" {
		return fallback
	}
	if fallback := strings.TrimSpace(settings.ElseNodeKey); fallback != "" {
		return fallback
	}
	return nextSortedKey(sorted, index)
}

func withFlowSystemFields(record map[string]any, inst *model.FlowInstance) map[string]any {
	out := make(map[string]any, len(record)+3)
	for k, v := range record {
		out[k] = v
	}
	if inst == nil {
		return out
	}
	if _, exists := out["submitter"]; !exists {
		out["submitter"] = inst.ApplicantUID
	}
	if _, exists := out["submitter_dept"]; !exists {
		out["submitter_dept"] = inst.ApplicantDeptID
	}
	if _, exists := out["submitter_post"]; !exists {
		out["submitter_post"] = nil
	}
	return out
}
