package entity

import (
	"encoding/json"
	"fmt"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

type fieldAuditChange struct {
	name     string
	oldValue string
	newValue string
	changed  bool
}

func jsonFieldAuditValue(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

// recordFieldAudit writes one audit row for every changed field-definition
// column, including nested JSON metadata, inside the caller's transaction.
func recordFieldAudit(
	tx *gorm.DB,
	event string,
	before, after *model.EntityField,
	uid int64,
) error {
	fieldID := after.ID
	if before != nil {
		fieldID = before.ID
	}
	changes, err := fieldAuditChanges(event, before, after)
	if err != nil {
		return err
	}
	for _, change := range changes {
		if err := audit.Record(
			tx, model.EntityField{}.TableName(), fieldID,
			event, change.name, change.oldValue, change.newValue, uid,
		); err != nil {
			return err
		}
	}
	return nil
}

func fieldAuditChanges(
	event string,
	before, after *model.EntityField,
) ([]fieldAuditChange, error) {
	switch event {
	case model.LogEventAdd:
		before = &model.EntityField{}
	default:
		if before == nil || after == nil {
			return nil, fmt.Errorf("字段审计缺少更新前后快照")
		}
	}
	changes := []fieldAuditChange{
		{name: "field", oldValue: before.Field, newValue: after.Field, changed: before.Field != after.Field},
		{name: "type", oldValue: before.Type, newValue: after.Type, changed: before.Type != after.Type},
		{name: "label", oldValue: before.Label, newValue: after.Label, changed: before.Label != after.Label},
		{name: "default_source", oldValue: before.DefaultSource, newValue: after.DefaultSource, changed: before.DefaultSource != after.DefaultSource},
		{name: "sort", oldValue: fmt.Sprint(before.Sort), newValue: fmt.Sprint(after.Sort), changed: before.Sort != after.Sort},
		{name: "status", oldValue: fmt.Sprint(before.Status), newValue: fmt.Sprint(after.Status), changed: before.Status != after.Status},
		{name: "validate_json", oldValue: jsonFieldAuditValue(before.ValidateJSON), newValue: jsonFieldAuditValue(after.ValidateJSON), changed: jsonFieldAuditValue(before.ValidateJSON) != jsonFieldAuditValue(after.ValidateJSON)},
		{name: "options_json", oldValue: jsonFieldAuditValue(before.OptionsJSON), newValue: jsonFieldAuditValue(after.OptionsJSON), changed: jsonFieldAuditValue(before.OptionsJSON) != jsonFieldAuditValue(after.OptionsJSON)},
		{name: "props_json", oldValue: jsonFieldAuditValue(before.PropsJSON), newValue: jsonFieldAuditValue(after.PropsJSON), changed: jsonFieldAuditValue(before.PropsJSON) != jsonFieldAuditValue(after.PropsJSON)},
		{name: "formula_json", oldValue: jsonFieldAuditValue(before.FormulaJSON), newValue: jsonFieldAuditValue(after.FormulaJSON), changed: jsonFieldAuditValue(before.FormulaJSON) != jsonFieldAuditValue(after.FormulaJSON)},
		{name: "labels_json", oldValue: jsonFieldAuditValue(before.LabelsJSON), newValue: jsonFieldAuditValue(after.LabelsJSON), changed: jsonFieldAuditValue(before.LabelsJSON) != jsonFieldAuditValue(after.LabelsJSON)},
	}
	filtered := make([]fieldAuditChange, 0, len(changes))
	for _, change := range changes {
		if event == model.LogEventUpdate && !change.changed {
			continue
		}
		if event == model.LogEventAdd {
			if change.newValue == "" || change.newValue == "null" || change.newValue == "[]" || change.newValue == "0" || change.newValue == "false" {
				if change.name != "field" && change.name != "type" && change.name != "label" {
					continue
				}
			}
		}
		filtered = append(filtered, change)
	}
	return filtered, nil
}
