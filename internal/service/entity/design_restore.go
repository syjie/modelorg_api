package entity

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
)

// DesignRestore 返回新草稿以及按当前数据和引用重新生成的发布检查结果。
type DesignRestore struct {
	*model.EntityDesignDraft
	Review *DesignPlan `json:"review_plan"`
}

// RestoreDesignVersion 将历史元数据叠加在当前结构上，授权与新增物理列沿用线上状态。
func RestoreDesignVersion(db *gorm.DB, id, versionID, uid, revision int64) (*DesignRestore, error) {
	var saved *model.EntityDesignDraft
	var review *DesignPlan
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		var version model.EntityDesignVersion
		if err := tx.Where("entity_id = ? AND id = ?", id, versionID).First(&version).Error; err != nil {
			return err
		}
		old, err := decodeDesignSnapshot(version.DesignJSON)
		if err != nil {
			return err
		}
		if old.Entity.ID != id {
			return errors.New("历史版本不属于当前实体")
		}
		live, err := currentDesignSnapshot(tx, id)
		if err != nil {
			return err
		}
		restoreDesignMetadata(live, old)
		for i := range live.OwnedSubtables {
			for _, historical := range old.OwnedSubtables {
				if live.OwnedSubtables[i].EntityID == historical.EntityID && historical.Design != nil {
					restoreDesignMetadata(live.OwnedSubtables[i].Design, historical.Design)
				}
			}
		}
		saved, err = saveDesignDraft(tx, id, uid, revision, *live, fmt.Sprintf("restore:%d", version.VersionNo))
		if err != nil {
			return err
		}
		review, _, err = prepareDesignPlan(tx, id, saved.Revision)
		if err != nil {
			return err
		}
		return audit.Record(tx, saved.TableName(), id, model.LogEventUpdate, "restore_version", "", fmt.Sprint(version.ID), uid)
	})
	if err != nil {
		return nil, err
	}
	return &DesignRestore{EntityDesignDraft: saved, Review: review}, nil
}

func restoreDesignMetadata(live, old *DesignSnapshot) {
	live.Entity.Name = old.Entity.Name
	live.Entity.TitleField = old.Entity.TitleField
	live.Entity.Remark = old.Entity.Remark
	live.Entity.LabelsJSON = old.Entity.LabelsJSON
	previous := fieldIndex(old.Fields)
	for i, current := range live.Fields {
		if f, ok := previous[current.Field]; ok && current.ID == f.ID && !current.IsSystem {
			live.Fields[i] = f
		}
	}
	for i, current := range live.Relations {
		if r := relationOf(old.Relations, current.FieldID); r != nil && r.ID == current.ID {
			live.Relations[i] = *r
		}
	}
	for i, current := range live.Layouts {
		for _, layout := range old.Layouts {
			if current.ID == layout.ID {
				live.Layouts[i].Name = layout.Name
				live.Layouts[i].SchemaJSON = layout.SchemaJSON
				live.Layouts[i].IsDefault = layout.IsDefault
			}
		}
	}
	live.Rules = old.Rules
}
