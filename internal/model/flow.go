package model

import "time"

// 流程定义状态。
const (
	FlowStatusDraft     = 0
	FlowStatusPublished = 1
	FlowStatusOffline   = 2
)

// 流程设计版本来源。
const (
	FlowDesignVersionSourceCreate   = "create"
	FlowDesignVersionSourceSave     = "save"
	FlowDesignVersionSourcePublish  = "publish"
	FlowDesignVersionSourceRollback = "rollback"
)

// 流程表单来源。
const (
	FlowFormModeReference = "reference"
	FlowFormModeSelf      = "self"
)

// 流程节点类型。
const (
	FlowNodeTypeStart     = "start"
	FlowNodeTypeApproval  = "approval"
	FlowNodeTypeCC        = "cc"
	FlowNodeTypeCondition = "condition"
	FlowNodeTypeEnd       = "end"
)

// 流程审批人类型。
const (
	ApproverTypeUser                = "user"
	ApproverTypeRole                = "role"
	ApproverTypeInitiator           = "initiator"
	ApproverTypeDeptLeader          = "dept_leader"
	ApproverTypeInitiatorDeptLeader = "initiator_dept_leader"
)

// 流程基础类型。
const (
	FlowKindNormal   = 1
	FlowKindApproval = 2
)

// 流程实例状态。
const (
	FlowInstanceStatusDraft    = 0
	FlowInstanceStatusRunning  = 1
	FlowInstanceStatusApproved = 2
	FlowInstanceStatusRejected = 3
	FlowInstanceStatusClosed   = 4
)

// 流程任务状态。
const (
	FlowTaskStatusPending     = 0
	FlowTaskStatusWaiting     = 1
	FlowTaskStatusApproved    = 2
	FlowTaskStatusRejected    = 3
	FlowTaskStatusTransferred = 4
)

// 流程意见动作。
const (
	FlowCommentActionApprove  = "approve"
	FlowCommentActionReject   = "reject"
	FlowCommentActionComment  = "comment"
	FlowCommentActionTransfer = "transfer"
	FlowCommentActionResubmit = "resubmit"
	FlowCommentActionWithdraw = "withdraw"
	FlowCommentActionClose    = "close"
)

// 审批回写事件。
const (
	FlowWritebackSubmit   = "submit"
	FlowWritebackApprove  = "approve"
	FlowWritebackReject   = "reject"
	FlowWritebackWithdraw = "withdraw"
	FlowWritebackClose    = "close"
)

// FlowDefinition 流程定义。
type FlowDefinition struct {
	ID           int64            `gorm:"primaryKey;autoIncrement" json:"id"`
	Name         string           `gorm:"size:64;not null" json:"name"`
	APIName      string           `gorm:"size:64;not null;uniqueIndex" json:"api_name"`
	FormMode     string           `gorm:"size:16;not null;default:reference" json:"form_mode"`
	EntityID     int64            `gorm:"not null;default:0;index" json:"entity_id"`
	Status       int              `gorm:"not null;default:0;index" json:"status"`
	Version      int              `gorm:"not null;default:0" json:"version"`
	GroupID      int64            `gorm:"not null;default:0;index" json:"group_id"`
	Type         int              `gorm:"not null;default:2;index" json:"type"`
	BgColor      string           `gorm:"size:32;not null;default:'#1677ff'" json:"bg_color"`
	Icon         string           `gorm:"size:64;not null" json:"icon"`
	Description  string           `gorm:"type:text;not null" json:"description"`
	SettingsJSON map[string]any   `gorm:"type:jsonb;serializer:json" json:"settings_json"`
	FormJSON     map[string]any   `gorm:"type:jsonb;serializer:json" json:"form_json"`
	FillJSON     map[string]any   `gorm:"type:jsonb;serializer:json" json:"fill_json"`
	FlowJSON     []map[string]any `gorm:"type:jsonb;serializer:json" json:"flow_json"`
	CreateUID    int64            `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID    int64            `gorm:"not null;default:0" json:"update_uid"`
	CreateTime   time.Time        `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime   time.Time        `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 流程定义表名。
func (FlowDefinition) TableName() string { return "ya_flow_definition" }

// FlowDesignVersion 流程设计历史快照。
type FlowDesignVersion struct {
	ID              int64            `gorm:"primaryKey;autoIncrement" json:"id"`
	FlowID          int64            `gorm:"not null;index" json:"flow_id"`
	VersionNo       int              `gorm:"not null" json:"version_no"`
	Source          string           `gorm:"size:16;not null;default:save" json:"source"`
	SourceVersionNo int              `gorm:"not null;default:0" json:"source_version_no"`
	Name            string           `gorm:"size:64;not null" json:"name"`
	Icon            string           `gorm:"size:64;not null" json:"icon"`
	Description     string           `gorm:"type:text;not null" json:"description"`
	GroupID         int64            `gorm:"not null;default:0" json:"group_id"`
	Type            int              `gorm:"not null;default:2" json:"type"`
	BgColor         string           `gorm:"size:32;not null;default:'#1677ff'" json:"bg_color"`
	SettingsJSON    map[string]any   `gorm:"type:jsonb;serializer:json;not null" json:"settings_json"`
	FormJSON        map[string]any   `gorm:"type:jsonb;serializer:json;not null" json:"form_json"`
	FillJSON        map[string]any   `gorm:"type:jsonb;serializer:json;not null" json:"fill_json"`
	FlowJSON        []map[string]any `gorm:"type:jsonb;serializer:json;not null" json:"flow_json"`
	CreateUID       int64            `gorm:"not null;default:0" json:"create_uid"`
	CreateTime      time.Time        `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 流程设计版本表名。
func (FlowDesignVersion) TableName() string { return "ya_flow_design_version" }

// FlowNode 流程节点。
type FlowNode struct {
	ID               int64          `gorm:"primaryKey;autoIncrement" json:"id"`
	FlowID           int64          `gorm:"not null;index" json:"flow_id"`
	NodeKey          string         `gorm:"size:64;not null" json:"node_key"`
	Name             string         `gorm:"size:128;not null" json:"name"`
	Type             string         `gorm:"size:16;not null" json:"type"`
	NodeTypeNum      int            `gorm:"not null;default:0" json:"node_type_num"`
	Sort             int            `gorm:"not null;default:0" json:"sort"`
	ApproverType     string         `gorm:"size:32;not null" json:"approver_type"`
	ApproverIDsJSON  []int64        `gorm:"type:jsonb;serializer:json" json:"approver_ids_json"`
	ConditionJSON    map[string]any `gorm:"type:jsonb;serializer:json" json:"condition_json"`
	SettingsJSON     map[string]any `gorm:"type:jsonb;serializer:json" json:"settings_json"`
	NodePropertyJSON map[string]any `gorm:"type:jsonb;serializer:json" json:"node_property_json"`
	EdgeJSON         map[string]any `gorm:"type:jsonb;serializer:json" json:"edge_json"`
	CreateTime       time.Time      `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime       time.Time      `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 流程节点表名。
func (FlowNode) TableName() string { return "ya_flow_node" }

// FlowInstance 流程实例（只存运行数据，表单数据在实体表）。
type FlowInstance struct {
	ID                int64            `gorm:"primaryKey;autoIncrement" json:"id"`
	FlowID            int64            `gorm:"not null;index" json:"flow_id"`
	EntityID          int64            `gorm:"not null;default:0" json:"entity_id"`
	RecordID          int64            `gorm:"not null;default:0" json:"record_id"`
	Title             string           `gorm:"size:255;not null" json:"title"`
	Status            int              `gorm:"not null;default:0;index" json:"status"`
	CurrentNodeKey    string           `gorm:"size:64;not null" json:"current_node_key"`
	ApplicantUID      int64            `gorm:"not null;default:0;index" json:"applicant_uid"`
	ApplicantDeptID   int64            `gorm:"not null;default:0" json:"applicant_dept_id"`
	Paused            bool             `gorm:"not null;default:false" json:"paused"`
	PauseReason       string           `gorm:"size:255;not null" json:"pause_reason"`
	Version           int              `gorm:"not null;default:1" json:"version"`
	FormSnapshotJSON  map[string]any   `gorm:"type:jsonb;serializer:json" json:"-"`
	FillSnapshotJSON  map[string]any   `gorm:"type:jsonb;serializer:json" json:"-"`
	FlowSnapshotJSON  []map[string]any `gorm:"type:jsonb;serializer:json" json:"-"`
	NodesSnapshotJSON []map[string]any `gorm:"type:jsonb;serializer:json" json:"-"`
	FinishTime        *time.Time       `json:"finish_time"`
	CreateTime        time.Time        `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime        time.Time        `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 流程实例表名。
func (FlowInstance) TableName() string { return "ya_flow_instance" }

// FlowTask 流程任务。
type FlowTask struct {
	ID              int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID      int64      `gorm:"not null;index" json:"instance_id"`
	NodeKey         string     `gorm:"size:64;not null" json:"node_key"`
	NodeName        string     `gorm:"size:128;not null" json:"node_name"`
	AssigneeUID     int64      `gorm:"not null;default:0;index" json:"assignee_uid"`
	Status          int        `gorm:"not null;default:0" json:"status"`
	Comment         string     `gorm:"type:text;not null" json:"comment"`
	DueTime         *time.Time `json:"due_time"`
	UrgedCount      int        `gorm:"not null;default:0" json:"urged_count"`
	IsCurrent       bool       `gorm:"not null;default:false" json:"is_current"`
	HandleTime      *time.Time `json:"handle_time"`
	Version         int        `gorm:"not null;default:1" json:"-"`
	TimeoutNotified bool       `gorm:"not null;default:false" json:"-"`
	CreateTime      time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime      time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 流程任务表名。
func (FlowTask) TableName() string { return "ya_flow_task" }

// FlowComment 流程意见。
type FlowComment struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID int64     `gorm:"not null;index" json:"instance_id"`
	TaskID     int64     `gorm:"not null;default:0" json:"task_id"`
	NodeKey    string    `gorm:"size:64;not null" json:"node_key"`
	UID        int64     `gorm:"not null;default:0" json:"uid"`
	Action     string    `gorm:"size:16;not null" json:"action"`
	Content    string    `gorm:"type:text;not null" json:"content"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 流程意见表名。
func (FlowComment) TableName() string { return "ya_flow_comment" }

// FlowCc 流程抄送。
type FlowCc struct {
	ID         int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID int64      `gorm:"not null;index" json:"instance_id"`
	NodeKey    string     `gorm:"size:64;not null" json:"node_key"`
	UID        int64      `gorm:"not null;default:0" json:"uid"`
	IsRead     bool       `gorm:"not null;default:false" json:"is_read"`
	ReadTime   *time.Time `json:"read_time"`
	Version    int        `gorm:"not null;default:1" json:"-"`
	CreateTime time.Time  `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 流程抄送表名。
func (FlowCc) TableName() string { return "ya_flow_cc" }

// FlowLog 流程日志。
type FlowLog struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID int64     `gorm:"not null;index" json:"instance_id"`
	Action     string    `gorm:"size:32;not null" json:"action"`
	NodeKey    string    `gorm:"size:64;not null" json:"node_key"`
	UID        int64     `gorm:"not null;default:0" json:"uid"`
	Content    string    `gorm:"type:text;not null" json:"content"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 流程日志表名。
func (FlowLog) TableName() string { return "ya_flow_log" }

// FlowWriteback 审批回写幂等记录。
type FlowWriteback struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID int64     `gorm:"not null;index" json:"instance_id"`
	EntityID   int64     `gorm:"not null;default:0" json:"entity_id"`
	RecordID   int64     `gorm:"not null;default:0" json:"record_id"`
	Event      string    `gorm:"size:16;not null" json:"event"`
	Version    int       `gorm:"not null;default:1" json:"version"`
	Status     int       `gorm:"not null;default:0" json:"status"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 流程回写表名。
func (FlowWriteback) TableName() string { return "ya_flow_writeback" }
