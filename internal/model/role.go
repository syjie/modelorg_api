package model

import "time"

type Role struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name       string    `gorm:"size:64;not null" json:"name"`
	Code       string    `gorm:"size:64;not null;uniqueIndex" json:"code"`
	Status     int       `gorm:"default:1" json:"status"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

type UserRole struct {
	ID     int64 `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID int64 `gorm:"index" json:"user_id"`
	RoleID int64 `gorm:"index" json:"role_id"`
}

func (Role) TableName() string     { return "ya_role" }
func (UserRole) TableName() string { return "ya_user_role" }
