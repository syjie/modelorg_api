package model

import "time"

type Dept struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name       string    `gorm:"size:64;not null" json:"name"`
	ParentID   int64     `gorm:"index;default:0" json:"parent_id"`
	Sort       int       `gorm:"default:0" json:"sort"`
	Status     int       `gorm:"default:1" json:"status"`
	LeaderUID  int64     `gorm:"column:leader_uid;not null;default:0" json:"leader_uid"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

func (Dept) TableName() string { return "ya_dept" }
