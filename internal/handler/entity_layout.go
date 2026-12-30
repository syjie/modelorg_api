package handler

import (
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// EntityLayoutGet 读取实体指定类型的默认布局。
func EntityLayoutGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		layout, err := entity.GetLayout(db, pathID(c), c.Param("layoutType"))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, layout)
	}
}

// EntityRuntimeLayoutGet 应用端读取已发布实体布局；普通用户需拥有对应实体/流程菜单。
func EntityRuntimeLayoutGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if err := system.CheckRuntimeEntitySchemaAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		u := cur(c)
		layout, err := entity.GetRuntimeLayout(
			db,
			entityID,
			c.Param("layoutType"),
			u.UID,
			u.IsSuper,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, layout)
	}
}

// EntityLayoutSave 新增或更新实体指定类型的默认布局。
func EntityLayoutSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Name       string         `json:"name"`
			SchemaJSON map[string]any `json:"schema_json"`
			IsDefault  *bool          `json:"is_default"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		layout, err := entity.SaveLayout(db, u.UID, pathID(c), c.Param("layoutType"), entity.SaveLayoutInput{
			Name:       req.Name,
			SchemaJSON: req.SchemaJSON,
			IsDefault:  req.IsDefault,
		})
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, layout)
	}
}
