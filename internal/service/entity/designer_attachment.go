package entity

import (
	"errors"
	"mime"
	"strings"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Bind attachments uploaded by the current user to their final record in the
// same transaction. Existing legacy fields retain their storage contract.
func bindDesignerAttachments(tx *gorm.DB, entity *model.Entity, fields []model.EntityField, recordID, uid int64, values, previous map[string]any) error {
	for _, field := range fields {
		component, _ := field.PropsJSON["designer_component"].(string)
		if field.Status != model.FieldStatusEnabled || (!isManagedRichText(field) && (field.Type != "attachment" || (component != "attachment" && component != "image"))) {
			continue
		}
		value, present := values[field.Field]
		if !present || isEmpty(value) || previous != nil && sameJSONValue(previous[field.Field], value) {
			continue
		}
		ids, err := designerAttachmentIDs(field, value)
		if err != nil {
			return fieldValidationError(field.Label, "附件格式无效")
		}
		maxCount, maxSize := 10, 20
		if component == "image" || isManagedRichText(field) {
			maxCount, maxSize = 9, 10
		}
		if count, ok := ruleInt(field.PropsJSON, "max_count"); ok && count > 0 {
			maxCount = count
		}
		if size, ok := ruleInt(field.PropsJSON, "max_size_mb"); ok && size > 0 && size <= 50 {
			maxSize = size
		}
		if len(ids) > maxCount {
			return fieldValidationError(field.Label, "附件数量超出限制")
		}
		oldIDs, _ := designerAttachmentIDs(field, previous[field.Field])
		seen := make(map[int64]bool)
		for _, id := range ids {
			if id <= 0 || seen[id] {
				return fieldValidationError(field.Label, "附件编号无效或重复")
			}
			seen[id] = true
			var attachment model.Attachment
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND is_deleted = false", id).First(&attachment).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fieldValidationError(field.Label, "附件不存在")
				}
				return err
			}
			retained := false
			for _, oldID := range oldIDs {
				if oldID == id {
					retained = true
				}
			}
			if retained {
				continue
			}
			if attachment.UploadUID != uid || attachment.RecordID != 0 || (attachment.EntityID != 0 && attachment.EntityID != entity.ID) {
				return ErrNoPermission
			}
			if attachment.Size > int64(maxSize)<<20 {
				return fieldValidationError(field.Label, "单个附件大小超出限制")
			}
			allowed := strings.Split(strings.TrimSpace(toStr(field.PropsJSON["accept"])), ",")
			if component == "image" || isManagedRichText(field) {
				allowed = []string{"image/jpeg", "image/png", "image/webp"}
			}
			if !designerAttachmentMimeAllowed(allowed, attachment.Mime) {
				return fieldValidationError(field.Label, "附件类型不在允许范围")
			}
			if err := tx.Model(&attachment).Updates(map[string]any{"entity_id": entity.ID, "record_id": recordID}).Error; err != nil {
				return err
			}
			if err := audit.Record(tx, attachment.TableName(), id, model.LogEventUpdate, "record_id", "0", toStr(recordID), uid); err != nil {
				return err
			}
		}
	}
	return nil
}

// designerAttachmentMimeAllowed matches detected content MIME. An extension
// constraint uses its known content type and never trusts the uploaded name.
func designerAttachmentMimeAllowed(allowed []string, detected string) bool {
	if len(allowed) == 0 || len(allowed) == 1 && strings.TrimSpace(allowed[0]) == "" {
		return true
	}
	detected = strings.ToLower(strings.TrimSpace(strings.SplitN(detected, ";", 2)[0]))
	for _, raw := range allowed {
		item := strings.ToLower(strings.TrimSpace(raw))
		if strings.HasPrefix(item, ".") {
			item = strings.SplitN(mime.TypeByExtension(item), ";", 2)[0]
		}
		if item != "" && (item == detected || strings.HasSuffix(item, "/*") && strings.HasPrefix(detected, strings.TrimSuffix(item, "*"))) {
			return true
		}
	}
	return false
}

// CheckAttachmentReadAccess authorizes staged files by uploader and bound
// files by the current record and readable attachment field.
func CheckAttachmentReadAccess(db *gorm.DB, attachment model.Attachment, actor system.Actor, deptID int64) error {
	if attachment.RecordID == 0 || attachment.EntityID == 0 {
		if actor.IsSuper || attachment.UploadUID == actor.UID {
			return nil
		}
		return ErrNoPermission
	}
	detail, err := GetEntity(db, attachment.EntityID)
	if err != nil {
		return err
	}
	direct := system.CheckRuntimeEntityAccess(db, actor, attachment.EntityID)
	if direct != nil && !errors.Is(direct, system.ErrRuntimeForbidden) {
		return direct
	}
	row, err := GetRecord(db, detail.Entity, detail.Fields, detail.Relations, attachment.RecordID, actor.UID, deptID, actor.IsSuper)
	if err != nil {
		return err
	}
	if direct != nil {
		parentID, _ := toInt64Safe(row["master_id"])
		if parentID <= 0 {
			return ErrNoPermission
		}
		var relations []model.EntityRelation
		if err := db.Where("target_entity_id = ? AND type IN ?", attachment.EntityID, MasterDetailRelationTypes()).Find(&relations).Error; err != nil {
			return err
		}
		authorized := false
		for _, relation := range relations {
			if err := system.CheckRuntimeEntityAccess(db, actor, relation.EntityID); err != nil {
				if errors.Is(err, system.ErrRuntimeForbidden) {
					continue
				}
				return err
			}
			parent, err := GetEntity(db, relation.EntityID)
			if err != nil {
				return err
			}
			if _, err := GetRecord(db, parent.Entity, parent.Fields, parent.Relations, parentID, actor.UID, deptID, actor.IsSuper); err != nil {
				if errors.Is(err, ErrRecordNotFound) || errors.Is(err, ErrNoPermission) {
					continue
				}
				return err
			}
			policy, err := LoadRuntimeFieldPolicy(db, parent.Entity, parent.Fields, actor.UID, actor.IsSuper)
			if err != nil {
				return err
			}
			for _, field := range parent.Fields {
				if field.ID == relation.FieldID && field.Status == model.FieldStatusEnabled && policy.CanRead(field.Field) {
					authorized = true
				}
			}
		}
		if !authorized {
			return ErrNoPermission
		}
	}
	if RecordReferencesAttachment(detail.Fields, row, attachment.ID) {
		return nil
	}
	return ErrNoPermission
}

// RecordReferencesAttachment checks only the fields and values already
// authorized by the caller, including private rich-text image references.
func RecordReferencesAttachment(fields []model.EntityField, row map[string]any, attachmentID int64) bool {
	for _, field := range fields {
		if (field.Type != "attachment" && !isManagedRichText(field)) || field.Status != model.FieldStatusEnabled {
			continue
		}
		ids, _ := designerAttachmentIDs(field, row[field.Field])
		for _, id := range ids {
			if id == attachmentID {
				return true
			}
		}
	}
	return false
}
