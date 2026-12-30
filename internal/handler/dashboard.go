package handler

import (
	"log"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/dashboard"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// DashboardSummary 返回当前用户工作台指标、待办与最近流程。
func DashboardSummary(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		summary, err := dashboard.GetSummary(db, u.UID, u.IsSuper)
		if err != nil {
			log.Printf("dashboard summary error: %v", err)
			response.Error(c, 500, "获取工作台数据失败")
			return
		}
		response.OK(c, summary)
	}
}
