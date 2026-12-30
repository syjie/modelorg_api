package handler

import (
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func registerFlowTemplates(group *gin.RouterGroup, db *gorm.DB) {
	group.GET("", func(ctx *gin.Context) {
		items, err := workflow.ListTemplates(db, flowActor(ctx))
		if err != nil {
			flowErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	})
	group.GET("/:id", func(ctx *gin.Context) {
		id, err := flowPathInt64(ctx, "id")
		if err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		revision, err := flowQueryInt(ctx, "revision", 0)
		if err != nil || revision < 0 {
			response.Error(ctx, 400, "版本号必须是非负整数")
			return
		}
		item, err := workflow.GetTemplate(db, flowActor(ctx), id, revision)
		if err != nil {
			flowErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	group.POST("", saveFlowTemplate(db, false, false))
	group.PUT("/:id", saveFlowTemplate(db, true, false))
	group.POST("/:id/copy", saveFlowTemplate(db, true, true))
}

func saveFlowTemplate(db *gorm.DB, existing, copyVersion bool) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var id int64
		var err error
		if existing {
			id, err = flowPathInt64(ctx, "id")
			if err != nil {
				response.Error(ctx, 400, err.Error())
				return
			}
		}
		var input workflow.TemplateInput
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		var result any
		if copyVersion {
			result, err = workflow.CopyTemplate(db, flowActor(ctx), id, input.Revision, input.Name)
		} else {
			result, err = workflow.SaveTemplate(db, flowActor(ctx), id, input)
		}
		if err != nil {
			flowErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	}
}
