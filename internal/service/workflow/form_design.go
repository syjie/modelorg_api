package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

var formFieldNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

var systemFlowFields = map[string]bool{
	"title":          true,
	"submitter":      true,
	"submitter_dept": true,
	"submitter_post": true,
}

// FormFieldSpec 表单字段展平后的规格。
type FormFieldSpec struct {
	Field            string
	Title            string
	DesignType       string
	EntityType       string
	Props            map[string]any
	Options          []map[string]any
	Validate         map[string]any
	DefaultSource    string
	DefaultSourceSet bool
	Sort             int
	Relation         *entity.RelationInput
	LookupFields     []model.EntityField
	Sync             bool
}

type formFieldTypeInfo struct {
	designType string
	entityType string
	dataField  bool
	format     string
}

func resolveFormFieldType(rule map[string]any) formFieldTypeInfo {
	props, _ := asMap(rule["props"])
	raw := firstString(props, "formFieldType")
	if raw == "" {
		raw, _ = stringOf(rule["type"])
	}
	if raw == "" {
		raw = "input"
	}
	propType, _ := stringOf(props["type"])
	switch raw {
	case "input", "text":
		return formFieldTypeInfo{designType: "input", entityType: "input", dataField: true}
	case "email":
		return formFieldTypeInfo{designType: "email", entityType: "input", dataField: true, format: "email"}
	case "phone", "mobile", "telephone":
		if raw == "mobile" {
			raw = "phone"
		}
		return formFieldTypeInfo{designType: raw, entityType: "input", dataField: true, format: "phone"}
	case "textarea":
		return formFieldTypeInfo{designType: "textarea", entityType: "textarea", dataField: true}
	case "richtext", "richText", "rich_text":
		return formFieldTypeInfo{designType: "richtext", entityType: "richtext", dataField: true}
	case "number", "inputNumber", "input_number":
		return formFieldTypeInfo{designType: "number", entityType: "number", dataField: true}
	case "select", "elSelect":
		return formFieldTypeInfo{designType: "select", entityType: "select", dataField: true}
	case "radio", "elRadioGroup":
		return formFieldTypeInfo{designType: "radio", entityType: "radio", dataField: true}
	case "checkbox", "elCheckboxGroup":
		return formFieldTypeInfo{designType: "checkbox", entityType: "checkbox", dataField: true}
	case "imageRadio", "image_radio":
		return formFieldTypeInfo{designType: "imageRadio", entityType: "radio", dataField: true}
	case "imageCheckbox", "image_checkbox":
		return formFieldTypeInfo{designType: "imageCheckbox", entityType: "checkbox", dataField: true}
	case "cascader", "cascade":
		return formFieldTypeInfo{designType: "cascader", entityType: "cascader", dataField: true}
	case "switch", "elSwitch":
		return formFieldTypeInfo{designType: "switch", entityType: "switch", dataField: true}
	case "date", "datePicker", "elDatePicker":
		if propType == "datetimerange" {
			return formFieldTypeInfo{designType: "datetimerange", entityType: "datetimerange", dataField: true}
		}
		if propType == "datetime" {
			return formFieldTypeInfo{designType: "datetime", entityType: "datetime", dataField: true}
		}
		return formFieldTypeInfo{designType: "date", entityType: "date", dataField: true}
	case "datetime", "dateTimePicker", "datetimerange":
		if raw == "datetimerange" || propType == "datetimerange" {
			return formFieldTypeInfo{designType: "datetimerange", entityType: "datetimerange", dataField: true}
		}
		return formFieldTypeInfo{designType: "datetime", entityType: "datetime", dataField: true}
	case "time", "timePicker":
		return formFieldTypeInfo{designType: "time", entityType: "time", dataField: true}
	case "rate":
		return formFieldTypeInfo{designType: "rate", entityType: "number", dataField: true}
	case "scan":
		return formFieldTypeInfo{designType: "scan", entityType: "input", dataField: true}
	case "stat":
		return formFieldTypeInfo{designType: "stat", entityType: "number", dataField: true}
	case "calculate", "formula":
		return formFieldTypeInfo{designType: "calculate", entityType: "number", dataField: true}
	case "member":
		return formFieldTypeInfo{designType: "member", entityType: "member", dataField: true}
	case "department":
		return formFieldTypeInfo{designType: "department", entityType: "department", dataField: true}
	case "dataSource":
		return formFieldTypeInfo{designType: "dataSource", entityType: "dataSource", dataField: true}
	case "region":
		return formFieldTypeInfo{designType: "region", entityType: "region", dataField: true}
	case "location":
		return formFieldTypeInfo{designType: "location", entityType: "location", dataField: true}
	case "serial":
		return formFieldTypeInfo{designType: "serial", entityType: "serial", dataField: true}
	case "attachment", "upload", "file":
		return formFieldTypeInfo{designType: "attachment", entityType: "attachment", dataField: true}
	case "signature":
		if props["signature_mode"] == "handwritten" {
			return formFieldTypeInfo{designType: "signature", entityType: "signature", dataField: true}
		}
		return formFieldTypeInfo{designType: "signature", entityType: "attachment", dataField: true}
	case "electronicSignature", "electronic_signature":
		return formFieldTypeInfo{designType: "electronicSignature", entityType: "attachment", dataField: true}
	case "lookup":
		return formFieldTypeInfo{designType: "lookup", entityType: "lookup", dataField: true}
	case "formLink":
		return formFieldTypeInfo{designType: "formLink", entityType: "lookup", dataField: true}
	case "masterDetail", "master_detail":
		return formFieldTypeInfo{designType: "masterDetail", entityType: "masterDetail", dataField: true}
	case "subform":
		return formFieldTypeInfo{designType: "subform", entityType: "masterDetail", dataField: true}
	case "divider":
		return formFieldTypeInfo{designType: "divider", dataField: false}
	case "desc":
		return formFieldTypeInfo{designType: "desc", dataField: false}
	default:
		return formFieldTypeInfo{designType: raw, dataField: false}
	}
}

func normalizeFormOptions(v any) []map[string]any {
	items, ok := asSlice(v)
	if !ok {
		if raw, ok := v.([]map[string]any); ok {
			items = make([]any, len(raw))
			for i := range raw {
				items[i] = raw[i]
			}
		} else {
			return []map[string]any{}
		}
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		switch x := item.(type) {
		case map[string]any:
			label := firstString(x, "label", "name", "value", "key")
			value := firstNonNil(x["value"], x["key"], x["id"], label)
			if label == "" {
				label = fmt.Sprintf("%v", value)
			}
			normalized := map[string]any{"label": label, "value": value}
			for k, v := range x {
				if k == "label" || k == "value" {
					continue
				}
				normalized[k] = cloneJSONValue(v)
			}
			out = append(out, normalized)
		case string:
			out = append(out, map[string]any{"label": x, "value": x})
		default:
			if x != nil {
				s := fmt.Sprintf("%v", x)
				out = append(out, map[string]any{"label": s, "value": s})
			}
		}
	}
	return out
}

func normalizeValidateRules(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := asMap(v); ok {
		out := make(map[string]any, len(m))
		for k, vv := range m {
			out[k] = cloneJSONValue(vv)
		}
		return out
	}
	items, ok := asSlice(v)
	if !ok {
		return nil
	}
	out := make(map[string]any)
	for _, item := range items {
		rule, ok := asMap(item)
		if !ok {
			continue
		}
		for key, value := range rule {
			if key == "message" {
				if _, hasTip := out["custom_tip"]; !hasTip {
					if text, ok := stringOf(value); ok && strings.TrimSpace(text) != "" {
						out["custom_tip"] = true
						out["custom_tip_text"] = strings.TrimSpace(text)
					}
				}
				continue
			}
			if key == "required" || key == "require" {
				if required, ok := boolOf(value); ok && required {
					out["required"] = true
				}
				continue
			}
			if _, exists := out[key]; !exists {
				out[key] = cloneJSONValue(value)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func firstPresent(values map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, exists := values[key]; exists {
			return value, true
		}
	}
	return nil, false
}

func isEmptyJSONValue(value any) bool {
	switch x := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	case []int64:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}

func resolveFormFixedDefault(props, rule map[string]any) (any, bool) {
	for _, key := range []string{"customDefaultValue", "default_value", "defaultValue"} {
		if value, exists := props[key]; exists && value != nil {
			return cloneJSONValue(value), true
		}
	}
	if value, exists := rule["value"]; exists && !isEmptyJSONValue(value) {
		return cloneJSONValue(value), true
	}
	return nil, false
}

func rawFormDefaultSource(props, rule map[string]any) (string, bool) {
	hasEmpty := false
	for _, source := range []map[string]any{props, rule} {
		for _, key := range []string{"defaultValueSource", "default_source"} {
			if value, exists := source[key]; exists {
				if text, ok := stringOf(value); ok {
					if text != "" {
						return text, true
					}
					hasEmpty = true
				}
			}
		}
	}
	return "", hasEmpty
}

func validateMapToRules(validate map[string]any) []any {
	if len(validate) == 0 {
		return []any{}
	}
	rule := make(map[string]any, len(validate)+1)
	for k, v := range validate {
		if k == "min_length" || k == "max_length" {
			continue
		}
		rule[k] = cloneJSONValue(v)
	}
	if minLen, ok := validate["min_length"]; ok {
		rule["min"] = cloneJSONValue(minLen)
	}
	if maxLen, ok := validate["max_length"]; ok {
		rule["max"] = cloneJSONValue(maxLen)
	}
	return []any{rule}
}

// normalizeFormJSON 归一化 form_json（兼容字符串/数组/对象），递归处理 children 并校验字段唯一。
func normalizeFormJSON(raw any) (map[string]any, error) {
	if raw == nil {
		return map[string]any{"rule": []any{}, "options": map[string]any{}}, nil
	}
	if x, ok := raw.(JSONMap); ok {
		raw = map[string]any(x)
	}
	if x, ok := raw.(model.JSONObject); ok {
		raw = map[string]any(x)
	}
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return map[string]any{"rule": []any{}, "options": map[string]any{}}, nil
		}
		var decoded any
		if err := jsoncodec.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, fmt.Errorf("%w：form_json 不是合法 JSON", ErrFormJSONInvalid)
		}
		raw = decoded
	}
	var ruleRaw any
	options := map[string]any{}
	designer := map[string]any{}
	switch x := raw.(type) {
	case []any:
		ruleRaw = x
	case []map[string]any:
		ruleRaw = x
	case model.JSONArray:
		ruleRaw = []map[string]any(x)
	case map[string]any:
		ruleRaw = firstNonNil(x["rule"], x["fields"])
		if opts, ok := asMap(x["options"]); ok {
			options = cloneJSONValue(opts).(map[string]any)
		}
		if d, ok := asMap(x["designer"]); ok {
			if cloned, cloneOK := cloneJSONValue(d).(map[string]any); cloneOK {
				designer = cloned
			}
		}
	default:
		return nil, fmt.Errorf("%w：form_json 必须是对象或数组", ErrFormJSONInvalid)
	}
	items, ok := asSlice(ruleRaw)
	if !ok {
		if ruleRaw == nil {
			items = []any{}
		} else {
			return nil, fmt.Errorf("%w：rule 必须是数组", ErrFormJSONInvalid)
		}
	}
	seen := make(map[string]struct{})
	rules, err := normalizeFormRuleList(items, "", seen)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"rule": rules, "options": options}
	if len(designer) > 0 {
		if layout, exists := designer["layout"]; exists && layout != nil {
			layoutMap, isMap := asMap(layout)
			_, hasVersion := layoutMap["version"]
			_, hasNodes := layoutMap["nodes"]
			if isMap && (hasVersion || hasNodes) {
				normalizedLayout, err := normalizeFormContainerLayout(layout, rules)
				if err != nil {
					return nil, fmt.Errorf("%w：%v", ErrFormJSONInvalid, err)
				}
				designer["layout"] = normalizedLayout
			}
		}
		result["designer"] = designer
	}
	return result, nil
}

func normalizeFormRuleList(items []any, parent string, seen map[string]struct{}) ([]any, error) {
	out := make([]any, 0, len(items))
	for index, item := range items {
		rule, ok := asMap(item)
		if !ok {
			return nil, fmt.Errorf("%w：第 %d 个表单项不是对象", ErrFormJSONInvalid, index+1)
		}
		normalized, err := normalizeFormRule(rule, parent, index, seen)
		if err != nil {
			return nil, err
		}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizeFormRule(rule map[string]any, parent string, index int, seen map[string]struct{}) (map[string]any, error) {
	out := cloneJSONValue(rule).(map[string]any)
	info := resolveFormFieldType(out)
	field := firstString(out, "field", "name")
	if field == "" {
		if props, ok := asMap(out["props"]); ok {
			field = firstString(props, "field", "fieldKey")
		}
	}
	if info.dataField {
		if field == "" {
			return nil, fmt.Errorf("%w：第 %d 个字段缺少 field", ErrFormJSONInvalid, index+1)
		}
		if !formFieldNameRE.MatchString(field) {
			return nil, fmt.Errorf("%w：字段 %s 不合法（小写字母开头，仅小写字母/数字/下划线，2-64 位）", ErrFormJSONInvalid, field)
		}
		if _, exists := seen[field]; exists {
			return nil, fmt.Errorf("%w：字段 %s 重复", ErrFormJSONInvalid, field)
		}
		seen[field] = struct{}{}
	}
	title := firstString(out, "title", "label")
	if title == "" {
		if props, ok := asMap(out["props"]); ok {
			title = firstString(props, "label")
		}
	}
	if title == "" {
		title = field
	}
	out["title"] = title
	if field != "" {
		out["field"] = field
	}

	props, _ := asMap(out["props"])
	if props == nil {
		props = map[string]any{}
	} else {
		props = cloneJSONValue(props).(map[string]any)
	}
	if info.designType != "" {
		props["formFieldType"] = info.designType
	}
	options := normalizeFormOptions(firstNonNil(props["options"], out["options"]))
	if len(options) > 0 {
		props["options"] = options
		out["options"] = options
	}
	out["props"] = props

	if rawValidate, exists := out["validate"]; exists && rawValidate != nil {
		if text, ok := rawValidate.(string); ok {
			var decoded any
			if err := jsoncodec.Unmarshal([]byte(strings.TrimSpace(text)), &decoded); err == nil {
				out["validate"] = decoded
			}
		}
	} else {
		out["validate"] = []any{}
	}
	if info.format != "" {
		switch validate := out["validate"].(type) {
		case map[string]any:
			if existing, _ := stringOf(validate["format"]); existing == "" {
				validate["format"] = info.format
			}
		case []any:
			hasFormat := false
			for _, item := range validate {
				if rule, ok := asMap(item); ok {
					if existing, _ := stringOf(rule["format"]); existing != "" {
						hasFormat = true
						break
					}
				}
			}
			if !hasFormat {
				out["validate"] = append(validate, map[string]any{"format": info.format})
			}
		default:
			out["validate"] = []any{map[string]any{"format": info.format}}
		}
	}

	if rawChildren, exists := rule["children"]; exists && rawChildren != nil {
		children, ok := asSlice(rawChildren)
		if !ok {
			return nil, fmt.Errorf("%w：字段 %s 的 children 必须是数组", ErrFormJSONInvalid, field)
		}
		normalizedChildren, err := normalizeFormRuleList(children, field, seen)
		if err != nil {
			return nil, err
		}
		out["children"] = normalizedChildren
	}
	return out, nil
}

func collectFormFields(raw any) ([]FormFieldSpec, map[string]bool, error) {
	normalized, err := normalizeFormJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	rules, _ := asSlice(normalized["rule"])
	specs := make([]FormFieldSpec, 0)
	names := make(map[string]bool)
	sort := 0
	var walk func(items []any, syncAllowed bool) error
	walk = func(items []any, syncAllowed bool) error {
		for _, item := range items {
			rule, ok := asMap(item)
			if !ok {
				continue
			}
			info := resolveFormFieldType(rule)
			field := firstString(rule, "field", "name")
			if field == "" {
				if props, ok := asMap(rule["props"]); ok {
					field = firstString(props, "field", "fieldKey")
				}
			}
			if field != "" {
				names[field] = true
			}
			if info.dataField && field != "" {
				sort++
				props, _ := asMap(rule["props"])
				if props == nil {
					props = map[string]any{}
				} else {
					props = cloneJSONValue(props).(map[string]any)
				}
				options := normalizeFormOptions(firstNonNil(props["options"], rule["options"]))
				validate := normalizeValidateRules(rule["validate"])
				if info.format != "" {
					if validate == nil {
						validate = map[string]any{}
					}
					if existing, _ := stringOf(validate["format"]); existing == "" {
						validate["format"] = info.format
					}
				}
				rawDefaultSource, hasRawDefaultSource := rawFormDefaultSource(props, rule)
				defaultSource := ""
				if hasRawDefaultSource {
					var sourceOK bool
					defaultSource, sourceOK = entity.NormalizeDefaultSource(rawDefaultSource)
					if !sourceOK {
						return fmt.Errorf("%w：字段 %s 默认值来源不合法：%s", ErrFormJSONInvalid, field, rawDefaultSource)
					}
				}
				if strings.TrimSpace(rawDefaultSource) == "" {
					// 兼容历史 form_json：未显式声明来源但携带默认值时按固定值处理。
					if _, exists := resolveFormFixedDefault(props, rule); exists {
						defaultSource = entity.DefaultSourceFixed
					}
				}
				if defaultSource != "" {
					props["defaultValueSource"] = defaultSource
				} else {
					delete(props, "defaultValueSource")
				}
				delete(props, "default_source")
				if defaultSource == entity.DefaultSourceFixed {
					if value, exists := resolveFormFixedDefault(props, rule); exists {
						props["customDefaultValue"] = cloneJSONValue(value)
						props["default_value"] = cloneJSONValue(value)
					}
				}
				spec := FormFieldSpec{
					Field:            field,
					Title:            firstString(rule, "title", "label"),
					DesignType:       info.designType,
					EntityType:       info.entityType,
					Props:            props,
					Options:          options,
					Validate:         validate,
					DefaultSource:    defaultSource,
					DefaultSourceSet: hasRawDefaultSource || defaultSource != "",
					Sort:             sort,
					Sync:             syncAllowed && info.entityType != "" && !systemFlowFields[field],
				}
				specs = append(specs, spec)
			}
			if children, ok := asSlice(rule["children"]); ok {
				childSyncAllowed := syncAllowed &&
					info.designType != "subform" &&
					info.designType != "masterDetail" &&
					info.designType != "formLink"
				if err := walk(children, childSyncAllowed); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(rules, true); err != nil {
		return nil, nil, err
	}
	return specs, names, nil
}

func relationTargetID(props map[string]any) int64 {
	if id, ok := int64Of(firstNonNil(
		props["related_entity_id"],
		props["relatedEntityId"],
		props["target_entity_id"],
		props["targetEntityId"],
		props["entity_id"],
	)); ok && id > 0 {
		return id
	}
	config, _ := asMap(props["formLinkConfig"])
	if config == nil {
		return 0
	}
	if id, ok := int64Of(firstNonNil(
		config["relatedEntityId"],
		config["entityId"],
		config["targetEntityId"],
		config["related_entity_id"],
	)); ok && id > 0 {
		return id
	}
	if relatedForm, ok := asMap(config["relatedForm"]); ok {
		if id, ok := int64Of(firstNonNil(relatedForm["entity_id"], relatedForm["entityId"])); ok && id > 0 {
			return id
		}
		if id, ok := int64Of(firstNonNil(relatedForm["id"])); ok && id > 0 {
			return id
		}
	}
	return 0
}

func resolveFormRelation(db *gorm.DB, spec FormFieldSpec) (*entity.RelationInput, error) {
	if spec.EntityType != "lookup" && spec.EntityType != "masterDetail" {
		return nil, nil
	}
	targetID := relationTargetID(spec.Props)
	if targetID > 0 && db != nil {
		var target model.Entity
		err := db.Select("id").Take(&target, targetID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var def model.FlowDefinition
			defErr := db.Select("id", "entity_id").Where("id = ?", targetID).Take(&def).Error
			if defErr == nil && def.EntityID > 0 {
				targetID = def.EntityID
			} else if defErr != nil && !errors.Is(defErr, gorm.ErrRecordNotFound) {
				return nil, defErr
			}
		} else if err != nil {
			return nil, err
		}
	}
	if targetID <= 0 {
		return nil, fmt.Errorf("%w：字段 %s 缺少 related_entity_id", ErrFormFieldRelationRequired, spec.Field)
	}
	config, _ := asMap(spec.Props["formLinkConfig"])
	relationName := firstString(spec.Props, "relation_name", "relationName")
	if relationName == "" {
		relationName = firstString(config, "relationName")
	}
	if relationName == "" {
		relationName = spec.Field + "_rel"
	}
	inverseName := firstString(spec.Props, "inverse_relation_name", "inverseRelationName")
	if inverseName == "" {
		inverseName = firstString(config, "inverseRelationName")
	}
	titleField := firstString(spec.Props, "title_field", "titleField")
	if titleField == "" {
		titleField = firstString(config, "titleField")
	}
	if titleField == "" {
		titleField = "title"
	}
	rel := &entity.RelationInput{
		TargetEntityID:      targetID,
		RelationName:        relationName,
		InverseRelationName: inverseName,
		TitleField:          titleField,
	}
	if b, ok := boolOf(firstNonNil(spec.Props["cascade_delete"], config["cascadeDelete"])); ok {
		rel.CascadeDelete = b
	}
	if display, ok := asSlice(firstNonNil(spec.Props["display_fields"], config["displayFields"])); ok {
		fields := make([]string, 0, len(display))
		for _, item := range display {
			switch x := item.(type) {
			case string:
				if strings.TrimSpace(x) != "" {
					fields = append(fields, strings.TrimSpace(x))
				}
			default:
				if m, ok := asMap(item); ok {
					if field := firstString(m, "field", "fieldKey"); field != "" {
						fields = append(fields, field)
					}
				}
			}
		}
		rel.DisplayFieldsJSON = fields
	}
	if filters, ok := asMap(firstNonNil(spec.Props["field_filters"], config["fieldFilters"])); ok {
		rel.FieldFiltersJSON = cloneJSONValue(filters).(map[string]any)
	}
	rawSubtable := firstNonNil(
		spec.Props["subtable_config"], config["subtableConfig"],
	)
	if rawSubtable != nil {
		subtable, ok := asMap(rawSubtable)
		if !ok {
			return nil, fmt.Errorf(
				"%w：字段 %s 的 subtable_config 必须是对象",
				ErrFormJSONInvalid, spec.Field,
			)
		}
		rel.SubtableJSON = cloneJSONValue(subtable).(map[string]any)
	}
	if spec.EntityType == "masterDetail" {
		if _, err := entity.NormalizeMasterDetailSubtableConfig(
			rel.SubtableJSON,
		); err != nil {
			return nil, fmt.Errorf(
				"%w：字段 %s 的子表配置无效：%v",
				ErrFormJSONInvalid, spec.Field, err,
			)
		}
	}
	if ops, exists := config["operations"]; exists && ops != nil {
		rel.WritebackJSON = legacyFormLinkWriteback(ops)
	}
	return rel, nil
}

func legacyFormLinkWriteback(raw any) map[string]any {
	items, ok := asSlice(raw)
	if !ok || len(items) == 0 {
		return nil
	}
	result := make(map[string]any, len(items))
	for _, item := range items {
		operation, ok := asMap(item)
		if !ok {
			continue
		}
		source := firstString(operation, "sourceField", "source_field", "source")
		target := firstString(operation, "targetField", "target_field", "target")
		if source == "" || target == "" {
			continue
		}
		operator := strings.ToLower(firstString(operation, "operator"))
		if operator == "" {
			operator = "replace"
		}
		mapping := map[string]any{
			"source":       source,
			"source_field": source,
			"operator":     operator,
		}
		if operator == "replace" {
			mapping["overwrite"] = true
		}
		result[target] = mapping
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// buildFormFieldSpecs 将 form_json 展平为实体同步规格，并解析关联字段的目标实体。
func buildFormFieldSpecs(db *gorm.DB, raw any) ([]FormFieldSpec, map[string]bool, error) {
	return buildFormFieldSpecsForEntity(db, 0, raw)
}

func buildFormFieldSpecsForEntity(
	db *gorm.DB,
	entityID int64,
	raw any,
) ([]FormFieldSpec, map[string]bool, error) {
	specs, names, err := collectFormFields(raw)
	if err != nil {
		return nil, nil, err
	}
	for i := range specs {
		relation, err := resolveFormRelation(db, specs[i])
		if err != nil {
			return nil, nil, err
		}
		if db != nil && entityID > 0 &&
			specs[i].EntityType == "masterDetail" &&
			relation != nil {
			existingField, err := existingFormField(
				db, entityID, specs[i].Field,
			)
			if err != nil {
				return nil, nil, err
			}
			relation, err = entity.EffectiveSyncRelation(db, entityID, existingField, relation, specs[i].EntityType)
			if err != nil {
				return nil, nil, err
			}
			excludeRelationID, err := existingFormRelationID(db, entityID, existingField)
			if err != nil {
				return nil, nil, err
			}
			if err := entity.ValidateMasterDetailConfig(
				db,
				entityID,
				relation.TargetEntityID,
				excludeRelationID,
				relation.SubtableJSON,
			); err != nil {
				return nil, nil, fmt.Errorf(
					"字段 %s：%w", specs[i].Field, err,
				)
			}
		}
		specs[i].Relation = relation
		if db != nil && relation != nil && specs[i].EntityType == "lookup" {
			target, err := entity.GetEntity(db, relation.TargetEntityID)
			if err == nil {
				specs[i].LookupFields = target.Fields
			} else if errors.Is(err, entity.ErrEntityNotFound) {
				specs[i].LookupFields = []model.EntityField{}
			} else {
				return nil, nil, err
			}
		}
	}
	return specs, names, nil
}

func existingFormField(
	db *gorm.DB,
	entityID int64,
	field string,
) (*model.EntityField, error) {
	var entityField model.EntityField
	err := db.Select("id").
		Where("entity_id = ? AND field = ?", entityID, field).
		Take(&entityField).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &entityField, err
}

func existingFormRelationID(db *gorm.DB, entityID int64, entityField *model.EntityField) (int64, error) {
	if entityField == nil {
		return 0, nil
	}
	var relation model.EntityRelation
	err := db.Select("id").
		Where(
			"entity_id = ? AND field_id = ?",
			entityID, entityField.ID,
		).
		Take(&relation).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return relation.ID, nil
}

func entitySyncSpecs(specs []FormFieldSpec) []entity.FieldSyncSpec {
	out := make([]entity.FieldSyncSpec, 0, len(specs))
	for _, spec := range specs {
		if !spec.Sync {
			continue
		}
		out = append(out, entity.FieldSyncSpec{
			Field:            spec.Field,
			Type:             spec.EntityType,
			Label:            spec.Title,
			ValidateJSON:     spec.Validate,
			OptionsJSON:      spec.Options,
			PropsJSON:        spec.Props,
			DefaultSource:    spec.DefaultSource,
			DefaultSourceSet: spec.DefaultSourceSet,
			Sort:             spec.Sort,
			Relation:         spec.Relation,
		})
	}
	return out
}

// formJSONFromEntity 由实体启用字段合成 form_json（历史流程回显）。
func formJSONFromEntity(ed *entity.EntityDetail) map[string]any {
	if ed == nil {
		return map[string]any{"rule": []any{}, "options": map[string]any{"form": map[string]any{"labelWidth": 120, "labelPosition": "left"}}}
	}
	relations := make(map[int64]model.EntityRelation, len(ed.Relations))
	for _, rel := range ed.Relations {
		relations[rel.FieldID] = rel
	}
	rules := make([]any, 0)
	for _, field := range ed.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		ruleType, formType := formTypeForEntityField(field)
		props := make(map[string]any, len(field.PropsJSON)+4)
		for k, v := range field.PropsJSON {
			props[k] = cloneJSONValue(v)
		}
		props["formFieldType"] = formType
		switch field.Type {
		case "date":
			props["type"] = "date"
		case "datetime":
			props["type"] = "datetime"
		case "datetimerange":
			props["type"] = "datetimerange"
		case "attachment":
			props["multiple"] = true
		case "lookup", "masterDetail":
			if rel, ok := relations[field.ID]; ok {
				props["related_entity_id"] = rel.TargetEntityID
				props["target_entity_id"] = rel.TargetEntityID
				props["relation_name"] = rel.RelationName
				props["title_field"] = rel.TitleField
				if len(rel.DisplayFieldsJSON) > 0 {
					props["display_fields"] = append([]string{}, rel.DisplayFieldsJSON...)
				}
				if len(rel.SubtableJSON) > 0 {
					props["subtable_config"] = cloneJSONValue(rel.SubtableJSON)
				}
			}
		}
		options := normalizeFormOptions(field.OptionsJSON)
		if len(options) > 0 {
			props["options"] = options
		}
		rule := map[string]any{
			"field":    field.Field,
			"type":     ruleType,
			"title":    field.Label,
			"props":    props,
			"validate": validateMapToRules(field.ValidateJSON),
		}
		if source, ok := entity.NormalizeDefaultSource(field.DefaultSource); ok && source != "" {
			props["defaultValueSource"] = source
			if source == entity.DefaultSourceFixed {
				if value, exists := entity.ResolveFixedDefaultValue(field.PropsJSON); exists {
					props["customDefaultValue"] = value
					props["default_value"] = value
					rule["value"] = value
				}
			}
		} else {
			delete(props, "defaultValueSource")
			delete(props, "default_source")
		}
		if len(options) > 0 {
			rule["options"] = options
		}
		rules = append(rules, rule)
	}
	result := map[string]any{
		"rule":    rules,
		"options": map[string]any{"form": map[string]any{"labelWidth": 120, "labelPosition": "left"}},
	}
	for _, layout := range ed.Layouts {
		if layout.LayoutType != "new" || !layout.IsDefault || layout.SchemaJSON["form_layout"] == nil {
			continue
		}
		raw, ok := asMap(cloneJSONValue(layout.SchemaJSON["form_layout"]))
		if !ok {
			continue
		}
		// The workflow start screen already renders the system title separately.
		raw["nodes"] = withoutFlowSystemTitle(raw["nodes"])
		result["designer"] = map[string]any{"schemaVersion": 1, "layout": raw}
		break
	}
	return result
}

func formTypeForEntityField(field model.EntityField) (ruleType, formType string) {
	entityType := field.Type
	designType := firstString(field.PropsJSON, "formFieldType")
	if designType != "" {
		info := resolveFormFieldType(map[string]any{"type": designType, "props": map[string]any(field.PropsJSON)})
		if info.dataField && info.entityType == entityType {
			formType = info.designType
			switch formType {
			case "email", "phone", "telephone", "scan", "dataSource":
				ruleType = "input"
			case "imageRadio":
				ruleType = "imageRadio"
			case "imageCheckbox":
				ruleType = "imageCheckbox"
			case "cascader":
				ruleType = "cascader"
			case "datetimerange":
				ruleType = "datePicker"
			case "rate":
				ruleType = "rate"
			case "signature", "electronicSignature":
				ruleType = "upload"
			case "subform":
				ruleType = "subform"
			case "formLink":
				ruleType = "formLink"
			case "stat", "calculate":
				ruleType = "number"
			default:
				ruleType = formType
			}
			return ruleType, formType
		}
	}
	switch entityType {
	case "date":
		return "datePicker", "date"
	case "datetime":
		return "datePicker", "datetime"
	case "datetimerange":
		return "datePicker", "datetimerange"
	case "time":
		return "timePicker", "time"
	case "member":
		return "input", "member"
	case "department":
		return "input", "department"
	case "attachment":
		return "attachment", "attachment"
	case "lookup":
		return "lookup", "lookup"
	case "masterDetail":
		return "masterDetail", "masterDetail"
	default:
		return entityType, entityType
	}
}

func formFieldNamesFromSpecs(specs []FormFieldSpec) map[string]bool {
	out := make(map[string]bool, len(specs))
	for _, spec := range specs {
		out[spec.Field] = true
	}
	return out
}

func formFieldNamesFromEntity(fields []model.EntityField) map[string]bool {
	out := make(map[string]bool, len(fields))
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled {
			out[field.Field] = true
		}
	}
	return out
}

func systemFormFieldTypes() map[string]string {
	return map[string]string{
		"title":          "input",
		"submitter":      "member",
		"submitter_dept": "department",
		"submitter_post": "input",
	}
}

// formFieldTypesFromSpecs 返回字段名到设计态控件类型的映射，含流程系统字段。
func formFieldTypesFromSpecs(specs []FormFieldSpec) map[string]string {
	out := systemFormFieldTypes()
	for _, spec := range specs {
		if spec.Field != "" {
			out[spec.Field] = spec.DesignType
		}
	}
	return out
}

// formFieldTypesFromEntity 返回实体启用字段的控件类型映射，含流程系统字段。
func formFieldTypesFromEntity(fields []model.EntityField) map[string]string {
	out := systemFormFieldTypes()
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		_, formType := formTypeForEntityField(field)
		if formType != "" {
			out[field.Field] = formType
		}
	}
	return out
}

func sortedSpecsBySort(specs []FormFieldSpec) []FormFieldSpec {
	out := append([]FormFieldSpec{}, specs...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out
}

func withoutFlowSystemTitle(raw any) []any {
	nodes, _ := asSlice(raw)
	result := make([]any, 0, len(nodes))
	for _, item := range nodes {
		node, ok := asMap(item)
		if !ok {
			continue
		}
		if node["type"] == "field" && node["field"] == "title" {
			continue
		}
		if children, ok := node["children"]; ok {
			node["children"] = withoutFlowSystemTitle(children)
		}
		if sections, ok := asSlice(node["sections"]); ok {
			for _, item := range sections {
				if section, ok := asMap(item); ok {
					section["children"] = withoutFlowSystemTitle(section["children"])
				}
			}
		}
		result = append(result, node)
	}
	return result
}
