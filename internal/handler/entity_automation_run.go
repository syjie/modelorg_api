package handler

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/automation"
	"modelorg-api/internal/service/entity"
)

// EntityAutomationSimulate 只读试运行实体自动化，不写入数据也不发起外部调用。
func EntityAutomationSimulate(db *gorm.DB) gin.HandlerFunc {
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
		var input automation.SimulationInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		result, err := automation.SimulateEntityAutomation(db, user.UID, pathID(ctx), automationID, input)
		if err != nil {
			automationErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	}
}

// EntityAutomationRuns 返回实体自动化的运行时间线。
func EntityAutomationRuns(db *gorm.DB) gin.HandlerFunc {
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
		limit := 50
		if raw := ctx.Query("limit"); raw != "" {
			if parsed, parseErr := strconv.Atoi(raw); parseErr == nil {
				limit = parsed
			}
		}
		items, err := automation.ListAutomationRuns(db, user.UID, pathID(ctx), automationID, limit)
		if err != nil {
			automationErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	}
}

// EntityAutomationRunRetry 安全重试暂停或失败的自动化运行。
func EntityAutomationRunRetry(db *gorm.DB) gin.HandlerFunc {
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
		runID, err := strconv.ParseInt(ctx.Param("runId"), 10, 64)
		if err != nil || runID < 1 {
			response.Error(ctx, 400, "运行记录标识无效")
			return
		}
		var input automation.RetryAutomationRunInput
		if err := bindOptionalJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		item, err := automation.RetryAutomationRunWithInput(
			db, user.UID, pathID(ctx), automationID, runID, input,
		)
		if err != nil {
			automationErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	}
}

func automationErr(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, automation.ErrAutomationRunNotFound):
		response.Error(ctx, 404, err.Error())
	case errors.Is(err, automation.ErrAutomationRunNotRetryable):
		response.Error(ctx, 409, err.Error())
	case errors.Is(err, automation.ErrAutomationRunNeedsReconciliation):
		response.Error(ctx, 409, err.Error())
	default:
		entityErr(ctx, err)
	}
}
