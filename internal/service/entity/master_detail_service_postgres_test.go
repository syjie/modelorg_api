package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestMasterDetailAggregateWritesAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback master detail test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		user := &model.User{
			Username: fmt.Sprintf("md_user_%d", suffix),
			Nickname: "主从测试用户",
			DeptID:   21,
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		role := &model.Role{
			Name:   "主从测试角色",
			Code:   fmt.Sprintf("md%d", suffix%100000000),
			Status: 1,
		}
		if err := tx.Create(role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: user.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}

		parent := &model.Entity{
			Name:       "主从主表",
			APIName:    fmt.Sprintf("md_parent_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusPublished,
		}
		if err := tx.Create(parent).Error; err != nil {
			return err
		}
		parentFields := []model.EntityField{
			{
				EntityID: parent.ID,
				Field:    "name",
				Type:     "input",
				Label:    "名称",
				Status:   model.FieldStatusEnabled,
				ValidateJSON: map[string]any{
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
				Field:    "grand_total",
				Type:     "number",
				Label:    "合计的两倍",
				Status:   model.FieldStatusEnabled,
				FormulaJSON: model.JSONObject{
					"expression":      "total * 2",
					"result_type":     "number",
					"formula_version": 1,
					"null_policy":     "propagate",
				},
			},
		}
		if err := tx.Create(&parentFields).Error; err != nil {
			return err
		}
		parentTable := EntityTableName(parent.APIName)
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
				grand_total numeric(16,2)
			)
		`, parentTable)).Error; err != nil {
			return err
		}

		child := &model.Entity{
			Name:            "主从明细",
			APIName:         fmt.Sprintf("md_child_%d", suffix),
			TitleField:      "name",
			AclMode:         model.AclModeAll,
			FieldAclEnabled: true,
			Status:          model.EntityStatusPublished,
		}
		if err := tx.Create(child).Error; err != nil {
			return err
		}
		childFields := []model.EntityField{
			{
				EntityID: child.ID,
				Field:    "name",
				Type:     "input",
				Label:    "明细名称",
				Status:   model.FieldStatusEnabled,
				ValidateJSON: map[string]any{
					"required": true,
				},
			},
			{
				EntityID: child.ID,
				Field:    "amount",
				Type:     "number",
				Label:    "金额",
				Status:   model.FieldStatusEnabled,
			},
			{
				EntityID: child.ID,
				Field:    "secret",
				Type:     "input",
				Label:    "隐藏字段",
				Status:   model.FieldStatusEnabled,
			},
		}
		if err := tx.Create(&childFields).Error; err != nil {
			return err
		}
		for _, field := range childFields {
			if field.Field == "secret" {
				continue
			}
			if err := tx.Create(&model.EntityFieldAcl{
				EntityID: child.ID,
				RoleID:   role.ID,
				FieldID:  field.ID,
				Access:   FieldAccessEdit,
			}).Error; err != nil {
				return err
			}
		}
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
				amount numeric(16,2),
				secret varchar(255) NOT NULL DEFAULT ''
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
			FieldFiltersJSON:    model.JSONObject{},
			DisplayFieldsJSON:   []string{},
			SortJSON:            model.JSONObject{},
			SubtableJSON: model.JSONObject{
				"min_rows":         1,
				"max_rows":         2,
				"allow_add":        true,
				"allow_delete":     true,
				"allow_copy":       true,
				"allow_sort":       true,
				"summary_position": "top",
				"columns": []MasterDetailColumnConfig{
					{Field: "name", Permission: MasterDetailColumnEdit},
					{Field: "amount", Permission: MasterDetailColumnEdit},
					{Field: "secret", Permission: MasterDetailColumnHidden},
				},
			},
			WritebackJSON: model.JSONObject{},
		}
		if err := tx.Create(relation).Error; err != nil {
			return err
		}
		uid, deptID := user.ID, user.DeptID
		now := "2026-12-24T10:00:00+08:00"
		emptyActions := []EntityAutomationActionInput{}
		parentAutomation, err := SaveEntityAutomation(tx, uid, parent.ID, 0, EntityAutomationInput{
			Name: "父记录新建后登记", TriggerType: "after_create", TriggerJSON: map[string]any{},
			ConditionJSON: map[string]any{}, Enabled: true, RunAsUID: uid,
			FailurePolicy: "pause", Actions: &emptyActions,
		})
		if err != nil {
			return err
		}

		if _, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			map[string]any{"name": "回滚主表"},
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{
					{
						Operation:   "create",
						ClientRowID: "ok",
						Fields:      map[string]any{"name": "合法行", "amount": 10},
					},
					{
						Operation:   "create",
						ClientRowID: "bad",
						Fields:      map[string]any{"name": ""},
					},
				},
			}},
			fmt.Sprintf("atomic-%d", suffix),
		); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid row error = %v, want ErrValidateFailed", err)
		}
		var failedParents int64
		if err := tx.Table(parentTable).
			Where("title = ?", "回滚主表").Count(&failedParents).Error; err != nil {
			return err
		}
		if failedParents != 0 {
			return fmt.Errorf("failed aggregate left %d parent rows", failedParents)
		}
		var failedOperations int64
		if err := tx.Model(&model.EntityMasterDetailOperation{}).
			Where("request_id = ?", fmt.Sprintf("atomic-%d", suffix)).
			Count(&failedOperations).Error; err != nil {
			return err
		}
		if failedOperations != 0 {
			return fmt.Errorf("failed aggregate left %d idempotency rows", failedOperations)
		}

		createRequestID := fmt.Sprintf("create-%d", suffix)
		createChanges := []MasterDetailChange{{
			RelationID: relation.ID,
			Rows: []MasterDetailRow{
				{
					Operation:   "create",
					ClientRowID: "tmp-a",
					Fields:      map[string]any{"name": "行一", "amount": 10},
				},
				{
					Operation:   "create",
					ClientRowID: "tmp-b",
					Fields:      map[string]any{"name": "行二", "amount": 20},
				},
			},
		}}
		if _, err := SaveUniqueRule(tx, uid, parent.ID, UniqueRuleInput{
			RuleKey: "uk_parent_name", Name: "父记录名称", Enabled: true, Fields: []string{"name"},
		}); err != nil {
			return err
		}
		emptyID, err := rawInsertReturningID(tx, parentTable, map[string]any{"name": ""})
		if err != nil {
			return err
		}
		created, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			map[string]any{"name": "主记录"},
			createChanges,
			createRequestID,
		)
		if err != nil {
			return err
		}
		if err := tx.Table(parentTable).Where("id = ?", emptyID).Update("is_deleted", 1).Error; err != nil {
			return err
		}
		var parentRuns int64
		if err := tx.Model(&model.EntityAutomationRun{}).
			Where("automation_id = ? AND record_id = ?", parentAutomation.ID, created.ID).
			Count(&parentRuns).Error; err != nil {
			return err
		}
		if parentRuns != 1 {
			return fmt.Errorf("master-detail parent automation runs = %d, want 1", parentRuns)
		}
		if len(created.Details) != 1 ||
			len(created.Details[0].Created) != 2 {
			return fmt.Errorf("create mappings = %+v", created.Details)
		}
		replayed, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			map[string]any{"name": "主记录"},
			createChanges,
			createRequestID,
		)
		if err != nil {
			return err
		}
		if replayed.ID != created.ID ||
			replayed.Details[0].Created[0].ID !=
				created.Details[0].Created[0].ID ||
			replayed.Details[0].Created[1].ID !=
				created.Details[0].Created[1].ID {
			return fmt.Errorf(
				"idempotent replay changed mapping: first=%+v replay=%+v",
				created, replayed,
			)
		}
		var childCount int64
		if err := tx.Table(childTable).
			Where("master_id = ? AND is_deleted = 0", created.ID).
			Count(&childCount).Error; err != nil {
			return err
		}
		if childCount != 2 {
			return fmt.Errorf("idempotent create produced %d rows", childCount)
		}
		var aggregateRow struct {
			Total      string
			GrandTotal string
		}
		if err := tx.Table(parentTable).
			Select("total::text AS total, grand_total::text AS grand_total").
			Where("id = ?", created.ID).
			Scan(&aggregateRow).Error; err != nil {
			return err
		}
		childDetail, err := GetEntity(tx, child.ID)
		if err != nil {
			return err
		}
		ownedID := created.Details[0].Created[0].ID
		if err := UpdateRecord(tx, child, childDetail.Fields, uid, deptID, true, ownedID,
			map[string]any{"amount": 100}, time.Now()); !errors.Is(err, ErrMasterDetailOwnership) {
			return fmt.Errorf("direct detail update = %v", err)
		}
		if err := DeleteRecord(tx, child, uid, deptID, true, ownedID); !errors.Is(err, ErrMasterDetailOwnership) {
			return fmt.Errorf("direct detail deletion = %v", err)
		}
		for _, invalid := range []map[string]any{
			{"master_id": created.ID, "status": 0, "amount": 100},
			{"master_id": created.ID, "is_deleted": 1, "amount": 100},
		} {
			if err := tx.Table(childTable).Create(invalid).Error; err != nil {
				return err
			}
		}
		for _, check := range []struct{ function, source, want string }{
			{"sum", "amount", "30"}, {"count", "", "2"}, {"count", "amount", "2"},
		} {
			value, err := loadMasterDetailAggregateValue(tx, created.ID, childDetail, fieldIndex(parentFields)["total"],
				MasterDetailAggregateConfig{Function: check.function, SourceField: check.source})
			if err != nil || fmt.Sprint(value) != check.want {
				return fmt.Errorf("active %s(%s) = %v, want %s, err = %v", check.function, check.source, value, check.want, err)
			}
		}
		if err := tx.Table(childTable).Where("master_id = ? AND amount = ?", created.ID, 100).Delete(&map[string]any{}).Error; err != nil {
			return err
		}
		if aggregateRow.Total != "30.00" ||
			aggregateRow.GrandTotal != "60.00" {
			return fmt.Errorf(
				"created aggregate = %+v, want total=30.00 grand_total=60.00",
				aggregateRow,
			)
		}
		if _, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			map[string]any{"name": "被篡改"},
			createChanges,
			createRequestID,
		); !errors.Is(err, ErrMasterDetailIdempotency) {
			return fmt.Errorf("changed replay error = %v", err)
		}

		if err := tx.Table(childTable).
			Where("id = ?", created.Details[0].Created[0].ID).
			Update("secret", "must-not-leak").Error; err != nil {
			return err
		}
		lists, err := ListMasterDetailRows(
			tx,
			parent,
			parentFields,
			[]model.EntityRelation{*relation},
			created.ID,
			0,
			uid,
			deptID,
			false,
			1,
			100,
		)
		if err != nil {
			return err
		}
		if len(lists) != 1 || lists[0].Total != 2 {
			return fmt.Errorf("related lists = %+v", lists)
		}
		for _, row := range lists[0].Rows {
			if _, leaked := row["secret"]; leaked {
				return fmt.Errorf("hidden child field leaked: %#v", row)
			}
		}
		for _, field := range lists[0].Fields {
			if field.Field == "secret" {
				return fmt.Errorf("hidden field metadata leaked: %+v", field)
			}
		}
		if len(lists[0].Summaries) != 1 || lists[0].Summaries[0].Field != "total" {
			return fmt.Errorf("saved summaries = %+v", lists[0].Summaries)
		}
		var amountACL model.EntityFieldAcl
		if err := tx.Where(
			"entity_id = ? AND role_id = ? AND field_id = ?",
			child.ID, role.ID, childFields[1].ID,
		).First(&amountACL).Error; err != nil {
			return err
		}
		if err := tx.Delete(&amountACL).Error; err != nil {
			return err
		}
		hiddenSummaryLists, err := ListMasterDetailRows(
			tx,
			parent,
			parentFields,
			[]model.EntityRelation{*relation},
			created.ID,
			0,
			uid,
			deptID,
			false,
			1,
			100,
		)
		if err != nil {
			return err
		}
		if len(hiddenSummaryLists) != 1 ||
			len(hiddenSummaryLists[0].Summaries) != 0 {
			return fmt.Errorf(
				"hidden aggregate source leaked summaries: %+v",
				hiddenSummaryLists,
			)
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: child.ID,
			RoleID:   role.ID,
			FieldID:  childFields[1].ID,
			Access:   FieldAccessEdit,
		}).Error; err != nil {
			return err
		}
		hiddenColumnRelation := *relation
		hiddenColumnRelation.SubtableJSON = model.JSONObject{
			"columns": []MasterDetailColumnConfig{
				{Field: "name", Permission: MasterDetailColumnEdit},
				{Field: "amount", Permission: MasterDetailColumnHidden},
			},
		}
		hiddenColumnLists, err := ListMasterDetailRows(
			tx, parent, parentFields, []model.EntityRelation{hiddenColumnRelation},
			created.ID, 0, uid, deptID, false, 1, 100,
		)
		if err != nil {
			return err
		}
		if len(hiddenColumnLists) != 1 || len(hiddenColumnLists[0].Summaries) != 0 {
			return fmt.Errorf("hidden subtable column leaked summaries: %+v", hiddenColumnLists)
		}
		if err := tx.Model(child).Update("acl_mode", model.AclModePrivate).Error; err != nil {
			return err
		}
		hiddenRowID := created.Details[0].Created[0].ID
		if err := tx.Table(childTable).Where("id = ?", hiddenRowID).Update("owner", uid+100).Error; err != nil {
			return err
		}
		scopedLists, err := ListMasterDetailRows(
			tx, parent, parentFields, []model.EntityRelation{*relation},
			created.ID, 0, uid, deptID, false, 1, 100,
		)
		if err != nil {
			return err
		}
		if len(scopedLists) != 1 || scopedLists[0].Total != 1 || len(scopedLists[0].Summaries) != 0 {
			return fmt.Errorf("restricted detail rows leaked full summaries: %+v", scopedLists)
		}
		if err := tx.Table(childTable).Where("id = ?", hiddenRowID).Update("owner", uid).Error; err != nil {
			return err
		}
		if err := tx.Model(child).Update("acl_mode", model.AclModeAll).Error; err != nil {
			return err
		}
		if lists[0].Subtable.MinRows != 1 ||
			lists[0].Subtable.MaxRows != 2 ||
			lists[0].Subtable.SummaryPosition != "top" {
			return fmt.Errorf("subtable config = %+v", lists[0].Subtable)
		}
		for _, column := range lists[0].Subtable.Columns {
			if column.Field == "secret" {
				return fmt.Errorf(
					"hidden subtable column metadata leaked: %+v",
					column,
				)
			}
		}

		rows := append([]map[string]any{}, lists[0].Rows...)
		rowA := rows[0]
		rowB := rows[1]
		if rowA["name"] != "行一" {
			rowA, rowB = rowB, rowA
		}
		oldParentVersion := created.UpdateTime
		updateRequestID := fmt.Sprintf("update-%d", suffix)
		sortFirst, sortLast := 1, 5
		updated, err := UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "主记录已改"},
			oldParentVersion,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{
					{
						Operation:  "update",
						ID:         mustTestInt64(rowA["id"]),
						UpdateTime: rowA["update_time"],
						SortNo:     &sortLast,
						Fields:     map[string]any{"name": "行一改"},
					},
					{
						Operation:  "delete",
						ID:         mustTestInt64(rowB["id"]),
						UpdateTime: rowB["update_time"],
					},
					{
						Operation:   "create",
						ClientRowID: "tmp-c",
						SortNo:      &sortFirst,
						Fields:      map[string]any{"name": "行三"},
					},
				},
			}},
			updateRequestID,
		)
		if err != nil {
			return err
		}
		if updated.UpdateTime == nil ||
			updated.UpdateTime.Equal(*oldParentVersion) {
			return fmt.Errorf(
				"parent version did not advance: old=%v new=%v",
				oldParentVersion, updated.UpdateTime,
			)
		}
		if err := tx.Table(parentTable).
			Select("total::text AS total, grand_total::text AS grand_total").
			Where("id = ?", created.ID).
			Scan(&aggregateRow).Error; err != nil {
			return err
		}
		if aggregateRow.Total != "10.00" ||
			aggregateRow.GrandTotal != "20.00" {
			return fmt.Errorf(
				"updated aggregate = %+v, want total=10.00 grand_total=20.00",
				aggregateRow,
			)
		}

		replayedUpdate, err := UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "主记录已改"},
			oldParentVersion,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{
					{
						Operation:  "update",
						ID:         mustTestInt64(rowA["id"]),
						UpdateTime: rowA["update_time"],
						SortNo:     &sortLast,
						Fields:     map[string]any{"name": "行一改"},
					},
					{
						Operation:  "delete",
						ID:         mustTestInt64(rowB["id"]),
						UpdateTime: rowB["update_time"],
					},
					{
						Operation:   "create",
						ClientRowID: "tmp-c",
						SortNo:      &sortFirst,
						Fields:      map[string]any{"name": "行三"},
					},
				},
			}},
			updateRequestID,
		)
		if err != nil {
			return err
		}
		if replayedUpdate.Details[0].Created[0].ID !=
			updated.Details[0].Created[0].ID {
			return fmt.Errorf("update replay changed mapping: %+v", replayedUpdate)
		}
		currentLists, err := ListMasterDetailRows(
			tx,
			parent,
			parentFields,
			[]model.EntityRelation{*relation},
			created.ID,
			relation.ID,
			uid,
			deptID,
			false,
			1,
			100,
		)
		if err != nil {
			return err
		}
		if len(currentLists) != 1 || len(currentLists[0].Rows) != 2 {
			return fmt.Errorf(
				"updated related list = %+v", currentLists,
			)
		}
		if currentLists[0].Rows[0]["name"] != "行三" ||
			currentLists[0].Rows[1]["name"] != "行一改" {
			return fmt.Errorf(
				"sorted rows = %+v, want 行三 then 行一改",
				currentLists[0].Rows,
			)
		}
		var currentRowA map[string]any
		var currentRowC map[string]any
		for _, row := range currentLists[0].Rows {
			if mustTestInt64(row["id"]) == mustTestInt64(rowA["id"]) {
				currentRowA = row
			}
			if row["name"] == "行三" {
				currentRowC = row
			}
		}
		if currentRowA == nil {
			return errors.New("updated row A not found")
		}
		if currentRowC == nil {
			return errors.New("created row C not found")
		}
		_, err = UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "不应超过上限"},
			updated.UpdateTime,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "overflow",
					Fields:      map[string]any{"name": "超限行"},
				}},
			}},
			fmt.Sprintf("overflow-%d", suffix),
		)
		if !errors.Is(err, ErrMasterDetailRequest) {
			return fmt.Errorf("max rows error = %v", err)
		}
		_, err = UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "不应清空"},
			updated.UpdateTime,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{
					{
						Operation:  "delete",
						ID:         mustTestInt64(currentRowA["id"]),
						UpdateTime: currentRowA["update_time"],
					},
					{
						Operation:  "delete",
						ID:         mustTestInt64(currentRowC["id"]),
						UpdateTime: currentRowC["update_time"],
					},
				},
			}},
			fmt.Sprintf("min-rows-%d", suffix),
		)
		if !errors.Is(err, ErrMasterDetailRequest) {
			return fmt.Errorf("min rows error = %v", err)
		}

		if _, err := UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "不应提交"},
			oldParentVersion,
			nil,
			fmt.Sprintf("stale-parent-%d", suffix),
		); !errors.Is(err, ErrVersionConflict) {
			return fmt.Errorf("stale parent error = %v", err)
		}

		_, err = UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "不应提交"},
			updated.UpdateTime,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:  "update",
					ID:         mustTestInt64(rowA["id"]),
					UpdateTime: rowA["update_time"],
					Fields:     map[string]any{"name": "不应提交"},
				}},
			}},
			fmt.Sprintf("stale-row-%d", suffix),
		)
		if !errors.Is(err, ErrVersionConflict) {
			return fmt.Errorf("stale row error = %v", err)
		}
		if _, err := GetRecord(
			tx,
			parent,
			parentFields,
			[]model.EntityRelation{*relation},
			created.ID,
			uid,
			deptID,
			false,
		); err != nil {
			return err
		}
		var rolledBackName string
		if err := tx.Table(parentTable).
			Where("id = ?", created.ID).
			Pluck("name", &rolledBackName).Error; err != nil {
			return err
		}
		if rolledBackName != "主记录已改" {
			return fmt.Errorf(
				"stale row updated parent name to %q", rolledBackName,
			)
		}

		other, err := CreateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			map[string]any{"name": "另一主表"},
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "other",
					Fields:      map[string]any{"name": "别家明细"},
				}},
			}},
			fmt.Sprintf("other-%d", suffix),
		)
		if err != nil {
			return err
		}
		_, err = UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "越权移动"},
			updated.UpdateTime,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:  "update",
					ID:         other.Details[0].Created[0].ID,
					UpdateTime: now,
					Fields:     map[string]any{"name": "越权"},
				}},
			}},
			fmt.Sprintf("foreign-%d", suffix),
		)
		if !errors.Is(err, ErrMasterDetailOwnership) {
			return fmt.Errorf("foreign row error = %v", err)
		}
		if err := tx.Table(parentTable).
			Where("id = ?", created.ID).
			Pluck("name", &rolledBackName).Error; err != nil {
			return err
		}
		if rolledBackName != "主记录已改" {
			return fmt.Errorf(
				"foreign row update partially changed parent to %q",
				rolledBackName,
			)
		}

		_, err = UpdateRecordWithDetails(
			tx,
			parent,
			parentFields,
			uid,
			deptID,
			false,
			created.ID,
			map[string]any{"name": "隐藏字段不应成功"},
			updated.UpdateTime,
			[]MasterDetailChange{{
				RelationID: relation.ID,
				Rows: []MasterDetailRow{{
					Operation:  "update",
					ID:         mustTestInt64(rowA["id"]),
					UpdateTime: currentRowA["update_time"],
					Fields:     map[string]any{"secret": "越权"},
				}},
			}},
			fmt.Sprintf("hidden-%d", suffix),
		)
		if !errors.Is(err, ErrNoPermission) {
			return fmt.Errorf("hidden field write error = %v", err)
		}

		var summaryAudits int64
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND field = ?",
				parentTable,
				created.ID,
				fmt.Sprintf("master_detail.%d", relation.ID),
			).
			Count(&summaryAudits).Error; err != nil {
			return err
		}
		if summaryAudits == 0 {
			return errors.New("master detail write has no aggregate audit")
		}
		var expected float64
		if err := tx.Table(parentTable).Where("id = ?", created.ID).Pluck("total", &expected).Error; err != nil {
			return err
		}
		if err := tx.Table(parentTable).Where("id = ?", created.ID).Updates(map[string]any{
			"total": -1, "grand_total": -2, "update_time": time.Now().Add(-time.Hour),
		}).Error; err != nil {
			return err
		}
		task, err := CreateMaintenanceTask(tx, uid, parent.ID, MaintenanceTaskInput{
			FieldID: fieldIndex(parentFields)["total"].ID, TaskType: "recalculate_formula",
		})
		if err != nil {
			return err
		}
		if _, err := RunMaintenanceTask(tx, uid, deptID, parent.ID, task.ID, 10); err != nil {
			return err
		}
		var restored int64
		if err := tx.Table(parentTable).Where("id = ? AND total = ? AND grand_total = ?", created.ID, expected, expected*2).Count(&restored).Error; err != nil {
			return err
		}
		if restored != 1 {
			return fmt.Errorf("aggregate and dependent formula not restored, expected total %v", expected)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("master detail write test error = %v", err)
	}
}

func mustTestInt64(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	default:
		panic(fmt.Sprintf("unexpected int64 value %#v", value))
	}
}
