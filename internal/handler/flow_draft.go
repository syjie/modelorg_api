package handler

import (
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func registerFlowDraftRoutes(group *gin.RouterGroup, db *gorm.DB) {
	read := func(open bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			id, err := flowPathInt64(c, "id")
			if err != nil {
				response.Error(c, 400, err.Error())
				return
			}
			draft, err := workflow.GetFlowDraft(db, flowActor(c), id, open)
			if err != nil {
				flowErr(c, err)
				return
			}
			response.OK(c, draft)
		}
	}
	group.GET("/draft", read(false))
	group.POST("/draft/open", read(true))
	group.PUT("/draft", flowDraftRequest(func(c *gin.Context, id int64, input workflow.FlowDraftInput) (any, error) {
		return workflow.SaveFlowDraft(db, flowActor(c), id, input, 0)
	}))
	group.POST("/versions/:versionId/restore-draft", flowDraftRequest(func(c *gin.Context, id int64, input workflow.DraftRevision) (any, error) {
		versionID, err := flowPathInt64(c, "versionId")
		if err != nil {
			return nil, err
		}
		return workflow.SaveFlowDraft(db, flowActor(c), id, workflow.FlowDraftInput{DraftRevision: input}, versionID)
	}))
	group.POST("/publish-preview", flowDraftRequest(func(c *gin.Context, id int64, input workflow.DraftRevision) (any, error) {
		return workflow.PreviewFlowDraft(db, flowActor(c), id, input)
	}))
	type comparison struct {
		Left  workflow.FlowDesignRef `json:"left"`
		Right workflow.FlowDesignRef `json:"right"`
	}
	group.POST("/compare", flowDraftRequest(func(c *gin.Context, id int64, input comparison) (any, error) {
		return workflow.CompareFlowDesigns(db, flowActor(c), id, input.Left, input.Right)
	}))
}

func flowDraftRequest[Input any](run func(*gin.Context, int64, Input) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var input Input
		if err := bindJSONUseNumber(c, &input); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := run(c, id, input)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}
