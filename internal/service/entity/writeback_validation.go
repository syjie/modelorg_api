package entity

import (
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func loadWritebackTargetFields(
	db *gorm.DB,
	relations []model.EntityRelation,
) (map[int64][]model.EntityField, error) {
	targetIDs := make([]int64, 0)
	seen := make(map[int64]struct{})
	for _, relation := range relations {
		if len(relation.WritebackJSON) == 0 || relation.TargetEntityID <= 0 {
			continue
		}
		if _, exists := seen[relation.TargetEntityID]; exists {
			continue
		}
		seen[relation.TargetEntityID] = struct{}{}
		targetIDs = append(targetIDs, relation.TargetEntityID)
	}
	if len(targetIDs) == 0 {
		return nil, nil
	}
	var fields []model.EntityField
	if err := db.
		Select("id", "entity_id", "field", "label", "type", "status", "is_system", "props_json").
		Where("entity_id IN ?", targetIDs).
		Order("entity_id ASC, sort ASC, id ASC").
		Find(&fields).Error; err != nil {
		return nil, err
	}
	result := make(map[int64][]model.EntityField, len(targetIDs))
	for _, targetID := range targetIDs {
		result[targetID] = []model.EntityField{}
	}
	for _, field := range fields {
		result[field.EntityID] = append(result[field.EntityID], field)
	}
	return result, nil
}

func populateWritebackTargetFields(db *gorm.DB, detail *EntityDetail) error {
	if detail == nil {
		return nil
	}
	fields, err := loadWritebackTargetFields(db, detail.Relations)
	if err != nil {
		return err
	}
	detail.writebackTargetFields = fields
	return nil
}

func writebackFieldTypesCompatible(source, target model.EntityField) bool {
	if source.Type == target.Type {
		return true
	}
	return (target.Type == "input" || target.Type == "textarea") &&
		(source.Type == "input" || source.Type == "textarea" || source.Type == "serial")
}
