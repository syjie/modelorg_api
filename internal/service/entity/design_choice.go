package entity

import (
	"fmt"
	"strings"

	"modelorg-api/internal/model"
)

// Disabled option IDs remain readable and valid in existing records. A write
// may retain an existing disabled choice, but may not newly select it.
func validateNewChoices(field *model.EntityField, value, previous any) error {
	if field.Type != "select" && field.Type != "radio" && field.Type != "checkbox" {
		return nil
	}
	disabled := map[string]bool{}
	for _, option := range field.OptionsJSON {
		if flag, ok := option["disabled"].(bool); ok && flag {
			disabled[toStr(option["value"])] = true
		}
	}
	if len(disabled) == 0 || isEmpty(value) {
		return nil
	}
	if field.Type != "checkbox" {
		if disabled[toStr(value)] && !sameJSONValue(value, previous) {
			return fieldValidationError(field.Label, "选项已停用")
		}
		return nil
	}
	current, err := toStrSlice(value)
	if err != nil {
		return err
	}
	old, _ := toStrSlice(previous)
	retained := map[string]bool{}
	for _, item := range old {
		retained[item] = true
	}
	for _, item := range current {
		if disabled[item] && !retained[item] {
			return fieldValidationError(field.Label, "包含已停用选项")
		}
	}
	return nil
}

func validateChoiceDefinition(field model.EntityField) error {
	if field.Type != "radio" && field.Type != "select" && field.Type != "checkbox" {
		return nil
	}
	if field.PropsJSON["designer_component"] == nil {
		return nil
	}
	ids, labels := map[string]bool{}, map[string]bool{}
	active := 0
	for _, item := range field.OptionsJSON {
		id, label := strings.TrimSpace(toStr(item["value"])), strings.TrimSpace(toStr(item["label"]))
		if id == "" || label == "" || ids[id] || labels[label] {
			return fmt.Errorf("字段 %s 的选项标识或名称为空或重复", field.Label)
		}
		ids[id], labels[label] = true, true
		if disabled, _ := item["disabled"].(bool); !disabled {
			active++
		}
	}
	min, _ := ruleInt(field.ValidateJSON, "min_items")
	max, _ := ruleInt(field.ValidateJSON, "max_items")
	if min < 0 || max < 0 || max > 0 && max < min || min > active || max > active {
		return fmt.Errorf("字段 %s 的选项数量限制不合法", field.Label)
	}
	if min > 0 && !designRequired(field) {
		return fmt.Errorf("字段 %s 最少选择大于零时必须设为必填", field.Label)
	}
	if field.DefaultSource == "fixed" {
		value, found := ResolveFixedDefaultValue(field.PropsJSON)
		if found {
			if err := validateFieldValue(&field, value); err != nil {
				return err
			}
			if err := validateNewChoices(&field, value, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func optionSelectionChanged(before, after model.EntityField) bool {
	selection := func(field model.EntityField) map[string]bool {
		result := make(map[string]bool, len(field.OptionsJSON))
		for _, option := range field.OptionsJSON {
			value, ok := option["value"]
			if !ok {
				value = option["label"]
			}
			disabled, _ := option["disabled"].(bool)
			result[toStr(value)] = disabled
		}
		return result
	}
	return !sameJSONValue(selection(before), selection(after))
}

// 英文显示名是展示元数据，独立修改时无需重新检查业务值约束。
func optionsWithoutTranslation(options model.JSONArray) model.JSONArray {
	if options == nil {
		return nil
	}
	result := make(model.JSONArray, len(options))
	for index, option := range options {
		result[index] = cloneMap(option)
		delete(result[index], "label_en")
	}
	return result
}
