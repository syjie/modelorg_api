package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func flowInstanceRequestDigest(
	flowID int64,
	actor Actor,
	input CreateInstanceInput,
) (string, error) {
	raw, err := json.Marshal(struct {
		FlowID         int64               `json:"flow_id"`
		ActorUID       int64               `json:"actor_uid"`
		DetailsPresent bool                `json:"details_present"`
		Input          CreateInstanceInput `json:"input"`
	}{
		FlowID:         flowID,
		ActorUID:       actor.UID,
		DetailsPresent: input.Details.Present,
		Input:          input,
	})
	if err != nil {
		return "", fmt.Errorf("计算流程发起请求摘要失败：%w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func claimFlowInstanceRequest(
	tx *gorm.DB,
	flowID int64,
	actor Actor,
	requestID, digest string,
) (*model.FlowInstanceRequest, bool, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, false, nil
	}
	if len([]rune(requestID)) > 128 {
		return nil, false, errors.New("request_id 不能超过 128 个字符")
	}
	record := model.FlowInstanceRequest{
		FlowID:       flowID,
		ApplicantUID: actor.UID,
		RequestID:    requestID,
		PayloadHash:  digest,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 1 {
		return &record, false, nil
	}
	var existing model.FlowInstanceRequest
	if err := tx.Where(
		"flow_id = ? AND applicant_uid = ? AND request_id = ?",
		flowID, actor.UID, requestID,
	).First(&existing).Error; err != nil {
		return nil, false, err
	}
	if existing.PayloadHash != digest {
		return nil, false, ErrInstanceRequestConflict
	}
	if existing.InstanceID <= 0 {
		return nil, false, errors.New("流程发起幂等结果缺少实例 ID")
	}
	return &existing, true, nil
}

func finishFlowInstanceRequest(
	tx *gorm.DB,
	request *model.FlowInstanceRequest,
	instanceID int64,
) error {
	if request == nil {
		return nil
	}
	return tx.Model(request).
		Update("instance_id", instanceID).Error
}
