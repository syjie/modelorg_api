package system

import (
	"gorm.io/gorm"
)

// UserPage 用户分页查询结果。
type UserPage struct {
	Total int64     `json:"total"`
	List  []UserDTO `json:"list"`
}

// UserPageQuery 用户分页列表（保留阶段 0 兼容签名）。
func UserPageQuery(db *gorm.DB, page, limit int) (UserPage, error) {
	return ListUsers(db, UserListQuery{Page: page, Limit: limit})
}
