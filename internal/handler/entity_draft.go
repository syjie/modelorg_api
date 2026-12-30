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
