package model

import "time"

// EntityDesignVersion 是发布时持久化的完整实体设计。
type EntityDesignVersion struct {
	ID         int64      `gorm:"primaryKey" json:"id"`
	EntityID   int64      `json:"entity_id"`
	VersionNo  int        `json:"version_no"`
	DesignJSON JSONObject `gorm:"type:jsonb" json:"design_json"`
	Source     string     `json:"source"`
	CreateUID  int64      `json:"create_uid"`
	CreateTime time.Time  `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 返回实体设计版本表名。
func (EntityDesignVersion) TableName() string { return "ya_entity_design_version" }

// EntityDesignDraft 是首版或修订的共享编辑草稿，首版基线为空。
type EntityDesignDraft struct {
	EntityID      int64      `gorm:"primaryKey;autoIncrement:false" json:"entity_id"`
	BaseVersionID int64      `gorm:"default:null" json:"base_version_id"`
	Revision      int64      `json:"revision"`
	DesignJSON    JSONObject `gorm:"type:jsonb" json:"design_json"`
	Source        string     `json:"source"`
	UpdateUID     int64      `json:"update_uid"`
	UpdateTime    time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName 返回实体设计草稿表名。
func (EntityDesignDraft) TableName() string { return "ya_entity_design_draft" }
