package workflow

import (
	"errors"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// PreviewLookupInput 是流程试填预览读取查找候选时的范围。
type PreviewLookupInput struct {
	SourceFields []string `json:"source_fields"`
	IdentityUID  int64    `json:"identity_uid"`
	RelationID   int64    `json:"relation_id"`
	Keyword      string   `json:"keyword"`
	Page         int      `json:"page"`
	Limit        int      `json:"limit"`
}

// PreviewFlowLookupCandidates 返回预览身份与当前操作者均可读取的查找候选交集。
func PreviewFlowLookupCandidates(
	db *gorm.DB,
	actor Actor,
	definitionID int64,
	input PreviewLookupInput,
) (*entity.RelationCandidatePage, error) {
	if input.RelationID <= 0 {
		return nil, errors.New("关系标识不合法")
	}
	identityUID := input.IdentityUID
	if identityUID <= 0 {
		identityUID = actor.UID
	}
	var definition model.FlowDefinition
	if err := db.Select("id", "entity_id", "create_uid").First(&definition, definitionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionNotFound
		}
		return nil, err
	}
	if err := requireDefinitionManage(&definition, actor); err != nil {
		return nil, err
	}
	if definition.EntityID <= 0 {
		return nil, errors.New("流程未绑定实体，无法读取查找候选")
	}
	var identity model.User
	if err := db.First(&identity, identityUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("预览身份不存在或已失效")
		}
		return nil, err
	}
	if identity.Status != model.UserStatusEnabled {
		return nil, errors.New("预览身份已失效")
	}
	identitySuper := identity.IsSuper
	if identity.ID == actor.UID {
		identitySuper = actor.IsSuper
	}
	return entity.PreviewRelationCandidatesForPrincipals(
		db, definition.EntityID, input.RelationID,
		[]entity.RelationPreviewPrincipal{
			{UID: identity.ID, DeptID: identity.DeptID, IsSuper: identitySuper},
			{UID: actor.UID, DeptID: actor.DeptID, IsSuper: actor.IsSuper},
		},
		input.Keyword, input.Page, input.Limit, input.SourceFields...,
	)
}
