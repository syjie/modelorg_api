package handler

import (
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// EntitySimulate 返回实体权限、字段写入及关联影响的只读模拟。
func EntitySimulate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req entity.EntitySimulationInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := entity.SimulateEntity(
			db,
			entity.SimulationActor{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper},
			pathID(c),
			req,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityFlowSimulationCandidates 返回引用该实体且当前操作者可验证的流程。
func EntityFlowSimulationCandidates(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		result, err := workflow.ListEntityFlowSimulationCandidates(
			db,
			workflow.Actor{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper},
			pathID(c),
		)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityFlowSimulationMapping 将实体可见样例映射到关联流程并返回缺失项与受影响路径。
func EntityFlowSimulationMapping(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		flowID, err := flowPathInt64(c, "flowId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.EntityFlowSimulationMappingInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		u := cur(c)
		result, err := workflow.MapEntitySimulationToFlow(
			db,
			workflow.Actor{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper},
			pathID(c),
			flowID,
			req,
		)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}
