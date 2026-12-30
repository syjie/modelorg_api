package workflow

import (
	"fmt"
	"sort"
	"strings"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
)

type parallelRegion struct {
	Fork          FlowNodeDTO
	Join          FlowNodeDTO
	BranchTargets []string
	BranchNodes   []map[string]struct{}
	Members       map[string]struct{}
}

func validateParallelNodeConfig(node FlowNodeDTO) error {
	prop := nodePropertyMap(node)
	switch node.Type {
	case model.FlowNodeTypeFork:
		mode := strings.ToLower(strings.TrimSpace(firstString(prop, "joinMode", "join_mode")))
		if mode != "" && mode != "all" {
			return fmt.Errorf("%w：%s", ErrParallelJoinModeUnsupported, mode)
		}
		if raw, exists := prop["requiredCount"]; exists && raw != nil {
			count, ok := intOf(raw)
			if !ok || count < 0 {
				return fmt.Errorf("%w：分叉节点 requiredCount 必须是非负整数", ErrFlowJSONInvalid)
			}
		}
	case model.FlowNodeTypeJoin:
		mode := strings.ToLower(strings.TrimSpace(firstString(prop, "joinMode", "join_mode")))
		if mode != "" && mode != "all" {
			return fmt.Errorf("%w：%s", ErrParallelJoinModeUnsupported, mode)
		}
		if raw, exists := prop["requiredCount"]; exists && raw != nil {
			count, ok := intOf(raw)
			if !ok || count < 0 {
				return fmt.Errorf("%w：汇合节点 requiredCount 必须是非负整数", ErrFlowJSONInvalid)
			}
		}
	}
	return nil
}

func analyzeParallelRegions(nodes []FlowNodeDTO) ([]parallelRegion, error) {
	sorted := SortedNodes(nodes)
	byKey := make(map[string]FlowNodeDTO, len(sorted))
	forkIndexes := make([]int, 0)
	joinIndexes := make([]int, 0)
	for index := range sorted {
		byKey[sorted[index].NodeKey] = sorted[index]
		switch sorted[index].Type {
		case model.FlowNodeTypeFork:
			forkIndexes = append(forkIndexes, index)
		case model.FlowNodeTypeJoin:
			joinIndexes = append(joinIndexes, index)
		}
	}
	if len(forkIndexes) == 0 && len(joinIndexes) == 0 {
		return nil, nil
	}

	regions := make([]parallelRegion, 0, len(forkIndexes))
	joinToFork := make(map[string]string, len(joinIndexes))
	memberToFork := make(map[string]string)
	for _, index := range forkIndexes {
		fork := sorted[index]
		region, err := analyzeParallelFork(fork, sorted, byKey)
		if err != nil {
			return nil, err
		}
		if owner, exists := joinToFork[region.Join.NodeKey]; exists {
			return nil, fmt.Errorf(
				"%w：汇合节点 %s 同时被分叉 %s 和 %s 使用",
				ErrParallelStructureInvalid, region.Join.NodeKey, owner, fork.NodeKey,
			)
		}
		joinToFork[region.Join.NodeKey] = fork.NodeKey
		for member := range region.Members {
			if owner, exists := memberToFork[member]; exists {
				return nil, fmt.Errorf(
					"%w：节点 %s 同时位于分叉 %s 和 %s 的并行区，禁止嵌套或交叉",
					ErrParallelStructureInvalid, member, owner, fork.NodeKey,
				)
			}
			memberToFork[member] = fork.NodeKey
		}
		regions = append(regions, region)
	}

	matchedJoins := make(map[string]struct{}, len(regions))
	for index := range regions {
		region := &regions[index]
		matchedJoins[region.Join.NodeKey] = struct{}{}
		if err := validateParallelRegionEdges(*region, sorted); err != nil {
			return nil, err
		}
	}
	for _, index := range joinIndexes {
		join := sorted[index]
		if _, exists := matchedJoins[join.NodeKey]; !exists {
			return nil, fmt.Errorf(
				"%w：汇合节点 %s 没有唯一的成对分叉",
				ErrParallelStructureInvalid, join.NodeKey,
			)
		}
	}
	return regions, nil
}

func analyzeParallelFork(
	fork FlowNodeDTO,
	sorted []FlowNodeDTO,
	byKey map[string]FlowNodeDTO,
) (parallelRegion, error) {
	targets := uniqueStrings(nodeEdgeTargets(fork))
	if len(targets) < 2 {
		return parallelRegion{}, fmt.Errorf(
			"%w：分叉节点 %s 至少需要两个分支出口",
			ErrParallelStructureInvalid, fork.NodeKey,
		)
	}
	for _, target := range targets {
		if _, exists := byKey[target]; !exists {
			return parallelRegion{}, fmt.Errorf(
				"%w：分叉节点 %s 指向不存在的节点 %s",
				ErrParallelStructureInvalid, fork.NodeKey, target,
			)
		}
	}

	terminals := make(map[string]struct{})
	branchSets := make([]map[string]struct{}, 0, len(targets))
	for _, target := range targets {
		set, branchTerminals, err := traceParallelBranch(fork.NodeKey, target, byKey)
		if err != nil {
			return parallelRegion{}, err
		}
		if len(branchTerminals) != 1 {
			return parallelRegion{}, fmt.Errorf(
				"%w：分叉节点 %s 的分支 %s 存在未闭合出口",
				ErrParallelStructureInvalid, fork.NodeKey, target,
			)
		}
		for terminal := range branchTerminals {
			terminals[terminal] = struct{}{}
		}
		branchSets = append(branchSets, set)
	}
	if len(terminals) != 1 {
		for terminal := range terminals {
			if strings.HasPrefix(terminal, "end:") {
				return parallelRegion{}, fmt.Errorf(
					"%w：分叉节点 %s 存在提前结束或未闭合的分支",
					ErrParallelStructureInvalid, fork.NodeKey,
				)
			}
		}
		return parallelRegion{}, fmt.Errorf(
			"%w：分叉节点 %s 的各分支未汇入同一个汇合节点",
			ErrParallelStructureInvalid, fork.NodeKey,
		)
	}
	var joinKey string
	for terminal := range terminals {
		joinKey = terminal
	}
	join, exists := byKey[joinKey]
	if !exists || join.Type != model.FlowNodeTypeJoin {
		return parallelRegion{}, fmt.Errorf(
			"%w：分叉节点 %s 的分支必须全部进入汇合节点，不能提前结束",
			ErrParallelStructureInvalid, fork.NodeKey,
		)
	}
	for first := 0; first < len(branchSets); first++ {
		for second := first + 1; second < len(branchSets); second++ {
			for member := range branchSets[first] {
				if _, merged := branchSets[second][member]; merged {
					return parallelRegion{}, fmt.Errorf(
						"%w：分叉节点 %s 的两个分支在汇合节点前提前合并到 %s",
						ErrParallelStructureInvalid, fork.NodeKey, member,
					)
				}
			}
		}
	}

	members := make(map[string]struct{})
	for _, set := range branchSets {
		for member := range set {
			members[member] = struct{}{}
		}
	}
	prop := nodePropertyMap(fork)
	if expected := strings.TrimSpace(firstString(prop, "joinNodeId", "join_node_id")); expected != "" &&
		expected != join.NodeKey {
		return parallelRegion{}, fmt.Errorf(
			"%w：分叉节点 %s 配置的汇合节点 %s 与实际汇合 %s 不一致",
			ErrParallelStructureInvalid, fork.NodeKey, expected, join.NodeKey,
		)
	}
	if err := validateParallelModeConfig(fork, len(targets)); err != nil {
		return parallelRegion{}, err
	}
	if err := validateParallelModeConfig(join, len(targets)); err != nil {
		return parallelRegion{}, err
	}
	if expected := strings.TrimSpace(firstString(nodePropertyMap(join), "forkNodeId", "fork_node_id")); expected != "" &&
		expected != fork.NodeKey {
		return parallelRegion{}, fmt.Errorf(
			"%w：汇合节点 %s 配置的分叉节点 %s 与实际分叉 %s 不一致",
			ErrParallelStructureInvalid, join.NodeKey, expected, fork.NodeKey,
		)
	}

	_ = sorted
	return parallelRegion{
		Fork: fork, Join: join, BranchTargets: targets,
		BranchNodes: branchSets, Members: members,
	}, nil
}

func validateParallelModeConfig(node FlowNodeDTO, branchCount int) error {
	prop := nodePropertyMap(node)
	mode := strings.ToLower(strings.TrimSpace(firstString(prop, "joinMode", "join_mode")))
	if mode != "" && mode != "all" {
		return fmt.Errorf("%w：%s", ErrParallelJoinModeUnsupported, mode)
	}
	if raw, exists := prop["requiredCount"]; exists && raw != nil {
		count, ok := intOf(raw)
		if !ok || count < 0 {
			return fmt.Errorf("%w：节点 %s requiredCount 必须是非负整数", ErrFlowJSONInvalid, node.NodeKey)
		}
		if count != 0 && count != branchCount {
			return fmt.Errorf(
				"%w：节点 %s 当前仅支持全部分支完成，requiredCount=%d，分支数=%d",
				ErrParallelJoinModeUnsupported, node.NodeKey, count, branchCount,
			)
		}
	}
	return nil
}

func traceParallelBranch(
	forkKey string,
	target string,
	byKey map[string]FlowNodeDTO,
) (map[string]struct{}, map[string]struct{}, error) {
	members := make(map[string]struct{})
	terminals := make(map[string]struct{})
	queue := []string{target}
	visited := make(map[string]struct{})
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		if _, seen := visited[key]; seen {
			continue
		}
		visited[key] = struct{}{}
		node, exists := byKey[key]
		if !exists {
			return nil, nil, fmt.Errorf(
				"%w：分叉节点 %s 的分支指向不存在的节点 %s",
				ErrParallelStructureInvalid, forkKey, key,
			)
		}
		switch node.Type {
		case model.FlowNodeTypeJoin:
			terminals[key] = struct{}{}
			continue
		case model.FlowNodeTypeEnd:
			terminals["end:"+key] = struct{}{}
			continue
		case model.FlowNodeTypeFork:
			return nil, nil, fmt.Errorf(
				"%w：当前版本不支持并行区内的嵌套分叉 %s",
				ErrParallelStructureInvalid, key,
			)
		case model.FlowNodeTypeStart:
			return nil, nil, fmt.Errorf(
				"%w：并行分支 %s 回指开始节点",
				ErrParallelStructureInvalid, key,
			)
		}
		members[key] = struct{}{}
		targets := uniqueStrings(flowNodeGraphTargets(node))
		if len(targets) == 0 {
			terminals["end:"+key] = struct{}{}
			continue
		}
		queue = append(queue, targets...)
	}
	return members, terminals, nil
}

func validateParallelRegionEdges(region parallelRegion, nodes []FlowNodeDTO) error {
	branchByMember := make(map[string]int, len(region.Members))
	for branch, members := range region.BranchNodes {
		for member := range members {
			branchByMember[member] = branch
		}
	}
	incoming := make(map[string][]string)
	for _, node := range nodes {
		for _, target := range uniqueStrings(flowNodeGraphTargets(node)) {
			incoming[target] = append(incoming[target], node.NodeKey)
		}
	}
	for member := range region.Members {
		for _, source := range incoming[member] {
			if source == region.Fork.NodeKey {
				continue
			}
			if _, sameRegion := region.Members[source]; !sameRegion {
				return fmt.Errorf(
					"%w：节点 %s 从并行区外跳入分支节点 %s",
					ErrParallelStructureInvalid, source, member,
				)
			}
		}
	}
	for _, source := range incoming[region.Join.NodeKey] {
		if source == region.Fork.NodeKey {
			continue
		}
		if _, member := region.Members[source]; member {
			continue
		}
		return fmt.Errorf(
			"%w：节点 %s 从并行区外跳入汇合节点 %s",
			ErrParallelStructureInvalid, source, region.Join.NodeKey,
		)
	}
	_ = branchByMember
	return nil
}

func flowNodeGraphTargets(node FlowNodeDTO) []string {
	targets := append([]string(nil), nodeEdgeTargets(node)...)
	switch node.Type {
	case model.FlowNodeTypeCondition:
		prop := nodePropertyMap(node)
		for _, group := range normalizeGroupsSafe(prop["groupConditions"]) {
			if target := firstString(group, "targetNodeId"); target != "" {
				targets = append(targets, target)
			}
		}
		if target := firstString(prop, "defaultTransitionNodeId"); target != "" {
			targets = append(targets, target)
		}
	case model.FlowNodeTypeExternal:
		config, err := flowExternalRequestActionConfig(nodePropertyMap(node))
		if err == nil {
			if route := config.failureRoute(); route != "" {
				targets = append(targets, route)
			}
		}
	case model.FlowNodeTypeSubflow:
		config, err := flowSubflowActionConfig(nodePropertyMap(node))
		if err == nil {
			for _, route := range []string{
				config.RejectRoute, config.CloseRoute, config.TimeoutRoute,
			} {
				if route != "" {
					targets = append(targets, route)
				}
			}
		}
	}
	return uniqueStrings(targets)
}

func validateParallelFlowGraph(nodes []FlowNodeDTO) error {
	_, err := analyzeParallelRegions(nodes)
	return err
}

func parallelRegionForFork(nodes []FlowNodeDTO, forkKey string) (parallelRegion, error) {
	regions, err := analyzeParallelRegions(nodes)
	if err != nil {
		return parallelRegion{}, err
	}
	for _, region := range regions {
		if region.Fork.NodeKey == forkKey {
			return region, nil
		}
	}
	return parallelRegion{}, fmt.Errorf(
		"%w：分叉节点 %s 没有成对汇合",
		ErrParallelStructureInvalid, forkKey,
	)
}

func parallelRegionForJoin(nodes []FlowNodeDTO, joinKey string) (parallelRegion, error) {
	regions, err := analyzeParallelRegions(nodes)
	if err != nil {
		return parallelRegion{}, err
	}
	for _, region := range regions {
		if region.Join.NodeKey == joinKey {
			return region, nil
		}
	}
	return parallelRegion{}, fmt.Errorf(
		"%w：汇合节点 %s 没有成对分叉",
		ErrParallelStructureInvalid, joinKey,
	)
}

func collectParallelDesignIssues(
	nodes []FlowNodeDTO,
	sourceEntityID int64,
	indexByKey map[string]int,
	sourceFields []model.EntityField,
) []design.Issue {
	regions, err := analyzeParallelRegions(nodes)
	if err != nil {
		return []design.Issue{{
			Rule: "parallel.structure_invalid", Severity: design.SeverityError,
			Step: "flow", Path: "flow_json",
			Message: err.Error(),
		}}
	}
	issues := make([]design.Issue, 0)
	for _, region := range regions {
		conflicts := parallelWriteConflicts(
			region, nodes, sourceEntityID, sourceFields,
		)
		for _, conflict := range conflicts {
			issues = append(issues, design.Issue{
				Rule: "parallel.field_conflict", Severity: design.SeverityError,
				Step: "flow", NodeID: region.Fork.NodeKey, Field: conflict,
				Path: fmt.Sprintf(
					"flow_json[%d].nodeTo", indexByKey[region.Fork.NodeKey],
				),
				Message: fmt.Sprintf(
					"并行区 %s → %s 的多个分支都会写字段 %s",
					region.Fork.NodeKey, region.Join.NodeKey, conflict,
				),
			})
		}
	}
	return issues
}

func parallelWriteConflicts(
	region parallelRegion,
	nodes []FlowNodeDTO,
	sourceEntityID int64,
	sourceFields []model.EntityField,
) []string {
	byKey := make(map[string]FlowNodeDTO, len(nodes))
	for _, node := range nodes {
		byKey[node.NodeKey] = node
	}
	owners := make(map[string]map[int]struct{})
	for branch, members := range region.BranchNodes {
		writes := make(map[string]struct{})
		for member := range members {
			node, exists := byKey[member]
			if !exists {
				continue
			}
			switch node.Type {
			case model.FlowNodeTypeApproval, model.FlowNodeTypeHandle:
				fields := editablePermissionFields(nodePropertyMap(node))
				if len(nodeFieldPermissionMap(node)) == 0 {
					fields = enabledSourceFieldNames(sourceFields)
				}
				for _, field := range fields {
					writes["field:"+field] = struct{}{}
				}
			case model.FlowNodeTypeUpdate:
				config, err := flowUpdateActionConfig(nodePropertyMap(node))
				if err != nil {
					continue
				}
				for _, mapping := range config.Mapping {
					if strings.TrimSpace(mapping.Target) == "" {
						continue
					}
					key := fmt.Sprintf("entity:%d:%s", config.TargetEntityID, mapping.Target)
					if sourceEntityID > 0 && config.TargetEntityID == sourceEntityID {
						key = "field:" + mapping.Target
					}
					writes[key] = struct{}{}
				}
			case model.FlowNodeTypeExternal:
				config, err := flowExternalRequestActionConfig(
					nodePropertyMap(node),
				)
				if err != nil {
					continue
				}
				for _, mapping := range config.ResponseMapping {
					if strings.TrimSpace(mapping.Target) == "" {
						continue
					}
					writes["field:"+mapping.Target] = struct{}{}
				}
			}
		}
		for field := range writes {
			if owners[field] == nil {
				owners[field] = make(map[int]struct{})
			}
			owners[field][branch] = struct{}{}
		}
	}
	conflicts := make([]string, 0)
	for field, branches := range owners {
		if len(branches) > 1 {
			conflicts = append(conflicts, field)
		}
	}
	sort.Strings(conflicts)
	return conflicts
}

func enabledSourceFieldNames(fields []model.EntityField) []string {
	names := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled && field.Field != "" {
			names = append(names, field.Field)
		}
	}
	return names
}

func editablePermissionFields(prop map[string]any) []string {
	raw, exists := prop["fieldPrems"]
	if !exists || raw == nil {
		return nil
	}
	items, ok := asSlice(raw)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, rawItem := range items {
		item, ok := asMap(rawItem)
		if !ok || strings.ToUpper(firstString(item, "perm")) != "E" {
			continue
		}
		field := firstString(item, "fieldId", "field", "fieldKey")
		if field != "" {
			out = append(out, field)
		}
	}
	return out
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
