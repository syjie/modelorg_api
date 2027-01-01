package entity

import (
	"errors"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

// CheckRuntimeSchemaAccess also allows a visible subtable to load schema and
// lookup options through the published parent entity menu and field policy.
func CheckRuntimeSchemaAccess(db *gorm.DB, actor system.Actor, id int64) error {
	if err := system.CheckRuntimeEntitySchemaAccess(db, actor, id); err == nil {
		return nil
	} else if !errors.Is(err, system.ErrRuntimeForbidden) {
		return err
	}
	child, err := GetEntity(db, id)
	if err != nil {
		return err
	}
	if child.Entity.Status != model.EntityStatusPublished {
		return ErrNoPermission
	}
	var relations []model.EntityRelation
	if err := db.Where("target_entity_id = ? AND type IN ?", id, MasterDetailRelationTypes()).Find(&relations).Error; err != nil {
		return err
	}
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
		if err := CanAccessEntity(db, parent.Entity, actor.UID, actor.IsSuper, "can_view"); err != nil {
			if errors.Is(err, ErrNoPermission) {
				continue
			}
			return err
		}
		policy, err := LoadRuntimeFieldPolicy(db, parent.Entity, parent.Fields, actor.UID, actor.IsSuper)
		if err != nil {
			return err
		}
		for _, field := range parent.Fields {
			if field.ID == relation.FieldID && field.Status == model.FieldStatusEnabled && field.Type == "masterDetail" &&
				FieldValueReadable(policy, parent.Fields, field.Field) {
				return nil
			}
		}
	}
	return system.ErrRuntimeForbidden
}
