package entity

import (
	"context"

	"gorm.io/gorm"
	"modelorg-api/internal/model"
)

type workflowCalculatedKey struct{}
type workflowCalculatedScope struct {
	entityID int64
	targets  map[string]bool
}

// WithWorkflowCalculatedFields permits a verified workflow formula result to be
// persisted as a calculate control. It must only wrap a write after the workflow
// service validated user input and evaluated the form formulas.
func WithWorkflowCalculatedFields(db *gorm.DB, entityID int64, targets map[string]bool) *gorm.DB {
	if len(targets) == 0 {
		return db
	}
	verified := make(map[string]bool, len(targets))
	for code, allowed := range targets {
		if allowed {
			verified[code] = true
		}
	}
	return db.WithContext(context.WithValue(db.Statement.Context, workflowCalculatedKey{}, workflowCalculatedScope{entityID, verified}))
}

func isWorkflowCalculatedField(db *gorm.DB, field model.EntityField) bool {
	if db == nil || db.Statement == nil || db.Statement.Context == nil {
		return false
	}
	scope, ok := db.Statement.Context.Value(workflowCalculatedKey{}).(workflowCalculatedScope)
	return ok && field.EntityID == scope.entityID && scope.targets[field.Field] &&
		field.Status == model.FieldStatusEnabled && field.Type == "number" &&
		!field.IsSystem && !IsComputedField(field) && field.PropsJSON["formFieldType"] == "calculate"
}

// Preserve the public entity mutation boundary; only the workflow's calculated
// numeric value may bypass the intrinsic calculate-control input restriction.
func rejectComputedFieldPatchForWrite(db *gorm.DB, fields []model.EntityField, patch map[string]any) error {
	for _, field := range fields {
		if isWorkflowCalculatedField(db, field) {
			continue
		}
		if err := rejectComputedFieldPatch([]model.EntityField{field}, patch); err != nil {
			return err
		}
	}
	return nil
}
