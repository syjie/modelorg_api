package entity

import (
	"errors"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func entitySearchable(field model.EntityField) bool {
	if field.Status != model.FieldStatusEnabled {
		return false
	}
	switch field.Type {
	case "input", "textarea", "richtext", "serial", "select", "radio":
		return true
	default:
		return false
	}
}

func applyEntityKeyword(db, query *gorm.DB, e *model.Entity, fields []model.EntityField, policy RuntimeFieldPolicy, keyword string) (*gorm.DB, error) {
	if strings.TrimSpace(keyword) == "" {
		return query, nil
	}
	codes := []string{"title"}
	layout, err := GetLayout(db, e.ID, "list")
	if err != nil && !errors.Is(err, ErrLayoutNotFound) {
		return nil, err
	}
	if layout != nil {
		if raw, exists := layout.SchemaJSON["search_fields"]; exists {
			codes, err = toStrSlice(raw)
			if err != nil {
				return nil, ErrLayoutFieldInvalid
			}
		}
	}
	visibility := NewFieldVisibility(policy, fields)
	byCode := fieldIndex(fields)
	conditions := []clause.Expression{}
	for _, code := range codes {
		if code == "title" {
			if !EntityTitleReadable(policy, e, fields) {
				continue
			}
			// 兼容修复前保存的记录，允许按已授权实际主字段检索。
			if field, exists := byCode[e.TitleField]; e.TitleField != "title" && exists && entitySearchable(field) && visibility.CanRead(field.Field) {
				conditions = append(conditions, clause.Expr{SQL: "? ILIKE ?", Vars: []any{clause.Column{Name: field.Field}, "%" + keyword + "%"}})
			}
		} else {
			field, exists := byCode[code]
			if !exists || !entitySearchable(field) || !visibility.CanRead(code) {
				continue
			}
		}
		conditions = append(conditions, clause.Expr{SQL: "? ILIKE ?", Vars: []any{clause.Column{Name: code}, "%" + keyword + "%"}})
	}
	if len(conditions) == 0 {
		return nil, ErrNoPermission
	}
	return query.Where(clause.Or(conditions...)), nil
}
