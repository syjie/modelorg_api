package handler

import (
	"log"

	"modelorg-api/internal/middleware"
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/dashboard"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// DashboardSummary 返回当前用户工作台指标、待办与最近流程。
func DashboardSummary(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		summary, err := dashboard.GetSummary(db, c.GetInt64(middleware.CtxUID))
		if err != nil {
			log.Printf("dashboard summary error: %v", err)
			response.Error(c, 500, "获取工作台数据失败")
			return
		}
		response.OK(c, summary)
	}
}
