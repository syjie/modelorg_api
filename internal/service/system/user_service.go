package system

import (
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// UserPage 用户分页查询结果。
type UserPage struct {
	Total int64        `json:"total"`
	List  []model.User `json:"list"`
}

// UserPageQuery 用户分页列表（阶段 0 骨架，不含复杂筛选）。
func UserPageQuery(db *gorm.DB, page, limit int) (UserPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	var result UserPage
	query := db.Model(&model.User{})
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	if err := query.Order("id asc").Offset((page - 1) * limit).Limit(limit).Find(&result.List).Error; err != nil {
		return result, err
	}
	return result, nil
}
