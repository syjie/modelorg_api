package entity

import (
	"context"
	"fmt"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type deferredSerialKey struct{}

// WithDeferredSerials reserves generated numbers until a managed workflow
// draft is submitted for the first time.
func WithDeferredSerials(db *gorm.DB) *gorm.DB {
	return db.WithContext(context.WithValue(db.Statement.Context, deferredSerialKey{}, true))
}

func deferSerials(db *gorm.DB) bool {
	deferred, _ := db.Statement.Context.Value(deferredSerialKey{}).(bool)
	return deferred
}

// FinalizeDeferredSerials allocates only missing numbers, in the current flow
// submission transaction, for the master record and its linked detail rows.
func FinalizeDeferredSerials(tx *gorm.DB, detail *EntityDetail, recordID, uid, deptID int64, super bool) error {
	if err := finalizeRecordSerials(tx, detail.Entity, detail.Fields, recordID, uid, deptID, super); err != nil {
		return err
	}
	for _, relation := range detail.Relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		child, err := GetEntity(tx, relation.TargetEntityID)
		if err != nil {
			return err
		}
		var ids []int64
		if err := recordScope(tx, child.Entity, uid, deptID, super).Table(EntityTableName(child.Entity.APIName)).
			Where("master_id = ? AND is_deleted = 0", recordID).Order("id asc").Pluck("id", &ids).Error; err != nil {
			return err
		}
		for _, childID := range ids {
			if err := finalizeRecordSerials(tx, child.Entity, child.Fields, childID, uid, deptID, super); err != nil {
				return err
			}
		}
	}
	return nil
}

func finalizeRecordSerials(tx *gorm.DB, entity *model.Entity, fields []model.EntityField, id, uid, deptID int64, super bool) error {
	var serialFields []model.EntityField
	for _, field := range fields {
		if field.Type == "serial" && field.Status == model.FieldStatusEnabled {
			serialFields = append(serialFields, field)
		}
	}
	if len(serialFields) == 0 {
		return nil
	}
	if err := CanAccessEntity(tx, entity, uid, super, "can_view"); err != nil {
		return err
	}
	table := EntityTableName(entity.APIName)
	var row map[string]any
	if err := recordScope(tx, entity, uid, deptID, super).Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND is_deleted = 0", id).Find(&row).Error; err != nil {
		return err
	}
	if len(row) == 0 {
		return ErrRecordNotFound
	}
	updates := map[string]any{}
	for _, field := range serialFields {
		if !isEmpty(row[field.Field]) {
			continue
		}
		number, err := NextSerial(tx, entity.ID, field.Field, field.PropsJSON)
		if err != nil {
			return err
		}
		updates[field.Field] = number
		if entity.TitleField == field.Field {
			updates["title"] = number
			if err := audit.Record(tx, table, id, model.LogEventUpdate, "title", toStr(row["title"]), number, uid); err != nil {
				return err
			}
		}
		if err := audit.Record(tx, table, id, model.LogEventUpdate, field.Field, "", fmt.Sprint(number), uid); err != nil {
			return err
		}
	}
	if len(updates) == 0 {
		return nil
	}
	updates["update_uid"], updates["update_time"] = uid, apptime.FromDB(tx)
	return tx.Table(table).Where("id = ? AND is_deleted = 0", id).Updates(updates).Error
}

// IsProvisionalWorkflowRecord reports whether a managed workflow record is
// being saved as a business draft instead of formally submitted.
func IsProvisionalWorkflowRecord(db *gorm.DB) bool { return deferSerials(db) }
