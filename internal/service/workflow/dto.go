package workflow

import (
	"encoding/json"
	"fmt"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/service/entity"
)

// Actor 当前登录操作人。
type Actor struct {
	UID     int64
	DeptID  int64
	IsSuper bool
}

// NodeCondition 条件节点配置。
type NodeCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

// NodeSettings 节点扩展配置。
type NodeSettings struct {
	TimeoutHours int    `json:"timeout_hours,omitempty"`
	AllowReject  *bool  `json:"allow_reject,omitempty"`
	NextNodeKey  string `json:"next_node_key,omitempty"`
	ElseNodeKey  string `json:"else_node_key,omitempty"`
}

// FlowNodeDTO 流程节点 DTO（与接口契约一致）。
type FlowNodeDTO struct {
	ID               int64          `json:"id,omitempty"`
	FlowID           int64          `json:"flow_id,omitempty"`
	NodeKey          string         `json:"node_key"`
	Name             string         `json:"name"`
	Type             string         `json:"type"`
	NodeTypeNum      int            `json:"node_type_num,omitempty"`
	Sort             int            `json:"sort"`
	ApproverType     string         `json:"approver_type,omitempty"`
	ApproverIDsJSON  []int64        `json:"approver_ids_json,omitempty"`
	ConditionJSON    *NodeCondition `json:"condition_json,omitempty"`
	SettingsJSON     *NodeSettings  `json:"settings_json,omitempty"`
	NodePropertyJSON map[string]any `json:"node_property_json,omitempty"`
	EdgeJSON         map[string]any `json:"edge_json,omitempty"`
}

// FlowDefinitionDTO 流程定义 DTO。
type FlowDefinitionDTO struct {
	PublishedVersionID *int64           `json:"published_version_id"`
	ID                 int64            `json:"id"`
	Name               string           `json:"name"`
	APIName            string           `json:"api_name"`
	FormMode           string           `json:"form_mode"`
	EntityID           int64            `json:"entity_id"`
	Status             int              `json:"status"`
	Version            int              `json:"version"`
	GroupID            int64            `json:"group_id"`
	Type               int              `json:"type"`
	BgColor            string           `json:"bg_color"`
	Icon               string           `json:"icon"`
	Description        string           `json:"description"`
	SettingsJSON       map[string]any   `json:"settings_json,omitempty"`
	FormJSON           JSONMap          `json:"form_json,omitempty"`
	FillJSON           JSONMap          `json:"fill_json,omitempty"`
	FlowJSON           []map[string]any `json:"flow_json,omitempty"`
	CreateUID          int64            `json:"create_uid"`
	UpdateUID          int64            `json:"update_uid"`
	CreateTime         time.Time        `json:"create_time"`
	UpdateTime         time.Time        `json:"update_time"`
}

// MarshalJSON 保证详情中的空 flow_json 输出为 []，而列表未填充时省略该字段。
func (d FlowDefinitionDTO) MarshalJSON() ([]byte, error) {
	type definitionAlias FlowDefinitionDTO
	var flowJSON *[]map[string]any
	if d.FlowJSON != nil {
		flowJSON = &d.FlowJSON
	}
	return json.Marshal(struct {
		definitionAlias
		FlowJSON *[]map[string]any `json:"flow_json,omitempty"`
	}{
		definitionAlias: definitionAlias(d),
		FlowJSON:        flowJSON,
	})
}

// FlowDefinitionListItem 流程定义列表行（含实体名与节点数）。
type FlowDefinitionListItem struct {
	FlowDefinitionDTO
	EntityName string `json:"entity_name"`
	NodeCount  int64  `json:"node_count"`
}

// MarshalJSON 保留列表附加字段，避免匿名嵌入的 FlowDefinitionDTO.MarshalJSON 吞掉它们。
func (d FlowDefinitionListItem) MarshalJSON() ([]byte, error) {
	type definitionAlias FlowDefinitionDTO
	var flowJSON *[]map[string]any
	if d.FlowJSON != nil {
		flowJSON = &d.FlowJSON
	}
	return json.Marshal(struct {
		definitionAlias
		FlowJSON   *[]map[string]any `json:"flow_json,omitempty"`
		EntityName string            `json:"entity_name"`
		NodeCount  int64             `json:"node_count"`
	}{definitionAlias: definitionAlias(d.FlowDefinitionDTO), FlowJSON: flowJSON, EntityName: d.EntityName, NodeCount: d.NodeCount})
}

// FlowDefinitionPage 流程定义分页结果。
type FlowDefinitionPage struct {
	Total int64                    `json:"total"`
	List  []FlowDefinitionListItem `json:"list"`
}

// DefinitionCreateResult 创建流程定义返回。
type DefinitionCreateResult struct {
	Definition FlowDefinitionDTO   `json:"definition"`
	FormJSON   JSONMap             `json:"form_json"`
	FillJSON   JSONMap             `json:"fill_json"`
	FlowJSON   []map[string]any    `json:"flow_json"`
	Entity     *model.Entity       `json:"entity"`
	Fields     []model.EntityField `json:"fields"`
	Nodes      []FlowNodeDTO       `json:"nodes"`
}

// DefinitionDetail 流程定义详情。
type DefinitionDetail struct {
	Definition FlowDefinitionDTO      `json:"definition"`
	FormJSON   JSONMap                `json:"form_json"`
	FillJSON   JSONMap                `json:"fill_json"`
	FlowJSON   []map[string]any       `json:"flow_json"`
	Entity     *model.Entity          `json:"entity"`
	Fields     []model.EntityField    `json:"fields"`
	Relations  []model.EntityRelation `json:"relations"`
	Nodes      []FlowNodeDTO          `json:"nodes"`
	Layouts    []model.EntityLayout   `json:"layouts"`
}

// PublishResult 流程发布结果。
type PublishResult struct {
	Version int `json:"version"`
	Status  int `json:"status"`
}

// DefinitionVersionDTO 流程设计版本列表项。
type DefinitionVersionDTO struct {
	ID              int64     `json:"id"`
	FlowID          int64     `json:"flow_id"`
	VersionNo       int       `json:"version_no"`
	Source          string    `json:"source"`
	SourceVersionNo int       `json:"source_version_no"`
	Name            string    `json:"name"`
	Icon            string    `json:"icon"`
	Description     string    `json:"description"`
	GroupID         int64     `json:"group_id"`
	Type            int       `json:"type"`
	BgColor         string    `json:"bg_color"`
	CreateUID       int64     `json:"create_uid"`
	CreatorName     string    `json:"creator_name"`
	CreateTime      time.Time `json:"create_time"`
}

// DefinitionVersionPage 流程设计版本分页结果。
type DefinitionVersionPage struct {
	Total int64                  `json:"total"`
	List  []DefinitionVersionDTO `json:"list"`
}

// DefinitionVersionDetail 流程设计版本完整快照。
type DefinitionVersionDetail struct {
	DefinitionVersionDTO
	SettingsJSON JSONMap  `json:"settings_json"`
	FormJSON     JSONMap  `json:"form_json"`
	FillJSON     JSONMap  `json:"fill_json"`
	FlowJSON     JSONList `json:"flow_json"`
}

// OfflineResult 流程下架结果。
type OfflineResult struct {
	Status int `json:"status"`
}

// FlowInstanceDTO 流程实例 DTO。
type FlowInstanceDTO struct {
	ID                int64      `json:"id"`
	FlowID            int64      `json:"flow_id"`
	FlowVersionID     int64      `json:"flow_version_id"`
	FlowName          string     `json:"flow_name"`
	EntityID          int64      `json:"entity_id"`
	RecordID          int64      `json:"record_id"`
	ParentInstanceID  int64      `json:"parent_instance_id"`
	ParentBranchID    int64      `json:"parent_branch_id"`
	ParentExecutionID int64      `json:"parent_execution_id"`
	NestingDepth      int        `json:"nesting_depth"`
	Title             string     `json:"title"`
	Status            int        `json:"status"`
	CurrentNodeKey    string     `json:"current_node_key"`
	CurrentNodeName   string     `json:"current_node_name"`
	ApplicantUID      int64      `json:"applicant_uid"`
	ApplicantName     string     `json:"applicant_name"`
	ApplicantDeptID   int64      `json:"applicant_dept_id"`
	Paused            bool       `json:"paused"`
	PauseReason       string     `json:"pause_reason"`
	PausedAt          *time.Time `json:"paused_at"`
	Version           int        `json:"version"`
	CreateTime        time.Time  `json:"create_time"`
	UpdateTime        time.Time  `json:"update_time"`
	FinishTime        *time.Time `json:"finish_time"`
}

// FlowTaskDTO 流程任务 DTO。
type FlowTaskDTO struct {
	ID           int64      `json:"id"`
	InstanceID   int64      `json:"instance_id"`
	NodeKey      string     `json:"node_key"`
	NodeName     string     `json:"node_name"`
	AssigneeUID  int64      `json:"assignee_uid"`
	AssigneeName string     `json:"assignee_name"`
	Status       int        `json:"status"`
	Comment      string     `json:"comment"`
	DueTime      *time.Time `json:"due_time"`
	UrgedCount   int        `json:"urged_count"`
	IsCurrent    bool       `json:"is_current"`
	Round        int        `json:"round"`
	BranchID     int64      `json:"branch_id"`
	HandleTime   *time.Time `json:"handle_time"`
	CreateTime   time.Time  `json:"create_time"`
	UpdateTime   time.Time  `json:"update_time"`
}

// FlowCommentDTO 流程意见 DTO。
type FlowCommentDTO struct {
	ID         int64     `json:"id"`
	InstanceID int64     `json:"instance_id"`
	TaskID     int64     `json:"task_id"`
	NodeKey    string    `json:"node_key"`
	UID        int64     `json:"uid"`
	UserName   string    `json:"user_name"`
	Action     string    `json:"action"`
	Content    string    `json:"content"`
	CreateTime time.Time `json:"create_time"`
}

// FlowCcDTO 流程抄送 DTO。
type FlowCcDTO struct {
	ID         int64      `json:"id"`
	InstanceID int64      `json:"instance_id"`
	NodeKey    string     `json:"node_key"`
	UID        int64      `json:"uid"`
	UserName   string     `json:"user_name"`
	IsRead     bool       `json:"is_read"`
	ReadTime   *time.Time `json:"read_time"`
	CreateTime time.Time  `json:"create_time"`
}

// FlowLogDTO 流程日志 DTO。
type FlowLogDTO struct {
	ID         int64     `json:"id"`
	InstanceID int64     `json:"instance_id"`
	Action     string    `json:"action"`
	NodeKey    string    `json:"node_key"`
	UID        int64     `json:"uid"`
	UserName   string    `json:"user_name"`
	Content    string    `json:"content"`
	CreateTime time.Time `json:"create_time"`
}

// FlowPermissions 流程实例上当前用户可执行动作。
type FlowPermissions struct {
	CanHandle   bool `json:"can_handle"`
	CanApprove  bool `json:"can_approve"`
	CanReject   bool `json:"can_reject"`
	CanWithdraw bool `json:"can_withdraw"`
	CanResubmit bool `json:"can_resubmit"`
	CanPause    bool `json:"can_pause"`
	CanUrge     bool `json:"can_urge"`
	CanClose    bool `json:"can_close"`
}

// FlowInstanceDetail 流程实例详情聚合。
type FlowInstanceDetail struct {
	Instance       FlowInstanceDTO                `json:"instance"`
	Flow           FlowDefinitionDTO              `json:"flow"`
	Nodes          []FlowNodeDTO                  `json:"nodes"`
	Entity         *model.Entity                  `json:"entity"`
	Fields         []model.EntityField            `json:"fields"`
	Relations      []model.EntityRelation         `json:"relations"`
	Record         map[string]any                 `json:"record"`
	Tasks          []FlowTaskDTO                  `json:"tasks"`
	Comments       []FlowCommentDTO               `json:"comments"`
	Ccs            []FlowCcDTO                    `json:"ccs"`
	Logs           []FlowLogDTO                   `json:"logs"`
	CurrentTasks   []FlowTaskDTO                  `json:"current_tasks"`
	Branches       []model.FlowBranch             `json:"branches"`
	ForkBatches    []model.FlowForkBatch          `json:"fork_batches"`
	JoinArrivals   []model.FlowJoinArrival        `json:"join_arrivals"`
	ActiveNodeKeys []string                       `json:"active_node_keys"`
	NodeExecutions []model.FlowNodeExecution      `json:"node_executions"`
	Permissions    FlowPermissions                `json:"permissions"`
	MasterDetail   *entity.MasterDetailSaveResult `json:"master_detail,omitempty"`
}

// FlowInstancePage 流程实例分页结果。
type FlowInstancePage struct {
	Total int64             `json:"total"`
	List  []FlowInstanceDTO `json:"list"`
}

// CreateDefinitionInput 创建流程定义入参。
type CreateDefinitionInput struct {
	ManagedDesign bool                `json:"managed_design"`
	Name          string              `json:"name"`
	APIName       string              `json:"api_name"`
	FormMode      string              `json:"form_mode"`
	EntityID      int64               `json:"entity_id"`
	Fields        []entity.FieldInput `json:"fields"`
	Nodes         []FlowNodeDTO       `json:"nodes"`
	Icon          string              `json:"icon"`
	Description   string              `json:"description"`
	SettingsJSON  map[string]any      `json:"settings_json"`
	GroupID       int64               `json:"group_id"`
	Type          int                 `json:"type"`
	BgColor       string              `json:"bg_color"`
	FormJSON      JSONMap             `json:"form_json"`
	FillJSON      JSONMap             `json:"fill_json"`
	FlowJSON      JSONList            `json:"flow_json"`
}

// UpdateDefinitionInput 更新流程定义入参。
type UpdateDefinitionInput struct {
	Name         *string         `json:"name"`
	Icon         *string         `json:"icon"`
	Description  *string         `json:"description"`
	Desc         *string         `json:"desc"`
	SettingsJSON *map[string]any `json:"settings_json"`
	GroupID      *int64          `json:"group_id"`
	Type         *int            `json:"type"`
	BgColor      *string         `json:"bg_color"`
}

// SaveDefinitionDesignInput 统一保存流程设计（基础信息 + 三份设计 JSON）。
type SaveDefinitionDesignInput struct {
	Name         *string         `json:"name"`
	Icon         *string         `json:"icon"`
	Description  *string         `json:"description"`
	Desc         *string         `json:"desc"`
	SettingsJSON *map[string]any `json:"settings_json"`
	GroupID      *int64          `json:"group_id"`
	Type         *int            `json:"type"`
	BgColor      *string         `json:"bg_color"`
	FormJSON     JSONMap         `json:"form_json"`
	FillJSON     JSONMap         `json:"fill_json"`
	FlowJSON     JSONList        `json:"flow_json"`
}

// DefinitionListQuery 流程定义列表查询。
type DefinitionListQuery struct {
	Page          int
	Limit         int
	Keyword       string
	Status        int  // -1 表示不过滤
	PublishedOnly bool // 仅返回流程及其绑定实体均已发布的定义
	RestrictIDs   bool
	AllowedIDs    []int64
}

// MasterDetailChanges 同时保留 details 字段是否出现，空数组不能被当作字段缺省。
type MasterDetailChanges struct {
	Present bool                        `json:"-"`
	Items   []entity.MasterDetailChange `json:"items"`
}

// UnmarshalJSON 解析主从变更并记录字段确实出现。
func (c *MasterDetailChanges) UnmarshalJSON(data []byte) error {
	c.Present = true
	c.Items = nil
	return jsoncodec.Unmarshal(data, &c.Items)
}

// HasChanges 判断是否包含至少一个关系变更包。
func (c MasterDetailChanges) HasChanges() bool {
	return len(c.Items) > 0
}

// Values 返回底层关系变更列表。
// 字段显式出现（包括 [] 或 null）时始终返回非 nil 切片，用于区分未携带。
func (c MasterDetailChanges) Values() []entity.MasterDetailChange {
	if c.Items == nil && c.Present {
		return []entity.MasterDetailChange{}
	}
	return c.Items
}

// CreateInstanceInput 新建流程实例入参。
type CreateInstanceInput struct {
	RecordID  int64               `json:"record_id"`
	Data      map[string]any      `json:"data"`
	Details   MasterDetailChanges `json:"details"`
	RequestID string              `json:"request_id"`
	Title     string              `json:"title"`
	Draft     bool                `json:"draft"`
}

// InstanceListQuery 流程实例列表查询。
type InstanceListQuery struct {
	Page    int
	Limit   int
	Status  int // -1 表示不过滤
	FlowID  int64
	Scope   string
	Keyword string
}

// ApproveInput 审批通过入参。
type ApproveInput struct {
	Comment          string              `json:"comment"`
	Fields           map[string]any      `json:"fields"`
	Details          MasterDetailChanges `json:"details"`
	RequestID        string              `json:"request_id"`
	RecordUpdateTime any                 `json:"record_update_time,omitempty"`
}

// RejectInput 审批驳入参。
type RejectInput struct {
	Comment string `json:"comment"`
}

// ResubmitInput 重提入参。
type ResubmitInput struct {
	Fields           map[string]any      `json:"fields"`
	Details          MasterDetailChanges `json:"details"`
	RequestID        string              `json:"request_id"`
	Comment          string              `json:"comment"`
	RecordUpdateTime any                 `json:"record_update_time,omitempty"`
}

// WithdrawInput 撤回入参。
type WithdrawInput struct {
	Comment string `json:"comment"`
}

// PauseInput 暂停入参。
type PauseInput struct {
	Reason string `json:"reason"`
}

// CloseInput 关闭入参。
type CloseInput struct {
	Reason string `json:"reason"`
}

// CommentInput 评论入参。
type CommentInput struct {
	Content string `json:"content"`
}

// TransferInput 转办入参。
type TransferInput struct {
	TaskID  int64  `json:"task_id"`
	ToUID   int64  `json:"to_uid"`
	Comment string `json:"comment"`
}

// WritebackKey 审批回写幂等键 (instance_id, event, version)。
type WritebackKey struct {
	InstanceID int64
	Event      string
	Version    int
}

// NewWritebackKey 构造并校验回写幂等键。
func NewWritebackKey(instanceID int64, event string, version int) (WritebackKey, error) {
	if instanceID <= 0 || version <= 0 || !isWritebackEvent(event) {
		return WritebackKey{}, fmt.Errorf("%w: instance=%d event=%q version=%d", ErrWritebackInvalid, instanceID, event, version)
	}
	return WritebackKey{InstanceID: instanceID, Event: event, Version: version}, nil
}

// String 返回幂等键的可读表示，便于日志与测试断言。
func (k WritebackKey) String() string {
	return fmt.Sprintf("%d:%s:%d", k.InstanceID, k.Event, k.Version)
}

// WritebackEventForAction 把业务动作映射为回写事件；不需要回写的动作返回 false。
func WritebackEventForAction(action string) (string, bool) {
	switch action {
	case "submit", "resubmit":
		return model.FlowWritebackSubmit, true
	case model.FlowCommentActionApprove:
		return model.FlowWritebackApprove, true
	case model.FlowCommentActionReject:
		return model.FlowWritebackReject, true
	case model.FlowCommentActionWithdraw:
		return model.FlowWritebackWithdraw, true
	case model.FlowCommentActionClose:
		return model.FlowWritebackClose, true
	default:
		return "", false
	}
}

func isWritebackEvent(event string) bool {
	switch event {
	case model.FlowWritebackSubmit,
		model.FlowWritebackApprove,
		model.FlowWritebackReject,
		model.FlowWritebackWithdraw,
		model.FlowWritebackClose:
		return true
	default:
		return false
	}
}

// WritebackDeduper 内存去重器（测试与纯逻辑演示幂等语义）。
type WritebackDeduper struct {
	seen map[WritebackKey]struct{}
}

// NewWritebackDeduper 创建回写幂等去重器。
func NewWritebackDeduper() *WritebackDeduper {
	return &WritebackDeduper{seen: make(map[WritebackKey]struct{})}
}

// Insert 插入幂等键，首次插入返回 true，重复返回 false。
func (d *WritebackDeduper) Insert(k WritebackKey) bool {
	if _, ok := d.seen[k]; ok {
		return false
	}
	d.seen[k] = struct{}{}
	return true
}

func definitionDTOFromModel(d *model.FlowDefinition) FlowDefinitionDTO {
	kind := d.Type
	if kind == 0 {
		kind = model.FlowKindApproval
	}
	bgColor := d.BgColor
	if bgColor == "" {
		bgColor = "#1677ff"
	}
	return FlowDefinitionDTO{
		PublishedVersionID: d.PublishedVersionID,
		ID:                 d.ID,
		Name:               d.Name,
		APIName:            d.APIName,
		FormMode:           d.FormMode,
		EntityID:           d.EntityID,
		Status:             d.Status,
		Version:            d.Version,
		GroupID:            d.GroupID,
		Type:               kind,
		BgColor:            bgColor,
		Icon:               d.Icon,
		Description:        d.Description,
		SettingsJSON:       d.SettingsJSON,
		CreateUID:          d.CreateUID,
		UpdateUID:          d.UpdateUID,
		CreateTime:         d.CreateTime,
		UpdateTime:         d.UpdateTime,
	}
}

func nodeDTOFromModel(n *model.FlowNode) (FlowNodeDTO, error) {
	nodeTypeNum := n.NodeTypeNum
	if nodeTypeNum == 0 {
		nodeTypeNum = nodeTypeNumFromString(n.Type)
	}
	prop, err := sanitizeFlowNodeProperty(nodeTypeNum, n.NodePropertyJSON)
	if err != nil {
		return FlowNodeDTO{}, fmt.Errorf("节点 %s node_property_json 清洗失败: %w", n.NodeKey, err)
	}
	var edge map[string]any
	if n.EdgeJSON != nil {
		edge = sanitizeSensitiveFlowNodePropertyMap(n.EdgeJSON)
	}
	dto := FlowNodeDTO{
		ID:               n.ID,
		FlowID:           n.FlowID,
		NodeKey:          n.NodeKey,
		Name:             n.Name,
		Type:             n.Type,
		NodeTypeNum:      nodeTypeNum,
		Sort:             n.Sort,
		ApproverType:     n.ApproverType,
		ApproverIDsJSON:  n.ApproverIDsJSON,
		NodePropertyJSON: prop,
		EdgeJSON:         edge,
	}
	if len(n.ConditionJSON) > 0 {
		var c NodeCondition
		if err := decodeMap(n.ConditionJSON, &c); err != nil {
			return dto, fmt.Errorf("节点 %s condition_json 解析失败: %w", n.NodeKey, err)
		}
		dto.ConditionJSON = &c
	}
	if len(n.SettingsJSON) > 0 {
		var s NodeSettings
		if err := decodeMap(n.SettingsJSON, &s); err != nil {
			return dto, fmt.Errorf("节点 %s settings_json 解析失败: %w", n.NodeKey, err)
		}
		dto.SettingsJSON = &s
	}
	return dto, nil
}

func nodeModelFromDTO(dto FlowNodeDTO, flowID int64) (model.FlowNode, error) {
	nodeTypeNum := dto.NodeTypeNum
	if nodeTypeNum == 0 {
		nodeTypeNum = nodeTypeNumFromString(dto.Type)
	}
	prop, err := sanitizeFlowNodeProperty(nodeTypeNum, dto.NodePropertyJSON)
	if err != nil {
		return model.FlowNode{}, err
	}
	var edge map[string]any
	if dto.EdgeJSON != nil {
		edge = sanitizeSensitiveFlowNodePropertyMap(dto.EdgeJSON)
	}
	n := model.FlowNode{
		FlowID:           flowID,
		NodeKey:          dto.NodeKey,
		Name:             dto.Name,
		Type:             dto.Type,
		NodeTypeNum:      nodeTypeNum,
		Sort:             dto.Sort,
		ApproverType:     dto.ApproverType,
		ApproverIDsJSON:  dto.ApproverIDsJSON,
		NodePropertyJSON: prop,
		EdgeJSON:         edge,
	}
	if dto.ConditionJSON != nil {
		m, err := encodeMap(dto.ConditionJSON)
		if err != nil {
			return n, err
		}
		n.ConditionJSON = m
	}
	if dto.SettingsJSON != nil {
		m, err := encodeMap(dto.SettingsJSON)
		if err != nil {
			return n, err
		}
		n.SettingsJSON = m
	}
	return n, nil
}

func encodeMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := jsoncodec.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func decodeMap(m map[string]any, dst any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return jsoncodec.Unmarshal(raw, dst)
}

// ComputePermissions 计算当前用户在实例上的可执行动作。
// 审批/驳回只认当前待处理任务处理人（超管不越权审批）；发起/管理动作允许发起人或超管。
func ComputePermissions(inst *model.FlowInstance, nodes []FlowNodeDTO, tasks []model.FlowTask, uid int64, isSuper bool) FlowPermissions {
	var p FlowPermissions
	canManage := isSuper || (inst != nil && inst.ApplicantUID == uid)
	if inst == nil {
		return p
	}

	hasCurrentTask := false
	currentTaskNodeKey := inst.CurrentNodeKey
	for _, t := range tasks {
		if t.InstanceID != inst.ID {
			continue
		}
		if t.Version != inst.Version ||
			(t.BranchID == 0 && t.NodeKey != inst.CurrentNodeKey) {
			continue
		}
		if t.AssigneeUID == uid && t.IsCurrent && t.Status == model.FlowTaskStatusPending {
			hasCurrentTask = true
			currentTaskNodeKey = t.NodeKey
			break
		}
	}
	canHandle := hasCurrentTask && inst.Status == model.FlowInstanceStatusRunning && !inst.Paused
	p.CanHandle = canHandle
	p.CanApprove = canHandle && !isHandleNode(nodes, currentTaskNodeKey)
	p.CanReject = canHandle && nodeAllowsReject(nodes, currentTaskNodeKey)

	if inst.Status == model.FlowInstanceStatusRunning || inst.Status == model.FlowInstanceStatusRejected {
		p.CanWithdraw = canManage
		p.CanClose = canManage
	}
	if inst.Status == model.FlowInstanceStatusRejected && inst.ApplicantUID == uid {
		p.CanResubmit = true
	}
	if inst.Status == model.FlowInstanceStatusRunning && !inst.Paused && canManage {
		p.CanPause = true
		p.CanUrge = true
	}
	return p
}

// CanViewInstance 判断用户是否可见实例：超管、发起人、任务处理人、抄送人。
func CanViewInstance(inst *model.FlowInstance, tasks []model.FlowTask, ccs []model.FlowCc, uid int64, isSuper bool) bool {
	if inst == nil {
		return false
	}
	if isSuper || inst.ApplicantUID == uid {
		return true
	}
	for _, t := range tasks {
		if t.AssigneeUID == uid {
			return true
		}
	}
	for _, c := range ccs {
		if c.UID == uid {
			return true
		}
	}
	return false
}

func isHandleNode(nodes []FlowNodeDTO, nodeKey string) bool {
	for _, node := range nodes {
		if node.NodeKey == nodeKey {
			return node.Type == model.FlowNodeTypeHandle
		}
	}
	return false
}

func nodeAllowsReject(nodes []FlowNodeDTO, nodeKey string) bool {
	for _, n := range nodes {
		if n.NodeKey != nodeKey {
			continue
		}
		if n.Type == model.FlowNodeTypeHandle {
			return false
		}
		if n.SettingsJSON != nil && n.SettingsJSON.AllowReject != nil {
			return *n.SettingsJSON.AllowReject
		}
		if prop := nodePropertyMap(n); prop != nil {
			if raw := firstNonNil(prop["allowReject"], prop["allow_reject"]); raw != nil {
				if b, ok := boolOf(raw); ok {
					return b
				}
			}
		}
		return true
	}
	return true
}

func truncateRunes(s string, max int) string {
	if len([]rune(s)) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
