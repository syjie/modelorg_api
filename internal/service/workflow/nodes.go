package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/pkg/jsoncodec"

	"gorm.io/gorm"
)

var flowAPINameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

var validNodeTypes = map[string]bool{
	model.FlowNodeTypeStart:     true,
	model.FlowNodeTypeApproval:  true,
	model.FlowNodeTypeCC:        true,
	model.FlowNodeTypeCondition: true,
	model.FlowNodeTypeHandle:    true,
	model.FlowNodeTypeUpdate:    true,
	model.FlowNodeTypeFork:      true,
	model.FlowNodeTypeJoin:      true,
	model.FlowNodeTypeDelay:     true,
	model.FlowNodeTypeSubflow:   true,
	model.FlowNodeTypeExternal:  true,
	model.FlowNodeTypeEnd:       true,
}

var validApproverTypes = map[string]bool{
	model.ApproverTypeUser:                true,
	model.ApproverTypeRole:                true,
	model.ApproverTypeInitiator:           true,
	model.ApproverTypeDeptLeader:          true,
	model.ApproverTypeInitiatorDeptLeader: true,
}

var validConditionOps = map[string]bool{
	"eq": true, "ne": true, "neq": true,
	"gt": true, "gte": true, "lt": true, "lte": true,
	"in": true, "contains": true, "not_contains": true,
	"empty": true, "not_empty": true,
}

// DefaultNodes 返回默认流程节点：start / approval(审批人=创建人) / end。
func DefaultNodes(creatorUID int64) []FlowNodeDTO {
	return []FlowNodeDTO{
		{NodeKey: "start", Name: "开始", Type: model.FlowNodeTypeStart, Sort: 0},
		{
			NodeKey:         "approval",
			Name:            "审批",
			Type:            model.FlowNodeTypeApproval,
			Sort:            1,
			ApproverType:    model.ApproverTypeUser,
			ApproverIDsJSON: []int64{creatorUID},
		},
		{NodeKey: "end", Name: "结束", Type: model.FlowNodeTypeEnd, Sort: 2},
	}
}

// ValidateNodes 校验节点基础结构（草稿保存即可使用，不要求流程完整）。
func ValidateNodes(nodes []FlowNodeDTO) error {
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		key := strings.TrimSpace(n.NodeKey)
		if key == "" {
			return ErrNodeKeyRequired
		}
		if len([]rune(key)) > 64 {
			return ErrNodeKeyTooLong
		}
		if _, ok := seen[key]; ok {
			return fmt.Errorf("%w：%s", ErrNodeKeyDuplicate, key)
		}
		seen[key] = struct{}{}

		if strings.TrimSpace(n.Name) == "" {
			return fmt.Errorf("%w：%s", ErrNodeNameRequired, key)
		}
		if len([]rune(strings.TrimSpace(n.Name))) > 128 {
			return fmt.Errorf("%w：%s", ErrNodeNameTooLong, key)
		}
		if !validNodeTypes[n.Type] {
			return fmt.Errorf("%w：%s (%s)", ErrNodeTypeInvalid, key, n.Type)
		}
		if n.ApproverType != "" && !validApproverTypes[n.ApproverType] {
			return fmt.Errorf("%w：%s (%s)", ErrNodeApproverTypeInvalid, key, n.ApproverType)
		}
		for _, id := range n.ApproverIDsJSON {
			if id <= 0 {
				return fmt.Errorf("%w：节点 %s 的审批人 ID 必须为正整数", ErrNodeApproverRequired, key)
			}
		}
		if n.ConditionJSON != nil {
			if err := ValidateCondition(n.ConditionJSON); err != nil {
				return fmt.Errorf("节点 %s：%w", key, err)
			}
		}
		if n.SettingsJSON != nil {
			if n.SettingsJSON.TimeoutHours < 0 {
				return fmt.Errorf("%w：%s", ErrNodeTimeoutInvalid, key)
			}
		}
	}
	return nil
}

// ValidateCondition 校验条件配置的结构和操作符。
func ValidateCondition(c *NodeCondition) error {
	if c == nil {
		return ErrNodeConditionInvalid
	}
	if strings.TrimSpace(c.Field) == "" {
		return fmt.Errorf("%w：field 不能为空", ErrNodeConditionInvalid)
	}
	if !validConditionOps[c.Op] {
		return fmt.Errorf("%w：op 不合法 (%s)", ErrNodeConditionInvalid, c.Op)
	}
	if c.Op != "empty" && c.Op != "not_empty" && c.Value == nil {
		return fmt.Errorf("%w：value 不能为空", ErrNodeConditionInvalid)
	}
	if c.Op == "in" {
		switch c.Value.(type) {
		case []any, []string, []int64, []float64:
		default:
			return fmt.Errorf("%w：in 操作的 value 必须是数组", ErrNodeConditionInvalid)
		}
	}
	return nil
}

// ValidateForPublish 校验流程是否满足发布条件。
func ValidateForPublish(nodes []FlowNodeDTO) error {
	if len(nodes) == 0 {
		return ErrFlowMissingStart
	}
	if err := ValidateNodes(nodes); err != nil {
		return err
	}
	keys := make(map[string]FlowNodeDTO, len(nodes))
	startCount, approvalCount, endCount := 0, 0, 0
	for _, n := range nodes {
		keys[strings.TrimSpace(n.NodeKey)] = n
		switch n.Type {
		case model.FlowNodeTypeStart:
			startCount++
		case model.FlowNodeTypeApproval, model.FlowNodeTypeHandle:
			approvalCount++
		case model.FlowNodeTypeEnd:
			endCount++
		}
	}
	if startCount == 0 {
		return ErrFlowMissingStart
	}
	if startCount > 1 {
		return ErrFlowMultipleStarts
	}
	if approvalCount == 0 {
		return ErrFlowMissingApproval
	}
	if endCount == 0 {
		return ErrFlowMissingEnd
	}

	for _, n := range nodes {
		key := strings.TrimSpace(n.NodeKey)
		switch n.Type {
		case model.FlowNodeTypeApproval:
			if err := validateApproverConfig(n); err != nil {
				return fmt.Errorf("节点 %s：%w", key, err)
			}
		case model.FlowNodeTypeHandle:
			if err := validateApproverConfig(n); err != nil {
				return fmt.Errorf("节点 %s：%w", key, err)
			}
		case model.FlowNodeTypeCC:
			if n.ApproverType != "" {
				if err := validateApproverConfig(n); err != nil {
					return fmt.Errorf("节点 %s：%w", key, err)
				}
			}
		case model.FlowNodeTypeCondition:
			if n.ConditionJSON == nil {
				return fmt.Errorf("%w：节点 %s 缺少 condition_json", ErrNodeConditionInvalid, key)
			}
			if err := ValidateCondition(n.ConditionJSON); err != nil {
				return fmt.Errorf("节点 %s：%w", key, err)
			}
		case model.FlowNodeTypeUpdate, model.FlowNodeTypeFork, model.FlowNodeTypeJoin,
			model.FlowNodeTypeDelay, model.FlowNodeTypeSubflow, model.FlowNodeTypeExternal:
			if err := validateAdvancedNodeConfig(n); err != nil {
				return fmt.Errorf("节点 %s：%w", key, err)
			}
		}
	}
	return validateFlowNodeTargets(nodes, keys)
}

func validateFlowNodeTargets(nodes []FlowNodeDTO, keys map[string]FlowNodeDTO) error {
	for _, n := range nodes {
		key := strings.TrimSpace(n.NodeKey)
		targets := make([]string, 0, 2)
		seen := make(map[string]struct{})
		add := func(target string) {
			target = strings.TrimSpace(target)
			if target == "" {
				return
			}
			if _, exists := seen[target]; exists {
				return
			}
			seen[target] = struct{}{}
			targets = append(targets, target)
		}
		if n.SettingsJSON != nil {
			add(n.SettingsJSON.NextNodeKey)
			add(n.SettingsJSON.ElseNodeKey)
		}
		for _, target := range nodeEdgeTargets(n) {
			add(target)
		}
		if n.Type == model.FlowNodeTypeCondition || n.NodeTypeNum == FlowNodeTypeNumCondition {
			if prop := nodePropertyMap(n); len(prop) > 0 {
				for _, group := range normalizeGroupsSafe(prop["groupConditions"]) {
					add(firstString(group, "targetNodeId"))
				}
				add(firstString(prop, "defaultTransitionNodeId"))
			}
		} else if n.Type == model.FlowNodeTypeFork ||
			n.NodeTypeNum == FlowNodeTypeNumFork {
			// 分叉节点允许并保存多个后继分支。
		} else if len(targets) > 1 {
			return fmt.Errorf("%w：节点 %s 仅支持配置一个后继节点", ErrFlowJSONInvalid, key)
		}
		for _, target := range targets {
			targetNode, exists := keys[target]
			if !exists {
				return fmt.Errorf("%w：节点 %s 指向不存在的节点 %s", ErrNodeReferenceInvalid, key, target)
			}
			if target == key {
				return fmt.Errorf("%w：节点 %s 不能指向自身", ErrFlowLoop, key)
			}
			if targetNode.Type == model.FlowNodeTypeStart || targetNode.NodeTypeNum == FlowNodeTypeNumStart {
				return fmt.Errorf("%w：节点 %s 不能指向开始节点 %s", ErrFlowLoop, key, target)
			}
		}
	}
	return nil
}

func validateApproverConfig(n FlowNodeDTO) error {
	if n.ApproverType == "" {
		return fmt.Errorf("%w：缺少 approver_type", ErrNodeApproverRequired)
	}
	if !validApproverTypes[n.ApproverType] {
		return fmt.Errorf("%w：%s", ErrNodeApproverTypeInvalid, n.ApproverType)
	}
	switch n.ApproverType {
	case model.ApproverTypeInitiator:
		// 发起人节点运行态解析为实例申请人。
	case model.ApproverTypeUser:
		if len(n.ApproverIDsJSON) == 0 && approvalUsesFormMembers(n) {
			return nil
		}
		if len(n.ApproverIDsJSON) == 0 {
			return fmt.Errorf("%w：approver_type=%s 时 approver_ids_json 不能为空", ErrNodeApproverRequired, n.ApproverType)
		}
	case model.ApproverTypeRole, model.ApproverTypeDeptLeader:
		if len(n.ApproverIDsJSON) == 0 {
			return fmt.Errorf("%w：approver_type=%s 时 approver_ids_json 不能为空", ErrNodeApproverRequired, n.ApproverType)
		}
	}
	return nil
}

func approvalUsesFormMembers(n FlowNodeDTO) bool {
	prop := nodePropertyMap(n)
	if prop == nil {
		return false
	}
	handlerType, ok := intOf(prop["handlerType"])
	if !ok || handlerType != 6 {
		return false
	}
	return len(normalizeNodeToValue(prop["formMemberFieldIds"])) > 0
}

// FindStartNode 查找开始节点。
func FindStartNode(nodes []FlowNodeDTO) (FlowNodeDTO, error) {
	sorted := SortedNodes(nodes)
	var found *FlowNodeDTO
	for i := range sorted {
		if sorted[i].Type != model.FlowNodeTypeStart {
			continue
		}
		if found != nil {
			return FlowNodeDTO{}, ErrFlowMultipleStarts
		}
		found = &sorted[i]
	}
	if found == nil {
		return FlowNodeDTO{}, ErrFlowMissingStart
	}
	return *found, nil
}

// SortedNodes 返回按 sort、原顺序排列的节点副本。
func SortedNodes(nodes []FlowNodeDTO) []FlowNodeDTO {
	out := make([]FlowNodeDTO, len(nodes))
	copy(out, nodes)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out
}

// PlanResult 节点推进计划：经过的抄送节点 + 命中审批或结束节点。
type PlanResult struct {
	CCs      []FlowNodeDTO
	Approval *FlowNodeDTO
	Fork     *FlowNodeDTO
	Join     *FlowNodeDTO
	Wait     *FlowNodeDTO
	End      *FlowNodeDTO
}

type transitionTrace struct {
	From          string
	To            string
	NodeType      string
	Groups        []conditionGroupTrace
	DefaultUsed   bool
	DefaultReason string
}

type traversalPlan struct {
	Result      PlanResult
	Transitions []transitionTrace
	Updates     []FlowNodeDTO
}

type transitionResolution struct {
	NextNodeKey string
	Trace       transitionTrace
}

type flowUpdatePreviewApplier func(FlowNodeDTO, map[string]any) (bool, error)

// PlanFromStart 从开始节点出发，沿抄送/条件节点推进到首个审批或结束节点。
func PlanFromStart(nodes []FlowNodeDTO, record map[string]any) (PlanResult, error) {
	plan, err := planFromStartWithTransitions(nodes, record)
	return plan.Result, err
}

func planFromStartWithTransitions(nodes []FlowNodeDTO, record map[string]any) (traversalPlan, error) {
	return planFromStartWithTransitionsUsing(nodes, record, nil)
}

func planFromStartWithTransitionsUsing(
	nodes []FlowNodeDTO,
	record map[string]any,
	applyUpdate flowUpdatePreviewApplier,
) (traversalPlan, error) {
	start, err := FindStartNode(nodes)
	if err != nil {
		return traversalPlan{}, err
	}
	return planAfterNodeWithTransitionsUsing(
		nodes, start.NodeKey, record, applyUpdate,
	)
}

// PlanAfterNode 从指定节点之后推进（处理 cc / condition，停在 approval 或 end）。
func PlanAfterNode(nodes []FlowNodeDTO, fromNodeKey string, record map[string]any) (PlanResult, error) {
	plan, err := planAfterNodeWithTransitions(nodes, fromNodeKey, record)
	return plan.Result, err
}

func planAfterNodeWithTransitions(
	nodes []FlowNodeDTO,
	fromNodeKey string,
	record map[string]any,
) (traversalPlan, error) {
	return planAfterNodeWithTransitionsUsing(nodes, fromNodeKey, record, nil)
}

func planAfterNodeWithTransitionsUsing(
	nodes []FlowNodeDTO,
	fromNodeKey string,
	record map[string]any,
	applyUpdate flowUpdatePreviewApplier,
) (traversalPlan, error) {
	sorted := SortedNodes(nodes)
	indexByKey := make(map[string]int, len(sorted))
	for i, n := range sorted {
		indexByKey[n.NodeKey] = i
	}
	fromIdx, ok := indexByKey[fromNodeKey]
	if !ok {
		return traversalPlan{}, fmt.Errorf("%w：%s", ErrNodeReferenceInvalid, fromNodeKey)
	}
	from := sorted[fromIdx]
	resolution, err := resolveNextNodeKeyWithTrace(from, sorted, fromIdx, record)
	if err != nil {
		return traversalPlan{}, err
	}
	nextKey := resolution.NextNodeKey
	plan := traversalPlan{Transitions: []transitionTrace{resolution.Trace}}

	visited := map[string]bool{fromNodeKey: true}
	for nextKey != "" {
		if visited[nextKey] {
			return traversalPlan{}, fmt.Errorf("%w：%s", ErrFlowLoop, nextKey)
		}
		visited[nextKey] = true
		idx, exists := indexByKey[nextKey]
		if !exists {
			return traversalPlan{}, fmt.Errorf("%w：%s", ErrNodeReferenceInvalid, nextKey)
		}
		n := sorted[idx]
		switch n.Type {
		case model.FlowNodeTypeCC:
			plan.Result.CCs = append(plan.Result.CCs, n)
			resolution, err := resolveNextNodeKeyWithTrace(n, sorted, idx, record)
			if err != nil {
				return traversalPlan{}, err
			}
			plan.Transitions = append(plan.Transitions, resolution.Trace)
			nextKey = resolution.NextNodeKey
		case model.FlowNodeTypeCondition:
			resolution, err := resolveConditionNextKeyWithTrace(n, sorted, idx, record)
			if err != nil {
				return traversalPlan{}, err
			}
			plan.Transitions = append(plan.Transitions, resolution.Trace)
			nextKey = resolution.NextNodeKey
		case model.FlowNodeTypeApproval, model.FlowNodeTypeHandle:
			node := n
			plan.Result.Approval = &node
			return plan, nil
		case model.FlowNodeTypeFork:
			node := n
			plan.Result.Fork = &node
			return plan, nil
		case model.FlowNodeTypeJoin:
			node := n
			plan.Result.Join = &node
			return plan, nil
		case model.FlowNodeTypeDelay, model.FlowNodeTypeSubflow:
			node := n
			plan.Result.Wait = &node
			return plan, nil
		case model.FlowNodeTypeUpdate:
			plan.Updates = append(plan.Updates, n)
			shouldContinue := true
			if applyUpdate == nil {
				if err := applyFlowUpdatePreview(n, record); err != nil {
					return traversalPlan{}, err
				}
			} else {
				var err error
				shouldContinue, err = applyUpdate(n, record)
				if err != nil {
					return traversalPlan{}, err
				}
			}
			if !shouldContinue {
				return plan, nil
			}
			resolution, err := resolveNextNodeKeyWithTrace(n, sorted, idx, record)
			if err != nil {
				return traversalPlan{}, err
			}
			plan.Transitions = append(plan.Transitions, resolution.Trace)
			nextKey = resolution.NextNodeKey
		case model.FlowNodeTypeExternal:
			if applyUpdate == nil {
				node := n
				plan.Result.Wait = &node
				return plan, nil
			}
			plan.Updates = append(plan.Updates, n)
			shouldContinue, err := applyUpdate(n, record)
			if err != nil {
				return traversalPlan{}, err
			}
			if !shouldContinue {
				return plan, nil
			}
			resolution, err := resolveNextNodeKeyWithTrace(n, sorted, idx, record)
			if err != nil {
				return traversalPlan{}, err
			}
			plan.Transitions = append(plan.Transitions, resolution.Trace)
			nextKey = resolution.NextNodeKey
		case model.FlowNodeTypeEnd:
			node := n
			plan.Result.End = &node
			return plan, nil
		case model.FlowNodeTypeStart:
			return traversalPlan{}, fmt.Errorf("%w：流程指向开始节点 %s", ErrFlowLoop, n.NodeKey)
		default:
			return traversalPlan{}, fmt.Errorf("%w：%s", ErrNodeTypeInvalid, n.Type)
		}
	}
	return traversalPlan{}, ErrFlowNoNextNode
}

func resolveNextNodeKey(from FlowNodeDTO, sorted []FlowNodeDTO, idx int, record map[string]any) (string, error) {
	resolution, err := resolveNextNodeKeyWithTrace(from, sorted, idx, record)
	return resolution.NextNodeKey, err
}

func resolveNextNodeKeyWithTrace(
	from FlowNodeDTO,
	sorted []FlowNodeDTO,
	idx int,
	record map[string]any,
) (transitionResolution, error) {
	settings := settingsOf(from)
	switch from.Type {
	case model.FlowNodeTypeCondition:
		return resolveConditionNextKeyWithTrace(from, sorted, idx, record)
	default:
		if next := strings.TrimSpace(settings.NextNodeKey); next != "" {
			return transitionResolution{
				NextNodeKey: next,
				Trace: transitionTrace{
					From: from.NodeKey, To: next, NodeType: from.Type,
				},
			}, nil
		}
		if targets := nodeEdgeTargets(from); len(targets) > 0 {
			next := targets[0]
			return transitionResolution{
				NextNodeKey: next,
				Trace: transitionTrace{
					From: from.NodeKey, To: next, NodeType: from.Type,
				},
			}, nil
		}
		next := nextSortedKey(sorted, idx)
		return transitionResolution{
			NextNodeKey: next,
			Trace: transitionTrace{
				From: from.NodeKey, To: next, NodeType: from.Type,
			},
		}, nil
	}
}

func resolveConditionNextKey(n FlowNodeDTO, sorted []FlowNodeDTO, idx int, record map[string]any) (string, error) {
	resolution, err := resolveConditionNextKeyWithTrace(n, sorted, idx, record)
	return resolution.NextNodeKey, err
}

func resolveConditionNextKeyWithTrace(
	n FlowNodeDTO,
	sorted []FlowNodeDTO,
	idx int,
	record map[string]any,
) (transitionResolution, error) {
	settings := settingsOf(n)
	prop := nodePropertyMap(n)
	trace := transitionTrace{From: n.NodeKey, NodeType: n.Type}
	if target, handled, groups, missReason, err := evaluateConditionGroupsDetailed(prop, record, n.NodeKey); err != nil {
		return transitionResolution{}, err
	} else if handled {
		trace.Groups = groups
		if target != "" {
			trace.To = target
			return transitionResolution{NextNodeKey: target, Trace: trace}, nil
		}
		next := conditionGroupsDefaultTarget(prop, settings, sorted, idx)
		trace.To = next
		trace.DefaultUsed = true
		trace.DefaultReason = missReason
		return transitionResolution{NextNodeKey: next, Trace: trace}, nil
	}
	if n.ConditionJSON != nil {
		ok, err := EvaluateCondition(n.ConditionJSON, record)
		if err != nil {
			return transitionResolution{}, fmt.Errorf("节点 %s 条件判断失败：%w", n.NodeKey, err)
		}
		if ok {
			if next := strings.TrimSpace(settings.NextNodeKey); next != "" {
				trace.To = next
				return transitionResolution{NextNodeKey: next, Trace: trace}, nil
			}
			next := nextSortedKey(sorted, idx)
			trace.To = next
			return transitionResolution{NextNodeKey: next, Trace: trace}, nil
		}
		trace.DefaultUsed = true
		trace.DefaultReason = "旧条件判断未命中"
		if next := strings.TrimSpace(settings.ElseNodeKey); next != "" {
			trace.To = next
			return transitionResolution{NextNodeKey: next, Trace: trace}, nil
		}
		next := nextSortedKey(sorted, idx)
		trace.To = next
		return transitionResolution{NextNodeKey: next, Trace: trace}, nil
	}
	trace.DefaultUsed = true
	trace.DefaultReason = "条件节点未配置条件，使用默认出口"
	if fallback := firstString(prop, "defaultTransitionNodeId"); fallback != "" {
		trace.To = fallback
		return transitionResolution{NextNodeKey: fallback, Trace: trace}, nil
	}
	next := nextSortedKey(sorted, idx)
	trace.To = next
	return transitionResolution{NextNodeKey: next, Trace: trace}, nil
}

func nextSortedKey(sorted []FlowNodeDTO, idx int) string {
	if idx+1 < len(sorted) {
		return sorted[idx+1].NodeKey
	}
	return ""
}

func settingsOf(n FlowNodeDTO) NodeSettings {
	if n.SettingsJSON == nil {
		return NodeSettings{}
	}
	return *n.SettingsJSON
}

// EvaluateCondition 对记录执行条件判断。操作符：eq/ne/neq/gt/gte/lt/lte/in/contains/not_contains/empty/not_empty。
func EvaluateCondition(cond *NodeCondition, record map[string]any) (bool, error) {
	if err := ValidateCondition(cond); err != nil {
		return false, err
	}
	field := strings.TrimSpace(cond.Field)
	actual, exists := record[field]
	if !exists {
		if v, ok := record[field+"_id"]; ok {
			actual = v
			exists = true
		}
	}
	if !exists {
		actual = nil
	}
	switch cond.Op {
	case "eq":
		return valuesEqual(actual, cond.Value), nil
	case "ne", "neq":
		return !valuesEqual(actual, cond.Value), nil
	case "gt", "gte", "lt", "lte":
		cmp, ok := compareValues(actual, cond.Value)
		if !ok {
			return false, nil
		}
		switch cond.Op {
		case "gt":
			return cmp > 0, nil
		case "gte":
			return cmp >= 0, nil
		case "lt":
			return cmp < 0, nil
		default:
			return cmp <= 0, nil
		}
	case "in":
		return valueIn(actual, cond.Value)
	case "contains":
		return valueContains(actual, cond.Value)
	case "not_contains":
		matched, err := valueContains(actual, cond.Value)
		if err != nil {
			return false, err
		}
		return !matched, nil
	case "empty":
		return isConditionEmpty(actual), nil
	case "not_empty":
		return !isConditionEmpty(actual), nil
	default:
		return false, ErrNodeConditionInvalid
	}
}

func isConditionEmpty(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	if items, ok := anySlice(v); ok {
		return len(items) == 0
	}
	return false
}

func valuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if comparison, ok := compareWorkflowNumbers(a, b); ok {
		return comparison == 0
	}
	if _, isBool := a.(bool); isBool {
		ab, _ := boolValue(a)
		if bb, bok := boolValue(b); bok {
			return ab == bb
		}
	}
	if _, isBool := b.(bool); isBool {
		bb, _ := boolValue(b)
		if ab, aok := boolValue(a); aok {
			return ab == bb
		}
	}
	if at, aok := timeValue(a); aok {
		if bt, bok := timeValue(b); bok {
			return at.Equal(bt)
		}
	}
	if as, aok := stringSliceValue(a); aok {
		if bs, bok := stringSliceValue(b); bok {
			if len(as) != len(bs) {
				return false
			}
			for i := range as {
				if as[i] != bs[i] {
					return false
				}
			}
			return true
		}
	}
	return toStrValue(a) == toStrValue(b)
}

func compareValues(a, b any) (int, bool) {
	if a == nil || b == nil {
		return 0, false
	}
	if comparison, ok := compareWorkflowNumbers(a, b); ok {
		return comparison, true
	}
	if at, aok := timeValue(a); aok {
		if bt, bok := timeValue(b); bok {
			switch {
			case at.Before(bt):
				return -1, true
			case at.After(bt):
				return 1, true
			default:
				return 0, true
			}
		}
	}
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		return strings.Compare(as, bs), true
	}
	return 0, false
}

func compareWorkflowNumbers(left, right any) (int, bool) {
	if isNativeNumber(left) || isNativeNumber(right) {
		return decimal.Compare(left, right)
	}
	if !canonicalDecimalText(left) || !canonicalDecimalText(right) {
		return 0, false
	}
	return decimal.Compare(left, right)
}

func isNativeNumber(value any) bool {
	switch value.(type) {
	case json.Number, float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return true
	default:
		return false
	}
}

func canonicalDecimalText(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	normalized, ok := decimal.Normalize(text)
	return ok && normalized == strings.TrimSpace(text)
}

func valueIn(actual, expected any) (bool, error) {
	items, ok := anySlice(expected)
	if !ok {
		return false, fmt.Errorf("%w：in 操作的 value 必须是数组", ErrNodeConditionInvalid)
	}
	for _, item := range items {
		if valuesEqual(actual, item) {
			return true, nil
		}
	}
	return false, nil
}

func valueContains(actual, expected any) (bool, error) {
	if actual == nil {
		return false, nil
	}
	if s, ok := actual.(string); ok {
		return strings.Contains(s, toStrValue(expected)), nil
	}
	if items, ok := anySlice(actual); ok {
		for _, item := range items {
			if valuesEqual(item, expected) {
				return true, nil
			}
		}
		return false, nil
	}
	return false, nil
}

func anySlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	case []int64:
		out := make([]any, len(x))
		for i, n := range x {
			out[i] = n
		}
		return out, true
	case []float64:
		out := make([]any, len(x))
		for i, n := range x {
			out[i] = n
		}
		return out, true
	default:
		return nil, false
	}
}

func stringSliceValue(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		return x, true
	case []any:
		out := make([]string, len(x))
		for i, item := range x {
			out[i] = toStrValue(item)
		}
		return out, true
	default:
		return nil, false
	}
}

func boolValue(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		return b, err == nil
	default:
		return false, false
	}
}

func timeValue(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case string:
		for _, layout := range []string{
			time.RFC3339Nano, time.RFC3339,
			"2006-01-02 15:04:05.999999-07",
			"2006-01-02 15:04:05",
			"2006-01-02",
		} {
			if t, err := time.Parse(layout, strings.TrimSpace(x)); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func toStrValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", x)
	}
}

// ApproverResolver 审批人解析数据源接口（便于无数据库单测）。
type ApproverResolver interface {
	UsersByRoleIDs(roleIDs []int64) ([]int64, error)
	DeptLeader(deptID int64) (int64, error)
}

// ResolveApprovers 按节点配置解析审批人/抄送人用户 ID（旧调用入口）。
func ResolveApprovers(node *FlowNodeDTO, applicantDeptID int64, resolver ApproverResolver) ([]int64, error) {
	return ResolveApproversWithApplicant(node, 0, applicantDeptID, resolver)
}

// ResolveApproversWithApplicant 按节点配置解析审批人/抄送人用户 ID（支持发起人类型）。
func ResolveApproversWithApplicant(node *FlowNodeDTO, applicantUID, applicantDeptID int64, resolver ApproverResolver) ([]int64, error) {
	if node == nil {
		return nil, ErrNodeApproverRequired
	}
	var ids []int64
	switch node.ApproverType {
	case model.ApproverTypeInitiator:
		if applicantUID <= 0 {
			return nil, fmt.Errorf("%w：节点 %s 无法解析流程发起人", ErrNoApproverResolved, node.NodeKey)
		}
		ids = append(ids, applicantUID)
	case model.ApproverTypeUser:
		ids = append(ids, node.ApproverIDsJSON...)
	case model.ApproverTypeRole:
		if resolver == nil {
			return nil, fmt.Errorf("%w：缺少角色解析器", ErrNoApproverResolved)
		}
		roleIDs := positiveIDs(node.ApproverIDsJSON)
		if len(roleIDs) == 0 {
			return nil, fmt.Errorf("%w：节点 %s 未配置角色", ErrNoApproverResolved, node.NodeKey)
		}
		found, err := resolver.UsersByRoleIDs(roleIDs)
		if err != nil {
			return nil, err
		}
		ids = append(ids, found...)
	case model.ApproverTypeDeptLeader:
		deptID := firstID(node.ApproverIDsJSON)
		if deptID <= 0 {
			return nil, fmt.Errorf("%w：节点 %s 未配置部门", ErrDeptLeaderNotFound, node.NodeKey)
		}
		leader, err := resolveDeptLeader(resolver, deptID)
		if err != nil {
			return nil, err
		}
		ids = append(ids, leader)
	case model.ApproverTypeInitiatorDeptLeader:
		leader, err := resolveDeptLeader(resolver, applicantDeptID)
		if err != nil {
			return nil, err
		}
		ids = append(ids, leader)
	case "":
		if len(node.ApproverIDsJSON) == 0 {
			return nil, fmt.Errorf("%w：节点 %s 未配置审批人", ErrNoApproverResolved, node.NodeKey)
		}
		ids = append(ids, node.ApproverIDsJSON...)
	default:
		return nil, fmt.Errorf("%w：%s", ErrNodeApproverTypeInvalid, node.ApproverType)
	}
	ids = positiveIDs(ids)
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w：节点 %s", ErrNoApproverResolved, node.NodeKey)
	}
	return ids, nil
}

func resolveNodeApprovers(
	node *FlowNodeDTO,
	applicantUID, applicantDeptID int64,
	record map[string]any,
	resolver ApproverResolver,
) ([]int64, error) {
	if node == nil {
		return nil, ErrNodeApproverRequired
	}
	prop := nodePropertyMap(*node)
	if len(prop) == 0 {
		return ResolveApproversWithApplicant(node, applicantUID, applicantDeptID, resolver)
	}
	handlerType, hasHandlerType := intOf(prop["handlerType"])
	if !hasHandlerType {
		if list := nodePropertyAssigneeList(prop); len(list) > 0 {
			return resolveAssigneeList(list, resolver)
		}
		return ResolveApproversWithApplicant(node, applicantUID, applicantDeptID, resolver)
	}
	switch handlerType {
	case 1:
		if applicantUID <= 0 {
			return nil, fmt.Errorf("%w：节点 %s 无法解析流程发起人", ErrNoApproverResolved, node.NodeKey)
		}
		return []int64{applicantUID}, nil
	case 2:
		return resolveDeptLeaderApprovers(node, prop, applicantDeptID, record, resolver)
	case 3, 4:
		list := nodePropertyAssigneeList(prop)
		if len(list) > 0 {
			return resolveAssigneeList(list, resolver)
		}
		return ResolveApproversWithApplicant(node, applicantUID, applicantDeptID, resolver)
	case 6:
		return resolveFormMemberApprovers(node, prop, record)
	default:
		return nil, fmt.Errorf("%w：%s", ErrNodeApproverTypeInvalid, node.ApproverType)
	}
}

func nodePropertyAssigneeList(prop map[string]any) []map[string]any {
	for _, key := range []string{"assigneeList", "handlerTagRoleList", "copyerAssigneeList"} {
		if list := normalizeAssigneeSafe(prop[key]); len(list) > 0 {
			return list
		}
	}
	return nil
}

func resolveAssigneeList(list []map[string]any, resolver ApproverResolver) ([]int64, error) {
	var ids []int64
	for _, item := range list {
		target, ok := int64Of(firstNonNil(item["targetId"], item["target_id"], item["id"]))
		if !ok || target <= 0 {
			continue
		}
		typ, _ := intOf(item["type"])
		switch typ {
		case 1:
			ids = append(ids, target)
		case 2:
			if resolver == nil {
				return nil, fmt.Errorf("%w：缺少角色解析器", ErrNoApproverResolved)
			}
			found, err := resolver.UsersByRoleIDs([]int64{target})
			if err != nil {
				return nil, err
			}
			ids = append(ids, found...)
		case 4:
			leader, err := resolveDeptLeader(resolver, target)
			if err != nil {
				return nil, err
			}
			ids = append(ids, leader)
		}
	}
	ids = positiveIDs(ids)
	if len(ids) == 0 {
		return nil, ErrNoApproverResolved
	}
	return ids, nil
}

func resolveDeptLeaderApprovers(
	node *FlowNodeDTO,
	prop map[string]any,
	applicantDeptID int64,
	record map[string]any,
	resolver ApproverResolver,
) ([]int64, error) {
	sourceType := 1
	if n, ok := intOf(prop["deptSourceType"]); ok && n >= 1 && n <= 4 {
		sourceType = n
	}
	var deptIDs []int64
	switch sourceType {
	case 1:
		deptIDs = appendPositiveID(deptIDs, applicantDeptID)
	case 2:
		for _, item := range normalizeFlowDeptListSafe(firstNonNil(prop["customDepts"], prop["deptList"])) {
			if id, ok := int64Of(firstNonNil(item["deptId"], item["dept_id"], item["id"])); ok {
				deptIDs = appendPositiveID(deptIDs, id)
			}
		}
		if len(deptIDs) == 0 {
			for _, item := range normalizeAssigneeSafe(prop["assigneeList"]) {
				if typ, _ := intOf(item["type"]); typ == 4 {
					if id, ok := int64Of(item["targetId"]); ok {
						deptIDs = appendPositiveID(deptIDs, id)
					}
				}
			}
		}
	case 3:
		fieldID := firstString(prop, "formDeptFieldId", "form_dept_field_id")
		if fieldID != "" && record != nil {
			value, exists := record[fieldID]
			if !exists {
				value = record[fieldID+"_id"]
			}
			for _, id := range extractRecordIDs(value, false) {
				deptIDs = appendPositiveID(deptIDs, id)
			}
		}
		if len(deptIDs) == 0 {
			deptIDs = appendPositiveID(deptIDs, applicantDeptID)
		}
	case 4:
		deptIDs = appendPositiveID(deptIDs, applicantDeptID)
	}
	if len(deptIDs) == 0 {
		return nil, fmt.Errorf("%w：节点 %s 未配置部门", ErrDeptLeaderNotFound, node.NodeKey)
	}
	var ids []int64
	var lastErr error
	for _, deptID := range deptIDs {
		leader, err := resolveDeptLeader(resolver, deptID)
		if err != nil {
			if !errors.Is(err, ErrDeptLeaderNotFound) {
				return nil, err
			}
			lastErr = err
			continue
		}
		ids = append(ids, leader)
	}
	ids = positiveIDs(ids)
	if len(ids) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("%w：节点 %s", ErrDeptLeaderNotFound, node.NodeKey)
	}
	return ids, nil
}

func normalizeFlowDeptListSafe(v any) []map[string]any {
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
			continue
		}
		if id, ok := int64Of(item); ok {
			out = append(out, map[string]any{"deptId": id})
		}
	}
	return out
}

func resolveFormMemberApprovers(
	node *FlowNodeDTO,
	prop map[string]any,
	record map[string]any,
) ([]int64, error) {
	fieldIDs := normalizeNodeToValue(prop["formMemberFieldIds"])
	if len(fieldIDs) == 0 {
		return nil, fmt.Errorf("%w：节点 %s 未选择表单人员字段", ErrNodeApproverRequired, node.NodeKey)
	}
	var ids []int64
	for _, fieldID := range fieldIDs {
		if record == nil {
			continue
		}
		value, exists := record[fieldID]
		if !exists {
			value = record[fieldID+"_id"]
		}
		for _, id := range extractRecordIDs(value, true) {
			ids = appendPositiveID(ids, id)
		}
	}
	ids = positiveIDs(ids)
	if len(ids) == 0 {
		nodeLabel := strings.TrimSpace(node.Name)
		if nodeLabel == "" {
			nodeLabel = "未命名节点"
		}
		return nil, fmt.Errorf("%w：节点「%s」未填写有效的人员字段。请补充人员后重试；如果字段为只读，请联系发起人或流程管理员处理", ErrNoApproverResolved, nodeLabel)
	}
	return ids, nil
}

func extractRecordIDs(v any, skipType4 bool) []int64 {
	var ids []int64
	switch x := v.(type) {
	case nil:
		return nil
	case int:
		ids = appendPositiveID(ids, int64(x))
	case int32:
		ids = appendPositiveID(ids, int64(x))
	case int64:
		ids = appendPositiveID(ids, x)
	case float64:
		if x == float64(int64(x)) {
			ids = appendPositiveID(ids, int64(x))
		}
	case float32:
		ids = appendPositiveID(ids, int64(x))
	case json.Number:
		if n, err := x.Int64(); err == nil {
			ids = appendPositiveID(ids, n)
		}
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			ids = appendPositiveID(ids, n)
			return ids
		}
		var decoded any
		if err := jsoncodec.Unmarshal([]byte(s), &decoded); err == nil {
			return extractRecordIDs(decoded, skipType4)
		}
	case []any:
		for _, item := range x {
			ids = append(ids, extractRecordIDs(item, skipType4)...)
		}
	case []int64:
		for _, item := range x {
			ids = appendPositiveID(ids, item)
		}
	case []int:
		for _, item := range x {
			ids = appendPositiveID(ids, int64(item))
		}
	case []float64:
		for _, item := range x {
			ids = append(ids, extractRecordIDs(item, skipType4)...)
		}
	case []string:
		for _, item := range x {
			ids = append(ids, extractRecordIDs(item, skipType4)...)
		}
	case map[string]any:
		if skipType4 {
			if typ, ok := intOf(x["type"]); ok && typ == 4 {
				return nil
			}
		}
		for _, key := range []string{"targetId", "target_id", "id", "value", "userId", "user_id", "uid", "deptId", "dept_id"} {
			if raw, exists := x[key]; exists {
				if id, ok := int64Of(raw); ok && id > 0 {
					ids = appendPositiveID(ids, id)
					return ids
				}
			}
		}
	}
	return uniquePositiveIDs(ids)
}

func appendPositiveID(ids []int64, id int64) []int64 {
	if id <= 0 {
		return ids
	}
	return append(ids, id)
}

func resolveDeptLeader(resolver ApproverResolver, deptID int64) (int64, error) {
	if deptID <= 0 {
		return 0, ErrDeptLeaderNotFound
	}
	if resolver == nil {
		return 0, fmt.Errorf("%w：缺少部门解析器", ErrDeptLeaderNotFound)
	}
	leader, err := resolver.DeptLeader(deptID)
	if err != nil {
		return 0, err
	}
	if leader <= 0 {
		return 0, fmt.Errorf("%w：dept_id=%d", ErrDeptLeaderNotFound, deptID)
	}
	return leader, nil
}

func positiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func firstID(ids []int64) int64 {
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// deptLeaderRecord 仅映射 ya_dept 的 id/leader_uid，避免修改他模块模型定义。
type deptLeaderRecord struct {
	ID        int64 `gorm:"column:id"`
	LeaderUID int64 `gorm:"column:leader_uid"`
}

// TableName 绑定到 ya_dept。
func (deptLeaderRecord) TableName() string { return "ya_dept" }

// dbApproverResolver GORM 实现：角色成员与部门负责人查询。
type dbApproverResolver struct {
	db *gorm.DB
}

func (r dbApproverResolver) UsersByRoleIDs(roleIDs []int64) ([]int64, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	var ids []int64
	err := r.db.Model(&model.User{}).
		Joins("JOIN ya_user_role ON ya_user_role.user_id = ya_user.id").
		Where("ya_user_role.role_id IN ? AND ya_user.status = ?", roleIDs, model.UserStatusEnabled).
		Distinct("ya_user.id").
		Pluck("ya_user.id", &ids).Error
	return ids, err
}

func (r dbApproverResolver) DeptLeader(deptID int64) (int64, error) {
	if deptID <= 0 {
		return 0, fmt.Errorf("%w：dept_id=%d", ErrDeptLeaderNotFound, deptID)
	}
	var dept deptLeaderRecord
	err := r.db.Model(&deptLeaderRecord{}).Select("id, leader_uid").Where("id = ?", deptID).Take(&dept).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, fmt.Errorf("%w：dept_id=%d", ErrDeptLeaderNotFound, deptID)
	}
	if err != nil {
		return 0, err
	}
	if dept.LeaderUID <= 0 {
		return 0, fmt.Errorf("%w：dept_id=%d 未设置 leader_uid", ErrDeptLeaderNotFound, deptID)
	}
	var user model.User
	err = r.db.Where("id = ? AND status = ?", dept.LeaderUID, model.UserStatusEnabled).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, fmt.Errorf("%w：dept_id=%d leader_uid=%d 用户不可用", ErrDeptLeaderNotFound, deptID, dept.LeaderUID)
	}
	if err != nil {
		return 0, err
	}
	return user.ID, nil
}
