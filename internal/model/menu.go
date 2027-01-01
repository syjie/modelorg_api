package model

import "time"

// 菜单目标类型。
const (
	MenuTargetTypeGroup  = "group"
	MenuTargetTypePage   = "page"
	MenuTargetTypeEntity = "entity"
	MenuTargetTypeFlow   = "flow"
	// MenuTargetTypeButton 表示菜单下可独立授权的操作权限节点。
	MenuTargetTypeButton = "button"
)

// 应用端内置页面标识（稳定值，不随前端路由调整）。
const (
	MenuPageWorkbench = "workbench"
	MenuPageFlows     = "flows"
	MenuPageTasks     = "tasks"
	MenuPageMessages  = "messages"
	MenuPageSettings  = "settings"
)

// Menu 应用菜单树节点，支持模块、目录、菜单和按钮权限。
type Menu struct {
	ID            int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ParentID      int64     `gorm:"index;default:0" json:"parent_id"`
	Title         string    `gorm:"size:64;not null" json:"title"`
	Path          string    `gorm:"size:128" json:"path"`
	TargetType    string    `gorm:"size:16;not null;default:'group'" json:"target_type"`
	IsEntityGroup bool      `gorm:"not null;default:false" json:"is_entity_group"`
	TargetID      int64     `gorm:"not null;default:0" json:"target_id"`
	TargetKey     string    `gorm:"size:64;not null;default:''" json:"target_key"`
	Icon          string    `gorm:"size:64" json:"icon"`
	Sort          int       `gorm:"default:0" json:"sort"`
	Status        int       `gorm:"default:1" json:"status"`
	CreateTime    time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime    time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

type RoleMenu struct {
	ID     int64 `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID int64 `gorm:"index" json:"role_id"`
	MenuID int64 `gorm:"index" json:"menu_id"`
}

func (Menu) TableName() string     { return "ya_menu" }
func (RoleMenu) TableName() string { return "ya_role_menu" }
