package system

import (
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// DeptOptions 部门选项（id + 名称，树形上级字段保留）。
func DeptOptions(db *gorm.DB) ([]model.Dept, error) {
	var list []model.Dept
	err := db.Order("sort asc, id asc").Find(&list).Error
	return list, err
}
