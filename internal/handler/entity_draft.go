package handler

import (
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func registerEntityDraftRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	admin = admin.Group("", func(ctx *gin.Context) {
		u := cur(ctx)
		if err := entity.CheckDesignManager(db, pathID(ctx), u.UID, u.IsSuper); err != nil {
			entityErr(ctx, err)
			ctx.Abort()
		}
	})
	admin.POST("/:id/draft/copy", func(ctx *gin.Context) {
		var input struct {
			Name    string `json:"name"`
			APIName string `json:"api_name"`
		}
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		u := cur(ctx)
		result, err := entity.CopySavedDesign(db, pathID(ctx), u.UID, u.IsSuper, input.Name, input.APIName)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	})
	admin.POST("/:id/draft/discard", func(ctx *gin.Context) {
		var input struct {
			ExpectedRevision int64 `json:"expected_revision"`
		}
		if err := bindJSONUseNumber(ctx, &input); err != nil || input.ExpectedRevision < 1 {
			response.Error(ctx, 400, "缺少草稿修订号")
			return
		}
		result, err := entity.DiscardDesignRevision(db, cur(ctx).UID, pathID(ctx), input.ExpectedRevision)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	})
	admin.DELETE("/:id/draft", func(ctx *gin.Context) {
		revision, err := strconv.ParseInt(ctx.Query("expected_revision"), 10, 64)
		if err != nil || revision < 0 {
			response.Error(ctx, 400, "缺少草稿修订号")
			return
		}
		if err := entity.DeleteInitialDesign(db, cur(ctx).UID, pathID(ctx), revision); err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, gin.H{"deleted": true})
	})
	admin.POST("/:id/draft/import", func(ctx *gin.Context) {
		filename, file, cleanup, ok := openDefinitionImportFile(ctx)
		if !ok {
			return
		}
		defer cleanup()
		revision, err := strconv.ParseInt(ctx.PostForm("expected_revision"), 10, 64)
		if err != nil || revision < 1 {
			response.Error(ctx, 400, "缺少草稿修订号")
			return
		}
		item, err := entity.ImportDesignDraft(db, pathID(ctx), cur(ctx).UID, revision, filename, file)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.POST("/:id/draft/simulate", func(ctx *gin.Context) {
		var input entity.DraftSimulationInput
		if err := bindJSONUseNumber(ctx, &input); err != nil || input.ExpectedRevision < 1 {
			response.Error(ctx, 400, "草稿修订号或试填数据无效")
			return
		}
		u := cur(ctx)
		result, err := entity.SimulateDesignDraft(db, pathID(ctx), entity.SimulationActor{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper}, input)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	})
	admin.GET("/:id/draft/fields/:fieldId/organization-options", func(ctx *gin.Context) {
		revision, err := strconv.ParseInt(ctx.Query("expected_revision"), 10, 64)
		fieldID, fieldErr := strconv.ParseInt(ctx.Param("fieldId"), 10, 64)
		identityUID, identityErr := queryOptionalPositiveInt64(ctx, "identity_uid")
		childID, childErr := queryOptionalPositiveInt64(ctx, "child_id")
		if err != nil || fieldErr != nil || identityErr != nil || childErr != nil || revision < 1 || fieldID == 0 {
			response.Error(ctx, 400, "修订号、字段或身份无效")
			return
		}
		u := cur(ctx)
		result, err := entity.DraftOrganizationOptions(db, entity.RelationPreviewPrincipal{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper}, pathID(ctx), fieldID, revision, identityUID, childID)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	})
	admin.GET("/:id/draft/relations/:relationId/candidates", func(ctx *gin.Context) {
		revision, err := strconv.ParseInt(ctx.Query("expected_revision"), 10, 64)
		relationID, relationErr := strconv.ParseInt(ctx.Param("relationId"), 10, 64)
		if err != nil || relationErr != nil || revision < 1 || relationID == 0 {
			response.Error(ctx, 400, "草稿修订号或关联标识无效")
			return
		}
		page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "50"))
		childID, err := queryOptionalPositiveInt64(ctx, "owned_child_id")
		if err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		identityUID, err := queryOptionalPositiveInt64(ctx, "identity_uid")
		if err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		u := cur(ctx)
		result, err := entity.PreviewDraftRelationCandidatesAs(db, pathID(ctx), relationID, revision,
			entity.RelationPreviewPrincipal{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper}, identityUID, ctx.Query("keyword"), page, limit, childID)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, result)
	})
	admin.GET("/:id/draft", func(ctx *gin.Context) {
		item, err := entity.GetDesignDraft(db, pathID(ctx))
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.POST("/:id/draft", func(ctx *gin.Context) {
		item, err := entity.OpenManagedDesignDraft(db, pathID(ctx), cur(ctx).UID, cur(ctx).IsSuper)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.PUT("/:id/draft", func(ctx *gin.Context) {
		var input struct {
			ExpectedRevision int64                 `json:"expected_revision"`
			Design           entity.DesignSnapshot `json:"design_json"`
		}
		if err := bindJSONUseNumber(ctx, &input); err != nil {
			response.Error(ctx, 400, err.Error())
			return
		}
		item, err := entity.SaveDesignDraft(db, pathID(ctx), cur(ctx).UID, input.ExpectedRevision, input.Design)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.POST("/:id/compare", func(ctx *gin.Context) {
		var input struct {
			LeftVersionID  int64 `json:"left_version_id"`
			RightVersionID int64 `json:"right_version_id"`
		}
		if err := bindJSONUseNumber(ctx, &input); err != nil || input.LeftVersionID < 1 || input.RightVersionID < 0 {
			response.Error(ctx, 400, "请选择两个有效版本，右侧可传 0 表示当前草稿")
			return
		}
		item, err := entity.CompareDesignVersions(db, pathID(ctx), input.LeftVersionID, input.RightVersionID)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.POST("/:id/versions/:versionID/restore", func(ctx *gin.Context) {
		var input struct {
			Revision int64 `json:"expected_revision"`
		}
		versionID, err := strconv.ParseInt(ctx.Param("versionID"), 10, 64)
		if err != nil || versionID < 1 || bindJSONUseNumber(ctx, &input) != nil || input.Revision < 1 {
			response.Error(ctx, 400, "版本或修订号无效")
			return
		}
		item, err := entity.RestoreDesignVersion(db, pathID(ctx), versionID, cur(ctx).UID, input.Revision)
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, item)
	})
	admin.GET("/:id/versions", func(ctx *gin.Context) {
		items, err := entity.ListDesignVersions(db, pathID(ctx))
		if err != nil {
			entityErr(ctx, err)
			return
		}
		response.OK(ctx, items)
	})
}
