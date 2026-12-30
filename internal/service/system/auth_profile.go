package system

import (
	"errors"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// GetDeptName 返回当前登录态用于规则变量的部门名称。
func GetDeptName(db *gorm.DB, deptID int64) (string, error) {
	if db == nil || deptID <= 0 {
		return "", nil
	}
	var dept model.Dept
	err := db.Select("id", "name").First(&dept, deptID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return dept.Name, nil
}
