package entity

import (
	"fmt"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// CopySavedDesign copies design metadata, including owned subtables, into a
// new first-release draft. All record and version identities are regenerated.
func CopySavedDesign(db *gorm.DB, sourceID, uid int64, super bool, name, apiName string) (*model.Entity, error) {
	var result *model.Entity
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, sourceID); err != nil {
			return err
		}
		if err := CheckDesignManager(tx, sourceID, uid, super); err != nil {
			return err
		}
		source, err := currentDesignSnapshot(tx, sourceID)
		if err != nil {
			return err
		}
		if draft, err := GetDesignDraft(tx, sourceID); err != nil {
			return err
		} else if draft != nil {
			source, err = decodeDesignSnapshot(draft.DesignJSON)
			if err != nil {
				return err
			}
		}
		result, err = CreateEntity(tx, uid, CreateInput{Name: name, APIName: apiName, AclMode: model.AclModePrivate})
		if err != nil {
			return err
		}
		opened, err := OpenDesignDraft(tx, result.ID, uid)
		if err != nil {
			return err
		}
		initial, err := decodeDesignSnapshot(opened.DesignJSON)
		if err != nil {
			return err
		}
		copied, err := cloneDesignForNewEntity(source, result, initial.Layouts)
		if err != nil {
			return err
		}
		if _, err := SaveDesignDraft(tx, result.ID, uid, opened.Revision, *copied); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func cloneDesignForNewEntity(source *DesignSnapshot, entity *model.Entity, layouts []model.EntityLayout) (*DesignSnapshot, error) {
	metadata, err := designMetadata(source)
	if err != nil {
		return nil, err
	}
	copied, err := decodeDesignSnapshot(metadata)
	if err != nil {
		return nil, err
	}
	copied.Entity = entity
	copied.Entity.TitleField = source.Entity.TitleField
	copied.Entity.Remark = source.Entity.Remark
	copied.Entity.LabelsJSON = cloneJSONObject(source.Entity.LabelsJSON)
	if copied.Entity.Name != source.Entity.Name {
		delete(copied.Entity.LabelsJSON, "en")
	}
	copied.Entity.FieldAclEnabled = false
	copied.Entity.AclMode = model.AclModePrivate
	copied.Entity.AclUIDJSON = nil
	copied.Acls = []model.EntityAcl{}
	copied.FieldACLs = []model.EntityFieldAcl{}
	copied.Edits = nil
	fieldIDs := make(map[int64]int64, len(copied.Fields))
	for i := range copied.Fields {
		field := &copied.Fields[i]
		if field.IsSystem {
			return nil, fmt.Errorf("系统字段 %s 需要使用兼容维护复制", field.Field)
		}
		id := -int64(i + 1)
		fieldIDs[field.ID] = id
		field.ID, field.EntityID = id, entity.ID
		field.CreateUID, field.UpdateUID = 0, 0
		field.CreateTime, field.UpdateTime = time.Time{}, time.Time{}
	}
	childIDs := make(map[int64]bool, len(copied.OwnedSubtables))
	for i := range copied.OwnedSubtables {
		child := &copied.OwnedSubtables[i]
		if child.Design == nil || child.Design.Entity == nil || fieldIDs[child.FieldID] == 0 {
			return nil, fmt.Errorf("专属子表快照无效")
		}
		childIDs[child.EntityID] = true
		next, err := cloneDesignForNewEntity(child.Design, &model.Entity{Name: child.Design.Entity.Name, AclMode: model.AclModePrivate}, nil)
		if err != nil {
			return nil, err
		}
		child.FieldID, child.EntityID, child.Revision = fieldIDs[child.FieldID], 0, 0
		child.Design = next
	}
	for i := range copied.Relations {
		relation := &copied.Relations[i]
		id, exists := fieldIDs[relation.FieldID]
		if !exists {
			return nil, fmt.Errorf("关系 %s 缺少源字段", relation.RelationName)
		}
		relation.ID, relation.FieldID, relation.EntityID = id, id, entity.ID
		relation.CreateTime, relation.UpdateTime = time.Time{}, time.Time{}
		if childIDs[relation.TargetEntityID] {
			relation.TargetEntityID = 0
		}
	}
	for i := range copied.Layouts {
		layout := &copied.Layouts[i]
		layout.ID, layout.EntityID = 0, entity.ID
		layout.CreateUID, layout.UpdateUID = 0, 0
		layout.CreateTime, layout.UpdateTime = time.Time{}, time.Time{}
		for _, target := range layouts {
			if target.LayoutType == layout.LayoutType {
				layout.ID = target.ID
				break
			}
		}
	}
	for i := range copied.UniqueRules {
		copied.UniqueRules[i].ID = -int64(i + 1)
		copied.UniqueRules[i].EntityID = entity.ID
	}
	return copied, nil
}
