package workflow

import (
	"fmt"
	"sort"
	"strings"

	"modelorg-api/internal/model"
)

// reconcileFlowNodes 以旧节点为基线协调新提交节点的重复配置字段。
// 任一侧相对旧值发生变化时由变化侧胜出并同步另一侧；两侧同时变化且不一致时返回冲突。
func reconcileFlowNodes(oldNodes, newNodes []FlowNodeDTO) ([]FlowNodeDTO, error) {
	oldByKey := make(map[string]FlowNodeDTO, len(oldNodes))
	for _, node := range oldNodes {
		oldByKey[strings.TrimSpace(node.NodeKey)] = node
	}
	out := make([]FlowNodeDTO, 0, len(newNodes))
	for _, node := range newNodes {
		key := strings.TrimSpace(node.NodeKey)
		var oldPtr *FlowNodeDTO
		if old, exists := oldByKey[key]; exists {
			oldCopy := old
			oldPtr = &oldCopy
		}
		reconciled, err := reconcileFlowNode(oldPtr, node)
		if err != nil {
			return nil, err
		}
		out = append(out, reconciled)
	}
	return out, nil
}

func reconcileFlowNode(old *FlowNodeDTO, node FlowNodeDTO) (FlowNodeDTO, error) {
	node.NodeKey = strings.TrimSpace(node.NodeKey)
	if old == nil {
		old = &FlowNodeDTO{
			NodeKey:     node.NodeKey,
			Type:        node.Type,
			NodeTypeNum: node.NodeTypeNum,
		}
	}
	nodeTypeNum := node.NodeTypeNum
	if nodeTypeNum <= 0 {
		nodeTypeNum = nodeTypeNumFromString(node.Type)
	}
	if node.Type == "" && nodeTypeNum > 0 {
		node.Type = nodeTypeStringFromNum(nodeTypeNum)
	}
	node.NodeTypeNum = nodeTypeNum

	oldTypeNum := old.NodeTypeNum
	if oldTypeNum <= 0 {
		oldTypeNum = nodeTypeNumFromString(old.Type)
	}
	if nodeTypeNum != oldTypeNum {
		// 节点类型变化时忽略旧类型的重复业务配置，避免跨类型误同步。
		old = &FlowNodeDTO{
			NodeKey:     old.NodeKey,
			Name:        old.Name,
			Type:        old.Type,
			NodeTypeNum: oldTypeNum,
			Sort:        old.Sort,
		}
	}

	prop := map[string]any{}
	if node.NodePropertyJSON != nil {
		prop = cloneNodeMap(node.NodePropertyJSON)
	} else {
		prop = cloneNodeMap(old.NodePropertyJSON)
	}
	edge := map[string]any{}
	if node.EdgeJSON != nil {
		edge = cloneNodeMap(node.EdgeJSON)
	} else {
		edge = cloneNodeMap(old.EdgeJSON)
	}
	oldEdge := cloneNodeMap(old.EdgeJSON)

	oldSettings := copyNodeSettings(settingsOf(*old))
	settings := oldSettings
	if node.SettingsJSON != nil {
		settings = copyNodeSettings(*node.SettingsJSON)
	}

	if nodeTypeNum == FlowNodeTypeNumApproval || nodeTypeNum == FlowNodeTypeNumHandle {
		if err := reconcileAllowReject(old, &node, &oldSettings, &settings, prop, node.NodePropertyJSON); err != nil {
			return FlowNodeDTO{}, err
		}
		if err := reconcileTimeoutHours(old, &node, &oldSettings, &settings, prop, node.NodePropertyJSON); err != nil {
			return FlowNodeDTO{}, err
		}
	}

	switch nodeTypeNum {
	case FlowNodeTypeNumCondition:
		if err := reconcileConditionNode(old, &node, &oldSettings, &settings, prop, &edge, oldEdge); err != nil {
			return FlowNodeDTO{}, err
		}
	default:
		if err := reconcileNextNodeTarget(old, &node, &oldSettings, &settings, &edge, oldEdge); err != nil {
			return FlowNodeDTO{}, err
		}
	}

	if nodeTypeNum == FlowNodeTypeNumApproval || nodeTypeNum == FlowNodeTypeNumHandle ||
		nodeTypeNum == FlowNodeTypeNumCC {
		if err := reconcileApproverConfig(old, &node, prop, node.NodePropertyJSON, nodeTypeNum); err != nil {
			return FlowNodeDTO{}, err
		}
	}

	if len(prop) == 0 {
		node.NodePropertyJSON = nil
	} else {
		node.NodePropertyJSON = prop
	}
	if len(edge) == 0 {
		node.EdgeJSON = nil
	} else {
		node.EdgeJSON = edge
	}
	if nodeSettingsEmpty(settings) {
		node.SettingsJSON = nil
	} else {
		settingsCopy := settings
		node.SettingsJSON = &settingsCopy
	}
	return node, nil
}

func cloneNodeMap(v map[string]any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	copied, _ := cloneJSONValue(v).(map[string]any)
	if copied == nil {
		return map[string]any{}
	}
	return copied
}

func copyNodeSettings(s NodeSettings) NodeSettings {
	if s.AllowReject != nil {
		v := *s.AllowReject
		s.AllowReject = &v
	}
	return s
}

func nodeSettingsEmpty(s NodeSettings) bool {
	return s.TimeoutHours == 0 && s.AllowReject == nil &&
		strings.TrimSpace(s.NextNodeKey) == "" && strings.TrimSpace(s.ElseNodeKey) == ""
}

func nodeConfigConflict(nodeKey, field, left, right string) error {
	return fmt.Errorf(
		"%w：节点 %s 的 %s 同时被修改为不一致的值（%s / %s）",
		ErrNodeConfigConflict, nodeKey, field, left, right,
	)
}

func propOptionalBool(m map[string]any, nodeKey string, strict bool) (*bool, bool, error) {
	if m == nil {
		return nil, false, nil
	}
	var resolved *bool
	for _, key := range []string{"allowReject", "allow_reject"} {
		raw, exists := m[key]
		if !exists || raw == nil {
			continue
		}
		value, ok := boolOf(raw)
		if !ok {
			if strict {
				return nil, false, fmt.Errorf("%w：节点 %s 的 %s 必须是布尔值", ErrFlowJSONInvalid, nodeKey, key)
			}
			continue
		}
		if resolved != nil && *resolved != value {
			if strict {
				return nil, false, nodeConfigConflict(nodeKey, "allowReject", fmt.Sprintf("%v", *resolved), fmt.Sprintf("%v", value))
			}
			continue
		}
		if resolved == nil {
			v := value
			resolved = &v
		}
	}
	return resolved, resolved != nil, nil
}

func propOptionalInt(m map[string]any, keys []string, nodeKey string, strict bool) (int, bool, error) {
	if m == nil {
		return 0, false, nil
	}
	value := 0
	found := false
	for _, key := range keys {
		raw, exists := m[key]
		if !exists || raw == nil {
			continue
		}
		n, ok := intOf(raw)
		if !ok {
			if strict {
				return 0, false, fmt.Errorf("%w：节点 %s 的 %s 必须是整数", ErrFlowJSONInvalid, nodeKey, key)
			}
			continue
		}
		if found && value != n {
			if strict {
				return 0, false, nodeConfigConflict(nodeKey, strings.Join(keys, "/"), fmt.Sprintf("%d", value), fmt.Sprintf("%d", n))
			}
			continue
		}
		if !found {
			value = n
			found = true
		}
	}
	return value, found, nil
}

func reconcileAllowReject(
	old *FlowNodeDTO,
	node *FlowNodeDTO,
	oldSettings *NodeSettings,
	settings *NodeSettings,
	prop map[string]any,
	newRawProp map[string]any,
) error {
	nodeKey := strings.TrimSpace(node.NodeKey)
	oldSettingSet := oldSettings.AllowReject != nil
	oldSettingVal := false
	if oldSettingSet {
		oldSettingVal = *oldSettings.AllowReject
	}
	newSettingDeclared := node.SettingsJSON != nil && node.SettingsJSON.AllowReject != nil
	newSettingVal := false
	if newSettingDeclared {
		newSettingVal = *node.SettingsJSON.AllowReject
	}
	oldPropVal, oldPropSet, _ := propOptionalBool(old.NodePropertyJSON, nodeKey, false)
	newPropVal, newPropDeclared, err := propOptionalBool(newRawProp, nodeKey, true)
	if err != nil {
		return err
	}
	settingChanged := newSettingDeclared && (!oldSettingSet || oldSettingVal != newSettingVal)
	propChanged := newPropDeclared && (!oldPropSet || *oldPropVal != *newPropVal)
	if !settingChanged && !propChanged {
		return nil
	}
	resolved := false
	switch {
	case settingChanged && propChanged:
		if newSettingVal != *newPropVal {
			return nodeConfigConflict(
				nodeKey,
				"allow_reject/allowReject",
				fmt.Sprintf("%v", newSettingVal),
				fmt.Sprintf("%v", *newPropVal),
			)
		}
		resolved = newSettingVal
	case settingChanged:
		resolved = newSettingVal
	default:
		resolved = *newPropVal
	}
	settings.AllowReject = &resolved
	prop["allowReject"] = resolved
	delete(prop, "allow_reject")
	return nil
}

func reconcileTimeoutHours(
	old *FlowNodeDTO,
	node *FlowNodeDTO,
	oldSettings *NodeSettings,
	settings *NodeSettings,
	prop map[string]any,
	newRawProp map[string]any,
) error {
	nodeKey := strings.TrimSpace(node.NodeKey)
	oldSettingVal := oldSettings.TimeoutHours
	newSettingDeclared := node.SettingsJSON != nil
	newSettingVal := oldSettingVal
	if newSettingDeclared {
		newSettingVal = node.SettingsJSON.TimeoutHours
	}
	settingChanged := newSettingDeclared && oldSettingVal != newSettingVal
	oldPropVal, oldPropSet, _ := propOptionalInt(old.NodePropertyJSON, []string{"timeoutHours", "timeout_hours"}, nodeKey, false)
	newPropVal, newPropDeclared, err := propOptionalInt(newRawProp, []string{"timeoutHours", "timeout_hours"}, nodeKey, true)
	if err != nil {
		return err
	}
	propChanged := newPropDeclared && (!oldPropSet || oldPropVal != newPropVal)
	if !settingChanged && !propChanged {
		return nil
	}
	resolved := 0
	switch {
	case settingChanged && propChanged:
		if newSettingVal != newPropVal {
			return nodeConfigConflict(
				nodeKey,
				"timeout_hours/timeoutHours",
				fmt.Sprintf("%d", newSettingVal),
				fmt.Sprintf("%d", newPropVal),
			)
		}
		resolved = newSettingVal
	case settingChanged:
		resolved = newSettingVal
	default:
		resolved = newPropVal
	}
	if resolved < 0 {
		return fmt.Errorf("%w：%s", ErrNodeTimeoutInvalid, nodeKey)
	}
	settings.TimeoutHours = resolved
	delete(prop, "timeout_hours")
	if resolved > 0 {
		prop["timeoutHours"] = resolved
	} else {
		delete(prop, "timeoutHours")
	}
	return nil
}

func equalStringSlices(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if strings.TrimSpace(left[i]) != strings.TrimSpace(right[i]) {
			return false
		}
	}
	return true
}

func equalInt64Slices(left, right []int64) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func sliceValueAt(list []string, index int) string {
	if index < 0 || index >= len(list) {
		return ""
	}
	return strings.TrimSpace(list[index])
}

func reconcileNextNodeTarget(
	old *FlowNodeDTO,
	node *FlowNodeDTO,
	oldSettings *NodeSettings,
	settings *NodeSettings,
	edge *map[string]any,
	oldEdge map[string]any,
) error {
	nodeKey := strings.TrimSpace(node.NodeKey)
	oldSettingsNext := strings.TrimSpace(oldSettings.NextNodeKey)
	newSettingsNext := strings.TrimSpace(settings.NextNodeKey)
	settingChanged := node.SettingsJSON != nil && newSettingsNext != oldSettingsNext

	oldEdgeTo := normalizeNodeToValue(old.EdgeJSON["nodeTo"])
	newEdgeTo := oldEdgeTo
	edgeDeclared := false
	if node.EdgeJSON != nil {
		if raw, exists := node.EdgeJSON["nodeTo"]; exists {
			edgeDeclared = true
			newEdgeTo = normalizeNodeToValue(raw)
		}
	}
	edgeChanged := edgeDeclared && !equalStringSlices(newEdgeTo, oldEdgeTo)
	if !settingChanged && !edgeChanged {
		return nil
	}
	nodeTypeNum := node.NodeTypeNum
	if nodeTypeNum <= 0 {
		nodeTypeNum = nodeTypeNumFromString(node.Type)
	}
	if nodeTypeNum == FlowNodeTypeNumFork && edgeDeclared {
		targets := uniqueStrings(newEdgeTo)
		settings.NextNodeKey = sliceValueAt(targets, 0)
		delete(*edge, "nodeTo")
		if len(targets) > 0 {
			(*edge)["nodeTo"] = targets
		}
		return nil
	}
	newEdgeTarget := sliceValueAt(newEdgeTo, 0)
	resolved := ""
	switch {
	case settingChanged && edgeChanged:
		if newSettingsNext != newEdgeTarget {
			return nodeConfigConflict(nodeKey, "next_node_key/nodeTo", newSettingsNext, newEdgeTarget)
		}
		resolved = newSettingsNext
	case settingChanged:
		resolved = newSettingsNext
	default:
		resolved = newEdgeTarget
	}
	settings.NextNodeKey = resolved
	delete(*edge, "nodeTo")
	if resolved != "" {
		(*edge)["nodeTo"] = []string{resolved}
	}
	return nil
}

func sortedConditionGroups(prop map[string]any) []map[string]any {
	groups := normalizeGroupsSafe(prop["groupConditions"])
	out := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		out = append(out, cloneNodeMap(group))
	}
	sort.SliceStable(out, func(i, j int) bool {
		wi, _ := intOf(out[i]["weight"])
		wj, _ := intOf(out[j]["weight"])
		return wi < wj
	})
	return out
}

func groupTargetList(groups []map[string]any) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, strings.TrimSpace(firstString(group, "targetNodeId", "target_node_id")))
	}
	return out
}

func normalizeConditionForSync(prop map[string]any, nodeTo []string, nodeKey string) (map[string]any, error) {
	filtered := map[string]any{}
	for _, key := range []string{
		"groupConditions", "conditionList", "condition_json", "defaultTransitionNodeId", "elseNodeId", "defaultNodeId",
	} {
		if raw, exists := prop[key]; exists {
			filtered[key] = cloneJSONValue(raw)
		}
	}
	normalized, err := normalizeFlowNodeProperty(FlowNodeTypeNumCondition, filtered, nodeTo)
	if err != nil {
		return nil, fmt.Errorf("节点 %s：%w", nodeKey, err)
	}
	return normalized, nil
}

func firstConditionMap(prop map[string]any, groups []map[string]any) map[string]any {
	for _, group := range groups {
		if items := normalizeGroupsSafe(group["conditionList"]); len(items) > 0 {
			return items[0]
		}
	}
	if items := normalizeGroupsSafe(prop["conditionList"]); len(items) > 0 {
		return items[0]
	}
	if legacy, ok := asMap(prop["condition_json"]); ok && len(legacy) > 0 {
		return legacy
	}
	return nil
}

func conditionMapsEqual(left, right map[string]any) bool {
	if len(left) == 0 || len(right) == 0 {
		return len(left) == 0 && len(right) == 0
	}
	lc := conditionFromMap(left)
	rc := conditionFromMap(right)
	if lc == nil || rc == nil {
		return false
	}
	leftText, errLeft := jsonText(map[string]any{
		"field": strings.TrimSpace(lc.Field), "op": strings.TrimSpace(lc.Op), "value": lc.Value,
	})
	rightText, errRight := jsonText(map[string]any{
		"field": strings.TrimSpace(rc.Field), "op": strings.TrimSpace(rc.Op), "value": rc.Value,
	})
	return errLeft == nil && errRight == nil && leftText == rightText
}

func nodeConditionsEqual(left, right *NodeCondition) bool {
	if left == nil && right == nil {
		return true
	}
	if left == nil || right == nil {
		return false
	}
	leftText, errLeft := jsonText(map[string]any{
		"field": strings.TrimSpace(left.Field), "op": strings.TrimSpace(left.Op), "value": left.Value,
	})
	rightText, errRight := jsonText(map[string]any{
		"field": strings.TrimSpace(right.Field), "op": strings.TrimSpace(right.Op), "value": right.Value,
	})
	return errLeft == nil && errRight == nil && leftText == rightText
}

func conditionMapFromNodeCondition(c *NodeCondition) map[string]any {
	if c == nil {
		return nil
	}
	return map[string]any{
		"field": strings.TrimSpace(c.Field),
		"op":    strings.TrimSpace(c.Op),
		"value": cloneJSONValue(c.Value),
	}
}

func applyConditionToGroup(group map[string]any, c *NodeCondition) {
	if group == nil || c == nil {
		return
	}
	items := normalizeGroupsSafe(group["conditionList"])
	if len(items) == 0 {
		group["conditionList"] = []map[string]any{conditionMapFromNodeCondition(c)}
		return
	}
	first := cloneNodeMap(items[0])
	first["field"] = strings.TrimSpace(c.Field)
	first["op"] = strings.TrimSpace(c.Op)
	first["value"] = cloneJSONValue(c.Value)
	delete(first, "key")
	delete(first, "columnDbName")
	delete(first, "optType")
	delete(first, "zdy1")
	items[0] = first
	group["conditionList"] = items
}

func buildConditionTargets(groups []map[string]any, fallbackTargets []string, defaultTarget string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, exists := seen[value]; exists {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(groups) > 0 {
		for _, group := range groups {
			add(firstString(group, "targetNodeId", "target_node_id"))
		}
	} else {
		for _, target := range fallbackTargets {
			add(target)
		}
	}
	add(defaultTarget)
	return out
}

func reconcileConditionNode(
	old *FlowNodeDTO,
	node *FlowNodeDTO,
	oldSettings *NodeSettings,
	settings *NodeSettings,
	prop map[string]any,
	edge *map[string]any,
	oldEdge map[string]any,
) error {
	nodeKey := strings.TrimSpace(node.NodeKey)
	oldEdgeTo := normalizeNodeToValue(oldEdge["nodeTo"])
	newEdgeTo := oldEdgeTo
	edgeDeclared := false
	if node.EdgeJSON != nil {
		if raw, exists := node.EdgeJSON["nodeTo"]; exists {
			edgeDeclared = true
			newEdgeTo = normalizeNodeToValue(raw)
		}
	}
	edgeChanged := edgeDeclared && !equalStringSlices(newEdgeTo, oldEdgeTo)

	oldNormProp, err := normalizeConditionForSync(old.NodePropertyJSON, oldEdgeTo, nodeKey)
	if err != nil {
		return err
	}
	oldGroups := sortedConditionGroups(oldNormProp)
	oldGroupTargets := groupTargetList(oldGroups)
	oldBaseTargets := append([]string{}, oldGroupTargets...)
	if len(oldBaseTargets) == 0 {
		if next := strings.TrimSpace(oldSettings.NextNodeKey); next != "" {
			oldBaseTargets = []string{next}
		} else if len(oldEdgeTo) > 0 {
			oldBaseTargets = []string{oldEdgeTo[0]}
		}
	}
	oldPropDefault := firstString(oldNormProp, "defaultTransitionNodeId", "elseNodeId", "defaultNodeId")
	oldEffectiveDefault := oldPropDefault
	if oldEffectiveDefault == "" {
		oldEffectiveDefault = strings.TrimSpace(oldSettings.ElseNodeKey)
	}
	if oldEffectiveDefault == "" && len(oldEdgeTo) > len(oldBaseTargets) {
		oldEffectiveDefault = oldEdgeTo[len(oldBaseTargets)]
	}

	propGroupsDeclared := false
	legacyCondDeclared := false
	if node.NodePropertyJSON != nil {
		if _, exists := node.NodePropertyJSON["groupConditions"]; exists {
			propGroupsDeclared = true
		} else if _, oldExists := old.NodePropertyJSON["groupConditions"]; !oldExists {
			if _, exists := node.NodePropertyJSON["conditionList"]; exists {
				propGroupsDeclared = true
			}
			if _, exists := node.NodePropertyJSON["condition_json"]; exists {
				legacyCondDeclared = true
			}
		}
	}

	newGroups := append([]map[string]any{}, oldGroups...)
	newNormProp := oldNormProp
	if propGroupsDeclared || legacyCondDeclared {
		newNormProp, err = normalizeConditionForSync(node.NodePropertyJSON, newEdgeTo, nodeKey)
		if err != nil {
			return err
		}
		if propGroupsDeclared {
			newGroups = sortedConditionGroups(newNormProp)
		}
	}
	newGroupTargets := groupTargetList(newGroups)
	propTargetsChanged := propGroupsDeclared && !equalStringSlices(newGroupTargets, oldGroupTargets)
	newPropDefault := firstString(newNormProp, "defaultTransitionNodeId", "elseNodeId", "defaultNodeId")
	propDefaultChanged := propGroupsDeclared && newPropDefault != oldPropDefault
	groupsChanged := propGroupsDeclared && (len(newGroups) != len(oldGroups) || !conditionGroupsEqual(oldGroups, newGroups))

	oldFirstCond := firstConditionMap(oldNormProp, oldGroups)
	newPropFirstCond := oldFirstCond
	if propGroupsDeclared || legacyCondDeclared {
		newPropFirstCond = firstConditionMap(newNormProp, newGroups)
	}
	propCondChanged := (propGroupsDeclared || legacyCondDeclared) && !conditionMapsEqual(oldFirstCond, newPropFirstCond)

	newCondDeclared := node.ConditionJSON != nil
	condDTOChanged := newCondDeclared && !nodeConditionsEqual(old.ConditionJSON, node.ConditionJSON)
	resolvedCond := old.ConditionJSON
	condTouched := condDTOChanged || propCondChanged
	switch {
	case condDTOChanged && propCondChanged:
		if !nodeConditionsEqual(node.ConditionJSON, conditionFromMap(newPropFirstCond)) {
			return nodeConfigConflict(
				nodeKey,
				"condition_json/groupConditions",
				formatNodeCondition(node.ConditionJSON),
				formatMapCondition(newPropFirstCond),
			)
		}
		resolvedCond = node.ConditionJSON
	case condDTOChanged:
		resolvedCond = node.ConditionJSON
	case propCondChanged:
		resolvedCond = conditionFromMap(newPropFirstCond)
	}
	if !condTouched && newCondDeclared {
		resolvedCond = node.ConditionJSON
	}

	oldSettingsNext := strings.TrimSpace(oldSettings.NextNodeKey)
	newSettingsNext := strings.TrimSpace(settings.NextNodeKey)
	settingNextChanged := node.SettingsJSON != nil && newSettingsNext != oldSettingsNext
	oldSettingsElse := strings.TrimSpace(oldSettings.ElseNodeKey)
	newSettingsElse := strings.TrimSpace(settings.ElseNodeKey)
	settingElseChanged := node.SettingsJSON != nil && newSettingsElse != oldSettingsElse

	desiredTargets := append([]string{}, oldBaseTargets...)
	if propGroupsDeclared {
		desiredTargets = append([]string{}, newGroupTargets...)
	}
	desiredDefault := oldEffectiveDefault
	if propDefaultChanged {
		desiredDefault = newPropDefault
	}
	defaultChangedByNonEdge := propDefaultChanged

	if settingNextChanged {
		if propTargetsChanged && len(newGroupTargets) > 0 && newGroupTargets[0] != newSettingsNext {
			return nodeConfigConflict(nodeKey, "next_node_key/groupConditions", newSettingsNext, newGroupTargets[0])
		}
		if len(desiredTargets) == 0 {
			if newSettingsNext != "" {
				desiredTargets = []string{newSettingsNext}
			}
		} else {
			desiredTargets[0] = newSettingsNext
		}
	}
	if settingElseChanged {
		if propDefaultChanged && desiredDefault != newSettingsElse {
			return nodeConfigConflict(nodeKey, "else_node_key/defaultTransitionNodeId", newSettingsElse, desiredDefault)
		}
		desiredDefault = newSettingsElse
		defaultChangedByNonEdge = true
	}
	if edgeChanged {
		maxLen := len(oldEdgeTo)
		if len(newEdgeTo) > maxLen {
			maxLen = len(newEdgeTo)
		}
		for index := 0; index < maxLen; index++ {
			oldValue := sliceValueAt(oldEdgeTo, index)
			newValue := sliceValueAt(newEdgeTo, index)
			if oldValue == newValue {
				continue
			}
			if index < len(desiredTargets) {
				oldPosition := sliceValueAt(oldBaseTargets, index)
				if desiredTargets[index] != oldPosition && desiredTargets[index] != newValue {
					return nodeConfigConflict(nodeKey, "nodeTo/groupConditions", newValue, desiredTargets[index])
				}
				desiredTargets[index] = newValue
				continue
			}
			if index == len(desiredTargets) {
				if defaultChangedByNonEdge && desiredDefault != newValue {
					return nodeConfigConflict(nodeKey, "nodeTo/defaultTransitionNodeId", newValue, desiredDefault)
				}
				desiredDefault = newValue
				defaultChangedByNonEdge = true
				continue
			}
		}
	}

	targetsTouched := settingNextChanged || settingElseChanged || edgeChanged ||
		propTargetsChanged || propDefaultChanged || groupsChanged
	needGroupSync := propGroupsDeclared || targetsTouched || condTouched
	baseGroups := cloneConditionGroups(oldGroups)
	if propGroupsDeclared {
		baseGroups = cloneConditionGroups(newGroups)
	}
	if needGroupSync && len(baseGroups) == 0 && resolvedCond != nil {
		group := map[string]any{
			"groupId":      "group_1",
			"weight":       0,
			"condRelation": true,
			"conditionList": []map[string]any{
				conditionMapFromNodeCondition(resolvedCond),
			},
		}
		if len(desiredTargets) > 0 {
			if target := strings.TrimSpace(desiredTargets[0]); target != "" {
				group["targetNodeId"] = target
			}
		}
		baseGroups = []map[string]any{group}
	} else {
		for index := range baseGroups {
			if index >= len(desiredTargets) {
				break
			}
			target := strings.TrimSpace(desiredTargets[index])
			if target == "" {
				delete(baseGroups[index], "targetNodeId")
				delete(baseGroups[index], "target_node_id")
			} else {
				baseGroups[index]["targetNodeId"] = target
				delete(baseGroups[index], "target_node_id")
			}
		}
	}
	if condTouched && len(baseGroups) > 0 {
		applyConditionToGroup(baseGroups[0], resolvedCond)
	}

	if needGroupSync {
		if len(baseGroups) > 0 {
			prop["groupConditions"] = baseGroups
		} else if propGroupsDeclared {
			delete(prop, "groupConditions")
		}
	}
	if targetsTouched || condTouched {
		if desiredDefault != "" {
			prop["defaultTransitionNodeId"] = desiredDefault
			delete(prop, "elseNodeId")
			delete(prop, "defaultNodeId")
		} else {
			delete(prop, "defaultTransitionNodeId")
			delete(prop, "elseNodeId")
			delete(prop, "defaultNodeId")
		}
	}
	if condTouched {
		if _, exists := prop["condition_json"]; exists {
			if resolvedCond != nil {
				prop["condition_json"] = conditionMapFromNodeCondition(resolvedCond)
			} else {
				delete(prop, "condition_json")
			}
		}
		if _, exists := prop["conditionList"]; exists && len(baseGroups) <= 1 {
			if resolvedCond != nil {
				prop["conditionList"] = []map[string]any{conditionMapFromNodeCondition(resolvedCond)}
			} else {
				delete(prop, "conditionList")
			}
		}
	}

	if targetsTouched || groupsChanged {
		firstTarget := ""
		if len(baseGroups) > 0 {
			firstTarget = strings.TrimSpace(firstString(baseGroups[0], "targetNodeId", "target_node_id"))
		} else if len(desiredTargets) > 0 {
			firstTarget = strings.TrimSpace(desiredTargets[0])
		}
		settings.NextNodeKey = firstTarget
		settings.ElseNodeKey = desiredDefault
		edgeTargets := buildConditionTargets(baseGroups, desiredTargets, desiredDefault)
		if len(edgeTargets) > 0 {
			(*edge)["nodeTo"] = edgeTargets
		} else {
			delete(*edge, "nodeTo")
		}
	}
	if needGroupSync {
		if len(baseGroups) > 0 {
			if first := firstConditionMap(prop, baseGroups); len(first) > 0 {
				node.ConditionJSON = conditionFromMap(first)
			} else if condTouched {
				node.ConditionJSON = nil
			}
		} else if condTouched {
			node.ConditionJSON = nil
		}
	}
	return nil
}

func cloneConditionGroups(groups []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		out = append(out, cloneNodeMap(group))
	}
	return out
}

func conditionGroupsEqual(left, right []map[string]any) bool {
	leftText, errLeft := jsonText(left)
	rightText, errRight := jsonText(right)
	return errLeft == nil && errRight == nil && leftText == rightText
}

func formatNodeCondition(c *NodeCondition) string {
	if c == nil {
		return "<empty>"
	}
	text, err := jsonText(map[string]any{"field": c.Field, "op": c.Op, "value": c.Value})
	if err != nil {
		return fmt.Sprintf("%+v", *c)
	}
	return text
}

func formatMapCondition(m map[string]any) string {
	if len(m) == 0 {
		return "<empty>"
	}
	text, err := jsonText(m)
	if err != nil {
		return fmt.Sprintf("%+v", m)
	}
	return text
}

func approverPropSignature(prop map[string]any, nodeTypeNum int, nodeKey string) (string, error) {
	if len(prop) == 0 {
		return "empty", nil
	}
	filtered := map[string]any{}
	keys := []string{
		"handlerType", "deptSourceType", "assigneeList", "handlerTagRoleList",
		"customDepts", "deptList", "formDeptFieldId", "form_dept_field_id",
		"formMemberFieldIds", "approver_type", "approver_ids_json",
		"approver_role_ids", "approver_dept_ids", "copyerAssigneeList",
	}
	for _, key := range keys {
		if raw, exists := prop[key]; exists {
			filtered[key] = cloneJSONValue(raw)
		}
	}
	if len(filtered) == 0 {
		return "empty", nil
	}
	normalized, err := normalizeFlowNodeProperty(nodeTypeNum, filtered, nil)
	if err != nil {
		return "", fmt.Errorf("节点 %s：%w", nodeKey, err)
	}
	typ, ids := approverConfigFromProperty(normalized, true)
	details := map[string]any{
		"approverType": typ,
		"ids":          ids,
	}
	if raw, exists := normalized["handlerType"]; exists && raw != nil {
		details["handlerType"] = raw
	}
	if raw, exists := normalized["deptSourceType"]; exists && raw != nil {
		details["deptSourceType"] = raw
	}
	if field := firstString(normalized, "formDeptFieldId"); field != "" {
		details["formDeptFieldId"] = field
	}
	if fields := normalizeNodeToValue(normalized["formMemberFieldIds"]); len(fields) > 0 {
		details["formMemberFieldIds"] = fields
	}
	if list := assigneeSignature(normalized["assigneeList"]); len(list) > 0 {
		details["assigneeList"] = list
	}
	if list := assigneeSignature(normalized["handlerTagRoleList"]); len(list) > 0 {
		details["handlerTagRoleList"] = list
	}
	if depts := normalizeFlowDeptListSafe(firstNonNil(normalized["customDepts"], normalized["deptList"])); len(depts) > 0 {
		details["customDepts"] = depts
	}
	if legacy := firstString(normalized, "approver_type"); legacy != "" {
		details["legacyType"] = legacy
		details["legacyIds"] = parseIDList(firstNonNil(
			normalized["approver_ids_json"], normalized["approver_role_ids"], normalized["approver_dept_ids"],
		))
	}
	if nodeTypeNum == FlowNodeTypeNumCC {
		if list := assigneeSignature(normalized["copyerAssigneeList"]); len(list) > 0 {
			details["copyerAssigneeList"] = list
		}
	}
	return jsonText(details)
}

func assigneeSignature(v any) []map[string]any {
	items := normalizeAssigneeSafe(v)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		typ, _ := intOf(item["type"])
		target, _ := int64Of(firstNonNil(item["targetId"], item["target_id"], item["id"]))
		if target <= 0 {
			continue
		}
		entry := map[string]any{"type": typ, "targetId": target}
		if name := firstString(item, "name", "label", "userName"); name != "" {
			entry["name"] = name
		}
		out = append(out, entry)
	}
	return out
}

func dtoApproverConfig(node FlowNodeDTO) (string, []int64) {
	return strings.TrimSpace(node.ApproverType), uniquePositiveIDs(node.ApproverIDsJSON)
}

func approverDTOMatchesProp(node FlowNodeDTO, prop map[string]any, nodeTypeNum int) bool {
	dtoType, dtoIDs := dtoApproverConfig(node)
	effectiveProp := prop
	if nodeTypeNum == FlowNodeTypeNumCC {
		if len(normalizeAssigneeSafe(prop["assigneeList"])) == 0 &&
			len(normalizeAssigneeSafe(prop["copyerAssigneeList"])) > 0 {
			effectiveProp = cloneNodeMap(prop)
			effectiveProp["assigneeList"] = cloneJSONValue(effectiveProp["copyerAssigneeList"])
		}
	}
	if handlerType, ok := intOf(effectiveProp["handlerType"]); ok {
		if handlerType == 6 {
			return dtoType == model.ApproverTypeUser && len(dtoIDs) == 0
		}
		if handlerType == 2 {
			if sourceType, ok := intOf(effectiveProp["deptSourceType"]); ok && (sourceType == 3 || sourceType == 4) {
				return dtoType == model.ApproverTypeInitiatorDeptLeader && len(dtoIDs) == 0
			}
		}
	}
	propType, propIDs := approverConfigFromProperty(effectiveProp, true)
	return dtoType == propType && equalInt64Slices(dtoIDs, uniquePositiveIDs(propIDs))
}

func clearApproverPropKeys(prop map[string]any) {
	for _, key := range []string{
		"handlerType", "deptSourceType", "customDepts", "deptList",
		"assigneeList", "handlerTagRoleList", "formDeptFieldId", "form_dept_field_id",
		"formMemberFieldIds", "approver_type", "approver_ids_json",
		"approver_role_ids", "approver_dept_ids", "copyerAssigneeList",
	} {
		delete(prop, key)
	}
}

func approverNamesFromProp(prop map[string]any) map[string]string {
	names := map[string]string{}
	for _, key := range []string{"assigneeList", "handlerTagRoleList", "copyerAssigneeList"} {
		for _, item := range normalizeAssigneeSafe(prop[key]) {
			typ, _ := intOf(item["type"])
			target, _ := int64Of(firstNonNil(item["targetId"], item["target_id"], item["id"]))
			name := firstString(item, "name", "label", "userName")
			if target > 0 && name != "" {
				names[fmt.Sprintf("%d:%d", typ, target)] = name
			}
		}
	}
	return names
}

func buildAssigneeList(typ int, ids []int64, names map[string]string) []map[string]any {
	list := make([]map[string]any, 0, len(ids))
	for _, id := range uniquePositiveIDs(ids) {
		item := map[string]any{"type": typ, "targetId": id}
		if name := names[fmt.Sprintf("%d:%d", typ, id)]; name != "" {
			item["name"] = name
		}
		list = append(list, item)
	}
	return list
}

func applyApproverConfigFromDTO(prop map[string]any, node FlowNodeDTO, nodeTypeNum int) {
	names := approverNamesFromProp(prop)
	_, preserveCopyer := prop["copyerAssigneeList"]
	clearApproverPropKeys(prop)
	ids := uniquePositiveIDs(node.ApproverIDsJSON)
	var assigneeList []map[string]any
	switch node.ApproverType {
	case model.ApproverTypeInitiator:
		prop["handlerType"] = 1
	case model.ApproverTypeInitiatorDeptLeader:
		prop["handlerType"] = 2
		prop["deptSourceType"] = 1
	case model.ApproverTypeDeptLeader:
		prop["handlerType"] = 2
		prop["deptSourceType"] = 2
		if len(ids) > 0 {
			dept := map[string]any{"deptId": ids[0]}
			if name := names[fmt.Sprintf("4:%d", ids[0])]; name != "" {
				dept["name"] = name
			}
			prop["customDepts"] = []map[string]any{dept}
		}
	case model.ApproverTypeRole:
		prop["handlerType"] = 4
		assigneeList = buildAssigneeList(2, ids, names)
		prop["assigneeList"] = assigneeList
	case model.ApproverTypeUser:
		prop["handlerType"] = 4
		assigneeList = buildAssigneeList(1, ids, names)
		prop["assigneeList"] = assigneeList
	}
	if nodeTypeNum == FlowNodeTypeNumCC && preserveCopyer && assigneeList != nil {
		prop["copyerAssigneeList"] = cloneJSONValue(assigneeList)
	}
}

func syncApproverDTOFromProp(node *FlowNodeDTO, prop map[string]any, nodeTypeNum int) {
	effective := prop
	if nodeTypeNum == FlowNodeTypeNumCC &&
		len(normalizeAssigneeSafe(prop["assigneeList"])) == 0 &&
		len(normalizeAssigneeSafe(prop["copyerAssigneeList"])) > 0 {
		effective = cloneNodeMap(prop)
		effective["assigneeList"] = cloneJSONValue(effective["copyerAssigneeList"])
	}
	typ, ids := approverConfigFromProperty(effective, true)
	node.ApproverType = typ
	node.ApproverIDsJSON = ids
}

func syncCCAssigneeAliases(prop map[string]any, preferCopyer bool) {
	var list any
	if preferCopyer && len(normalizeAssigneeSafe(prop["copyerAssigneeList"])) > 0 {
		list = prop["copyerAssigneeList"]
	} else if len(normalizeAssigneeSafe(prop["assigneeList"])) > 0 {
		list = prop["assigneeList"]
	} else if len(normalizeAssigneeSafe(prop["copyerAssigneeList"])) > 0 {
		list = prop["copyerAssigneeList"]
	}
	if list == nil {
		return
	}
	prop["assigneeList"] = cloneJSONValue(list)
	prop["copyerAssigneeList"] = cloneJSONValue(list)
}

func reconcileApproverConfig(
	old *FlowNodeDTO,
	node *FlowNodeDTO,
	prop map[string]any,
	newRawProp map[string]any,
	nodeTypeNum int,
) error {
	nodeKey := strings.TrimSpace(node.NodeKey)
	oldType, oldIDs := dtoApproverConfig(*old)
	newType, newIDs := dtoApproverConfig(*node)
	dtoChanged := oldType != newType || !equalInt64Slices(oldIDs, newIDs)

	oldSig, err := approverPropSignature(old.NodePropertyJSON, nodeTypeNum, nodeKey)
	if err != nil {
		return err
	}
	newSig := oldSig
	if node.NodePropertyJSON != nil {
		newSig, err = approverPropSignature(newRawProp, nodeTypeNum, nodeKey)
		if err != nil {
			return err
		}
	}
	propChanged := oldSig != newSig

	ccPreferCopyer := false
	if nodeTypeNum == FlowNodeTypeNumCC && propChanged {
		oldAssignee := assigneeSignature(old.NodePropertyJSON["assigneeList"])
		newAssignee := assigneeSignature(newRawProp["assigneeList"])
		oldCopyer := assigneeSignature(old.NodePropertyJSON["copyerAssigneeList"])
		newCopyer := assigneeSignature(newRawProp["copyerAssigneeList"])
		ccPreferCopyer = equalStringSlices(sliceStrings(oldAssignee), sliceStrings(newAssignee)) &&
			!equalStringSlices(sliceStrings(oldCopyer), sliceStrings(newCopyer))
	}

	switch {
	case !dtoChanged && !propChanged:
		return nil
	case dtoChanged && !propChanged:
		applyApproverConfigFromDTO(prop, *node, nodeTypeNum)
	case !dtoChanged && propChanged:
		syncApproverDTOFromProp(node, prop, nodeTypeNum)
	case dtoChanged && propChanged:
		if !approverDTOMatchesProp(*node, prop, nodeTypeNum) {
			return nodeConfigConflict(
				nodeKey,
				"approver_type/approver_ids_json/handlerType/assigneeList",
				fmt.Sprintf("%s:%v", newType, newIDs),
				approverConflictSummary(prop),
			)
		}
		syncApproverDTOFromProp(node, prop, nodeTypeNum)
	}
	if nodeTypeNum == FlowNodeTypeNumCC {
		syncCCAssigneeAliases(prop, ccPreferCopyer)
	}
	return nil
}

func sliceStrings(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, err := jsonText(item)
		if err != nil {
			text = fmt.Sprintf("%v", item)
		}
		out = append(out, text)
	}
	return out
}

func approverConflictSummary(prop map[string]any) string {
	typ, ids := approverConfigFromProperty(prop, true)
	return fmt.Sprintf("%s:%v", typ, ids)
}

func applyApproverConfigForOutput(prop map[string]any, node FlowNodeDTO, nodeTypeNum int) {
	if nodeTypeNum != FlowNodeTypeNumApproval && nodeTypeNum != FlowNodeTypeNumHandle &&
		nodeTypeNum != FlowNodeTypeNumCC {
		return
	}
	if approverDTOMatchesProp(node, prop, nodeTypeNum) {
		return
	}
	if node.ApproverType == "" && len(uniquePositiveIDs(node.ApproverIDsJSON)) == 0 {
		return
	}
	applyApproverConfigFromDTO(prop, node, nodeTypeNum)
	if nodeTypeNum == FlowNodeTypeNumCC {
		syncCCAssigneeAliases(prop, false)
	}
}

func flowConditionPropsForOutput(
	prop map[string]any,
	node FlowNodeDTO,
	settings NodeSettings,
	fallbackBranch string,
	fallbackDefault string,
) []string {
	groups := sortedConditionGroups(prop)
	if len(groups) == 0 && node.ConditionJSON != nil {
		group := map[string]any{
			"groupId":      "group_1",
			"weight":       0,
			"condRelation": true,
			"conditionList": []map[string]any{
				conditionMapFromNodeCondition(node.ConditionJSON),
			},
		}
		target := strings.TrimSpace(settings.NextNodeKey)
		if target == "" {
			target = strings.TrimSpace(fallbackBranch)
		}
		if target != "" {
			group["targetNodeId"] = target
		}
		groups = []map[string]any{group}
	} else {
		if len(groups) > 0 && node.ConditionJSON != nil {
			applyConditionToGroup(groups[0], node.ConditionJSON)
		}
		if len(groups) > 0 && strings.TrimSpace(settings.NextNodeKey) != "" {
			groups[0]["targetNodeId"] = strings.TrimSpace(settings.NextNodeKey)
			delete(groups[0], "target_node_id")
		}
	}
	if len(groups) > 0 {
		prop["groupConditions"] = groups
	}
	if strings.TrimSpace(settings.ElseNodeKey) != "" {
		prop["defaultTransitionNodeId"] = strings.TrimSpace(settings.ElseNodeKey)
		delete(prop, "elseNodeId")
		delete(prop, "defaultNodeId")
	} else if firstString(prop, "defaultTransitionNodeId", "elseNodeId", "defaultNodeId") == "" && fallbackDefault != "" {
		prop["defaultTransitionNodeId"] = fallbackDefault
	}
	if len(groups) > 0 {
		return conditionGroupTargets(prop)
	}
	return nil
}

// mergeFlowJSONMetadata 用旧 flow_json 中的画布设计态字段补齐本次由节点合成的新 flow_json。
func mergeFlowJSONMetadata(derived []map[string]any, oldFlowJSON []map[string]any) []map[string]any {
	oldByID := make(map[string]map[string]any, len(oldFlowJSON))
	for _, node := range oldFlowJSON {
		id := firstString(node, "nodeId", "nodeKey")
		if id != "" {
			oldByID[id] = node
		}
	}
	out := make([]map[string]any, 0, len(derived))
	for _, node := range derived {
		id := firstString(node, "nodeId", "nodeKey")
		oldNode, exists := oldByID[id]
		if !exists {
			out = append(out, node)
			continue
		}
		merged := cloneNodeMap(oldNode)
		for key, value := range node {
			merged[key] = cloneJSONValue(value)
		}
		out = append(out, merged)
	}
	return out
}
