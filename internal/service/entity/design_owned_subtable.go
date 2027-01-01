package entity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// OwnedSubtableDesign ties a subtable definition and its revision to a parent field.
type OwnedSubtableDesign struct {
	FieldID  int64           `json:"field_id"`
	EntityID int64           `json:"entity_id"`
	Revision int64           `json:"revision"`
	Design   *DesignSnapshot `json:"design"`
}

type ownerDesignKey struct{}
type designOverridesKey struct{}

func ownerDesignID(db *gorm.DB) int64 {
	id, _ := db.Statement.Context.Value(ownerDesignKey{}).(int64)
	return id
}

func managingOwnedDesign(tx *gorm.DB, parentID int64) *gorm.DB {
	return tx.WithContext(context.WithValue(tx.Statement.Context, ownerDesignKey{}, parentID))
}

func designOverride(db *gorm.DB, id int64) *DesignSnapshot {
	overrides, _ := db.Statement.Context.Value(designOverridesKey{}).(map[int64]*DesignSnapshot)
	return overrides[id]
}

// Only the already validated attached child drafts can override reads during preview.
func withOwnedDesignOverrides(tx *gorm.DB, children []OwnedSubtableDesign) *gorm.DB {
	overrides := make(map[int64]*DesignSnapshot, len(children))
	for _, child := range children {
		if child.Design == nil || child.Design.Entity == nil {
			continue
		}
		snapshot := *child.Design
		entity := *snapshot.Entity
		entity.Status = model.EntityStatusPublished
		snapshot.Entity = &entity
		overrides[child.EntityID] = &snapshot
	}
	return tx.WithContext(context.WithValue(tx.Statement.Context, designOverridesKey{}, overrides))
}

func currentOwnedSubtables(db *gorm.DB, snapshot *DesignSnapshot) ([]OwnedSubtableDesign, error) {
	if snapshot.Entity.OwnerEntityID != nil {
		return nil, nil
	}
	var children []OwnedSubtableDesign
	for _, relation := range snapshot.Relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		var actual model.Entity
		if err := db.Select("id", "owner_entity_id").First(&actual, relation.TargetEntityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		if actual.OwnerEntityID == nil || *actual.OwnerEntityID != snapshot.Entity.ID {
			continue
		}
		child, err := currentDesignSnapshot(db, actual.ID)
		if err != nil {
			return nil, err
		}
		draft, err := GetDesignDraft(db, actual.ID)
		if err != nil {
			return nil, err
		}
		var revision int64
		if draft != nil {
			revision = draft.Revision
			if draft.Source == "online" {
				child, err = decodeDesignSnapshot(draft.DesignJSON)
				if err != nil {
					return nil, err
				}
			}
		}
		children = append(children, OwnedSubtableDesign{FieldID: relation.FieldID, EntityID: actual.ID, Revision: revision, Design: child})
	}
	return children, nil
}

func createOwnedSubtable(tx *gorm.DB, parent *model.Entity, field model.EntityField, uid int64) (*model.Entity, error) {
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("sub_%d_%s", parent.ID, hex.EncodeToString(token[:]))
	child, err := CreateEntity(tx, uid, CreateInput{Name: field.Label, APIName: name, AclMode: parent.AclMode})
	if err != nil {
		return nil, err
	}
	if err := tx.Model(child).Updates(map[string]any{"owner_entity_id": parent.ID, "owner_field_code": field.Field}).Error; err != nil {
		return nil, err
	}
	child.OwnerEntityID = &parent.ID
	child.OwnerFieldCode = field.Field
	if err := audit.Record(tx, child.TableName(), child.ID, model.LogEventUpdate, "owner_entity_id", "", fmt.Sprint(parent.ID), uid); err != nil {
		return nil, err
	}
	return child, nil
}

func saveOwnedSubtables(tx *gorm.DB, uid int64, parent *model.Entity, prior, next *DesignSnapshot, source string) error {
	if len(next.OwnedSubtables) == 0 && len(prior.OwnedSubtables) == 0 {
		return checkOwnedRelationTargets(tx, parent.ID, next)
	}
	if parent.OwnerEntityID != nil {
		return errors.New("专属子表不能再拥有子表")
	}
	fields := make(map[int64]model.EntityField, len(next.Fields))
	for _, field := range next.Fields {
		fields[field.ID] = field
	}
	known := make(map[int64]OwnedSubtableDesign)
	for _, child := range prior.OwnedSubtables {
		known[child.EntityID] = child
	}
	retained := make(map[int64]bool)
	seenFields := make(map[int64]bool)
	for index := range next.OwnedSubtables {
		item := &next.OwnedSubtables[index]
		field, ok := fields[item.FieldID]
		if !ok || field.Type != "masterDetail" || seenFields[field.ID] || item.Design == nil || len(item.Design.OwnedSubtables) != 0 {
			return errors.New("专属子表字段或设计无效")
		}
		seenFields[field.ID] = true
		for i := range item.Design.Fields {
			column := &item.Design.Fields[i]
			if column.Type == "masterDetail" || column.Type == "richtext" || column.Type == "signature" || column.PropsJSON["designer_component"] == "stat" ||
				column.PropsJSON["designer_component"] == "signature" {
				return fmt.Errorf("子表列 %s 不支持该组件", column.Label)
			}
		}
		var actual *model.Entity
		if item.EntityID == 0 {
			if field.ID >= 0 || field.Status != model.FieldStatusEnabled {
				return errors.New("仅新建子表可以生成专属实体")
			}
			created, err := createOwnedSubtable(tx, parent, field, uid)
			if err != nil {
				return err
			}
			actual = created
			item.EntityID = actual.ID
		} else {
			if _, exists := known[item.EntityID]; !exists {
				return errors.New("子表不属于当前草稿")
			}
			actual = &model.Entity{}
			if err := tx.First(actual, item.EntityID).Error; err != nil {
				return err
			}
			if actual.OwnerEntityID == nil || *actual.OwnerEntityID != parent.ID || retained[actual.ID] {
				return ErrNoPermission
			}
			if actual.OwnerFieldCode != field.Field {
				if actual.Status != model.EntityStatusDraft {
					return errors.New("已发布子表禁止修改编码")
				}
				if err := tx.Model(actual).Update("owner_field_code", field.Field).Error; err != nil {
					return err
				}
				actual.OwnerFieldCode = field.Field
			}
		}
		retained[actual.ID] = true
		childTx := managingOwnedDesign(tx, parent.ID)
		opened, err := OpenManagedDesignDraft(childTx, actual.ID, uid, true)
		if err != nil {
			return err
		}
		if item.Revision != 0 && item.Revision != opened.Revision {
			return ErrVersionConflict
		}
		// Child rows use the same record/role scope as their parent. Column
		// permissions remain the responsibility of the master's relation config.
		candidate := *item.Design
		childEntity := *actual
		childEntity.Name = field.Label
		if english, ok := field.LabelsJSON["en"].(string); ok {
			childEntity.LabelsJSON = cloneJSONObject(childEntity.LabelsJSON)
			if childEntity.LabelsJSON == nil {
				childEntity.LabelsJSON = model.JSONObject{}
			}
			childEntity.LabelsJSON["en"] = english
		}
		childEntity.AclMode = next.Entity.AclMode
		childEntity.AclUIDJSON = next.Entity.AclUIDJSON
		candidate.Entity = &childEntity
		candidate.Acls = append([]model.EntityAcl{}, next.Acls...)
		for i := range candidate.Acls {
			candidate.Acls[i].EntityID = actual.ID
		}
		for i := range candidate.Fields {
			candidate.Fields[i].EntityID = actual.ID
		}
		for i := range candidate.Relations {
			candidate.Relations[i].EntityID = actual.ID
		}
		for i := range candidate.UniqueRules {
			candidate.UniqueRules[i].EntityID = actual.ID
		}
		// The target does not need an additional title field or its own form layout.
		baseline, err := decodeDesignSnapshot(opened.DesignJSON)
		if err != nil {
			return err
		}
		candidate.Layouts = baseline.Layouts
		if candidate.UniqueRules == nil {
			candidate.UniqueRules = baseline.UniqueRules
		}
		if candidate.FieldACLs == nil {
			candidate.FieldACLs = baseline.FieldACLs
		}
		if candidate.Relations == nil && len(baseline.Relations) == 0 {
			candidate.Relations = baseline.Relations
		}
		saved, err := saveDesignDraft(childTx, actual.ID, uid, opened.Revision, candidate, source)
		if err != nil {
			return err
		}
		childDesign, err := decodeDesignSnapshot(saved.DesignJSON)
		if err != nil {
			return err
		}
		item.Design, item.Revision = childDesign, saved.Revision
		relation := relationOf(next.Relations, field.ID)
		if relation == nil {
			next.Relations = append(next.Relations, model.EntityRelation{ID: field.ID, EntityID: parent.ID, FieldID: field.ID, Type: "master_detail",
				TargetEntityID: actual.ID, RelationName: field.Label, InverseRelationName: parent.Name, CascadeDelete: true, TitleField: "title"})
		} else {
			relation.TargetEntityID = actual.ID
			relation.Type = "master_detail"
			relation.CascadeDelete = true
		}
	}
	for _, child := range prior.OwnedSubtables {
		if retained[child.EntityID] {
			continue
		}
		var actual model.Entity
		if err := tx.First(&actual, child.EntityID).Error; err != nil {
			return err
		}
		if actual.Status != model.EntityStatusDraft || actual.Version != 0 {
			return errors.New("已发布专属子表必须停用并保留历史数据")
		}
		if err := removeUnpublishedOwnedSubtable(tx, parent.ID, actual, uid); err != nil {
			return err
		}
	}
	return checkOwnedRelationTargets(tx, parent.ID, next)
}

func checkOwnedRelationTargets(tx *gorm.DB, parentID int64, next *DesignSnapshot) error {
	allowed := make(map[int64]int64)
	for _, item := range next.OwnedSubtables {
		allowed[item.EntityID] = item.FieldID
	}
	for _, relation := range next.Relations {
		if relation.TargetEntityID <= 0 {
			continue
		}
		var target model.Entity
		if err := tx.Select("id", "owner_entity_id").First(&target, relation.TargetEntityID).Error; err != nil {
			return err
		}
		if target.OwnerEntityID != nil && (*target.OwnerEntityID != parentID || allowed[target.ID] != relation.FieldID ||
			!IsMasterDetailRelationType(relation.Type)) {
			return errors.New("专属子表只能由所属主实体的对应字段引用")
		}
	}
	return nil
}

func removeUnpublishedOwnedSubtable(tx *gorm.DB, parentID int64, current model.Entity, uid int64) error {
	if current.OwnerEntityID == nil || *current.OwnerEntityID != parentID || current.Version != 0 || current.Status != model.EntityStatusDraft ||
		tx.Migrator().HasTable(EntityTableName(current.APIName)) {
		return errors.New("专属子表已有结构或发布历史，不能删除")
	}
	for _, owned := range []any{&model.EntityDesignDraft{}, &model.EntityFieldAcl{}, &model.EntityAcl{}, &model.EntityRule{}, &model.EntityLayout{}, &model.EntityRelation{}, &model.EntityField{}} {
		if err := tx.Where("entity_id = ?", current.ID).Delete(owned).Error; err != nil {
			return err
		}
	}
	if err := tx.Delete(&current).Error; err != nil {
		return err
	}
	return audit.Record(tx, current.TableName(), current.ID, model.LogEventDelete, "name", current.Name, "", uid)
}

// checkOwnedSubtableRevisions verifies that embedded child revisions still exist
// and belong to this specific parent.
func checkOwnedSubtableRevisions(tx *gorm.DB, next *DesignSnapshot) error {
	seen := make(map[int64]bool)
	for _, child := range next.OwnedSubtables {
		if child.EntityID <= 0 || seen[child.EntityID] || child.Design == nil || child.Design.Entity == nil {
			return errors.New("专属子表快照无效")
		}
		seen[child.EntityID] = true
		var actual model.Entity
		if err := tx.First(&actual, child.EntityID).Error; err != nil {
			return err
		}
		if actual.OwnerEntityID == nil || *actual.OwnerEntityID != next.Entity.ID {
			return ErrNoPermission
		}
		draft, err := GetDesignDraft(tx, child.EntityID)
		if err != nil {
			return err
		}
		if draft == nil || draft.Revision != child.Revision {
			return ErrVersionConflict
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		if !sameJSONValue(snapshot, child.Design) {
			return ErrVersionConflict
		}
	}
	return checkOwnedRelationTargets(tx, next.Entity.ID, next)
}

func ownedSubtableActive(snapshot *DesignSnapshot, id int64) bool {
	for _, child := range snapshot.OwnedSubtables {
		if child.EntityID != id {
			continue
		}
		for _, field := range snapshot.Fields {
			if child.FieldID == field.ID && field.Status == model.FieldStatusEnabled {
				return true
			}
		}
	}
	return false
}

func ownedSubtableName(snapshot *DesignSnapshot, id int64) string {
	for _, child := range snapshot.OwnedSubtables {
		if child.EntityID == id && child.Design != nil && child.Design.Entity != nil {
			return strings.TrimSpace(child.Design.Entity.Name)
		}
	}
	return fmt.Sprint(id)
}

func validateOwnedTarget(tx *gorm.DB, sourceID, targetID int64, relationType string) error {
	var target model.Entity
	if err := tx.Select("id", "owner_entity_id").First(&target, targetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRelationTarget
		}
		return err
	}
	if target.OwnerEntityID != nil && (*target.OwnerEntityID != sourceID || !IsMasterDetailRelationType(relationType)) {
		return errors.New("专属子表只能由所属主实体引用")
	}
	return nil
}

type ownedRecordCreateKey struct{}

func createOwnedRecordContext(tx *gorm.DB, childID int64) *gorm.DB {
	return tx.WithContext(context.WithValue(tx.Statement.Context, ownedRecordCreateKey{}, childID))
}

func allowOwnedRecordCreate(tx *gorm.DB, child *model.Entity) bool {
	if child.OwnerEntityID == nil {
		return true
	}
	id, _ := tx.Statement.Context.Value(ownedRecordCreateKey{}).(int64)
	return id == child.ID
}
