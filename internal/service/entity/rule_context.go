package entity

import (
	"errors"
	"time"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
)

// RuleVariables 构造规则与公式共用的系统变量上下文。
func RuleVariables(db *gorm.DB, uid, deptID int64) (map[string]any, error) {
	return RuleVariablesAt(db, uid, deptID, apptime.Now())
}

// RuleVariablesAt 使用固定时间构造规则与公式共用的系统变量上下文。
func RuleVariablesAt(
	db *gorm.DB,
	uid, deptID int64,
	now time.Time,
) (map[string]any, error) {
	currentUser := ""
	if db != nil && uid > 0 {
		var user model.User
		err := db.Select("id", "username", "dept_id").First(&user, uid).Error
		switch {
		case err == nil:
			currentUser = user.Username
			if deptID == 0 {
				deptID = user.DeptID
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
		default:
			return nil, err
		}
	}
	currentDept := ""
	if db != nil && deptID > 0 {
		var dept model.Dept
		err := db.Select("id", "name").First(&dept, deptID).Error
		switch {
		case err == nil:
			currentDept = dept.Name
		case errors.Is(err, gorm.ErrRecordNotFound):
		default:
			return nil, err
		}
	}
	return map[string]any{
		"current_user":    currentUser,
		"current_user_id": uid,
		"current_dept":    currentDept,
		"current_dept_id": deptID,
		"today":           formula.FormatDate(now, apptime.Location),
		"now":             formula.FormatDateTime(now, apptime.Location),
		"submit_time":     formula.FormatDateTime(now, apptime.Location),
	}, nil
}
