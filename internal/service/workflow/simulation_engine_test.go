package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

type simulationResolverStub struct {
	roleUsers map[int64][]int64
	leaders   map[int64]int64
}

func (stub simulationResolverStub) UsersByRoleIDs(roleIDs []int64) ([]int64, error) {
	var ids []int64
	for _, roleID := range roleIDs {
		ids = append(ids, stub.roleUsers[roleID]...)
	}
	return uniquePositiveIDs(ids), nil
}

func (stub simulationResolverStub) DeptLeader(deptID int64) (int64, error) {
	leader, exists := stub.leaders[deptID]
	if !exists || leader <= 0 {
		return 0, ErrDeptLeaderNotFound
	}
	return leader, nil
}

func TestFlowSimulationResolvesFormMembersFromRecord(t *testing.T) {
	node := FlowNodeDTO{
		NodeKey: "approval", Name: "会签", Type: model.FlowNodeTypeApproval,
		NodePropertyJSON: map[string]any{
			"handlerType":        6,
			"formMemberFieldIds": []any{"approvers"},
		},
	}
	session := &flowSimulationSession{
		identity: FlowSimulationIdentity{UID: 7, ApplicantDeptID: 12},
		values: map[string]any{
			"approvers": []any{int64(3), int64(4), int64(3)},
		},
		resolver: simulationResolverStub{},
	}
	ids, source, err := session.resolveNodeActors(&node)
	if err != nil {
		t.Fatalf("resolveNodeActors error = %v", err)
	}
	if len(ids) != 2 || ids[0] != 3 || ids[1] != 4 {
		t.Fatalf("resolved ids = %v, want [3 4]", ids)
	}
	if source.Kind != "form_member" || !source.Resolved ||
		source.FixPath == "" {
		t.Fatalf("actor source = %+v", source)
	}
}

func TestFlowSimulationExplainsUnresolvedDeptLeader(t *testing.T) {
	node := FlowNodeDTO{
		NodeKey: "approval", Name: "部门审批", Type: model.FlowNodeTypeApproval,
		NodePropertyJSON: map[string]any{
			"handlerType":    2,
			"deptSourceType": 1,
		},
	}
	session := &flowSimulationSession{
		identity: FlowSimulationIdentity{UID: 7, ApplicantDeptID: 12},
		values:   map[string]any{},
		resolver: simulationResolverStub{},
	}
	ids, source, err := session.resolveNodeActors(&node)
	if !errors.Is(err, ErrDeptLeaderNotFound) {
		t.Fatalf("resolveNodeActors error = %v, want ErrDeptLeaderNotFound", err)
	}
	if len(ids) != 0 || source.Resolved || source.Kind != "applicant_dept_leader" {
		t.Fatalf("resolution = ids %v source %+v", ids, source)
	}
	if source.FixPath == "" {
		t.Fatal("unresolved approver must expose a repair path")
	}
}

func TestFlowSimulationRestrictsFieldsByOperatorPolicy(t *testing.T) {
	identityPolicy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": entity.FieldAccessEdit,
			"note":   entity.FieldAccessEdit,
		},
	}
	operatorPolicy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": entity.FieldAccessRead,
			"note":   entity.FieldAccessHidden,
		},
	}
	restricted := restrictFlowSimulationPolicy(identityPolicy, operatorPolicy)
	if !restricted.CanRead("amount") || restricted.CanWrite("amount") {
		t.Fatalf("amount access = %+v, want read only", restricted)
	}
	if restricted.CanRead("note") || restricted.CanWrite("note") {
		t.Fatalf("note access = %+v, want hidden", restricted)
	}
}

func TestFlowSimulationRejectKeepsSiblingTaskWaiting(t *testing.T) {
	session := &flowSimulationSession{
		nodes: []FlowNodeDTO{{
			NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
		}},
		version: 1,
		pendingTasks: []flowSimulationPendingTask{
			{ID: "sim-v1-approval-3", NodeID: "approval", AssigneeUID: 3, Status: "pending"},
			{ID: "sim-v1-approval-4", NodeID: "approval", AssigneeUID: 4, Status: "pending"},
		},
	}
	session.currentNode = &session.nodes[0]
	session.activeNodeID = "approval"
	session.appendStep(FlowSimulationStep{
		NodeID: "approval", NodeKey: "approval", NodeType: model.FlowNodeTypeApproval,
		Status: FlowSimulationStepCurrent,
	})

	err := session.reject(FlowSimulationAction{
		Type: "reject", NodeID: "approval", TaskID: "sim-v1-approval-3",
		AssigneeUID: 3, Reason: "信息不完整",
	})
	if err != nil {
		t.Fatalf("reject error = %v", err)
	}
	if session.stopReason != FlowSimulationStopRejected {
		t.Fatalf("stop reason = %q, want rejected", session.stopReason)
	}
	if session.lastRejectTask == nil || session.lastRejectTask.AssigneeUID != 3 {
		t.Fatalf("last reject task = %+v", session.lastRejectTask)
	}
	if session.pendingTasks[0].Status != "rejected" ||
		session.pendingTasks[1].Status != "waiting" {
		t.Fatalf("pending tasks = %+v", session.pendingTasks)
	}
	if !strings.Contains(session.steps[0].Reason, "驳回") {
		t.Fatalf("step reason = %q, want rejection reason", session.steps[0].Reason)
	}
}

func TestFlowSimulationRejectsUnknownSyntheticTask(t *testing.T) {
	session := &flowSimulationSession{
		nodes: []FlowNodeDTO{{
			NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
		}},
		pendingTasks: []flowSimulationPendingTask{{
			ID: "sim-v1-approval-3", NodeID: "approval",
			AssigneeUID: 3, Status: "pending",
		}},
	}
	session.currentNode = &session.nodes[0]
	_, ok, err := session.matchActionTask(FlowSimulationAction{
		Type: "approve", NodeID: "approval", TaskID: "task-from-real-instance",
	})
	if err != nil {
		t.Fatalf("matchActionTask error = %v", err)
	}
	if ok || session.stopReason != FlowSimulationStopActionInvalid {
		t.Fatalf("matched = %v stop = %q", ok, session.stopReason)
	}
}

func TestFlowSimulationInvalidActionStopsLaterActions(t *testing.T) {
	session := &flowSimulationSession{
		nodes: []FlowNodeDTO{{
			NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
		}},
		version:   1,
		startedAt: time.Now(),
		pendingTasks: []flowSimulationPendingTask{{
			ID: "sim-v1-approval-3", NodeID: "approval",
			AssigneeUID: 3, Status: "pending",
		}},
	}
	session.currentNode = &session.nodes[0]
	session.activeNodeID = "approval"
	session.appendStep(FlowSimulationStep{
		NodeID: "approval", NodeKey: "approval", NodeType: model.FlowNodeTypeApproval,
		Status: FlowSimulationStepCurrent,
	})

	err := session.applyActions([]FlowSimulationAction{
		{Type: "unknown", NodeID: "approval", TaskID: "sim-v1-approval-3", AssigneeUID: 3},
		{Type: "reject", NodeID: "approval", TaskID: "sim-v1-approval-3", AssigneeUID: 3, Reason: "不应执行"},
	})
	if err != nil {
		t.Fatalf("applyActions error = %v", err)
	}
	if session.stopReason != FlowSimulationStopActionInvalid {
		t.Fatalf("stop reason = %q, want action_invalid", session.stopReason)
	}
	if session.lastRejectTask != nil ||
		session.pendingTasks[0].Status != "pending" {
		t.Fatalf("later reject action was applied: %+v", session.pendingTasks)
	}
}

func TestFlowSimulationStopsForMissingConditionInput(t *testing.T) {
	session := &flowSimulationSession{
		nodes: []FlowNodeDTO{{
			NodeKey: "condition", Name: "金额判断", Type: model.FlowNodeTypeCondition,
			NodePropertyJSON: map[string]any{
				"groupConditions": []any{map[string]any{
					"groupId": "high",
					"conditionList": []any{map[string]any{
						"field": "amount", "op": "gt", "value": float64(5000),
					}},
				}},
			},
		}},
		values: map[string]any{"amount": nil},
	}
	session.appendStep(FlowSimulationStep{
		NodeID: "start", NodeKey: "start", NodeType: model.FlowNodeTypeStart,
		Status: FlowSimulationStepPassed,
		FieldPermissions: []FlowSimulationFieldPermission{{
			Field: "amount", Title: "金额", Visible: true, Editable: true,
		}},
	})
	plan := traversalPlan{Transitions: []transitionTrace{{From: "condition"}}}
	missing := session.missingConditionInputs(plan, "start", nil)
	if len(missing) != 1 || missing[0].Field != "amount" ||
		missing[0].NodeID != "condition" {
		t.Fatalf("missing inputs = %+v", missing)
	}
	session.stopForMissingConditionInputs(missing, nil)
	if session.stopReason != FlowSimulationStopAwaitingInput ||
		session.activeNodeID != "condition" {
		t.Fatalf("stop = %q active = %q", session.stopReason, session.activeNodeID)
	}
	if len(session.requiredInputs) != 1 ||
		session.requiredInputs[0].FixPath != "form_data.amount" {
		t.Fatalf("required inputs = %+v", session.requiredInputs)
	}

	explicit := session.missingConditionInputs(
		plan, "start", map[string]any{"amount": nil},
	)
	if len(explicit) != 0 {
		t.Fatalf("explicit empty input should not be treated as missing: %+v", explicit)
	}
}

func TestFlowSimulationParallelConditionUsesEarlierEditablePermissions(t *testing.T) {
	session := &flowSimulationSession{
		nodes: []FlowNodeDTO{
			parallelTestNode("start", model.FlowNodeTypeStart, "fork"),
			parallelTestNode("fork", model.FlowNodeTypeFork, "condition", "branch_b"),
			{
				NodeKey: "condition", Name: "金额判断",
				Type:     model.FlowNodeTypeCondition,
				EdgeJSON: map[string]any{"nodeTo": []string{"join", "join"}},
				NodePropertyJSON: map[string]any{
					"groupConditions": []any{map[string]any{
						"groupId": "high",
						"conditionList": []any{map[string]any{
							"field": "amount", "op": "gt", "value": float64(5000),
						}},
					}},
				},
			},
			parallelTestNode("branch_b", model.FlowNodeTypeApproval, "join"),
			parallelTestNode("join", model.FlowNodeTypeJoin, "end"),
			parallelTestNode("end", model.FlowNodeTypeEnd),
		},
		values: map[string]any{"amount": nil},
	}
	session.appendStep(FlowSimulationStep{
		NodeID: "start", NodeKey: "start", NodeType: model.FlowNodeTypeStart,
		Status: FlowSimulationStepPassed,
		FieldPermissions: []FlowSimulationFieldPermission{{
			Field: "amount", Title: "金额", Visible: true, Editable: true,
		}},
	})
	session.appendStep(FlowSimulationStep{
		NodeID: "fork", NodeKey: "fork", NodeType: model.FlowNodeTypeFork,
		Status: FlowSimulationStepPassed,
	})
	plan := traversalPlan{Transitions: []transitionTrace{{From: "condition"}}}
	missing := session.missingConditionInputs(plan, "fork", nil)
	if len(missing) != 1 || missing[0].Field != "amount" ||
		missing[0].NodeID != "condition" || missing[0].StepSeq != 1 {
		t.Fatalf("missing parallel condition inputs = %+v", missing)
	}
}

func TestFlowSimulationParallelBranchStatusUsesCurrentRoundAndJoin(t *testing.T) {
	session := &flowSimulationSession{nodes: parallelTestNodes(), round: 1}
	session.appendStep(FlowSimulationStep{
		NodeID: "branch_a", NodeKey: "branch_a", NodeType: model.FlowNodeTypeApproval,
		Status: FlowSimulationStepCurrent, BranchID: "fork:b1",
	})
	session.round = 2
	session.appendStep(FlowSimulationStep{
		NodeID: "branch_b", NodeKey: "branch_b", NodeType: model.FlowNodeTypeHandle,
		Status: FlowSimulationStepCurrent, BranchID: "fork:b2",
	})
	session.appendStep(FlowSimulationStep{
		NodeID: "join", NodeKey: "join", NodeType: model.FlowNodeTypeJoin,
		Status: FlowSimulationStepPassed, BranchID: "fork:b1",
	})
	regions := session.simulationParallelRegions()
	if len(regions) != 1 || len(regions[0].Branches) != 2 {
		t.Fatalf("parallel regions = %+v", regions)
	}
	if regions[0].Branches[0].Status != "completed" ||
		regions[0].Branches[1].Status != "waiting" {
		t.Fatalf("parallel branch statuses = %+v", regions[0].Branches)
	}
}

func TestFlowSimulationAssumptionMarksConditionHypothetical(t *testing.T) {
	session := &flowSimulationSession{}
	session.appendStep(FlowSimulationStep{
		NodeID: "condition", NodeKey: "condition", NodeType: model.FlowNodeTypeCondition,
		Status: FlowSimulationStepPassed, Reason: "命中条件组",
	})
	session.recordConditionAssumptions([]simulationMissingConditionInput{{
		NodeID: "condition", Field: "amount", StepSeq: 2,
	}}, &FlowSimulationAction{NodeID: "approval"})
	if !session.hypothetical || len(session.assumptions) != 1 ||
		session.assumptions[0].Code != "condition_input_assumed" {
		t.Fatalf("assumptions = %+v hypothetical = %v",
			session.assumptions, session.hypothetical)
	}
	if !session.steps[0].Assumption || !strings.Contains(session.steps[0].Reason, "假设") {
		t.Fatalf("condition step = %+v", session.steps[0])
	}
}

func TestFlowSimulationRoundIsolationAllowsRepeatedNode(t *testing.T) {
	session := &flowSimulationSession{round: 1}
	session.appendStep(FlowSimulationStep{
		NodeID: "approval", NodeKey: "approval",
		NodeType: model.FlowNodeTypeApproval,
		Status:   FlowSimulationStepPassed,
	})
	session.round = 2
	if index := session.stepForNode("approval"); index != -1 {
		t.Fatalf("previous round step index = %d, want -1", index)
	}
	session.appendStep(FlowSimulationStep{
		NodeID: "approval", NodeKey: "approval",
		NodeType: model.FlowNodeTypeApproval,
		Status:   FlowSimulationStepCurrent,
	})
	index := session.stepForNode("approval")
	if index < 0 || session.steps[index].Round != 2 {
		t.Fatalf("current round step = %+v", session.steps)
	}
}

func TestFlowSimulationInputRejectsUnknownAndSystemFields(t *testing.T) {
	session := &flowSimulationSession{
		snapshot: &designSnapshot{entity: &entity.EntityDetail{
			Fields: []model.EntityField{
				{Field: "amount", Status: model.FieldStatusEnabled, Type: "number"},
				{
					Field: "submitter", Status: model.FieldStatusEnabled,
					Type: "user", IsSystem: true,
				},
			},
		}},
	}
	values := map[string]any{"amount": 1, "unknown": "x", "submitter": 99}
	if session.validateInputWhitelist(values, "start", "form_data") {
		t.Fatal("unknown and system fields must be rejected")
	}
	if session.stopReason != FlowSimulationStopValidationFailed {
		t.Fatalf("stop reason = %q", session.stopReason)
	}
	rules := make(map[string]int)
	for _, issue := range session.validationResult().Issues {
		rules[issue.Rule]++
	}
	if rules["field.unknown"] != 1 || rules["field.permission_denied"] != 1 {
		t.Fatalf("validation rules = %v", rules)
	}
}

func TestFlowSimulationSystemFieldPatchIsRejected(t *testing.T) {
	session := &flowSimulationSession{}
	if session.validateSystemFieldPatch(
		map[string]any{"owner": 9}, "approval", "actions[0].data",
	) {
		t.Fatal("system field patch must be rejected")
	}
	if session.stopReason != FlowSimulationStopPermissionDenied ||
		len(session.requiredInputs) != 0 {
		t.Fatalf("stop reason = %q required inputs = %+v",
			session.stopReason, session.requiredInputs)
	}
}

func TestFlowSimulationStopAtMarksExistingNodeCurrent(t *testing.T) {
	session := &flowSimulationSession{stopAt: "approval"}
	session.appendStep(FlowSimulationStep{
		NodeID: "approval", NodeKey: "approval",
		NodeType: model.FlowNodeTypeApproval,
		Status:   FlowSimulationStepPassed,
	})
	node := FlowNodeDTO{
		NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval,
	}
	stopped, err := session.stopAtNode(node)
	if err != nil {
		t.Fatalf("stopAtNode error = %v", err)
	}
	if !stopped || session.stopReason != FlowSimulationStopAt ||
		session.activeNodeID != "approval" {
		t.Fatalf("stop = %v reason = %q active = %q",
			stopped, session.stopReason, session.activeNodeID)
	}
	if session.steps[0].Status != FlowSimulationStepCurrent ||
		!strings.Contains(session.steps[0].Reason, "stop_at") {
		t.Fatalf("step = %+v", session.steps[0])
	}
}

func TestFlowSimulationReadOnlyPoolRejectsPrepareAndExec(t *testing.T) {
	pool := simulationReadOnlyConnPool{}
	if _, err := pool.PrepareContext(context.Background(), "select 1"); !errors.Is(
		err, errSimulationReadOnly,
	) {
		t.Fatalf("PrepareContext error = %v", err)
	}
	if _, err := pool.ExecContext(
		context.Background(), "delete from ya_flow_task",
	); !errors.Is(err, errSimulationReadOnly) {
		t.Fatalf("ExecContext error = %v", err)
	}
}

func TestFlowSimulationReadOnlyDBDoesNotMutateCaller(t *testing.T) {
	configPool := &simulationReadOnlyConnPool{}
	transactionPool := &simulationReadOnlyConnPool{}
	caller := &gorm.DB{
		Config: &gorm.Config{ConnPool: configPool},
		Statement: &gorm.Statement{
			ConnPool: transactionPool,
		},
	}
	isolated := simulationReadOnlyDB(caller)
	if caller.Statement.ConnPool != transactionPool {
		t.Fatal("caller statement connection pool was replaced")
	}
	if caller.Config.ConnPool != configPool {
		t.Fatal("caller config connection pool was replaced")
	}
	if isolated.Statement == caller.Statement {
		t.Fatal("simulation session shares the caller statement")
	}
	if _, readonly := isolated.Config.ConnPool.(simulationReadOnlyConnPool); !readonly {
		t.Fatalf("simulation config pool = %T", isolated.Config.ConnPool)
	}
	pool, ok := isolated.Statement.ConnPool.(simulationReadOnlyConnPool)
	if !ok || pool.inner != transactionPool {
		t.Fatalf("simulation statement pool = %#v, want transaction pool", isolated.Statement.ConnPool)
	}
}

func TestFlowSimulationEdgeExpansionStopsAtLimit(t *testing.T) {
	session := &flowSimulationSession{}
	groups := make([]conditionGroupTrace, 0, flowSimulationDefaultMaxEdges+8)
	for index := 0; index < flowSimulationDefaultMaxEdges+8; index++ {
		groups = append(groups, conditionGroupTrace{
			GroupKey: fmt.Sprintf("group-%d", index),
			Target:   fmt.Sprintf("target-%d", index),
		})
	}
	session.appendTransition(transitionTrace{
		From: "condition", To: "default",
		NodeType: model.FlowNodeTypeCondition, Groups: groups,
	})
	if session.limitError == nil {
		t.Fatal("edge expansion must set a limit error")
	}
	if len(session.edges) != flowSimulationDefaultMaxEdges {
		t.Fatalf("edge count = %d, want %d",
			len(session.edges), flowSimulationDefaultMaxEdges)
	}
}

func TestFlowSimulationApplicantDeptMatchesIdentity(t *testing.T) {
	deptID, err := simulationApplicantDeptID(12, 0)
	if err != nil || deptID != 12 {
		t.Fatalf("default dept = %d, error = %v", deptID, err)
	}
	deptID, err = simulationApplicantDeptID(12, 12)
	if err != nil || deptID != 12 {
		t.Fatalf("matching dept = %d, error = %v", deptID, err)
	}
	if _, err := simulationApplicantDeptID(12, 13); err == nil {
		t.Fatal("mismatched applicant_dept_id must be rejected")
	}
}
