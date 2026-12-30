package handler

import (
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type entityViewRequest struct {
	Name               string                  `json:"name"`
	Scope              string                  `json:"scope"`
	ViewType           string                  `json:"view_type"`
	Config             entity.EntityViewConfig `json:"config_json"`
	RoleIDs            []int64                 `json:"role_ids"`
	IsDefault          bool                    `json:"is_default"`
	ExpectedUpdateTime string                  `json:"expected_update_time"`
}

func pathViewID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("viewId"), 10, 64)
	return id
}

func bindEntityViewRequest(c *gin.Context) (entity.EntityViewInput, bool) {
	var request entityViewRequest
	if err := bindJSONUseNumber(c, &request); err != nil {
		response.Error(c, 400, "参数错误："+err.Error())
		return entity.EntityViewInput{}, false
	}
	return entity.EntityViewInput{
		Name:               request.Name,
		Scope:              request.Scope,
		ViewType:           request.ViewType,
		Config:             request.Config,
		RoleIDs:            request.RoleIDs,
		IsDefault:          request.IsDefault,
		ExpectedUpdateTime: request.ExpectedUpdateTime,
	}, true
}

func entityViewListHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntitySchemaAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		u := cur(c)
		result, err := entity.ListEntityViews(db, entityID, u.UID, u.IsSuper, asAdmin)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func entityViewCreateHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		input, ok := bindEntityViewRequest(c)
		if !ok {
			return
		}
		u := cur(c)
		result, err := entity.CreateEntityView(db, entityID, u.UID, u.IsSuper, asAdmin, input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func entityViewUpdateHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		input, ok := bindEntityViewRequest(c)
		if !ok {
			return
		}
		u := cur(c)
		result, err := entity.UpdateEntityView(
			db, entityID, pathViewID(c), u.UID, u.IsSuper, asAdmin, input,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func entityViewDeleteHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		u := cur(c)
		if err := entity.DeleteEntityView(
			db, entityID, pathViewID(c), u.UID, u.IsSuper, asAdmin,
		); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"deleted": true})
	}
}

func entityViewCloneHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		input, ok := bindEntityViewRequest(c)
		if !ok {
			return
		}
		u := cur(c)
		result, err := entity.CloneEntityView(
			db, entityID, pathViewID(c), u.UID, u.IsSuper, asAdmin, input,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func entityViewDefaultHandler(db *gorm.DB, asAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if !asAdmin {
			if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
				entityErr(c, err)
				return
			}
		}
		var request struct {
			ExpectedUpdateTime string `json:"expected_update_time"`
		}
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.SetDefaultEntityView(
			db, entityID, pathViewID(c), u.UID, u.IsSuper, asAdmin,
			request.ExpectedUpdateTime,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityAdminViewsList 管理端读取实体共享视图。
func EntityAdminViewsList(db *gorm.DB) gin.HandlerFunc {
	return entityViewListHandler(db, true)
}

// EntityAdminViewCreate 管理端新建共享视图。
func EntityAdminViewCreate(db *gorm.DB) gin.HandlerFunc {
	return entityViewCreateHandler(db, true)
}

// EntityAdminViewUpdate 管理端修订共享视图。
func EntityAdminViewUpdate(db *gorm.DB) gin.HandlerFunc {
	return entityViewUpdateHandler(db, true)
}

// EntityAdminViewDelete 管理端删除共享视图。
func EntityAdminViewDelete(db *gorm.DB) gin.HandlerFunc {
	return entityViewDeleteHandler(db, true)
}

// EntityAdminViewClone 管理端复制共享视图，不继承原授权。
func EntityAdminViewClone(db *gorm.DB) gin.HandlerFunc {
	return entityViewCloneHandler(db, true)
}

// EntityAdminViewDefault 管理端设置默认共享视图。
func EntityAdminViewDefault(db *gorm.DB) gin.HandlerFunc {
	return entityViewDefaultHandler(db, true)
}

// EntityRuntimeViewsList 应用端读取默认视图及当前账号可见的保存视图。
func EntityRuntimeViewsList(db *gorm.DB) gin.HandlerFunc {
	return entityViewListHandler(db, false)
}

// EntityRuntimeViewCreate 应用端保存当前账号的个人视图。
func EntityRuntimeViewCreate(db *gorm.DB) gin.HandlerFunc {
	return entityViewCreateHandler(db, false)
}

// EntityRuntimeViewUpdate 应用端修订当前账号的个人视图。
func EntityRuntimeViewUpdate(db *gorm.DB) gin.HandlerFunc {
	return entityViewUpdateHandler(db, false)
}

// EntityRuntimeViewDelete 应用端删除当前账号的个人视图。
func EntityRuntimeViewDelete(db *gorm.DB) gin.HandlerFunc {
	return entityViewDeleteHandler(db, false)
}

// EntityRuntimeViewClone 应用端把可见视图复制为当前账号的个人视图。
func EntityRuntimeViewClone(db *gorm.DB) gin.HandlerFunc {
	return entityViewCloneHandler(db, false)
}

// EntityRuntimeViewDefault 应用端设置当前账号的默认个人视图。
func EntityRuntimeViewDefault(db *gorm.DB) gin.HandlerFunc {
	return entityViewDefaultHandler(db, false)
}

// EntityRuntimeViewData 按保存视图重新校验当前权限后查询记录。
func EntityRuntimeViewData(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		u := cur(c)
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		result, err := entity.ListEntityViewRecords(
			db, entityID, pathViewID(c), u.UID, u.DeptID, u.IsSuper,
			page, limit, c.Query("keyword"),
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}
