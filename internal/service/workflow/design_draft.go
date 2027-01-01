package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

const draftReleaseSource = "draft_release"

// DraftRevision 标识本次操作所依据的线上快照和共享草稿修订。
type DraftRevision struct {
	BaseVersionID int64 `json:"base_version_id"`
	Revision      int64 `json:"revision"`
}

// FlowDraftInput 保存完整的流程设计元数据，不包含试填数据。
type FlowDraftInput struct {
	DraftRevision
	Design    SaveDefinitionDesignInput `json:"design"`
	Milestone bool                      `json:"milestone"`
}

func ensureFlowBaselineTx(tx *gorm.DB, def *model.FlowDefinition) error {
	if def.PublishedVersionID != nil {
		return nil
	}
	if def.Status != model.FlowStatusPublished {
		return ErrDefinitionNotPublished
	}
	if err := createDefinitionVersionTx(tx, def.ID, def.UpdateUID, model.FlowDesignVersionSourcePublish, 0); err != nil {
		return err
	}
	return tx.Select("published_version_id").First(def, def.ID).Error
}

func guardSharedFlowDraft(tx *gorm.DB, id int64) error {
	var count int64
	if err := tx.Model(&model.FlowDesignDraft{}).Where("flow_id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w：请通过流程共享草稿编辑和发布", entity.ErrDesignDraftRequired)
	}
	return nil
}

func rebaseOwnerDraftTx(tx *gorm.DB, actor Actor, owner *model.FlowDefinition) error {
	var draft model.FlowDesignDraft
	if err := tx.Clauses(lockForUpdate()).Where("flow_id = ?", owner.ID).Limit(1).Find(&draft).Error; err != nil {
		return err
	}
	if draft.FlowID == 0 {
		return nil
	}
	current, err := loadDefinitionByID(tx, owner.ID)
	if err != nil {
		return err
	}
	if owner.PublishedVersionID == nil || *owner.PublishedVersionID != draft.BaseVersionID || current.PublishedVersionID == nil {
		return entity.ErrVersionConflict
	}
	base, revision := draft.BaseVersionID, draft.Revision
	if err := tx.Model(&draft).Updates(map[string]any{
		"base_version_id": *current.PublishedVersionID, "revision": revision + 1, "update_uid": actor.UID,
	}).Error; err != nil {
		return err
	}
	return auditUpdateTx(tx, draft.TableName(), owner.ID, actor.UID, []fieldChange{
		fieldChangeOf("revision", revision, revision+1),
		fieldChangeOf("base_version_id", base, *current.PublishedVersionID),
	})
}

func flowDraftTx(db *gorm.DB, actor Actor, id int64, expected *DraftRevision,
	apply func(*gorm.DB, *model.FlowDefinition, *model.FlowDesignDraft) error,
) error {
	return db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		var draft model.FlowDesignDraft
		if err := tx.Clauses(lockForUpdate()).Where("flow_id = ?", id).Limit(1).Find(&draft).Error; err != nil {
			return err
		}
		if expected != nil && (draft.FlowID == 0 || draft.Revision != expected.Revision ||
			draft.BaseVersionID != expected.BaseVersionID || def.PublishedVersionID == nil ||
			*def.PublishedVersionID != draft.BaseVersionID) {
			return fmt.Errorf("%w：草稿或线上版本已变化，请比较后重新加载", entity.ErrVersionConflict)
		}
		return apply(tx, def, &draft)
	})
}

func draftMetadata(input SaveDefinitionDesignInput) (model.JSONObject, error) {
	if input.FormJSON == nil || input.FillJSON == nil || input.FlowJSON == nil {
		return nil, errors.New("请提交完整的表单、填单和流程设计")
	}
	input.FlowJSON = normalizeFlowJSONForOutput(input.FlowJSON)
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	var metadata model.JSONObject
	if err := jsoncodec.Unmarshal(raw, &metadata); err != nil {
		return nil, err
	}
	return metadata, nil
}

func draftInput(metadata model.JSONObject) (SaveDefinitionDesignInput, error) {
	var input SaveDefinitionDesignInput
	raw, err := json.Marshal(metadata)
	if err != nil {
		return input, err
	}
	err = jsoncodec.Unmarshal(raw, &input)
	return input, err
}

func versionDesign(tx *gorm.DB, flowID, versionID int64) (model.JSONObject, int, error) {
	version, err := GetDefinitionVersion(tx, flowID, versionID)
	if err != nil {
		return nil, 0, err
	}
	settings := map[string]any(version.SettingsJSON)
	metadata, err := draftMetadata(SaveDefinitionDesignInput{
		Name: &version.Name, Icon: &version.Icon, Description: &version.Description,
		GroupID: &version.GroupID, Type: &version.Type, BgColor: &version.BgColor,
		SettingsJSON: &settings, FormJSON: version.FormJSON, FillJSON: version.FillJSON,
		FlowJSON: version.FlowJSON,
	})
	return metadata, version.VersionNo, err
}

// GetFlowDraft 读取已有共享草稿，open 为真时允许首次从线上快照复制。
func GetFlowDraft(db *gorm.DB, actor Actor, id int64, open bool) (*model.FlowDesignDraft, error) {
	var result *model.FlowDesignDraft
	err := flowDraftTx(db, actor, id, nil, func(tx *gorm.DB, def *model.FlowDefinition, draft *model.FlowDesignDraft) error {
		if draft.FlowID != 0 {
			result = draft
			return nil
		}
		if !open {
			return nil
		}
		if def.Status != model.FlowStatusPublished {
			return ErrDefinitionNotPublished
		}
		if err := ensureFlowBaselineTx(tx, def); err != nil {
			return err
		}
		base := *def.PublishedVersionID
		metadata, _, err := versionDesign(tx, id, base)
		if err != nil {
			return err
		}
		result = &model.FlowDesignDraft{
			FlowID: id, BaseVersionID: base, SourceVersionID: base, Revision: 1,
			DesignJSON: metadata, UpdateUID: actor.UID,
		}
		if err := tx.Create(result).Error; err != nil {
			return err
		}
		return auditAddTx(tx, draft.TableName(), id, actor.UID, "base_version_id", valueText(base))
	})
	return result, err
}

func draftMilestone(tx *gorm.DB, draft *model.FlowDesignDraft, uid int64, source string, sourceNo int) error {
	input, err := draftInput(draft.DesignJSON)
	if err != nil {
		return err
	}
	detail, err := GetDefinitionDetail(tx, draft.FlowID)
	if err != nil {
		return err
	}
	def := &detail.Definition
	if input.Name != nil {
		def.Name = *input.Name
	}
	if input.Icon != nil {
		def.Icon = *input.Icon
	}
	if input.Description != nil {
		def.Description = *input.Description
	}
	if input.GroupID != nil {
		def.GroupID = *input.GroupID
	}
	if input.Type != nil {
		def.Type = *input.Type
	}
	if input.BgColor != nil {
		def.BgColor = *input.BgColor
	}
	if input.SettingsJSON != nil {
		def.SettingsJSON = *input.SettingsJSON
	}
	detail.FormJSON, detail.FillJSON, detail.FlowJSON = input.FormJSON, input.FillJSON, input.FlowJSON
	return saveVersionSnapshotTx(tx, detail, uid, source, sourceNo)
}

// SaveFlowDraft 条件更新共享草稿，恢复前保留被替换的设计里程碑。
func SaveFlowDraft(db *gorm.DB, actor Actor, id int64, input FlowDraftInput, restoreID int64) (*model.FlowDesignDraft, error) {
	var result *model.FlowDesignDraft
	err := flowDraftTx(db, actor, id, &input.DraftRevision, func(tx *gorm.DB, def *model.FlowDefinition, draft *model.FlowDesignDraft) error {
		var metadata model.JSONObject
		var err error
		sourceID, sourceNo := draft.SourceVersionID, 0
		if restoreID > 0 {
			sourceID = restoreID
			metadata, sourceNo, err = versionDesign(tx, id, restoreID)
			if err != nil {
				return err
			}
			if err := draftMilestone(tx, draft, actor.UID, model.FlowDesignVersionSourceSave, 0); err != nil {
				return err
			}
		} else {
			metadata, err = draftMetadata(input.Design)
			if err != nil {
				return err
			}
			for key, value := range metadata {
				if value == nil {
					metadata[key] = draft.DesignJSON[key]
				}
			}
		}
		if def.FormMode == model.FlowFormModeSelf {
			if err := entity.LockEntityDesign(tx, def.EntityID); err != nil {
				return err
			}
			live, err := entity.GetEntity(tx, def.EntityID)
			if err != nil {
				return err
			}
			design, err := draftInput(metadata)
			if err != nil {
				return err
			}
			specs, _, err := buildFormFieldSpecsForEntity(tx, def.EntityID, design.FormJSON)
			if err != nil {
				return err
			}
			managed := live.Entity.PublishedVersionID != nil
			if !managed {
				for _, spec := range specs {
					if spec.EntityType == "signature" && spec.Props["signature_mode"] == "handwritten" {
						managed = true
						break
					}
				}
			}
			if managed {
				if err := entity.SyncFlowPrivateDraft(tx, def.EntityID, actor.UID, actor.IsSuper, entitySyncSpecs(specs)); err != nil {
					return err
				}
			}
		}
		next := *draft
		next.DesignJSON, next.SourceVersionID = metadata, sourceID
		next.UpdateUID, next.UpdateTime = actor.UID, time.Now()
		next.Revision++
		write := tx.Model(&model.FlowDesignDraft{}).Where("flow_id = ? AND revision = ?", id, draft.Revision).
			Select("design_json", "revision", "update_uid", "update_time", "source_version_id").Updates(&next)
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return entity.ErrVersionConflict
		}
		changes := []fieldChange{
			fieldChangeOf("revision", draft.Revision, next.Revision),
			fieldChangeOf("source_version_id", draft.SourceVersionID, sourceID),
		}
		for key, value := range metadata {
			changes = append(changes, fieldChangeOf(key, draft.DesignJSON[key], value))
		}
		if err := auditUpdateTx(tx, draft.TableName(), id, actor.UID, changes); err != nil {
			return err
		}
		result = &next
		if restoreID > 0 {
			return draftMilestone(tx, result, actor.UID, model.FlowDesignVersionSourceRollback, sourceNo)
		}
		if input.Milestone {
			return draftMilestone(tx, result, actor.UID, model.FlowDesignVersionSourceSave, 0)
		}
		return nil
	})
	return result, err
}
