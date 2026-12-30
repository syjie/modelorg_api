package workflow

import (
	"fmt"

	"modelorg-api/internal/model"
)

func (session *flowSimulationSession) enterSimulationFork(
	fork FlowNodeDTO,
	record map[string]any,
) error {
	region, err := parallelRegionForFork(session.nodes, fork.NodeKey)
	if err != nil {
		return err
	}
	session.appendStep(FlowSimulationStep{
		NodeID: fork.NodeKey, NodeKey: fork.NodeKey, NodeType: fork.Type,
		Status:           FlowSimulationStepPassed,
		ActorIDs:         []int64{},
		FieldPermissions: []FlowSimulationFieldPermission{},
		Reason: fmt.Sprintf(
			"并行分叉为 %d 个分支，汇合节点 %s，按全部分支完成推演",
			len(region.BranchTargets), region.Join.NodeKey,
		),
	})
	session.parallelRun = &flowSimulationParallelRun{
		ForkNodeID: fork.NodeKey,
		JoinNodeID: region.Join.NodeKey,
		Targets:    append([]string{}, region.BranchTargets...),
		Completed:  make(map[int]bool),
	}
	return session.startNextSimulationParallelBranch(record)
}

func (session *flowSimulationSession) startNextSimulationParallelBranch(
	record map[string]any,
) error {
	run := session.parallelRun
	if run == nil || run.Index >= len(run.Targets) {
		return nil
	}
	targetKey := run.Targets[run.Index]
	target := session.nodeByKey(targetKey)
	if target == nil {
		return fmt.Errorf("%w：%s", ErrNodeReferenceInvalid, targetKey)
	}
	session.currentBranchID = fmt.Sprintf("%s:b%d", run.ForkNodeID, run.Index+1)
	if target.Type == model.FlowNodeTypeJoin {
		session.appendTransition(transitionTrace{
			From: run.ForkNodeID, To: targetKey, NodeType: model.FlowNodeTypeFork,
		})
		if session.limitError != nil {
			return session.limitError
		}
		return session.arriveSimulationJoin(*target, record)
	}
	if target.Type == model.FlowNodeTypeUpdate {
		if _, err := session.applyFlowUpdatePreview(*target, record); err != nil {
			return err
		}
	}
	if target.Type == model.FlowNodeTypeExternal {
		if _, err := session.applyExternalRequestPreview(*target, record); err != nil {
			return err
		}
	}
	if target.Type == model.FlowNodeTypeApproval ||
		target.Type == model.FlowNodeTypeHandle ||
		target.Type == model.FlowNodeTypeDelay ||
		target.Type == model.FlowNodeTypeSubflow {
		return session.consumePlan(traversalPlan{
			Transitions: []transitionTrace{{
				From: run.ForkNodeID, To: targetKey,
				NodeType: model.FlowNodeTypeFork,
			}},
		})
	}
	plan, err := session.planAfterNodeWithTransitions(targetKey)
	if err != nil {
		return err
	}
	plan.Transitions = append(
		[]transitionTrace{{
			From: run.ForkNodeID, To: targetKey, NodeType: model.FlowNodeTypeFork,
		}},
		plan.Transitions...,
	)
	missing := session.missingConditionInputs(
		plan, run.ForkNodeID, nil,
	)
	if len(missing) > 0 {
		session.pausedPlan = &plan
		session.pausedMissing = append(
			[]simulationMissingConditionInput{}, missing...,
		)
		session.stopForMissingConditionInputs(missing, nil)
		return nil
	}
	return session.consumePlan(plan)
}

func (session *flowSimulationSession) arriveSimulationJoin(
	join FlowNodeDTO,
	record map[string]any,
) error {
	run := session.parallelRun
	if run == nil || run.JoinNodeID != join.NodeKey {
		session.addIssue(
			"parallel.join_invalid", "", join.NodeKey, "flow_json.nodeTo",
			"模拟到达了未成对或不匹配的汇合节点",
		)
		session.stopReason = FlowSimulationStopValidationFailed
		session.activeNodeID = join.NodeKey
		return nil
	}
	run.Completed[run.Index] = true
	remaining := len(run.Targets) - len(run.Completed)
	reason := fmt.Sprintf(
		"分支 %s 已到达汇合节点，等待其余 %d 个分支",
		session.currentBranchID, remaining,
	)
	if remaining == 0 {
		reason = fmt.Sprintf(
			"全部分支已到达汇合节点 %s，继续后续流程", join.NodeKey,
		)
	}
	session.appendStep(FlowSimulationStep{
		NodeID: join.NodeKey, NodeKey: join.NodeKey, NodeType: join.Type,
		Status:           FlowSimulationStepPassed,
		ActorIDs:         []int64{},
		FieldPermissions: []FlowSimulationFieldPermission{},
		Reason:           reason,
	})
	if remaining > 0 {
		run.Index++
		return session.startNextSimulationParallelBranch(record)
	}

	session.parallelRun = nil
	session.currentBranchID = ""
	plan, err := session.planAfterNodeWithTransitions(join.NodeKey)
	if err != nil {
		return err
	}
	missing := session.missingConditionInputs(plan, join.NodeKey, nil)
	if len(missing) > 0 {
		session.pausedPlan = &plan
		session.pausedMissing = append(
			[]simulationMissingConditionInput{}, missing...,
		)
		session.stopForMissingConditionInputs(missing, nil)
		return nil
	}
	return session.consumePlan(plan)
}

func (session *flowSimulationSession) simulationParallelRegions() []FlowSimulationParallelRegion {
	regions, err := analyzeParallelRegions(session.nodes)
	if err != nil || len(regions) == 0 {
		return []FlowSimulationParallelRegion{}
	}
	out := make([]FlowSimulationParallelRegion, 0, len(regions))
	for _, region := range regions {
		item := FlowSimulationParallelRegion{
			ForkNodeID: region.Fork.NodeKey,
			JoinNodeID: region.Join.NodeKey, JoinMode: "all",
			RequiredCount: len(region.BranchTargets),
			Branches:      make([]FlowSimulationParallelBranch, 0, len(region.BranchTargets)),
		}
		for index, target := range region.BranchTargets {
			branchID := fmt.Sprintf("%s:b%d", region.Fork.NodeKey, index+1)
			members := region.BranchNodes[index]
			branch := FlowSimulationParallelBranch{
				BranchID: branchID, BranchNo: index + 1, TargetNodeID: target,
				NodeIDs: make([]string, 0, len(members)), Status: "pending",
			}
			passed := 0
			waiting := false
			joined := false
			for _, node := range SortedNodes(session.nodes) {
				if _, exists := members[node.NodeKey]; exists {
					branch.NodeIDs = append(branch.NodeIDs, node.NodeKey)
				}
			}
			for _, step := range session.steps {
				if step.BranchID != branchID || step.Round != session.round {
					continue
				}
				if step.NodeID == region.Join.NodeKey &&
					step.Status == FlowSimulationStepPassed {
					joined = true
				}
				if _, exists := members[step.NodeKey]; !exists {
					continue
				}
				if step.Status == FlowSimulationStepCurrent ||
					step.Status == FlowSimulationStepUncertain {
					waiting = true
				}
				if step.Status == FlowSimulationStepPassed {
					passed++
				}
			}
			if waiting {
				branch.Status = "waiting"
			} else if joined ||
				(len(branch.NodeIDs) > 0 && passed >= len(branch.NodeIDs)) {
				branch.Status = "completed"
			} else if passed > 0 {
				branch.Status = "in_progress"
			}
			item.Branches = append(item.Branches, branch)
		}
		out = append(out, item)
	}
	return out
}
