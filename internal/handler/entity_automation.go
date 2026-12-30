package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
)

// EntityAutomationsList 返回实体自动化配置和最近运行状态。
func EntityAutomationsList(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		user := cur(ctx)
		if err := entity.CheckDesignManager(db, pathID(ctx), user.UID, user.IsSuper); err != nil {
			entityErr(ctx, err)
			return
		}
		items, err := entity.ListEntityAutomations(db, pathID(ctx))
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	}
}

// EntityAutomationSave 新建或按预期版本更新实体自动化。
func EntityAutomationSave(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		user := cur(ctx)
		if err := entity.CheckDesignManager(db, pathID(ctx), user.UID, user.IsSuper); err != nil {
			entityErr(ctx, err)
			return
		}
		var input entity.EntityAutomationInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		id := int64(0)
		if raw := ctx.Param("automationId"); raw != "" {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || parsed < 1 {
				response.Error(ctx, 400, "自动化标识无效")
				return
			}
			id = parsed
		}
		item, err := entity.SaveEntityAutomation(db, user.UID, pathID(ctx), id, input)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	}
}
