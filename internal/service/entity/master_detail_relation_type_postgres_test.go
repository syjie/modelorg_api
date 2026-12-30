package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestLegacyMasterDetailRelationTypesAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback legacy relation type test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid, deptID := int64(7201), int64(61)
		parent := model.Entity{
			Name:       "历史关系主表",
			APIName:    fmt.Sprintf("legacy_md_parent_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
		}
		child := model.Entity{
			Name:       "历史关系明细",
			APIName:    fmt.Sprintf("legacy_md_child_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
		}
		if err := tx.Create(&parent).Error; err != nil {
			return err
		}
		if err := tx.Create(&child).Error; err != nil {
			return err
		}
		parentFields := []model.EntityField{
			{
				EntityID: parent.ID, Field: "name", Type: "input",
				Label: "名称", Status: model.FieldStatusEnabled,
			},
			{
				EntityID: parent.ID, Field: "items", Type: "masterDetail",
				Label: "明细", Status: model.FieldStatusEnabled,
			},
		}
		childFields := []model.EntityField{
			{
				EntityID: child.ID, Field: "name", Type: "input",
				Label: "明细名称", Status: model.FieldStatusEnabled,
			},
			{
				EntityID: child.ID, Field: "amount", Type: "number",
				Label: "金额", Status: model.FieldStatusEnabled,
			},
		}
		if err := tx.Create(&parentFields).Error; err != nil {
			return err
		}
		if err := tx.Create(&childFields).Error; err != nil {
			return err
		}
		parentTable := EntityTableName(parent.APIName)
		childTable := EntityTableName(child.APIName)
		if err := tx.Exec(fmt.Sprintf(`
			CREATE TABLE %s (
				id bigserial PRIMARY KEY,
				title varchar(255) NOT NULL DEFAULT '',
				owner bigint NOT NULL DEFAULT 0,
				owner_dept bigint NOT NULL DEFAULT 0,
				status int NOT NULL DEFAULT 1,
				is_deleted smallint NOT NULL DEFAULT 0,
				master_id bigint NOT NULL DEFAULT 0,
				sort_no bigint NOT NULL DEFAULT 0,
				create_uid bigint NOT NULL DEFAULT 0,
				update_uid bigint NOT NULL DEFAULT 0,
				create_time timestamptz NOT NULL DEFAULT now(),
				update_time timestamptz NOT NULL DEFAULT now(),
				name varchar(255) NOT NULL DEFAULT ''
			)
		`, parentTable)).Error; err != nil {
			return err
		}
		if err := tx.Exec(fmt.Sprintf(`
			CREATE TABLE %s (
				id bigserial PRIMARY KEY,
				title varchar(255) NOT NULL DEFAULT '',
				owner bigint NOT NULL DEFAULT 0,
				owner_dept bigint NOT NULL DEFAULT 0,
				status int NOT NULL DEFAULT 1,
				is_deleted smallint NOT NULL DEFAULT 0,
				master_id bigint NOT NULL DEFAULT 0,
				sort_no bigint NOT NULL DEFAULT 0,
				create_uid bigint NOT NULL DEFAULT 0,
				update_uid bigint NOT NULL DEFAULT 0,
				create_time timestamptz NOT NULL DEFAULT now(),
				update_time timestamptz NOT NULL DEFAULT now(),
				name varchar(255) NOT NULL DEFAULT '',
				amount numeric(16,2)
			)
		`, childTable)).Error; err != nil {
			return err
		}
		var parentRecordID int64
		if err := tx.Raw(fmt.Sprintf(
			"INSERT INTO %s (title, owner, owner_dept, name) VALUES (?, ?, ?, ?) RETURNING id",
			parentTable,
		), "历史主记录", uid, deptID, "历史主记录").Scan(&parentRecordID).Error; err != nil {
			return err
		}
		relation := model.EntityRelation{
			EntityID:            parent.ID,
			FieldID:             parentFields[1].ID,
			TargetEntityID:      child.ID,
			RelationName:        "明细",
			InverseRelationName: "主表",
			CascadeDelete:       true,
		}
		for _, relationType := range []string{"master_detail", "masterDetail", "subform"} {
			relation.Type = relationType
			if relation.ID == 0 {
				if err := tx.Create(&relation).Error; err != nil {
					return err
				}
			} else if err := tx.Model(&relation).
				Update("type", relationType).Error; err != nil {
				return err
			}
			var childRecordID int64
			if err := tx.Raw(fmt.Sprintf(
				"INSERT INTO %s (title, owner, owner_dept, master_id, name, amount) "+
					"VALUES (?, ?, ?, ?, ?, ?) RETURNING id",
				childTable,
			), "历史明细", uid, deptID, parentRecordID, "历史明细", 10).
				Scan(&childRecordID).Error; err != nil {
				return err
			}
			lists, err := ListMasterDetailRows(
				tx, &parent, parentFields, []model.EntityRelation{relation},
				parentRecordID, relation.ID, uid, deptID, true, 1, 20,
			)
			if err != nil {
				return fmt.Errorf("%s list: %w", relationType, err)
			}
			if len(lists) != 1 || lists[0].Total != 1 {
				return fmt.Errorf(
					"%s list result = %+v, want one row", relationType, lists,
				)
			}
			var childUpdateTime, parentUpdateTime time.Time
			if err := tx.Raw(
				"SELECT update_time FROM "+childTable+" WHERE id = ?",
				childRecordID,
			).Scan(&childUpdateTime).Error; err != nil {
				return err
			}
			if err := tx.Raw(
				"SELECT update_time FROM "+parentTable+" WHERE id = ?",
				parentRecordID,
			).Scan(&parentUpdateTime).Error; err != nil {
				return err
			}
			if _, err := UpdateRecordWithDetailsScoped(
				tx, &parent, parentFields, uid, deptID, true,
				parentRecordID, map[string]any{}, parentUpdateTime,
				[]MasterDetailChange{{
					RelationID: relation.ID,
					Rows: []MasterDetailRow{{
						Operation:  "update",
						ID:         childRecordID,
						UpdateTime: childUpdateTime,
						Fields:     map[string]any{"amount": 20},
					}},
				}},
				fmt.Sprintf("legacy-%s-%d", relationType, suffix),
				MasterDetailWriteScope{},
			); err != nil {
				return fmt.Errorf("%s update: %w", relationType, err)
			}
			if relationType == "subform" {
				if err := validateMasterDetailRelation(
					tx, parent.ID, child.ID, 0,
				); err == nil || !strings.Contains(err.Error(), "master_id") {
					return fmt.Errorf(
						"legacy ambiguity check error = %v", err,
					)
				}
			}
			if err := deleteMasterDetailChildren(
				tx, parent.ID, parentRecordID, uid, deptID, true, 0,
			); err != nil {
				return fmt.Errorf("%s cascade delete: %w", relationType, err)
			}
			var deleted int
			if err := tx.Raw(
				"SELECT is_deleted FROM "+childTable+" WHERE id = ?",
				childRecordID,
			).Scan(&deleted).Error; err != nil {
				return err
			}
			if deleted != 1 {
				return fmt.Errorf(
					"%s cascade delete did not soft-delete child", relationType,
				)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("legacy relation type transaction: %v", err)
	}
}

func TestMasterDetailRelationRejectsNestedAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback nested relation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		parent := model.Entity{
			Name:    "一级主表",
			APIName: fmt.Sprintf("md_level_parent_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		child := model.Entity{
			Name:    "一级明细",
			APIName: fmt.Sprintf("md_level_child_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		grandchild := model.Entity{
			Name:    "不应允许的二级明细",
			APIName: fmt.Sprintf("md_level_grandchild_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		for _, entity := range []*model.Entity{&parent, &child, &grandchild} {
			if err := tx.Create(entity).Error; err != nil {
				return err
			}
		}
		relation := &model.EntityRelation{
			EntityID:       parent.ID,
			Type:           "master_detail",
			TargetEntityID: child.ID,
			RelationName:   "明细",
		}
		if err := tx.Create(relation).Error; err != nil {
			return err
		}
		if err := validateMasterDetailRelation(
			tx, child.ID, grandchild.ID, 0,
		); err == nil || !strings.Contains(err.Error(), "一级") {
			return fmt.Errorf("nested relation error = %v, want 一级 restriction", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("nested relation transaction: %v", err)
	}
}

func TestMasterDetailRelationRejectsTargetWithChildrenAgainstPostgres(
	t *testing.T,
) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback target child relation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		root := model.Entity{
			Name:    "父实体",
			APIName: fmt.Sprintf("md_target_root_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		middle := model.Entity{
			Name:    "已包含子表的实体",
			APIName: fmt.Sprintf("md_target_middle_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		leaf := model.Entity{
			Name:    "叶明细",
			APIName: fmt.Sprintf("md_target_leaf_%d", suffix),
			AclMode: model.AclModeAll,
			Status:  model.EntityStatusDraft,
		}
		for _, entity := range []*model.Entity{&root, &middle, &leaf} {
			if err := tx.Create(entity).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&model.EntityRelation{
			EntityID:       middle.ID,
			Type:           "master_detail",
			TargetEntityID: leaf.ID,
			RelationName:   "叶明细",
		}).Error; err != nil {
			return err
		}
		if err := validateMasterDetailRelation(
			tx, root.ID, middle.ID, 0,
		); err == nil || !strings.Contains(err.Error(), "一级") {
			return fmt.Errorf(
				"target outgoing relation error = %v, want 一级 restriction", err,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("target outgoing relation transaction: %v", err)
	}
}
