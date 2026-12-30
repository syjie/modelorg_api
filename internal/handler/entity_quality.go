package handler

import (
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// EntityUniqueRulesList 返回实体的唯一规则列表。
func EntityUniqueRulesList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.ListUniqueRules(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityUniqueRuleCheck 只读检查唯一规则的存量冲突。
func EntityUniqueRuleCheck(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			entity.UniqueRuleInput
			SampleLimit int `json:"sample_limit"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		detail, err := entity.GetEntity(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		result, err := entity.CheckUniqueRule(
			db, detail.Entity, detail.Fields, req.UniqueRuleInput, req.SampleLimit,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityUniqueRuleSave 创建或更新唯一规则，启用时复检并建立数据库唯一索引。
func EntityUniqueRuleSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input entity.UniqueRuleInput
		if err := bindJSONUseNumber(c, &input); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.SaveUniqueRule(db, cur(c).UID, pathID(c), input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityUniqueRuleDelete 删除唯一规则并移除索引。
func EntityUniqueRuleDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ruleID, err := strconv.ParseInt(c.Param("ruleId"), 10, 64)
		if err != nil || ruleID <= 0 {
			response.Error(c, 400, "参数错误：ruleId 必须是正整数")
			return
		}
		if err := entity.DeleteUniqueRule(db, cur(c).UID, pathID(c), ruleID); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "deleted"})
	}
}

// EntityFieldConstraintCheck 只读预检字段约束收紧会影响的历史记录。
func EntityFieldConstraintCheck(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		fieldID, err := strconv.ParseInt(c.Param("fieldId"), 10, 64)
		if err != nil || fieldID <= 0 {
			response.Error(c, 400, "参数错误：fieldId 必须是正整数")
			return
		}
		var candidate entity.ConstraintCandidate
		if err := bindJSONUseNumber(c, &candidate); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		detail, err := entity.GetEntity(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		result, err := entity.CheckFieldConstraintTightening(
			db, detail.Entity, detail.Fields, fieldID, candidate,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityMaintenanceTaskPreview 只读预览回填范围。
func EntityMaintenanceTaskPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input entity.MaintenanceTaskInput
		if err := bindJSONUseNumber(c, &input); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		detail, err := entity.GetEntity(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		result, err := entity.PreviewMaintenanceTask(db, detail.Entity, detail.Fields, input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityMaintenanceTaskCreate 创建回填任务。
func EntityMaintenanceTaskCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input entity.MaintenanceTaskInput
		if err := bindJSONUseNumber(c, &input); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := entity.CreateMaintenanceTask(db, cur(c).UID, pathID(c), input)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityMaintenanceTaskList 返回回填任务列表。
func EntityMaintenanceTaskList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.ListMaintenanceTasks(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityMaintenanceTaskRun 分批推进回填任务，可重复调用续跑。
func EntityMaintenanceTaskRun(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		taskID, err := strconv.ParseInt(c.Param("taskId"), 10, 64)
		if err != nil || taskID <= 0 {
			response.Error(c, 400, "参数错误：taskId 必须是正整数")
			return
		}
		maxBatches, _ := strconv.Atoi(c.DefaultQuery("max_batches", "5"))
		actor := cur(c)
		result, err := entity.RunMaintenanceTask(
			db, actor.UID, actor.DeptID, pathID(c), taskID, maxBatches,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityDependencies 返回字段依赖图与完整环路。
func EntityDependencies(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.GetEntityDependencyGraph(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityDataRestore 恢复软删除记录，并重新触发唯一约束校验。
func EntityDataRestore(db *gorm.DB) gin.HandlerFunc {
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
		if err := entity.RestoreRecord(
			db, detail.Entity, u.UID, u.DeptID, u.IsSuper, pathDataID(c),
		); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "restored"})
	}
}
