package handler

import (
	"errors"
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// EntityDesignValidate 检查当前或候选实体设计并返回可定位问题清单。
func EntityDesignValidate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var candidate *entity.EntityDesignCandidate
		if err := bindOptionalJSONUseNumber(c, &candidate); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.ValidateEntityDesign(db, pathID(c), candidate)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityPermissionGet 读取实体角色操作权限和字段权限。
func EntityPermissionGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.GetEntityPermissions(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityPermissionSave 预演或保存实体角色与字段权限。
func EntityPermissionSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req entity.SavePermissionsInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.SaveEntityPermissions(db, cur(c).UID, pathID(c), req)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityPermissionEffective 返回指定用户的有效权限、来源及实际记录范围。
func EntityPermissionEffective(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		operation := c.DefaultQuery("operation", "can_view")
		scope := c.Query("scope")
		var result *entity.EffectiveEntityPermission
		var err error
		if rawRoleID := c.Query("role_id"); rawRoleID != "" {
			roleID, parseErr := strconv.ParseInt(rawRoleID, 10, 64)
			if parseErr != nil || roleID <= 0 {
				response.Error(c, 400, "参数错误：role_id 必须是正整数")
				return
			}
			result, err = entity.GetEffectiveRolePermission(db, pathID(c), roleID, operation, scope)
		} else {
			uid, parseErr := strconv.ParseInt(c.Query("uid"), 10, 64)
			if parseErr != nil || uid <= 0 {
				response.Error(c, 400, "参数错误：uid 必须是正整数")
				return
			}
			result, err = entity.GetEffectiveEntityPermission(db, pathID(c), uid, operation, scope)
		}
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityReferences 返回实体字段在布局、关系、流程、历史版本和在途实例中的引用。
func EntityReferences(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.CollectEntityReferences(db, pathID(c), c.Query("field"))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityRulesGet 返回实体规则配置、修订号及静态检查结果。
func EntityRulesGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.GetEntityRules(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityRulesSave 以乐观锁替换实体规则配置。
func EntityRulesSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input entity.SaveEntityRulesInput
		if err := bindJSONUseNumber(c, &input); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.SaveEntityRules(db, cur(c).UID, pathID(c), input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityRelationGraph 返回当前实体为中心的关系图数据。
func EntityRelationGraph(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.GetRelationGraph(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityRelationPreview 返回查找关联目标权限和过滤条件交集后的候选记录。
func EntityRelationPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			RelationID int64  `json:"relation_id"`
			Keyword    string `json:"keyword"`
			Page       int    `json:"page"`
			Limit      int    `json:"limit"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.PreviewRelationCandidates(
			db, pathID(c), req.RelationID, u.UID, u.DeptID, u.IsSuper,
			req.Keyword, req.Page, req.Limit,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

type fieldPreviewRequest struct {
	entity.FieldInput
	Fields []entity.FieldInput `json:"fields"`
}

// FieldPreview 执行单字段或批量字段预检，不执行 DDL 或写入元数据。
func FieldPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req fieldPreviewRequest
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		inputs := req.Fields
		if len(inputs) == 0 {
			inputs = []entity.FieldInput{req.FieldInput}
		}
		result, err := entity.PreviewFields(db, pathID(c), inputs)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FieldBatchAdd 在一个事务中创建一批草稿实体字段。
func FieldBatchAdd(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Fields []entity.FieldInput `json:"fields"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		fields, err := entity.BatchAddFields(db, u.UID, pathID(c), req.Fields)
		if err != nil {
			var batchErr *entity.FieldBatchError
			if errors.As(err, &batchErr) {
				response.ErrorWithData(c, 400, err.Error(), gin.H{"issues": batchErr.Issues})
				return
			}
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"fields": fields, "count": len(fields)})
	}
}
