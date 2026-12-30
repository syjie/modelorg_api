package model

import "time"

// 实体自动化运行状态。
const (
	AutomationRunStatusPending   = "pending"
	AutomationRunStatusRunning   = "running"
	AutomationRunStatusPaused    = "paused"
	AutomationRunStatusRetrying  = "retrying"
	AutomationRunStatusCompleted = "completed"
	AutomationRunStatusFailed    = "failed"
	AutomationRunStatusCanceled  = "canceled"
	AutomationRunStatusSkipped   = "skipped"
)

// 实体自动化动作执行状态。
const (
	AutomationActionStatusPending   = "pending"
	AutomationActionStatusRunning   = "running"
	AutomationActionStatusCompleted = "completed"
	AutomationActionStatusFailed    = "failed"
	AutomationActionStatusSkipped   = "skipped"
	AutomationActionStatusUncertain = "uncertain"
)

// EntityAutomation 是实体记录事件触发的自动化配置；运行值不存入配置 JSON。
type EntityAutomation struct {
	ID            int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID      int64      `gorm:"not null;index" json:"entity_id"`
	Name          string     `gorm:"size:128;not null" json:"name"`
	TriggerType   string     `gorm:"size:32;not null" json:"trigger_type"`
	TriggerJSON   JSONObject `gorm:"type:jsonb" json:"trigger_json"`
	ConditionJSON JSONObject `gorm:"type:jsonb" json:"condition_json"`
	Enabled       bool       `gorm:"not null;default:false" json:"enabled"`
	Version       int        `gorm:"not null;default:1" json:"version"`
	RunAsUID      int64      `gorm:"not null" json:"run_as_uid"`
	FailurePolicy string     `gorm:"size:16;not null;default:pause" json:"failure_policy"`
	CreateUID     int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID     int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime    time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime    time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回实体自动化配置表名。
func (EntityAutomation) TableName() string { return "ya_entity_automation" }

// EntityAutomationRun 记录一次触发、条件判定和执行状态，不保存业务记录快照。
type EntityAutomationRun struct {
	ID                int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	AutomationID      int64      `gorm:"not null;index" json:"automation_id"`
	AutomationVersion int        `gorm:"not null" json:"automation_version"`
	EntityID          int64      `gorm:"not null;index" json:"entity_id"`
	RecordID          int64      `gorm:"not null;index" json:"record_id"`
	ChangeKey         string     `gorm:"size:128;not null" json:"change_key"`
	IdempotencyKey    string     `gorm:"size:255;not null;uniqueIndex" json:"-"`
	Status            string     `gorm:"size:16;not null" json:"status"`
	ConditionMatched  bool       `gorm:"not null;default:false" json:"condition_matched"`
	TriggerDepth      int        `gorm:"not null;default:0" json:"trigger_depth"`
	ParentRunID       int64      `gorm:"not null;default:0" json:"parent_run_id"`
	ErrorSummary      string     `gorm:"type:text;not null;default:''" json:"error_summary"`
	Attempts          int        `gorm:"not null;default:0" json:"attempts"`
	NextRunTime       *time.Time `json:"next_run_time"`
	LeaseUntil        *time.Time `json:"lease_until"`
	ActorUID          int64      `gorm:"not null;default:0" json:"actor_uid"`
	ChangedFields     []string   `gorm:"type:jsonb;serializer:json" json:"changed_fields"`
	TriggerChain      string     `gorm:"size:1024;not null;default:''" json:"trigger_chain"`
	ScheduledFor      *time.Time `json:"scheduled_for"`
	CreateTime        time.Time  `gorm:"autoCreateTime" json:"create_time"`
	FinishTime        *time.Time `json:"finish_time"`
}

// TableName 返回实体自动化运行表名。
func (EntityAutomationRun) TableName() string { return "ya_entity_automation_run" }
