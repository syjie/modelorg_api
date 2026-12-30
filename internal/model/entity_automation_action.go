package model

import "time"

// 实体自动化动作类型。
const (
	AutomationActionCreateRecord   = "create_record"
	AutomationActionUpdateRecord   = "update_record"
	AutomationActionSendMessage    = "send_message"
	AutomationActionStartFlow      = "start_flow"
	AutomationActionCallConnection = "call_connection"
)

// EntityAutomationAction 是自动化的一个有序动作配置。
// 映射与目标选择属于配置元数据；业务记录值在运行时从真实列读取，不保存在此。
type EntityAutomationAction struct {
	ID           int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	AutomationID int64      `gorm:"not null;index" json:"automation_id"`
	EntityID     int64      `gorm:"not null;index" json:"entity_id"`
	Seq          int        `gorm:"not null" json:"seq"`
	ActionType   string     `gorm:"size:32;not null" json:"action_type"`
	Enabled      bool       `gorm:"not null;default:true" json:"enabled"`
	ConfigJSON   JSONObject `gorm:"type:jsonb" json:"config_json"`
	CreateUID    int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID    int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime   time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime   time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回自动化动作配置表名。
func (EntityAutomationAction) TableName() string { return "ya_entity_automation_action" }

// EntityAutomationRunAction 记录某次运行中单个动作的执行状态，供时间线与安全重试使用。
type EntityAutomationRunAction struct {
	ID                 int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	RunID              int64      `gorm:"not null;index" json:"run_id"`
	AutomationID       int64      `gorm:"not null" json:"automation_id"`
	Seq                int        `gorm:"not null" json:"seq"`
	ActionType         string     `gorm:"size:32;not null" json:"action_type"`
	ConfigJSON         JSONObject `gorm:"type:jsonb;not null" json:"config_json"`
	IdempotencyKey     string     `gorm:"size:255;not null;uniqueIndex" json:"-"`
	Status             string     `gorm:"size:16;not null;default:pending" json:"status"`
	TargetEntityID     int64      `gorm:"not null;default:0" json:"target_entity_id"`
	TargetRecordID     int64      `gorm:"not null;default:0" json:"target_record_id"`
	TargetLocked       bool       `gorm:"not null;default:false" json:"target_locked"`
	ResultSummary      string     `gorm:"size:500;not null;default:''" json:"result_summary"`
	ErrorSummary       string     `gorm:"type:text;not null;default:''" json:"error_summary"`
	Attempts           int        `gorm:"not null;default:0" json:"attempts"`
	LeaseUntil         *time.Time `json:"lease_until"`
	ReconciledUID      int64      `gorm:"not null;default:0" json:"reconciled_uid"`
	ReconciledTime     *time.Time `json:"reconciled_time"`
	ReconciliationNote string     `gorm:"size:500;not null;default:''" json:"reconciliation_note"`
	CreateTime         time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime         time.Time  `gorm:"autoUpdateTime" json:"update_time"`
	FinishTime         *time.Time `json:"finish_time"`
}

// TableName 返回自动化动作执行记录表名。
func (EntityAutomationRunAction) TableName() string { return "ya_entity_automation_run_action" }
