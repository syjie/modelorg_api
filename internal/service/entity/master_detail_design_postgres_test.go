package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestMasterDetailAggregateDesignAndWriteAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback aggregate design test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid := int64(7002)

		parent, err := CreateEntity(tx, uid, CreateInput{
			Name:    "聚合设计主表",
			APIName: fmt.Sprintf("md_design_parent_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		child, err := CreateEntity(tx, uid, CreateInput{
			Name:    "聚合设计明细",
			APIName: fmt.Sprintf("md_design_child_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, parent.ID, FieldInput{
			Field: "name", Type: "input", Label: "名称",
			ValidateJSON: map[string]any{"required": true},
		}); err != nil {
			return err
		}
		childName, err := AddField(tx, nil, uid, child.ID, FieldInput{
			Field: "name", Type: "input", Label: "明细名称",
			ValidateJSON: map[string]any{"required": true},
		})
		if err != nil {
			return err
		}
		_ = childName
		childAmount, err := AddField(tx, nil, uid, child.ID, FieldInput{
			Field: "amount", Type: "number", Label: "金额",
		})
		if err != nil {
			return err
		}
		relationField, err := AddField(tx, nil, uid, parent.ID, FieldInput{
			Field: "items", Type: "masterDetail", Label: "明细",
			Relation: &RelationInput{
				TargetEntityID:      child.ID,
				RelationName:        "明细",
				InverseRelationName: "主表",
			},
		})
		if err != nil {
			return err
		}
		var relation model.EntityRelation
		if err := tx.Where(
			"entity_id = ? AND field_id = ?", parent.ID, relationField.ID,
		).Take(&relation).Error; err != nil {
			return err
		}
		if relation.Type != "master_detail" {
			return fmt.Errorf("relation type = %q, want master_detail", relation.Type)
		}
		if _, err := AddField(tx, nil, uid, parent.ID, FieldInput{
			Field: "total", Type: "number", Label: "合计",
			PropsJSON: map[string]any{
				"precision": 16,
				"scale":     2,
				"aggregate": map[string]any{
					"relation_field": "items",
					"source_field":   "amount",
					"function":       "sum",
				},
			},
		}); err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, parent.ID, FieldInput{
			Field: "invalid_total", Type: "number", Label: "错误合计",
			PropsJSON: map[string]any{
				"aggregate": map[string]any{
					"relation_field": "items",
					"source_field":   "missing",
					"function":       "sum",
				},
			},
		}); !errors.Is(err, ErrValidateFailed) {
			return errors.New("invalid aggregate must fail field creation validation")
		}
		if _, err := PublishEntity(tx, tx, uid, child.ID, false); err != nil {
			return err
		}
		if _, err := PublishEntity(tx, tx, uid, parent.ID, false); err != nil {
			return err
		}
		detail, err := GetEntity(tx, parent.ID)
		if err != nil {
			return err
		}
		if _, err := CreateRecordWithDetails(
			tx, detail.Entity, detail.Fields, uid, 31, true,
			map[string]any{"name": "聚合主记录"},
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "row-1",
					Fields: map[string]any{
						"name":   "第一行",
						"amount": 10,
					},
				}},
			}},
			fmt.Sprintf("aggregate-design-%d", suffix),
		); err != nil {
			return err
		}
		var aggregate struct {
			Total string
		}
		if err := tx.Table(EntityTableName(parent.APIName)).
			Select("total::text AS total").
			Order("id DESC").
			Take(&aggregate).Error; err != nil {
			return err
		}
		if aggregate.Total != "10.00" {
			return fmt.Errorf("aggregate total = %q, want 10.00", aggregate.Total)
		}

		if err := DisableField(tx, uid, childAmount.ID); !errors.Is(err, ErrFieldInUse) {
			return errors.New("disabling aggregate source must be blocked")
		}
		otherChild, err := CreateEntity(tx, uid, CreateInput{
			Name:    "另一明细",
			APIName: fmt.Sprintf("md_design_other_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, otherChild.ID, FieldInput{
			Field: "name", Type: "input", Label: "名称",
		}); err != nil {
			return err
		}
		if err := UpdateField(tx, nil, uid, relationField.ID, FieldUpdateInput{
			Label: "明细",
			Relation: &RelationInput{
				ID:                  relation.ID,
				TargetEntityID:      otherChild.ID,
				RelationName:        "明细",
				InverseRelationName: "主表",
			},
		}); !errors.Is(err, ErrFieldInUse) {
			return errors.New("changing aggregate relation target must be blocked")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("aggregate design transaction: %v", err)
	}
}

func TestMasterDetailOperationScopesRequestsAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback master detail scope test")
	err := db.Transaction(func(tx *gorm.DB) error {
		firstScope := MasterDetailWriteScope{
			Type: "flow_instance", ID: 101,
		}
		secondScope := MasterDetailWriteScope{
			Type: "flow_approve", ID: 102, Ref: 201,
		}
		first, duplicate, err := claimMasterDetailOperation(
			tx, firstScope, 1001, 7003, "shared-request",
			"create", "same-digest",
		)
		if err != nil || duplicate || first == nil {
			return errors.New("first scoped operation must insert")
		}
		second, duplicate, err := claimMasterDetailOperation(
			tx, secondScope, 1001, 7003, "shared-request",
			"update", "same-digest",
		)
		if err != nil || duplicate || second == nil {
			return errors.New("different operation scope must not collide")
		}
		_, duplicate, err = claimMasterDetailOperation(
			tx, firstScope, 1001, 7003, "shared-request",
			"create", "same-digest",
		)
		if err != nil || !duplicate {
			return errors.New("same scoped operation must replay")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("master detail scope transaction: %v", err)
	}
}
