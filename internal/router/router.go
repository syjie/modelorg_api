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
	authed.Use(middleware.Auth(cfg))
	{
		authed.GET("/auth/me", handler.Me)
		authed.GET("/users", handler.UserList(db))
		authed.GET("/depts", handler.DeptList(db))

		// 实体模组
		authed.POST("/entity", handler.EntityCreate(db))
		authed.GET("/entity", handler.EntityList(db))
		authed.GET("/entity/:id", handler.EntityDetail(db))
		authed.PUT("/entity/:id", handler.EntityUpdate(db))
		authed.POST("/entity/:id/publish", handler.EntityPublish(db, ddlDB))
		authed.POST("/entity/:id/offline", handler.EntityOffline(db))

		authed.POST("/entity/:id/fields", handler.FieldAdd(db, ddlDB))
		authed.PUT("/entity/fields/:fieldId", handler.FieldUpdate(db, ddlDB))
		authed.POST("/entity/fields/:fieldId/disable", handler.FieldDisable(db))

		authed.GET("/entity/:id/data", handler.EntityDataList(db))
		authed.POST("/entity/:id/data", handler.EntityDataCreate(db))
		authed.GET("/entity/:id/data/:dataId", handler.EntityDataGet(db))
		authed.PUT("/entity/:id/data/:dataId", handler.EntityDataUpdate(db))
		authed.DELETE("/entity/:id/data/:dataId", handler.EntityDataDelete(db))
	}
	return r
}
