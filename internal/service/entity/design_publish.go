package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
)

// PublishDesignDraft 复查依赖并在同一事务中应用兼容结构、设计与版本指针。
func PublishDesignDraft(db *gorm.DB, id, uid, revision int64, fingerprint string) (*model.EntityDesignDraft, error) {
	return PublishWithOwner(db, id, uid, revision, fingerprint, 0, nil)
}

// PublishWithOwner 在已锁定所属流程后复核归属，并在同一事务内执行流程发布。
func PublishWithOwner(db *gorm.DB, id, uid, revision int64, fingerprint string, ownerID int64, publishOwner func(*gorm.DB) error) (*model.EntityDesignDraft, error) {
	var saved *model.EntityDesignDraft
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockDesignDependencies(tx, id); err != nil {
			return err
		}
		var current model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, id).Error; err != nil {
			return err
		}
		plan, next, err := prepareDesignPlan(tx, id, revision)
		if err != nil {
			return err
		}
		if plan.Fingerprint != fingerprint || plan.OwnerFlowID != ownerID || (ownerID != 0 && publishOwner == nil) {
			return ErrVersionConflict
		}
		if !plan.Allowed || len(plan.Changes) == 0 {
			return ErrEntityDesignInvalid
		}
		for _, child := range plan.OwnedSubtables {
			if len(child.Plan.Changes) == 0 {
				continue
			}
			if _, err := PublishDesignDraft(managingOwnedDesign(tx, id), child.EntityID, uid, child.Plan.Revision, child.Plan.Fingerprint); err != nil {
				return err
			}
		}
		if err := applyDesignSnapshot(applyingDesignSnapshot(tx, id), uid, next); err != nil {
			return err
		}
		validation, err := ValidateEntityDesign(tx, id, nil)
		if err != nil {
			return err
		}
		if !validation.Valid {
			return designValidationError(ErrEntityDesignInvalid, validation)
		}
		live, err := currentDesignSnapshot(tx, id)
		if err != nil {
			return err
		}
		live.Entity.Status = model.EntityStatusPublished
		live.Entity.Version = current.Version + 1
		live.Edits = publishedDesignEdits(next, live)
		live.Entity.PublishedVersionID = nil
		metadata, err := designMetadata(live)
		if err != nil {
			return err
		}
		version := model.EntityDesignVersion{EntityID: id, VersionNo: live.Entity.Version, Source: "publish", CreateUID: uid, DesignJSON: metadata}
		if strings.HasPrefix(plan.Source, "restore:") {
			version.Source = plan.Source
		}
		if err := tx.Create(&version).Error; err != nil {
			return err
		}
		entityUpdate := tx.Model(&model.Entity{}).Where("id = ?", id)
		if plan.BaseVersionID == 0 {
			entityUpdate = entityUpdate.Where("published_version_id IS NULL AND status = ?", model.EntityStatusDraft)
		} else {
			entityUpdate = entityUpdate.Where("published_version_id = ?", plan.BaseVersionID)
		}
		update := entityUpdate.Updates(map[string]any{
			"status": model.EntityStatusPublished, "version": version.VersionNo, "published_version_id": version.ID, "update_uid": uid,
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrVersionConflict
		}
		saved = &model.EntityDesignDraft{EntityID: id, BaseVersionID: version.ID, Revision: revision + 1, DesignJSON: metadata, Source: "online", UpdateUID: uid, UpdateTime: time.Now()}
		result := tx.Model(&model.EntityDesignDraft{}).Where("entity_id = ? AND revision = ?", id, revision).Updates(saved)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrVersionConflict
		}
		if ownerID != 0 {
			if err := publishOwner(tx); err != nil {
				return err
			}
		}
		if plan.BaseVersionID == 0 {
			if err := audit.Record(tx, current.TableName(), id, model.LogEventUpdate, "status", "0", "1", uid); err != nil {
				return err
			}
		}
		if err := audit.Record(tx, current.TableName(), id, model.LogEventUpdate, "version", fmt.Sprint(current.Version), fmt.Sprint(version.VersionNo), uid); err != nil {
			return err
		}
		return audit.Record(tx, current.TableName(), id, model.LogEventUpdate, "published_version_id", fmt.Sprint(plan.BaseVersionID), fmt.Sprint(version.ID), uid)
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func designRelationInput(rel *model.EntityRelation) *RelationInput {
	if rel == nil {
		return nil
	}
	return &RelationInput{ID: rel.ID, TargetEntityID: rel.TargetEntityID, RelationName: rel.RelationName, InverseRelationName: rel.InverseRelationName,
		CascadeDelete: rel.CascadeDelete, FieldFiltersJSON: rel.FieldFiltersJSON, DisplayFieldsJSON: rel.DisplayFieldsJSON, TitleField: rel.TitleField, SortJSON: rel.SortJSON,
		SubtableJSON: rel.SubtableJSON, WritebackJSON: rel.WritebackJSON}
}

func publishedDesignEdits(draft, live *DesignSnapshot) map[string]designEdit {
	fields := fieldIndex(live.Fields)
	fieldIDs := make(map[int64]int64)
	for _, field := range draft.Fields {
		if stored, found := fields[field.Field]; found {
			fieldIDs[field.ID] = stored.ID
		}
	}
	keys := make(map[string]string)
	for _, layout := range draft.Layouts {
		for _, stored := range live.Layouts {
			if stored.LayoutType == layout.LayoutType {
				keys[fmt.Sprintf("layouts.%s#%d", layout.LayoutType, layout.ID)] = fmt.Sprintf("layouts.%s#%d", stored.LayoutType, stored.ID)
			}
		}
	}
	for _, acl := range draft.FieldACLs {
		if stored, found := fieldIDs[acl.FieldID]; found {
			keys[fmt.Sprintf("field_roles.%d:%d", acl.RoleID, acl.FieldID)] = fmt.Sprintf("field_roles.%d:%d", acl.RoleID, stored)
		}
	}
	for _, relation := range draft.Relations {
		if stored := relationOf(live.Relations, fieldIDs[relation.FieldID]); stored != nil {
			keys[fmt.Sprintf("relations.%d", relation.ID)] = fmt.Sprintf("relations.%d", stored.ID)
		}
	}
	result := make(map[string]designEdit, len(draft.Edits))
	for key, edit := range draft.Edits {
		if index := strings.LastIndexByte(key, '.'); index > 0 {
			if mapped, ok := keys[key[:index]]; ok {
				key = mapped + key[index:]
			}
		}
		result[key] = edit
	}
	return result
}

func applyDesignSnapshot(tx *gorm.DB, uid int64, next *DesignSnapshot) error {
	candidate := next.Entity
	id := candidate.ID
	live, err := currentDesignSnapshot(tx, id)
	if err != nil {
		return err
	}
	existing := fieldIndex(live.Fields)
	mapped := map[int64]int64{}
	for _, field := range next.Fields {
		if field.ID >= 0 || field.Status == 0 {
			continue
		}
		input := FieldInput{Field: field.Field, Type: field.Type, Label: field.Label, LabelsJSON: field.LabelsJSON, ValidateJSON: field.ValidateJSON, OptionsJSON: field.OptionsJSON,
			PropsJSON: field.PropsJSON, FormulaJSON: field.FormulaJSON, DefaultSource: field.DefaultSource, Sort: field.Sort,
			Relation: designRelationInput(relationOf(next.Relations, field.ID))}
		if input.Relation != nil {
			input.Relation.ID = 0
		}
		added, err := AddField(tx, nil, uid, id, input)
		if err != nil {
			return err
		}
		mapped[field.ID] = added.ID
	}
	for _, field := range next.Fields {
		old, ok := existing[field.Field]
		if !ok || field.Status == 0 {
			continue
		}
		relation := relationOf(next.Relations, field.ID)
		if sameJSONValue(old, field) && sameJSONValue(relation, relationOf(live.Relations, field.ID)) {
			continue
		}
		if old.IsSystem {
			return errors.New("系统字段不可修改")
		}
		if old.Status == 0 {
			if err := tx.Model(&model.EntityField{}).Where("id = ? AND entity_id = ?", old.ID, id).Update("status", 1).Error; err != nil {
				return err
			}
			if err := audit.Record(tx, old.TableName(), old.ID, model.LogEventUpdate, "status", "0", "1", uid); err != nil {
				return err
			}
		}
		if err := UpdateField(tx, nil, uid, old.ID, FieldUpdateInput{Label: field.Label, LabelsJSON: field.LabelsJSON, ValidateJSON: field.ValidateJSON, OptionsJSON: field.OptionsJSON,
			PropsJSON: field.PropsJSON, FormulaJSON: field.FormulaJSON, DefaultSource: field.DefaultSource, Sort: field.Sort, Relation: designRelationInput(relation)}); err != nil {
			return err
		}
	}
	updated, err := UpdateEntity(tx, uid, id, UpdateInput{Name: candidate.Name, TitleField: candidate.TitleField, AclMode: candidate.AclMode, AclUIDJSON: candidate.AclUIDJSON, Remark: candidate.Remark, LabelsJSON: candidate.LabelsJSON})
	if err != nil {
		return err
	}
	for _, layout := range next.Layouts {
		unchanged := false
		for _, old := range live.Layouts {
			if old.ID == layout.ID && sameJSONValue(old, layout) {
				unchanged = true
				break
			}
		}
		if unchanged {
			continue
		}
		if _, err := SaveLayout(tx, uid, id, layout.LayoutType, SaveLayoutInput{Name: layout.Name, SchemaJSON: layout.SchemaJSON, IsDefault: &layout.IsDefault}); err != nil {
			return err
		}
	}
	if (len(live.Rules) > 0 || len(next.Rules) > 0) && !sameJSONValue(live.Rules, next.Rules) {
		result, err := SaveEntityRules(tx, uid, id, SaveEntityRulesInput{ExpectedRevision: updated.DesignRevision, Rules: next.Rules})
		if err != nil {
			return err
		}
		updated.DesignRevision = result.DesignRevision
	}
	if err := applyPreparedUniqueRules(tx, uid, live, next); err != nil {
		return err
	}
	for _, field := range next.Fields {
		if field.ID > 0 && field.Status == 0 && existing[field.Field].Status == 1 {
			if err := DisableField(tx, uid, field.ID); err != nil {
				return err
			}
		}
	}
	if live.Entity.FieldAclEnabled != candidate.FieldAclEnabled || !sameJSONValue(live.Acls, next.Acls) || !sameJSONValue(live.FieldACLs, next.FieldACLs) {
		permissions := SavePermissionsInput{ExpectedRevision: updated.DesignRevision, FieldACLEnabled: candidate.FieldAclEnabled}
		for _, acl := range next.Acls {
			permissions.ACLs = append(permissions.ACLs, RolePermission{RoleID: acl.RoleID, CanView: acl.CanView, CanCreate: acl.CanCreate, CanEdit: acl.CanEdit, CanDelete: acl.CanDelete})
		}
		for _, acl := range next.FieldACLs {
			fieldID := acl.FieldID
			if fieldID < 0 {
				fieldID = mapped[fieldID]
			}
			permissions.FieldPermissions = append(permissions.FieldPermissions, FieldPermission{RoleID: acl.RoleID, FieldID: fieldID, Access: acl.Access})
		}
		if _, err := SaveEntityPermissions(tx, uid, id, permissions); err != nil {
			return err
		}
	}
	return nil
}
