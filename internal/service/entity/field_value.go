package entity

import (
	"fmt"
	"reflect"
	"strings"

	"modelorg-api/internal/model"
)

// FieldValueEmpty reports whether a logical field value is empty according to
// the physical representation of its field type.
func FieldValueEmpty(field *model.EntityField, value any) bool {
	if field == nil {
		return AutomationValueEmpty(value)
	}
	multi := propsBool(field.PropsJSON, "multiple")
	switch field.Type {
	case "lookup":
		id, err := toInt64Safe(value)
		return err != nil || id <= 0
	case "member", "department":
		if multi {
			return collectionValueEmpty(value)
		}
		id, err := toInt64Safe(value)
		return err != nil || id <= 0
	case "datetimerange":
		if value == nil {
			return true
		}
		items, ok := anySlice(value)
		if !ok {
			return AutomationValueEmpty(value)
		}
		if len(items) == 0 {
			return true
		}
		if len(items) == 1 {
			return AutomationValueEmpty(items[0])
		}
		return AutomationValueEmpty(items[0]) && AutomationValueEmpty(items[1])
	case "location":
		location, ok := value.(map[string]any)
		if !ok {
			return value == nil
		}
		lngEmpty := locationNumberEmpty(location["lng"])
		latEmpty := locationNumberEmpty(location["lat"])
		return lngEmpty && latEmpty
	case "checkbox", "cascader", "attachment":
		return collectionValueEmpty(value)
	case "region", "dataSource":
		if multi {
			return collectionValueEmpty(value)
		}
		return AutomationValueEmpty(value)
	default:
		return AutomationValueEmpty(value)
	}
}

// RecordFieldValueEmpty reads the physical or normalized representation from a
// record map and applies the same field-type empty semantics everywhere.
func RecordFieldValueEmpty(record map[string]any, field *model.EntityField) bool {
	if field == nil {
		return true
	}
	switch field.Type {
	case "lookup":
		if value, exists := record[field.Field+"_id"]; exists {
			return FieldValueEmpty(field, value)
		}
	case "datetimerange":
		if _, exists := record[field.Field]; !exists {
			startEmpty := AutomationValueEmpty(record[field.Field+"_start"])
			endEmpty := AutomationValueEmpty(record[field.Field+"_end"])
			return startEmpty && endEmpty
		}
	case "location":
		if _, exists := record[field.Field]; !exists {
			location := map[string]any{
				"lng": record[field.Field+"_lng"],
				"lat": record[field.Field+"_lat"],
			}
			return FieldValueEmpty(field, location)
		}
	}
	return FieldValueEmpty(field, record[field.Field])
}

func collectionValueEmpty(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		trimmed := strings.TrimSpace(text)
		return trimmed == "" || trimmed == "{}" || trimmed == "[]"
	}
	typed := reflect.ValueOf(value)
	switch typed.Kind() {
	case reflect.Array, reflect.Slice, reflect.Map:
		return typed.Len() == 0
	default:
		return AutomationValueEmpty(value)
	}
}

func anySlice(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []string:
		items := make([]any, len(typed))
		for index := range typed {
			items[index] = typed[index]
		}
		return items, true
	case []int64:
		items := make([]any, len(typed))
		for index := range typed {
			items[index] = typed[index]
		}
		return items, true
	default:
		return nil, false
	}
}

func locationNumberEmpty(value any) bool {
	if value == nil {
		return true
	}
	number, err := toFloat(value)
	if err != nil {
		return strings.TrimSpace(fmt.Sprint(value)) == ""
	}
	return number == 0
}
