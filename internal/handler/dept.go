package handler

import (
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// DeptList 部门树（阶段 1：实体 member/department 字段选项用）。
func DeptList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := system.DeptOptions(db)
		if err != nil {
			response.Error(c, 500, "查询失败")
			return
		}
		response.OK(c, list)
	}
}
