package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
)

type entityAutomationActionsSaveInput struct {
	ExpectedVersion int                                  `json:"expected_version"`
	Actions         []entity.EntityAutomationActionInput `json:"actions"`
}

// EntityAutomationActionsList 返回自动化的动作配置。
func EntityAutomationActionsList(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		user := cur(ctx)
		if err := entity.CheckDesignManager(db, pathID(ctx), user.UID, user.IsSuper); err != nil {
			entityErr(ctx, err)
			return
		}
		automationID, err := strconv.ParseInt(ctx.Param("automationId"), 10, 64)
		if err != nil || automationID < 1 {
			response.Error(ctx, 400, "自动化标识无效")
			return
		}
		items, err := entity.ListEntityAutomationActions(db, pathID(ctx), automationID)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	}
}

// EntityAutomationActionsSave 整体替换自动化的动作配置。
func EntityAutomationActionsSave(db *gorm.DB) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		user := cur(ctx)
		if err := entity.CheckDesignManager(db, pathID(ctx), user.UID, user.IsSuper); err != nil {
			entityErr(ctx, err)
			return
		}
		automationID, err := strconv.ParseInt(ctx.Param("automationId"), 10, 64)
		if err != nil || automationID < 1 {
			response.Error(ctx, 400, "自动化标识无效")
			return
		}
		var input entityAutomationActionsSaveInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		items, err := entity.SaveEntityAutomationActions(db, user.UID, pathID(ctx), automationID, input.ExpectedVersion, input.Actions)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	}
}
