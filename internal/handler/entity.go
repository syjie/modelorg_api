package handler

import (
	"encoding/json"
	"errors"
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// entityErr 统一业务错误映射（http 恒 200，code 区分语义）。
func entityErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, entity.ErrEntityNotFound),
		errors.Is(err, entity.ErrRecordNotFound),
		errors.Is(err, entity.ErrLayoutNotFound):
		response.Error(c, 404, err.Error())
	case errors.Is(err, entity.ErrNoPermission):
		response.Error(c, 403, err.Error())
	case errors.Is(err, system.ErrRuntimeForbidden):
		response.Error(c, 403, err.Error())
	default:
		response.Error(c, 400, err.Error())
	}
}

func EntityCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			Name       string  `json:"name"`
			APIName    string  `json:"api_name"`
			TitleField string  `json:"title_field"`
			AclMode    string  `json:"acl_mode"`
			AclUIDJSON []int64 `json:"acl_uid_json"`
			Remark     string  `json:"remark"`
			IsSystem   bool    `json:"is_system"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		e, err := entity.CreateEntity(db, u.UID, entity.CreateInput{
			Name:       req.Name,
			APIName:    req.APIName,
			TitleField: req.TitleField,
			AclMode:    req.AclMode,
			AclUIDJSON: req.AclUIDJSON,
			Remark:     req.Remark,
			IsSystem:   req.IsSystem,
		})
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, e)
	}
}

func EntityList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		status, err := parseStatusQuery(c.Query("status"))
		if err != nil {
			response.Error(c, 400, "参数错误：status 必须是整数")
			return
		}
		roleIDs, err := entity.UserRoleIDs(db, u.UID)
		if err != nil {
			entityErr(c, err)
			return
		}
		result, err := entity.ListEntities(db, page, limit, c.Query("keyword"), status, u.UID, roleIDs, u.IsSuper)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// parseStatusQuery 解析实体列表 status 查询参数。
// 缺省（空串）表示不过滤（-1）；非整数返回错误，由调用方回 400——
// 避免 strconv.Atoi 失败落 0 时静默只返回草稿列表。
func parseStatusQuery(raw string) (int, error) {
	if raw == "" {
		return -1, nil
	}
	return strconv.Atoi(raw)
}

func EntityDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		detail, err := entity.GetEntity(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, detail)
	}
}

// EntityRuntimeDetail 应用端读取已发布实体表单元数据；普通用户需拥有实体菜单或绑定该实体的流程菜单。
func EntityRuntimeDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if err := system.CheckRuntimeEntitySchemaAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, detail)
	}
}

func EntityUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			Name       string  `json:"name"`
			TitleField string  `json:"title_field"`
			AclMode    string  `json:"acl_mode"`
			AclUIDJSON []int64 `json:"acl_uid_json"`
			Remark     string  `json:"remark"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		e, err := entity.UpdateEntity(db, u.UID, pathID(c), entity.UpdateInput{
			Name:       req.Name,
			TitleField: req.TitleField,
			AclMode:    req.AclMode,
			AclUIDJSON: req.AclUIDJSON,
			Remark:     req.Remark,
		})
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, e)
	}
}

func EntityPublish(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			DryRun bool `json:"dry_run"`
		}
		_ = c.ShouldBindJSON(&req)
		result, err := entity.PublishEntity(db, ddlDB, u.UID, pathID(c), req.DryRun)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func EntityOffline(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		if err := entity.OfflineEntity(db, u.UID, pathID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "offline"})
	}
}

func FieldAdd(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req entity.FieldInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		f, err := entity.AddField(db, ddlDB, u.UID, pathID(c), req)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, f)
	}
}

func FieldUpdate(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req entity.FieldUpdateInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := entity.UpdateField(db, ddlDB, u.UID, pathFieldID(c), req); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "ok"})
	}
}

func FieldDisable(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		if err := entity.DisableField(db, u.UID, pathFieldID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "disabled"})
	}
}

func EntityDataList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		var filters map[string]any
		if raw := c.Query("filters"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &filters); err != nil {
				response.Error(c, 400, "filters 不是合法 JSON")
				return
			}
		}
		result, err := entity.ListRecords(db, detail.Entity, detail.Fields, detail.Relations,
			u.UID, u.DeptID, u.IsSuper, page, limit, c.Query("keyword"), filters, c.Query("sort"))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func EntityDataCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		var req struct {
			Data map[string]any `json:"data"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		id, err := entity.CreateRecord(db, detail.Entity, detail.Fields, u.UID, u.DeptID, u.IsSuper, req.Data)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

func EntityDataGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		row, err := entity.GetRecord(db, detail.Entity, detail.Fields, detail.Relations,
			pathDataID(c), u.UID, u.DeptID, u.IsSuper)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, row)
	}
}

func EntityDataUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		var req struct {
			Fields     map[string]any `json:"fields"`
			UpdateTime any            `json:"update_time"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := entity.UpdateRecord(db, detail.Entity, detail.Fields, u.UID, u.DeptID, u.IsSuper,
			pathDataID(c), req.Fields, req.UpdateTime); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "ok"})
	}
}

func EntityDataDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		if err := entity.DeleteRecord(db, detail.Entity, u.UID, u.DeptID, u.IsSuper, pathDataID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "deleted"})
	}
}

// RegisterEntityAdminRoutes 注册管理端实体设计、字段、布局与发布路由（期望已挂载超管中间件）。
func RegisterEntityAdminRoutes(admin *gin.RouterGroup, db, ddlDB *gorm.DB) {
	admin.POST("", EntityCreate(db))
	admin.GET("", EntityList(db))
	admin.GET("/:id", EntityDetail(db))
	admin.PUT("/:id", EntityUpdate(db))
	admin.POST("/:id/publish", EntityPublish(db, ddlDB))
	admin.POST("/:id/offline", EntityOffline(db))

	admin.POST("/:id/fields", FieldAdd(db, ddlDB))
	admin.PUT("/fields/:fieldId", FieldUpdate(db, ddlDB))
	admin.POST("/fields/:fieldId/disable", FieldDisable(db))
	admin.GET("/:id/layouts/:layoutType", EntityLayoutGet(db))
	admin.PUT("/:id/layouts/:layoutType", EntityLayoutSave(db))
}

// RegisterEntityLegacyAdminRoutes 保留旧实体配置路由作为超管兼容别名。
func RegisterEntityLegacyAdminRoutes(legacy *gin.RouterGroup, db, ddlDB *gorm.DB) {
	legacy.POST("/entity", EntityCreate(db))
	legacy.GET("/entity", EntityList(db))
	legacy.PUT("/entity/:id", EntityUpdate(db))
	legacy.POST("/entity/:id/publish", EntityPublish(db, ddlDB))
	legacy.POST("/entity/:id/offline", EntityOffline(db))
	legacy.POST("/entity/:id/fields", FieldAdd(db, ddlDB))
	legacy.PUT("/entity/fields/:fieldId", FieldUpdate(db, ddlDB))
	legacy.POST("/entity/fields/:fieldId/disable", FieldDisable(db))
	legacy.PUT("/entity/:id/layouts/:layoutType", EntityLayoutSave(db))
}

// RegisterEntityAppRoutes 注册应用端实体元数据、布局与记录运行路由。
func RegisterEntityAppRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/entity/:id", EntityRuntimeDetail(db))
	authed.GET("/entity/:id/layouts/:layoutType", EntityRuntimeLayoutGet(db))
	authed.GET("/entity/:id/data", EntityDataList(db))
	authed.POST("/entity/:id/data", EntityDataCreate(db))
	authed.GET("/entity/:id/data/:dataId", EntityDataGet(db))
	authed.PUT("/entity/:id/data/:dataId", EntityDataUpdate(db))
	authed.DELETE("/entity/:id/data/:dataId", EntityDataDelete(db))
}
