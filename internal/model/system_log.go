package model

import "time"

// SystemLog 审计日志（对照参考项目 ya_system_log 字段级口径）。
type SystemLog struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Table      string    `gorm:"column:table_name;size:64;not null;index" json:"table"`
	PKID       int64     `gorm:"index" json:"pk_id"`
	Event      string    `gorm:"size:16;not null" json:"event"`
	Field      string    `gorm:"size:128" json:"field"`
	OldValue   string    `gorm:"type:text" json:"old_value"`
	NewValue   string    `gorm:"type:text" json:"new_value"`
	CreateUID  int64     `gorm:"index" json:"create_uid"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

func (SystemLog) TableName() string { return "ya_system_log" }

const (
	LogEventAdd    = "add"
	LogEventUpdate = "update"
	LogEventDelete = "delete"
)
