package model

import "time"

type Dept struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name       string    `gorm:"size:64;not null" json:"name"`
	ParentID   int64     `gorm:"index;default:0" json:"parent_id"`
	Sort       int       `gorm:"default:0" json:"sort"`
	Status     int       `gorm:"default:1" json:"status"`
	CreateTime time.Time `json:"create_time"`
	UpdateTime time.Time `json:"update_time"`
}

func (Dept) TableName() string { return "ya_dept" }
