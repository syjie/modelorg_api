package model

import "time"

type Menu struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ParentID   int64     `gorm:"index;default:0" json:"parent_id"`
	Title      string    `gorm:"size:64;not null" json:"title"`
	Path       string    `gorm:"size:128" json:"path"`
	Icon       string    `gorm:"size:64" json:"icon"`
	Sort       int       `gorm:"default:0" json:"sort"`
	Status     int       `gorm:"default:1" json:"status"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

type RoleMenu struct {
	ID     int64 `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID int64 `gorm:"index" json:"role_id"`
	MenuID int64 `gorm:"index" json:"menu_id"`
}

func (Menu) TableName() string     { return "ya_menu" }
func (RoleMenu) TableName() string { return "ya_role_menu" }
