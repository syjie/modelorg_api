package model

import "time"

type User struct {
	ID                 int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Username           string    `gorm:"size:64;not null;uniqueIndex" json:"username"`
	Nickname           string    `gorm:"size:64;not null" json:"nickname"`
	PasswordHash       string    `gorm:"size:255;not null" json:"-"`
	DeptID             int64     `gorm:"index;default:0" json:"dept_id"`
	Status             int       `gorm:"default:1" json:"status"`
	IsSuper            bool      `gorm:"default:false" json:"is_super"`
	MustChangePassword bool      `gorm:"not null;default:false" json:"must_change_password"`
	CreateTime         time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime         time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

func (User) TableName() string { return "ya_user" }

const (
	UserStatusDisabled = 0
	UserStatusEnabled  = 1
)
