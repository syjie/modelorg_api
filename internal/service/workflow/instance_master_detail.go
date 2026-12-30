package workflow

import (
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

const (
	flowMasterDetailOperationCreate = "create"
	flowMasterDetailOperationUpdate = "update"
)

func flowInstanceMasterDetailScope(flowID int64) entity.MasterDetailWriteScope {
	return entity.MasterDetailWriteScope{
		Type: "flow_instance",
		ID:   flowID,
	}
}

func flowApproveMasterDetailScope(
	instanceID, taskID int64,
) entity.MasterDetailWriteScope {
	return entity.MasterDetailWriteScope{
		Type: "flow_approve",
		ID:   instanceID,
		Ref:  taskID,
	}
}

func flowResubmitMasterDetailScope(
	instanceID int64,
) entity.MasterDetailWriteScope {
	return entity.MasterDetailWriteScope{
		Type: "flow_resubmit",
		ID:   instanceID,
	}
}

// loadFlowMasterDetailResult 读取流程实例对应的主从写入保存结果。
// 用于幂等重放时返回首次写入的临时行到真实行映射。
func loadFlowMasterDetailResult(
	tx *gorm.DB,
	instanceID, uid int64,
	requestID string,
	operation string,
	scope entity.MasterDetailWriteScope,
) (*entity.MasterDetailSaveResult, error) {
	requestID = strings.TrimSpace(requestID)
	if instanceID <= 0 || uid <= 0 || requestID == "" {
		return nil, nil
	}
	var inst model.FlowInstance
	if err := tx.Select("id", "entity_id", "record_id").
		Where("id = ?", instanceID).
		Take(&inst).Error; err != nil {
		return nil, err
	}
	if inst.RecordID <= 0 {
		return nil, nil
	}
	result, ok, err := entity.FindMasterDetailSaveResultScoped(
		tx, inst.EntityID, uid, requestID, inst.RecordID,
		operation, scope,
	)
	if err != nil || !ok {
		return nil, err
	}
	return result, nil
}
