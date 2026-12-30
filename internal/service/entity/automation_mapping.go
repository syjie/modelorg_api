package entity

import (
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/model"
)

// AutomationIdentity 是自动化或流程节点执行时使用的受限身份。
type AutomationIdentity struct {
	UID     int64
	DeptID  int64
	IsSuper bool
}

// PlannedMapping 是单个字段映射的解析结果，用于只读试运行与执行前预览。
type PlannedMapping struct {
	Target      string `json:"target"`
	Source      string `json:"source"`
	SourceKind  string `json:"source_kind"`
	SourceField string `json:"source_field,omitempty"`
	SourceName  string `json:"source_name,omitempty"`
	Value       any    `json:"value,omitempty"`
	Present     bool   `json:"present"`
	Missing     string `json:"missing"`
	Redacted    bool   `json:"redacted,omitempty"`
}

// ResolveAutomationMappings 按映射配置从记录行与执行身份解析目标值。
// 缺值策略 skip / default / error 由映射配置决定；来源字段本身不会被改写。
func ResolveAutomationMappings(
	config AutomationActionConfig,
	row map[string]any,
	identity AutomationIdentity,
) (map[string]any, []PlannedMapping, error) {
	return ResolveAutomationMappingsForFields(config, row, identity, nil)
}

// ResolveAutomationMappingsForFields applies field-type physical empty
// semantics to source values when the source field definitions are available.
func ResolveAutomationMappingsForFields(
	config AutomationActionConfig,
	row map[string]any,
	identity AutomationIdentity,
	fields []model.EntityField,
) (map[string]any, []PlannedMapping, error) {
	fieldByCode := make(map[string]model.EntityField, len(fields))
	for _, field := range fields {
		fieldByCode[field.Field] = field
	}
	values := make(map[string]any, len(config.Mapping))
	planned := make([]PlannedMapping, 0, len(config.Mapping))
	for _, mapping := range config.Mapping {
		label := AutomationSourceLabel(mapping.Source)
		value, present := automationSourceValue(
			mapping.Source, row, identity, fieldByCode,
		)
		item := PlannedMapping{
			Target:      mapping.Target,
			Source:      label,
			SourceKind:  mapping.Source.Kind,
			SourceField: mapping.Source.Field,
			SourceName:  mapping.Source.Name,
			Missing:     mapping.Missing,
		}
		if !present {
			switch mapping.Missing {
			case "default":
				value = mapping.Default
				present = true
			case "skip":
				planned = append(planned, item)
				continue
			default:
				return nil, planned, fmt.Errorf("映射目标 %s 的来源 %s 缺值", mapping.Target, label)
			}
		}
		values[mapping.Target] = value
		item.Value = value
		item.Present = present
		planned = append(planned, item)
	}
	return values, planned, nil
}

// AutomationSourceLabel 返回映射来源的可读标签。
func AutomationSourceLabel(source AutomationActionSource) string {
	switch source.Kind {
	case "field":
		return "field:" + source.Field
	case "system":
		return "system:" + source.Name
	case "literal":
		return "literal"
	}
	return source.Kind
}

func automationSourceValue(
	source AutomationActionSource,
	row map[string]any,
	identity AutomationIdentity,
	fieldByCode map[string]model.EntityField,
) (any, bool) {
	switch source.Kind {
	case "field":
		value, exists := row[source.Field]
		if !exists {
			if lookup, lookupExists := row[source.Field+"_id"]; lookupExists {
				value, exists = lookup, true
			}
		}
		if !exists {
			return nil, false
		}
		if definition, defined := fieldByCode[source.Field]; defined {
			if RecordFieldValueEmpty(row, &definition) {
				return nil, false
			}
			return value, true
		}
		if AutomationValueEmpty(value) {
			return nil, false
		}
		return value, true
	case "system":
		switch source.Name {
		case "record.id":
			value, exists := row["id"]
			if !exists || AutomationValueEmpty(value) {
				return nil, false
			}
			return value, true
		case "record.title":
			value, exists := row["title"]
			if !exists || AutomationValueEmpty(value) {
				return nil, false
			}
			return value, true
		case "run_as.uid":
			if identity.UID == 0 {
				return nil, false
			}
			return identity.UID, true
		case "run_as.dept_id":
			if identity.DeptID == 0 {
				return nil, false
			}
			return identity.DeptID, true
		}
	case "literal":
		return source.Value, true
	}
	return nil, false
}

// AutomationValueEmpty 判断映射来源值是否视为缺值。
func AutomationValueEmpty(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	case time.Time:
		return typed.IsZero()
	}
	return false
}

// AutomationSampleDefaults returns the normalized values of an existing row's
// physical defaults for fields omitted from a read-only simulation sample.
func AutomationSampleDefaults(fields []model.EntityField) map[string]any {
	defaults := make(map[string]any, len(fields))
	for _, field := range fields {
		multiple := propsBool(field.PropsJSON, "multiple")
		switch field.Type {
		case "input", "select", "radio", "serial":
			defaults[field.Field] = ""
		case "region", "dataSource":
			if multiple {
				defaults[field.Field] = nil
			} else {
				defaults[field.Field] = ""
			}
		case "member", "department":
			if multiple {
				defaults[field.Field] = nil
			} else {
				defaults[field.Field] = int64(0)
			}
		case "switch":
			defaults[field.Field] = false
		case "lookup":
			defaults[field.Field] = int64(0)
			defaults[field.Field+"_id"] = int64(0)
		case "datetimerange":
			defaults[field.Field] = []any{nil, nil}
		case "location":
			defaults[field.Field] = map[string]any{"lng": float64(0), "lat": float64(0)}
		case "textarea", "richtext", "number", "date", "datetime", "time",
			"checkbox", "cascader", "attachment":
			defaults[field.Field] = nil
		}
	}
	return defaults
}
