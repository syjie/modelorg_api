package model

import "time"

// FlowBranch 是流程实例中的一个执行分支；旧单链实例可没有分支记录。
type FlowBranch struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID     int64      `gorm:"not null;index" json:"instance_id"`
	ForkBatchID    int64      `gorm:"not null;default:0" json:"fork_batch_id"`
	ParentBranchID int64      `gorm:"not null;default:0" json:"parent_branch_id"`
	ForkNodeKey    string     `gorm:"size:64;not null;default:''" json:"fork_node_key"`
	NodeKey        string     `gorm:"size:64;not null;default:''" json:"node_key"`
	BranchNo       int        `gorm:"not null;default:0" json:"branch_no"`
	Status         string     `gorm:"size:16;not null;default:active" json:"status"`
	Version        int        `gorm:"not null;default:1" json:"version"`
	ArrivedAt      *time.Time `json:"arrived_at"`
	CompletedAt    *time.Time `json:"completed_at"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回流程分支表名。
func (FlowBranch) TableName() string { return "ya_flow_branch" }

// FlowForkBatch 表示一次分叉批次及其汇合条件。
type FlowForkBatch struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID     int64      `gorm:"not null;index" json:"instance_id"`
	ForkNodeKey    string     `gorm:"size:64;not null" json:"fork_node_key"`
	JoinNodeKey    string     `gorm:"size:64;not null;default:''" json:"join_node_key"`
	JoinMode       string     `gorm:"size:16;not null;default:all" json:"join_mode"`
	RequiredCount  int        `gorm:"not null;default:0" json:"required_count"`
	SourceBranchID int64      `gorm:"not null;default:0" json:"source_branch_id"`
	Status         string     `gorm:"size:16;not null;default:running" json:"status"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time  `gorm:"autoUpdateTime" json:"update_time"`
	FinishTime     *time.Time `json:"finish_time"`
}

// TableName 返回分叉批次表名。
func (FlowForkBatch) TableName() string { return "ya_flow_fork_batch" }

// FlowJoinArrival 记录分支到达汇合节点，唯一索引阻止迟到请求重复计数。
type FlowJoinArrival struct {
	ID          int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID  int64     `gorm:"not null;index" json:"instance_id"`
	ForkBatchID int64     `gorm:"not null;index" json:"fork_batch_id"`
	JoinNodeKey string    `gorm:"size:64;not null" json:"join_node_key"`
	BranchID    int64     `gorm:"not null;uniqueIndex" json:"branch_id"`
	CreateTime  time.Time `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 返回汇合到达表名。
func (FlowJoinArrival) TableName() string { return "ya_flow_join_arrival" }

// FlowNodeExecution 是异步或可重试节点的持久化执行意图；业务值不保存在此表。
type FlowNodeExecution struct {
	ID                 int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	InstanceID         int64      `gorm:"not null;index" json:"instance_id"`
	BranchID           int64      `gorm:"not null;default:0" json:"branch_id"`
	NodeKey            string     `gorm:"size:64;not null" json:"node_key"`
	NodeType           string     `gorm:"size:32;not null" json:"node_type"`
	RoundNo            int        `gorm:"not null;default:1" json:"round_no"`
	Status             string     `gorm:"size:16;not null;default:pending" json:"status"`
	Attempts           int        `gorm:"not null;default:0" json:"attempts"`
	DueAt              *time.Time `json:"due_at"`
	RemainingSeconds   int64      `gorm:"not null;default:0" json:"remaining_seconds"`
	TimingMode         string     `gorm:"size:16;not null;default:''" json:"timing_mode"`
	PauseStartedAt     *time.Time `json:"pause_started_at"`
	LeaseUntil         *time.Time `json:"lease_until"`
	TargetEntityID     int64      `gorm:"not null;default:0" json:"target_entity_id"`
	TargetRecordID     int64      `gorm:"not null;default:0" json:"target_record_id"`
	ChildInstanceID    int64      `gorm:"not null;default:0" json:"child_instance_id"`
	IdempotencyKey     string     `gorm:"size:255;not null;uniqueIndex" json:"-"`
	ResultSummary      string     `gorm:"size:500;not null;default:''" json:"result_summary"`
	ErrorSummary       string     `gorm:"type:text;not null;default:''" json:"error_summary"`
	ReconciledUID      int64      `gorm:"not null;default:0" json:"reconciled_uid"`
	ReconciledTime     *time.Time `json:"reconciled_time"`
	ReconciliationNote string     `gorm:"size:500;not null;default:''" json:"reconciliation_note"`
	CreateTime         time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime         time.Time  `gorm:"autoUpdateTime" json:"update_time"`
	FinishTime         *time.Time `json:"finish_time"`
}

// TableName 返回节点执行表名。
func (FlowNodeExecution) TableName() string { return "ya_flow_node_execution" }
