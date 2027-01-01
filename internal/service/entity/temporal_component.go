package entity

import (
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
)

func managedTemporal(field model.EntityField) bool {
	switch field.Type {
	case "date", "time", "datetime", "datetimerange":
		return field.PropsJSON["designer_component"] == field.Type
	}
	return false
}

func temporalDateAnchor(field model.EntityField, raw time.Time) string {
	switch field.PropsJSON["date_precision"] {
	case "year":
		return raw.Format("2006") + "-01-01"
	case "month":
		return raw.Format("2006-01") + "-01"
	default:
		return raw.Format("2006-01-02")
	}
}

func parseManagedDate(value any) (time.Time, bool) {
	if t, ok := value.(time.Time); ok {
		return t.In(apptime.Location), !t.IsZero()
	}
	raw := strings.TrimSpace(toStr(value))
	for _, layout := range []string{"2006-01-02", "2006-01", "2006", "2006/01/02", "2006年01月02日", "2006年01月", "2006年"} {
		if parsed, err := time.ParseInLocation(layout, raw, apptime.Location); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func parseManagedTime(value any, kind string) (time.Time, bool) {
	if kind == "date" {
		return parseManagedDate(value)
	}
	if t, ok := value.(time.Time); ok {
		return t.In(apptime.Location), !t.IsZero()
	}
	raw := strings.TrimSpace(toStr(value))
	if kind == "time" {
		for _, layout := range []string{"15:04:05", "15:04"} {
			if parsed, err := time.ParseInLocation(layout, raw, apptime.Location); err == nil {
				return parsed, true
			}
		}
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04", "2006-01-02 15:04", "2006年01月02日 15:04", "2006年01月02日 15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, raw, apptime.Location); err == nil {
			return parsed.In(apptime.Location), true
		}
	}
	return time.Time{}, false
}

func normalizeManagedTemporal(field model.EntityField, value any) (any, error) {
	if !managedTemporal(field) || isEmpty(value) {
		return value, nil
	}
	if field.Type == "datetimerange" {
		items, ok := toAnySlice(value)
		if !ok || len(items) != 2 {
			return nil, fieldValidationError(field.Label, "日期时间范围必须成对填写")
		}
		kind := "datetime"
		if field.PropsJSON["range_mode"] == "date" {
			kind = "date"
		}
		start, startOK := parseManagedTime(items[0], kind)
		end, endOK := parseManagedTime(items[1], kind)
		if !startOK || !endOK || end.Before(start) {
			return nil, fieldValidationError(field.Label, "日期时间范围不合法")
		}
		return []any{start, end}, nil
	}
	parsed, ok := parseManagedTime(value, field.Type)
	if !ok {
		return nil, fieldValidationError(field.Label, "日期时间格式不合法")
	}
	switch field.Type {
	case "date":
		return temporalDateAnchor(field, parsed), nil
	case "time":
		return parsed.Format("15:04:05"), nil
	default:
		return parsed, nil
	}
}

// NormalizeTemporalValue exposes the same precision and Beijing-time conversion
// to import/export without changing legacy fields.
func NormalizeTemporalValue(field model.EntityField, value any) (any, error) {
	return normalizeManagedTemporal(field, value)
}

// FormatTemporalValue formats new temporal fields without exposing artificial
// storage anchors for month/year or date-only ranges.
func FormatTemporalValue(field model.EntityField, value any) (string, bool) {
	if !managedTemporal(field) || isEmpty(value) {
		return "", false
	}
	if field.Type == "datetimerange" {
		items, ok := toAnySlice(value)
		if !ok || len(items) != 2 {
			return "", true
		}
		kind, format := "datetime", "2006-01-02 15:04:05"
		if field.PropsJSON["range_mode"] == "date" {
			kind, format = "date", "2006-01-02"
		}
		start, startOK := parseManagedTime(items[0], kind)
		end, endOK := parseManagedTime(items[1], kind)
		if !startOK || !endOK {
			return "", true
		}
		return start.Format(format) + " ~ " + end.Format(format), true
	}
	t, ok := parseManagedTime(value, field.Type)
	if !ok {
		return toStr(value), true
	}
	switch field.Type {
	case "date":
		switch field.PropsJSON["date_precision"] {
		case "month":
			return t.Format("2006-01"), true
		case "year":
			return t.Format("2006"), true
		}
		switch field.PropsJSON["date_format"] {
		case "slash":
			return t.Format("2006/01/02"), true
		case "chinese":
			return t.Format("2006年01月02日"), true
		}
		return t.Format("2006-01-02"), true
	case "time":
		if field.PropsJSON["show_seconds"] == true {
			return t.Format("15:04:05"), true
		}
		return t.Format("15:04"), true
	default:
		format := "2006-01-02 15:04"
		if field.PropsJSON["date_format"] == "chinese" {
			format = "2006年01月02日 15:04"
		}
		if field.PropsJSON["show_seconds"] == true {
			format += ":05"
		}
		return t.Format(format), true
	}
}

func validateTemporalBounds(fields []model.EntityField, values map[string]any, now time.Time) error {
	for _, field := range fields {
		if !managedTemporal(field) || field.Status != model.FieldStatusEnabled || isEmpty(values[field.Field]) {
			continue
		}
		kind := field.Type
		samples := []any{values[field.Field]}
		if kind == "datetimerange" {
			kind = "datetime"
			if field.PropsJSON["range_mode"] == "date" {
				kind = "date"
			}
			samples, _ = toAnySlice(values[field.Field])
		}
		for _, boundary := range []string{"temporal_min", "temporal_max"} {
			raw := field.ValidateJSON[boundary]
			if raw == nil {
				continue
			}
			rule, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%w：%s 日期范围配置无效", ErrValidateFailed, field.Label)
			}
			var bound any
			switch rule["kind"] {
			case "current":
				switch kind {
				case "date":
					bound = now.In(apptime.Location).Format("2006-01-02")
				case "time":
					bound = now.In(apptime.Location).Format("15:04:05")
				default:
					bound = now
				}
			case "field":
				code, _ := rule["value"].(string)
				bound = values[code]
				if isEmpty(bound) {
					continue
				}
			case "fixed":
				bound = rule["value"]
			default:
				continue
			}
			limit, ok := parseManagedTime(bound, kind)
			if !ok {
				return fieldValidationError(field.Label, "日期时间上下界无效")
			}
			for _, sample := range samples {
				t, ok := parseManagedTime(sample, kind)
				if !ok {
					return fieldValidationError(field.Label, "日期时间格式不合法")
				}
				if boundary == "temporal_min" && t.Before(limit) || boundary == "temporal_max" && t.After(limit) {
					return fieldValidationError(field.Label, "超出允许的日期时间范围")
				}
			}
		}
	}
	return nil
}

// validateManagedComponentDefinition rejects malformed field configuration before publication.
func validateManagedComponentDefinition(field model.EntityField, fields map[string]model.EntityField) error {
	if managedTemporal(field) {
		kind := field.Type
		if kind == "datetimerange" {
			kind = "datetime"
			if field.PropsJSON["range_mode"] == "date" {
				kind = "date"
			}
		}
		for _, side := range []string{"temporal_min", "temporal_max"} {
			raw := field.ValidateJSON[side]
			if raw == nil {
				continue
			}
			rule, ok := raw.(map[string]any)
			if !ok {
				return fieldValidationError(field.Label, "日期时间范围配置无效")
			}
			switch rule["kind"] {
			case "current":
			case "fixed":
				if _, ok := parseManagedTime(rule["value"], kind); !ok {
					return fieldValidationError(field.Label, "固定日期时间限制不合法")
				}
			case "field":
				code, _ := rule["value"].(string)
				other, exists := fields[code]
				if !exists || other.ID == field.ID || other.Status != model.FieldStatusEnabled || other.Type != kind {
					return fieldValidationError(field.Label, "日期时间限制引用字段无效")
				}
			default:
				return fieldValidationError(field.Label, "日期时间限制类型无效")
			}
		}
	}
	if managedOrganization(field) {
		switch field.PropsJSON["org_scope"] {
		case nil, "", "all", "own_department", "department_tree":
		case "specified_departments":
			ids, err := toInt64Slice(field.PropsJSON["org_department_ids"])
			if err != nil || len(ids) == 0 {
				return fieldValidationError(field.Label, "请选择指定部门")
			}
		case "specified_members":
			ids, err := toInt64Slice(field.PropsJSON["org_member_ids"])
			if err != nil || len(ids) == 0 || field.Type != "member" {
				return fieldValidationError(field.Label, "请选择指定人员")
			}
		default:
			return fieldValidationError(field.Label, "组织选择范围无效")
		}
	}
	return nil
}
