package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestMasterDetailCreateEvaluatesAggregateRulesAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback master detail rule test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		user := &model.User{
			Username: fmt.Sprintf("md_rule_user_%d", suffix),
			Nickname: "主从规则测试用户",
			DeptID:   21,
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		parent := &model.Entity{
			Name:       "主从规则主表",
			APIName:    fmt.Sprintf("md_rule_parent_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
		}
		if err := tx.Create(parent).Error; err != nil {
			return err
		}
		child := &model.Entity{
			Name:       "主从规则明细",
			APIName:    fmt.Sprintf("md_rule_child_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
		}
		if err := tx.Create(child).Error; err != nil {
			return err
		}
		parentFields := []model.EntityField{
			{
				EntityID: parent.ID,
				Field:    "name",
				Type:     "input",
				Label:    "名称",
				Status:   model.FieldStatusEnabled,
				ValidateJSON: model.JSONObject{
					"required": true,
				},
			},
			{
				EntityID: parent.ID,
				Field:    "items",
				Type:     "masterDetail",
				Label:    "明细",
				Status:   model.FieldStatusEnabled,
			},
			{
				EntityID: parent.ID,
				Field:    "total",
				Type:     "number",
				Label:    "合计",
				Status:   model.FieldStatusEnabled,
				PropsJSON: model.JSONObject{
					"precision": 16,
					"scale":     2,
					"aggregate": map[string]any{
						"relation_field": "items",
						"source_field":   "amount",
						"function":       "sum",
					},
				},
			},
			{
				EntityID: parent.ID,
				Field:    "reason",
				Type:     "textarea",
				Label:    "说明",
				Status:   model.FieldStatusEnabled,
			},
		}
		if err := tx.Create(&parentFields).Error; err != nil {
			return err
		}
		childFields := []model.EntityField{
			{
				EntityID: child.ID,
				Field:    "name",
				Type:     "input",
				Label:    "名称",
				Status:   model.FieldStatusEnabled,
			},
			{
				EntityID: child.ID,
				Field:    "amount",
				Type:     "number",
				Label:    "金额",
				Status:   model.FieldStatusEnabled,
				PropsJSON: model.JSONObject{
					"precision": 16,
					"scale":     2,
				},
			},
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
				name varchar(255) NOT NULL DEFAULT '',
				total numeric(16,2),
				reason text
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
		relation := &model.EntityRelation{
			EntityID:            parent.ID,
			Type:                "master_detail",
			FieldID:             parentFields[1].ID,
			TargetEntityID:      child.ID,
			RelationName:        "明细",
			InverseRelationName: "主表",
		}
		if err := tx.Create(relation).Error; err != nil {
			return err
		}
		rule := &model.EntityRule{
			EntityID:    parent.ID,
			RuleKey:     "require_reason_when_zero",
			Name:        "合计为零需填写说明",
			Enabled:     true,
			Priority:    1,
			TriggerCode: "submit",
			DefinitionJSON: model.JSONObject{
				"when": map[string]any{
					"field": "total",
					"op":    "eq",
					"value": 0,
				},
				"then": []any{map[string]any{
					"target": "reason",
					"action": "required",
				}},
			},
		}
		if err := tx.Create(rule).Error; err != nil {
			return err
		}

		created, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			user.ID,
			user.DeptID,
			false,
			map[string]any{"name": "带明细主记录"},
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "line-1",
					Fields: map[string]any{
						"name":   "第一行",
						"amount": 10,
					},
				}},
			}},
			fmt.Sprintf("rule-create-%d", suffix),
		)
		if err != nil {
			return fmt.Errorf("create with details failed: %w", err)
		}
		var row struct {
			Total  string  `gorm:"column:total"`
			Reason *string `gorm:"column:reason"`
		}
		if err := tx.Table(parentTable).
			Select("total", "reason").
			Where("id = ?", created.ID).
			Scan(&row).Error; err != nil {
			return err
		}
		if row.Total != "10.00" {
			return fmt.Errorf("aggregate total = %q, want 10.00", row.Total)
		}
		if row.Reason != nil {
			return fmt.Errorf("reason should stay empty, got %q", *row.Reason)
		}
		var childCount int64
		if err := tx.Table(childTable).
			Where("master_id = ? AND is_deleted = 0", created.ID).
			Count(&childCount).Error; err != nil {
			return err
		}
		if childCount != 1 {
			return fmt.Errorf("child rows = %d, want 1", childCount)
		}
		var auditCount int64
		if err := tx.Table("ya_system_log").
			Where(
				"table_name = ? AND pk_id = ? AND field = ?",
				parentTable, created.ID, "total",
			).
			Count(&auditCount).Error; err != nil {
			return err
		}
		if auditCount != 0 {
			return fmt.Errorf("create should not emit field update audit, got %d", auditCount)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("transaction error = %v", err)
	}
}
