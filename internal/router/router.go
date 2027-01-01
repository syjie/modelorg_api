package router

import (
	"modelorg-api/internal/config"
	"modelorg-api/internal/handler"
	"modelorg-api/internal/middleware"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// New 装配路由。ddlDB 为独立 DDL 发布连接（未配置时为 nil，publish 回退业务连接）。
func New(cfg *config.Config, db, ddlDB *gorm.DB) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	r.GET("/api/v1/health", handler.Health)

	api := r.Group("/api/v1")
	api.POST("/auth/login", handler.Login(db, cfg))

	authed := api.Group("")
	authed.Use(middleware.Auth(cfg, db))
	{
		authed.GET("/auth/me", handler.Me(db))
		authed.POST("/auth/change-password", handler.ChangePassword(db))
		handler.RegisterSignatureRoutes(authed, db)
		authed.GET("/dashboard/summary", handler.DashboardSummary(db))

		// 应用端：菜单树、选项与运行能力
		handler.RegisterSystemAppRoutes(authed, db)
		handler.RegisterEntityAppRoutes(authed, db)
		handler.RegisterEntityFlowSimulationRoutes(authed.Group("/entity"), db)
		handler.RegisterEntityTransferRoutes(authed, db)
		handler.RegisterAttachmentRoutes(authed, db)
		handler.RegisterMessageRoutes(authed, db)
		handler.RegisterFlowAppRoutes(authed, db)
	}

	admin := authed.Group("/admin")
	admin.Use(middleware.SuperOnly())
	{
		admin.POST("/entity-translation", handler.EntityTranslation(cfg))
		handler.RegisterEntityAdminRoutes(admin.Group("/entities"), db, ddlDB)
		handler.RegisterEntityTemplateRoutes(admin, db)
		handler.RegisterFlowAdminRoutes(admin.Group("/flows"), db)
		handler.RegisterSystemAdminRoutes(admin.Group("/system"), db)
		handler.RegisterExternalAdminRoutes(admin.Group("/external-connections"), db)
	}

	// 旧配置路由作为兼容别名，同样仅超管可用
	legacyAdmin := authed.Group("")
	legacyAdmin.Use(middleware.SuperOnly())
	{
		handler.RegisterSystemLegacyAdminRoutes(legacyAdmin, db)
		handler.RegisterEntityLegacyAdminRoutes(legacyAdmin, db, ddlDB)
		handler.RegisterFlowLegacyAdminRoutes(legacyAdmin, db)
	}
	return r
}
