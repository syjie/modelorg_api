package workflow

import (
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

const (
	// FlowSimulationStepPassed 表示节点已在本次推演中走过。
	FlowSimulationStepPassed = "passed"
	// FlowSimulationStepCurrent 表示节点当前等待输入或处理。
	FlowSimulationStepCurrent = "current"
	// FlowSimulationStepNotTaken 表示分支存在但未选中。
	FlowSimulationStepNotTaken = "not_taken"
	// FlowSimulationStepUncertain 表示缺少未来输入，无法安全确定。
	FlowSimulationStepUncertain = "uncertain"
)

const (
	// FlowSimulationStopCompleted 表示流程已正常办结。
	FlowSimulationStopCompleted = "completed"
	// FlowSimulationStopAwaitingAction 表示当前审批节点等待用户选择处理动作。
	FlowSimulationStopAwaitingAction = "awaiting_action"
	// FlowSimulationStopAwaitingInput 表示缺少可编辑字段输入。
	FlowSimulationStopAwaitingInput = "awaiting_input"
	// FlowSimulationStopAwaitingTimer 表示流程等待持久化延时到期。
	FlowSimulationStopAwaitingTimer = "awaiting_timer"
	// FlowSimulationStopAwaitingSubflow 表示流程同步等待固定发布版本的子流程。
	FlowSimulationStopAwaitingSubflow = "awaiting_subflow"
	// FlowSimulationStopApproverUnresolved 表示审批人无法从配置和组织结构解析。
	FlowSimulationStopApproverUnresolved = "approver_unresolved"
	// FlowSimulationStopRejected 表示流程当前处于驳回待重提状态。
	FlowSimulationStopRejected = "rejected"
	// FlowSimulationStopActionInvalid 表示动作与当前独立推演状态不一致。
	FlowSimulationStopActionInvalid = "action_invalid"
	// FlowSimulationStopPermissionDenied 表示测试身份或操作者权限不足。
	FlowSimulationStopPermissionDenied = "permission_denied"
	// FlowSimulationStopValidationFailed 表示当前表单或实体校验失败。
	FlowSimulationStopValidationFailed = "validation_failed"
	// FlowSimulationStopAt 表示按 stop_at 在设计指定节点停止。
	FlowSimulationStopAt = "stop_at"
)

// FlowSimulationInput 是流程只读模拟的完整无状态输入。
type FlowSimulationInput struct {
	Details []entity.MasterDetailChange `json:"details,omitempty"`
	DesignCheckInput
	IdentityUID     int64                  `json:"identity_uid"`
	ApplicantDeptID int64                  `json:"applicant_dept_id"`
	FixedTime       string                 `json:"fixed_time"`
	FormData        map[string]any         `json:"form_data"`
	Actions         []FlowSimulationAction `json:"actions"`
	StopAt          string                 `json:"stop_at"`
}

// FlowSimulationAction 是用户为一次流程模拟选择的审批或重提动作。
type FlowSimulationAction struct {
	Type        string         `json:"type"`
	NodeID      string         `json:"node_id"`
	TaskID      string         `json:"task_id"`
	AssigneeUID int64          `json:"assignee_uid"`
	Data        map[string]any `json:"data"`
	Reason      string         `json:"reason"`
	Comment     string         `json:"comment"`
	Assume      bool           `json:"assume"`
}

// FlowSimulationIdentity 是本次模拟采用的固定身份。
type FlowSimulationIdentity struct {
	UID             int64  `json:"uid"`
	Name            string `json:"name"`
	DeptID          int64  `json:"dept_id"`
	ApplicantDeptID int64  `json:"applicant_dept_id"`
	IsSuper         bool   `json:"is_super"`
}

// FlowSimulationActorSource 解释审批人、抄送人或处理人来源。
type FlowSimulationActorSource struct {
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Resolved bool   `json:"resolved"`
	FixPath  string `json:"fix_path,omitempty"`
	Message  string `json:"message,omitempty"`
}

// FlowSimulationConditionGroupTrace 是一次条件组执行轨迹。
type FlowSimulationConditionGroupTrace struct {
	GroupKey string `json:"group_key"`
	Weight   int    `json:"weight"`
	Matched  bool   `json:"matched"`
	Executed bool   `json:"executed"`
	Target   string `json:"target,omitempty"`
}

// FlowSimulationFieldPermission 是节点字段权限的结果与原因。
type FlowSimulationFieldPermission struct {
	Field     string   `json:"field_id"`
	Title     string   `json:"field_name,omitempty"`
	State     string   `json:"state"`
	Visible   bool     `json:"visible"`
	Editable  bool     `json:"editable"`
	Required  bool     `json:"required"`
	Reasons   []string `json:"reasons"`
	Reference string   `json:"reference,omitempty"`
}

// FlowSimulationTask 是由服务端推演生成的合成任务，不对应真实任务表。
type FlowSimulationTask struct {
	ID          string `json:"task_id"`
	NodeID      string `json:"node_id"`
	AssigneeUID int64  `json:"assignee_uid"`
	Status      string `json:"status"`
	Synthetic   bool   `json:"synthetic"`
}

// FlowSimulationExternalPreview 展示外部请求只读模拟使用的映射输入和样例响应。
type FlowSimulationExternalPreview struct {
	ConnectionID   int64          `json:"connection_id"`
	ConnectionName string         `json:"connection_name"`
	OperationID    int64          `json:"operation_id"`
	OperationName  string         `json:"operation_name"`
	Method         string         `json:"method"`
	Path           string         `json:"path"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	Idempotent     bool           `json:"idempotent"`
	Request        map[string]any `json:"request"`
	SampleResponse map[string]any `json:"sample_response"`
	MappedFields   map[string]any `json:"mapped_fields"`
}

// FlowSimulationStep 是时间线中的一个节点步骤。
type FlowSimulationStep struct {
	Seq              int                                 `json:"seq"`
	Round            int                                 `json:"round"`
	NodeID           string                              `json:"node_id"`
	NodeKey          string                              `json:"node_key"`
	NodeType         string                              `json:"node_type"`
	Status           string                              `json:"status"`
	ActorIDs         []int64                             `json:"actor_ids"`
	ActorSource      *FlowSimulationActorSource          `json:"actor_source,omitempty"`
	ConditionTrace   []FlowSimulationConditionGroupTrace `json:"condition_trace,omitempty"`
	FieldPermissions []FlowSimulationFieldPermission     `json:"field_permissions"`
	Tasks            []FlowSimulationTask                `json:"tasks,omitempty"`
	BranchID         string                              `json:"branch_id,omitempty"`
	ScheduledAt      string                              `json:"scheduled_at,omitempty"`
	ChildFlowID      int64                               `json:"child_flow_id,omitempty"`
	ChildVersionID   int64                               `json:"child_version_id,omitempty"`
	ExternalRequest  *FlowSimulationExternalPreview      `json:"external_request,omitempty"`
	Reason           string                              `json:"reason"`
	Assumption       bool                                `json:"assumption"`
}

// FlowSimulationEdge 是路径推演使用的真实转移及其条件轨迹。
type FlowSimulationEdge struct {
	From          string                              `json:"from"`
	To            string                              `json:"to"`
	NodeType      string                              `json:"node_type"`
	Groups        []FlowSimulationConditionGroupTrace `json:"groups,omitempty"`
	DefaultUsed   bool                                `json:"default_used"`
	DefaultReason string                              `json:"default_reason,omitempty"`
	Status        string                              `json:"status"`
	BranchID      string                              `json:"branch_id,omitempty"`
}

// FlowSimulationParallelBranch 描述并行区内一条分支的模拟覆盖情况。
type FlowSimulationParallelBranch struct {
	BranchID     string   `json:"branch_id"`
	BranchNo     int      `json:"branch_no"`
	TargetNodeID string   `json:"target_node_id"`
	NodeIDs      []string `json:"node_ids"`
	Status       string   `json:"status"`
}

// FlowSimulationParallelRegion 描述一组成对分叉与汇合的模拟摘要。
type FlowSimulationParallelRegion struct {
	ForkNodeID    string                         `json:"fork_node_id"`
	JoinNodeID    string                         `json:"join_node_id"`
	JoinMode      string                         `json:"join_mode"`
	RequiredCount int                            `json:"required_count"`
	Branches      []FlowSimulationParallelBranch `json:"branches"`
}

// FlowSimulationRequiredInput 指出继续推演所需的字段、处理人或审批人修复。
type FlowSimulationRequiredInput struct {
	Kind     string `json:"kind"`
	NodeID   string `json:"node_id"`
	StepSeq  int    `json:"step_seq"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
	FixPath  string `json:"fix_path"`
	Action   string `json:"action,omitempty"`
	Multiple bool   `json:"multiple,omitempty"`
}

// FlowSimulationAssumption 记录一次显式假设及其影响。
type FlowSimulationAssumption struct {
	Code     string `json:"code"`
	NodeID   string `json:"node_id,omitempty"`
	Sequence int    `json:"sequence,omitempty"`
	Message  string `json:"message"`
}

// FlowSimulationLimits 是本次推演的限制与实际用量。
type FlowSimulationLimits struct {
	MaxSteps          int   `json:"max_steps"`
	MaxEdges          int   `json:"max_edges"`
	MaxDesignNodes    int   `json:"max_design_nodes"`
	MaxDurationMillis int64 `json:"max_duration_ms"`
	MaxResponseBytes  int   `json:"max_response_bytes"`
	StepsUsed         int   `json:"steps_used"`
	EdgesUsed         int   `json:"edges_used"`
	DurationMillis    int64 `json:"duration_ms"`
	ResponseBytes     int   `json:"response_bytes"`
}

// FlowSimulationResult 是流程只读模拟结果。
type FlowSimulationResult struct {
	DesignRevision     int64                          `json:"design_revision"`
	Identity           FlowSimulationIdentity         `json:"identity"`
	StartedAt          string                         `json:"started_at"`
	Validation         design.Result                  `json:"validation"`
	Steps              []FlowSimulationStep           `json:"steps"`
	Edges              []FlowSimulationEdge           `json:"edges"`
	ActiveNodeID       string                         `json:"active_node_id,omitempty"`
	StopReason         string                         `json:"stop_reason"`
	RequiredInputs     []FlowSimulationRequiredInput  `json:"required_inputs"`
	Assumptions        []FlowSimulationAssumption     `json:"assumptions"`
	ParallelRegions    []FlowSimulationParallelRegion `json:"parallel_regions"`
	Hypothetical       bool                           `json:"hypothetical"`
	Limits             FlowSimulationLimits           `json:"limits"`
	ContextFingerprint string                         `json:"context_fingerprint"`
	PreviewOnly        bool                           `json:"preview_only"`
}

type flowSimulationSession struct {
	db                 *gorm.DB
	actor              Actor
	snapshot           *designSnapshot
	nodes              []FlowNodeDTO
	identity           FlowSimulationIdentity
	identityUser       model.User
	fixedTime          time.Time
	resolver           ApproverResolver
	values             map[string]any
	normalizedForm     map[string]any
	fieldStates        map[string]rules.State
	steps              []FlowSimulationStep
	edges              []FlowSimulationEdge
	requiredInputs     []FlowSimulationRequiredInput
	assumptions        []FlowSimulationAssumption
	hypothetical       bool
	stopReason         string
	activeNodeID       string
	currentNode        *FlowNodeDTO
	pendingTasks       []flowSimulationPendingTask
	lastRejectTask     *flowSimulationPendingTask
	version            int
	actionIndex        int
	validationIssues   []design.Issue
	round              int
	stopAt             string
	contextFingerprint string
	pausedPlan         *traversalPlan
	pausedMissing      []simulationMissingConditionInput
	limitError         error
	startedAt          time.Time
	updatePreviews     map[string]simulationUpdatePreview
	externalPreviews   map[string]simulationExternalPreview
	parallelRun        *flowSimulationParallelRun
	currentBranchID    string
}

type flowSimulationParallelRun struct {
	ForkNodeID string
	JoinNodeID string
	Targets    []string
	Index      int
	Completed  map[int]bool
}

type simulationUpdatePreview struct {
	TargetEntityID int64
	TargetRecordID int64
	Targets        []string
	MutatesContext bool
	StopReason     string
	Rule           string
	Path           string
	Message        string
}

type simulationExternalPreview struct {
	Preview    FlowSimulationExternalPreview
	StopReason string
	Rule       string
	Path       string
	Message    string
}

type flowSimulationPendingTask struct {
	ID          string
	NodeID      string
	AssigneeUID int64
	Status      string
}

type simulationPrincipal struct {
	UID     int64
	DeptID  int64
	IsSuper bool
	Name    string
}
