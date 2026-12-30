package handler

import (
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func pathTemplateID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("templateId"), 10, 64)
	return id
}

// EntityTemplateList 返回实体模板列表。
func EntityTemplateList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.ListEntityTemplates(db)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityTemplateDetail 返回模板及完整定义。
func EntityTemplateDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.GetEntityTemplate(db, pathTemplateID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityTemplateSave 从实体保存可复用模板。
func EntityTemplateSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request entity.EntityTemplateSaveInput
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.SaveEntityTemplate(
			db, u.UID, pathID(c), request,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityTemplateDelete 删除实体模板。
func EntityTemplateDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		if err := entity.DeleteEntityTemplate(
			db, u.UID, pathTemplateID(c),
		); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"deleted": true})
	}
}

// EntityTemplateInstantiatePreview 检查模板实例化目标和依赖。
func EntityTemplateInstantiatePreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request entity.EntityTemplateInstantiateInput
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.PreviewEntityTemplateInstantiation(
			db, pathTemplateID(c), request,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityTemplateInstantiate 使用模板生成新草稿实体。
func EntityTemplateInstantiate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request entity.EntityTemplateInstantiateInput
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.InstantiateEntityTemplate(
			db, u.UID, pathTemplateID(c), request,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityStructureCopyPreview 检查结构复制的新编码和关系重绑定。
func EntityStructureCopyPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request entity.EntityTemplateInstantiateInput
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.PreviewEntityStructureCopy(
			db, pathID(c), request,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityStructureCopy 复制完整结构并生成新草稿实体。
func EntityStructureCopy(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request entity.EntityTemplateInstantiateInput
		if err := bindJSONUseNumber(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.CopyEntityStructure(
			db, u.UID, pathID(c), request,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// RegisterEntityTemplateRoutes 注册模板保存、结构复制与模板实例化路由。
func RegisterEntityTemplateRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	admin.GET("/entity-templates", EntityTemplateList(db))
	admin.GET("/entity-templates/:templateId", EntityTemplateDetail(db))
	admin.DELETE("/entity-templates/:templateId", EntityTemplateDelete(db))
	admin.POST("/entity-templates/:templateId/instantiate/preview", EntityTemplateInstantiatePreview(db))
	admin.POST("/entity-templates/:templateId/instantiate", EntityTemplateInstantiate(db))
	admin.POST("/entities/:id/templates", EntityTemplateSave(db))
	admin.POST("/entities/:id/copy/preview", EntityStructureCopyPreview(db))
	admin.POST("/entities/:id/copy", EntityStructureCopy(db))
}
