package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func flowActionRequestDigest(
	action string,
	instanceID, taskID int64,
	actor Actor,
	input any,
	detailsPresent bool,
) (string, error) {
	raw, err := json.Marshal(struct {
		Action         string `json:"action"`
		InstanceID     int64  `json:"instance_id"`
		TaskID         int64  `json:"task_id"`
		ActorUID       int64  `json:"actor_uid"`
		DetailsPresent bool   `json:"details_present"`
		Input          any    `json:"input"`
	}{
		Action:         action,
		InstanceID:     instanceID,
		TaskID:         taskID,
		ActorUID:       actor.UID,
		DetailsPresent: detailsPresent,
		Input:          input,
	})
	if err != nil {
		return "", fmt.Errorf("计算流程办理请求摘要失败：%w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func claimFlowActionRequest(
	tx *gorm.DB,
	action string,
	instanceID, taskID int64,
	actor Actor,
	requestID, digest string,
) (bool, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return false, nil
	}
	if len([]rune(requestID)) > 128 {
		return false, fmt.Errorf("request_id 不能超过 128 个字符")
	}
	record := model.FlowActionRequest{
		InstanceID:  instanceID,
		ActorUID:    actor.UID,
		RequestID:   requestID,
		ActionType:  action,
		TaskID:      taskID,
		PayloadHash: digest,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return false, nil
	}
	var existing model.FlowActionRequest
	if err := tx.Where(
		"instance_id = ? AND actor_uid = ? AND action_type = ? AND request_id = ?",
		instanceID, actor.UID, action, requestID,
	).First(&existing).Error; err != nil {
		return false, err
	}
	if existing.PayloadHash != digest ||
		existing.TaskID != taskID {
		return false, ErrActionRequestConflict
	}
	return true, nil
}
