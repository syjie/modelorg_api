package handler

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/external"
)

// ExternalConnectionsList 返回管理员维护的外部连接与操作白名单。
func ExternalConnectionsList(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		items, err := external.ListConnections(db)
		if err != nil {
			externalErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	}
}

// ExternalConnectionSave 新建或更新外部连接。
func ExternalConnectionSave(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var input external.ConnectionInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		id, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
		if err != nil {
			id = 0
		}
		item, err := external.SaveConnection(db, cur(ctx).UID, id, input)
		if err != nil {
			externalErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	}
}

// ExternalOperationSave 新建或更新连接下的操作。
func ExternalOperationSave(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		connectionID, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
		if err != nil || connectionID < 1 {
			response.Error(ctx, 400, "连接标识无效")
			return
		}
		var input external.OperationInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		operationID, err := strconv.ParseInt(ctx.Param("operationId"), 10, 64)
		if err != nil {
			operationID = 0
		}
		item, err := external.SaveOperation(db, cur(ctx).UID, connectionID, operationID, input)
		if err != nil {
			externalErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	}
}

func externalErr(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, external.ErrConnectionNotFound), errors.Is(err, external.ErrOperationNotFound):
		response.Error(ctx, 404, err.Error())
	default:
		response.Error(ctx, 400, err.Error())
	}
}

// RegisterExternalAdminRoutes 注册外部连接与操作的管理员路由。
func RegisterExternalAdminRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	admin.GET("", ExternalConnectionsList(db))
	admin.POST("", ExternalConnectionSave(db))
	admin.PUT("/:id", ExternalConnectionSave(db))
	admin.POST("/:id/operations", ExternalOperationSave(db))
	admin.PUT("/:id/operations/:operationId", ExternalOperationSave(db))
}
