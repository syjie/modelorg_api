package model

import "time"

// FlowTemplate 保存模板目录及当前共享范围。
type FlowTemplate struct {
	ID          int64     `gorm:"primaryKey" json:"id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	RoleIDsJSON []int64   `gorm:"type:jsonb;serializer:json" json:"role_ids_json"`
	Revision    int       `json:"revision"`
	Disabled    bool      `json:"disabled"`
	CreateUID   int64     `json:"create_uid"`
	UpdateTime  time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回流程模板目录表名。
func (FlowTemplate) TableName() string { return "ya_flow_template" }

// FlowTemplateVersion 保存不可变的设计片段。
type FlowTemplateVersion struct {
	ID             int64      `gorm:"primaryKey" json:"id"`
	TemplateID     int64      `json:"template_id"`
	Revision       int        `json:"revision"`
	DefinitionJSON JSONObject `gorm:"type:jsonb" json:"definition_json"`
	CreateUID      int64      `json:"create_uid"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 返回流程模板版本表名。
func (FlowTemplateVersion) TableName() string { return "ya_flow_template_version" }
