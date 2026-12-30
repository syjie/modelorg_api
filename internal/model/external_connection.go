package model

import "time"

// ExternalConnection 是管理员维护的外部连接；凭证只保存服务端引用，不保存明文。
type ExternalConnection struct {
	ID            int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name          string    `gorm:"size:128;not null;uniqueIndex" json:"name"`
	BaseURL       string    `gorm:"size:512;not null" json:"base_url"`
	AllowedHosts  []string  `gorm:"type:jsonb;serializer:json;default:(-)" json:"allowed_hosts"`
	CredentialRef string    `gorm:"size:128;not null;default:''" json:"credential_ref"`
	AuthHeader    string    `gorm:"size:64;not null;default:Authorization" json:"auth_header"`
	Enabled       bool      `gorm:"not null;default:false" json:"enabled"`
	Remark        string    `gorm:"size:255;not null;default:''" json:"remark"`
	CreateUID     int64     `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID     int64     `gorm:"not null;default:0" json:"update_uid"`
	CreateTime    time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime    time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回外部连接表名。
func (ExternalConnection) TableName() string { return "ya_external_connection" }

// ExternalOperation 是连接下经管理员批准的单个操作。
type ExternalOperation struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	ConnectionID   int64      `gorm:"not null;index" json:"connection_id"`
	Name           string     `gorm:"size:128;not null" json:"name"`
	Method         string     `gorm:"size:8;not null;default:POST" json:"method"`
	Path           string     `gorm:"size:512;not null" json:"path"`
	TimeoutMs      int        `gorm:"not null;default:5000" json:"timeout_ms"`
	Idempotent     bool       `gorm:"not null;default:false" json:"idempotent"`
	SampleResponse JSONObject `gorm:"type:jsonb;default:(-)" json:"sample_response"`
	Enabled        bool       `gorm:"not null;default:true" json:"enabled"`
	CreateUID      int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID      int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回外部操作表名。
func (ExternalOperation) TableName() string { return "ya_external_operation" }
