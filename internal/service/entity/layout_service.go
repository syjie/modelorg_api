package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"

	"gorm.io/gorm"
)

var (
	// ErrLayoutTypeInvalid 布局类型不在 new/detail/list/mobile 范围内。
	ErrLayoutTypeInvalid = errors.New("布局类型不合法：new | detail | list | mobile")
	// ErrLayoutNotFound 指定实体下不存在该类型的布局。
	ErrLayoutNotFound = errors.New("布局不存在")
	// ErrLayoutFieldInvalid 布局中的字段配置不合法。
	ErrLayoutFieldInvalid = errors.New("布局字段配置不合法")
)

var layoutTypeNames = map[string]string{
	"new":    "默认新建布局",
	"detail": "默认详情布局",
	"list":   "默认列表布局",
	"mobile": "默认移动布局",
}

// LayoutFieldConfig 布局中一个字段的位置与展示配置。
type LayoutFieldConfig struct {
	Field   string `json:"field"`
	Visible bool   `json:"visible"`
	Width   string `json:"width"`
}

// SaveLayoutInput 保存布局配置入参。
type SaveLayoutInput struct {
	Name       string         `json:"name"`
	SchemaJSON map[string]any `json:"schema_json"`
	IsDefault  *bool          `json:"is_default"`
}

// GetLayout 读取实体指定类型的默认布局。
func GetLayout(db *gorm.DB, entityID int64, layoutType string) (*model.EntityLayout, error) {
	if err := validateLayoutType(layoutType); err != nil {
		return nil, err
	}
	var layout model.EntityLayout
	err := db.Where("entity_id = ? AND layout_type = ?", entityID, layoutType).
		Order("is_default DESC, id ASC").
		First(&layout).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLayoutNotFound
	}
	if err != nil {
		return nil, err
	}
	return &layout, nil
}

// SaveLayout 新增或更新实体指定类型的默认布局，并写入字段级审计。
func SaveLayout(
	db *gorm.DB,
	uid, entityID int64,
	layoutType string,
	in SaveLayoutInput,
) (*model.EntityLayout, error) {
	if err := validateLayoutType(layoutType); err != nil {
		return nil, err
	}
	var entity model.Entity
	if err := db.First(&entity, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntityNotFound
		}
		return nil, err
	}
	var saved model.EntityLayout
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		allowedFields, err := layoutAllowedFields(tx, entityID)
		if err != nil {
			return err
		}
		schema, err := normalizeLayoutSchema(in.SchemaJSON, allowedFields)
		if err != nil {
			return err
		}
		var existing model.EntityLayout
		findErr := tx.Where("entity_id = ? AND layout_type = ?", entityID, layoutType).
			Order("is_default DESC, id ASC").
			First(&existing).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		name := strings.TrimSpace(in.Name)
		if findErr == nil && name == "" {
			name = existing.Name
		}
		if name == "" {
			name = layoutTypeNames[layoutType]
		}
		isDefault := true
		if in.IsDefault != nil {
			isDefault = *in.IsDefault
		} else if findErr == nil {
			isDefault = existing.IsDefault
		}

		if findErr == nil {
			oldName := existing.Name
			oldSchema := existing.SchemaJSON
			oldDefault := existing.IsDefault
			updates := map[string]any{
				"name":        name,
				"is_default":  isDefault,
				"update_uid":  uid,
				"update_time": time.Now(),
			}
			schemaText, err := jsonbText(schema)
			if err != nil {
				return err
			}
			updates["schema_json"] = schemaText
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return err
			}
			if err := validateEntityDesignWrite(tx, entityID); err != nil {
				return err
			}
			if err := auditLayoutUpdate(
				tx,
				uid,
				existing.ID,
				oldName,
				oldSchema,
				oldDefault,
				name,
				schema,
				isDefault,
			); err != nil {
				return err
			}
			saved = existing
		} else {
			saved = model.EntityLayout{
				EntityID:   entityID,
				LayoutType: layoutType,
				Name:       name,
				SchemaJSON: schema,
				IsDefault:  isDefault,
				CreateUID:  uid,
				UpdateUID:  uid,
			}
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
			if err := validateEntityDesignWrite(tx, entityID); err != nil {
				return err
			}
			schemaText, err := jsonbText(schema)
			if err != nil {
				return err
			}
			if err := audit.Record(
				tx,
				model.EntityLayout{}.TableName(),
				saved.ID,
				model.LogEventAdd,
				"layout",
				"",
				schemaText,
				uid,
			); err != nil {
				return err
			}
		}
		return tx.First(&saved, saved.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func validateLayoutType(layoutType string) error {
	if _, ok := layoutTypeNames[layoutType]; !ok {
		return ErrLayoutTypeInvalid
	}
	return nil
}

func layoutAllowedFields(db *gorm.DB, entityID int64) (map[string]struct{}, error) {
	var names []string
	if err := db.Model(&model.EntityField{}).
		Where("entity_id = ? AND status = ?", entityID, model.FieldStatusEnabled).
		Pluck("field", &names).Error; err != nil {
		return nil, err
	}
	allowed := make(map[string]struct{}, len(names)+1)
	allowed["title"] = struct{}{}
	for _, name := range names {
		allowed[name] = struct{}{}
	}
	return allowed, nil
}

func normalizeLayoutSchema(schema map[string]any, allowed map[string]struct{}) (map[string]any, error) {
	result := make(map[string]any, len(schema))
	for key, value := range schema {
		result[key] = value
	}
	if raw, exists := result["search_fields"]; exists {
		codes, err := toStrSlice(raw)
		if err != nil {
			return nil, fmt.Errorf("%w：搜索字段配置无效", ErrLayoutFieldInvalid)
		}
		seen := map[string]bool{}
		for _, code := range codes {
			if _, ok := allowed[code]; !ok || seen[code] {
				return nil, fmt.Errorf("%w：搜索字段 %s 不存在或重复", ErrLayoutFieldInvalid, code)
			}
			seen[code] = true
		}
	}
	rawFields, exists := result["fields"]
	if !exists || rawFields == nil {
		if result["form_layout"] != nil {
			return nil, fmt.Errorf("%w：画布缺少字段布局", ErrLayoutFieldInvalid)
		}
		return result, nil
	}

	encoded, err := json.Marshal(rawFields)
	if err != nil {
		return nil, fmt.Errorf("%w：fields 不是合法数组", ErrLayoutFieldInvalid)
	}
	var fields []map[string]any
	if err := jsoncodec.Unmarshal(encoded, &fields); err != nil {
		return nil, fmt.Errorf("%w：fields 不是合法数组", ErrLayoutFieldInvalid)
	}

	seen := make(map[string]struct{}, len(fields))
	normalized := make([]map[string]any, 0, len(fields))
	for index, item := range fields {
		field, _ := item["field"].(string)
		field = strings.TrimSpace(field)
		if field == "" {
			return nil, fmt.Errorf("%w：第 %d 项缺少 field", ErrLayoutFieldInvalid, index+1)
		}
		if _, ok := allowed[field]; !ok && !isDisplaySystemColumn(field) {
			return nil, fmt.Errorf("%w：字段 %s 不存在", ErrLayoutFieldInvalid, field)
		}
		if _, duplicate := seen[field]; duplicate {
			return nil, fmt.Errorf("%w：字段 %s 重复", ErrLayoutFieldInvalid, field)
		}
		seen[field] = struct{}{}

		visible := true
		if rawVisible, ok := item["visible"]; ok {
			parsed, valid := rawVisible.(bool)
			if !valid {
				return nil, fmt.Errorf("%w：字段 %s 的 visible 必须是布尔值", ErrLayoutFieldInvalid, field)
			}
			visible = parsed
		}
		width := "full"
		if rawWidth, ok := item["width"]; ok && rawWidth != nil {
			parsed, valid := rawWidth.(string)
			if !valid {
				return nil, fmt.Errorf("%w：字段 %s 的 width 必须是字符串", ErrLayoutFieldInvalid, field)
			}
			width = strings.TrimSpace(parsed)
			if width == "" {
				width = "full"
			}
		}
		if width != "full" && width != "half" && width != "third" && width != "quarter" && width != "twoThirds" && width != "threeQuarters" {
			return nil, fmt.Errorf("%w：字段 %s 的宽度不合法", ErrLayoutFieldInvalid, field)
		}

		next := make(map[string]any, len(item)+3)
		for key, value := range item {
			next[key] = value
		}
		next["field"] = field
		next["visible"] = visible
		next["width"] = width
		normalized = append(normalized, next)
	}
	result["fields"] = normalized
	if tree, ok := result["form_layout"]; ok {
		if err := validateEntityFormTree(tree, normalized); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func auditLayoutUpdate(
	tx *gorm.DB,
	uid int64,
	layoutID int64,
	oldName string,
	oldSchemaJSON map[string]any,
	oldDefault bool,
	name string,
	schema map[string]any,
	isDefault bool,
) error {
	table := model.EntityLayout{}.TableName()
	if oldName != name {
		if err := audit.Record(tx, table, layoutID, model.LogEventUpdate, "name", oldName, name, uid); err != nil {
			return err
		}
	}
	oldSchema, err := jsonbText(oldSchemaJSON)
	if err != nil {
		return err
	}
	newSchema, err := jsonbText(schema)
	if err != nil {
		return err
	}
	if oldSchema != newSchema {
		if err := audit.Record(tx, table, layoutID, model.LogEventUpdate, "schema_json", oldSchema, newSchema, uid); err != nil {
			return err
		}
	}
	if oldDefault != isDefault {
		if err := audit.Record(
			tx,
			table,
			layoutID,
			model.LogEventUpdate,
			"is_default",
			strconv.FormatBool(oldDefault),
			strconv.FormatBool(isDefault),
			uid,
		); err != nil {
			return err
		}
	}
	return nil
}
