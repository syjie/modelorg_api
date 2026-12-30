package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestEntitySimulationUsesFormalRulesWithoutWritesAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback simulation test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		entity := &model.Entity{
			Name: "模拟测试", APIName: fmt.Sprintf("sim_%d", suffix),
			TitleField: "name", AclMode: model.AclModeAll,
			FieldAclEnabled: true, Status: model.EntityStatusPublished,
		}
		if err := tx.Create(entity).Error; err != nil {
			return err
		}
		fields := []model.EntityField{
			{
				EntityID: entity.ID, Field: "name", Type: "input", Label: "名称",
				Status:       model.FieldStatusEnabled,
				ValidateJSON: model.JSONObject{"required": true},
			},
			{
				EntityID: entity.ID, Field: "secret", Type: "input", Label: "只读",
				Status: model.FieldStatusEnabled,
			},
			{
				EntityID: entity.ID, Field: "salary", Type: "number", Label: "隐藏",
				Status: model.FieldStatusEnabled,
			},
			{
				EntityID: entity.ID, Field: "customer", Type: "lookup", Label: "关联",
				Status: model.FieldStatusEnabled,
			},
			{
				EntityID: entity.ID, Field: "serial_no", Type: "serial", Label: "流水号",
				Status: model.FieldStatusEnabled,
			},
			{
				EntityID: entity.ID, Field: "day", Type: "date", Label: "日期",
				Status: model.FieldStatusEnabled, DefaultSource: DefaultSourceDate,
			},
		}
		if err := tx.Create(&fields).Error; err != nil {
			return err
		}
		fieldByName := fieldIndex(fields)
		table := EntityTableName(entity.APIName)
		ddl := fmt.Sprintf(`CREATE TABLE %s (
			id bigserial PRIMARY KEY,
			title varchar(255) NOT NULL DEFAULT '',
			owner bigint NOT NULL DEFAULT 0,
			owner_dept bigint NOT NULL DEFAULT 0,
			is_deleted smallint NOT NULL DEFAULT 0,
			status int NOT NULL DEFAULT 1,
			master_id bigint NOT NULL DEFAULT 0,
			sort_no bigint NOT NULL DEFAULT 0,
			name varchar(255), secret varchar(255), salary numeric(16,2),
			customer_id bigint NOT NULL DEFAULT 0, serial_no varchar(64),
			day date
		)`, table)
		if err := tx.Exec(ddl).Error; err != nil {
			return err
		}
		child := &model.Entity{
			Name: "模拟明细", APIName: fmt.Sprintf("sim_child_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusPublished,
		}
		if err := tx.Create(child).Error; err != nil {
			return err
		}
		childTable := EntityTableName(child.APIName)
		if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
			id bigserial PRIMARY KEY, title varchar(255) NOT NULL DEFAULT '',
			owner bigint NOT NULL DEFAULT 0, owner_dept bigint NOT NULL DEFAULT 0,
			is_deleted smallint NOT NULL DEFAULT 0, master_id bigint NOT NULL DEFAULT 0,
			sort_no bigint NOT NULL DEFAULT 0
		)`, childTable)).Error; err != nil {
			return err
		}
		user := &model.User{
			Username: fmt.Sprintf("sim_user_%d", suffix), Nickname: "模拟用户",
			DeptID: 11, Status: model.UserStatusEnabled,
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		role := &model.Role{
			Name: "模拟角色", Code: fmt.Sprintf("sim%d", suffix%100000000), Status: 1,
		}
		if err := tx.Create(role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{UserID: user.ID, RoleID: role.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: entity.ID, RoleID: role.ID,
			CanView: true, CanCreate: true, CanEdit: true, CanDelete: true,
		}).Error; err != nil {
			return err
		}
		grants := []model.EntityFieldAcl{
			{EntityID: entity.ID, RoleID: role.ID, FieldID: fieldByName["name"].ID, Access: FieldAccessEdit},
			{EntityID: entity.ID, RoleID: role.ID, FieldID: fieldByName["secret"].ID, Access: FieldAccessRead},
			{EntityID: entity.ID, RoleID: role.ID, FieldID: fieldByName["customer"].ID, Access: FieldAccessEdit},
			{EntityID: entity.ID, RoleID: role.ID, FieldID: fieldByName["serial_no"].ID, Access: FieldAccessRead},
			{EntityID: entity.ID, RoleID: role.ID, FieldID: fieldByName["day"].ID, Access: FieldAccessEdit},
		}
		if err := tx.Create(&grants).Error; err != nil {
			return err
		}
		menu := &model.Menu{
			Title: "模拟菜单", TargetType: model.MenuTargetTypeEntity,
			TargetID: entity.ID, Status: 1,
		}
		if err := tx.Create(menu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
			return err
		}
		record := map[string]any{
			"title": "已有记录", "name": "已有", "owner": int64(999),
			"owner_dept": int64(99), "is_deleted": 0,
		}
		if err := tx.Table(table).Create(record).Error; err != nil {
			return err
		}
		var recordID int64
		if err := tx.Table(table).Select("id").Order("id DESC").Limit(1).Scan(&recordID).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityRelation{
			EntityID: entity.ID, Type: "lookup", FieldID: fieldByName["customer"].ID,
			TargetEntityID: entity.ID, RelationName: "customer",
			InverseRelationName: "orders", TitleField: "name",
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityUniqueRule{
			EntityID: entity.ID, RuleKey: "sim_unique_name", Name: "名称唯一",
			FieldsJSON: []string{"name"}, Enabled: true,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityUniqueRule{
			EntityID: entity.ID, RuleKey: "sim_unique_day", Name: "日期唯一",
			FieldsJSON: []string{"day"}, IgnoreEmpty: true, Enabled: true,
		}).Error; err != nil {
			return err
		}
		relation := &model.EntityRelation{
			EntityID: entity.ID, Type: "master_detail", TargetEntityID: child.ID,
			RelationName: "lines", InverseRelationName: "master", CascadeDelete: false,
		}
		if err := tx.Create(relation).Error; err != nil {
			return err
		}
		if err := tx.Table(childTable).Create(map[string]any{
			"title": "明细", "master_id": recordID, "owner": user.ID,
			"owner_dept": user.DeptID, "is_deleted": 0,
		}).Error; err != nil {
			return err
		}
		blockedUser := &model.User{
			Username: fmt.Sprintf("sim_block_%d", suffix), Nickname: "无权限",
			DeptID: 12, Status: model.UserStatusEnabled,
		}
		if err := tx.Create(blockedUser).Error; err != nil {
			return err
		}
		actor := SimulationActor{UID: user.ID, DeptID: user.DeptID}
		fixedTime := "2026-02-03T23:30:00Z"
		created, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			FixedTime: fixedTime,
			Sample: map[string]any{
				"name": "新记录", "customer": recordID,
			},
		})
		if err != nil {
			return err
		}
		if !created.Allowed || created.GeneratedTitle != "新记录" {
			return fmt.Errorf("create simulation = %+v", created)
		}
		if got := simulationField(created, "day").Final; got != "2026-02-04" {
			return fmt.Errorf("fixed default date = %#v", got)
		}
		if simulationField(created, "serial_no").Generated == "" {
			return fmt.Errorf("serial placeholder missing: %+v", created.Fields)
		}
		readonlyInput, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			Sample: map[string]any{
				"name": "只读输入", "secret": "不应写入", "salary": 88,
				"customer": recordID,
			},
		})
		if err != nil {
			return err
		}
		if readonlyInput.Allowed ||
			simulationField(readonlyInput, "name").Final != nil ||
			simulationField(readonlyInput, "secret").Final != nil ||
			simulationField(readonlyInput, "salary").Input != nil {
			return fmt.Errorf("readonly or hidden input was accepted or leaked: %+v", readonlyInput)
		}

		invalidRelation, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			Sample: map[string]any{"name": "错误关联", "customer": int64(9999999)},
		})
		if err != nil {
			return err
		}
		if invalidRelation.Allowed || simulationField(invalidRelation, "name").Final != nil {
			return fmt.Errorf("invalid relation produced proposed write: %+v", invalidRelation)
		}
		missingRequired, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			Sample: map[string]any{"customer": recordID},
		})
		if err != nil {
			return err
		}
		if missingRequired.Allowed || simulationField(missingRequired, "day").Final != nil {
			return fmt.Errorf("failed field validation was marked allowed: %+v", missingRequired)
		}
		if missingRequired.GeneratedTitle != "" {
			return fmt.Errorf("failed field validation kept generated title: %q", missingRequired.GeneratedTitle)
		}
		invalidDate, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			Sample: map[string]any{
				"name": "非法日期", "day": "not-a-date", "customer": recordID,
			},
		})
		if err != nil {
			return fmt.Errorf("invalid unique date reached database query: %w", err)
		}
		if invalidDate.Allowed ||
			simulationField(invalidDate, "day").Final != nil ||
			invalidDate.GeneratedTitle != "" {
			return fmt.Errorf("invalid unique date kept proposals: %+v", invalidDate)
		}
		uniqueConflict, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "create", RecordScope: "all",
			Sample: map[string]any{"name": "已有", "customer": recordID},
		})
		if err != nil {
			return err
		}
		if uniqueConflict.Allowed || simulationField(uniqueConflict, "name").Final != nil {
			return fmt.Errorf("unique conflict was marked allowed: %+v", uniqueConflict)
		}
		if uniqueConflict.GeneratedTitle != "" {
			return fmt.Errorf("unique conflict kept generated title: %q", uniqueConflict.GeneratedTitle)
		}

		outOfScope, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "view", RecordID: recordID,
			RecordScope: "own",
		})
		if err != nil {
			return err
		}
		if outOfScope.Allowed || simulationField(outOfScope, "name").Final != nil {
			return fmt.Errorf("out-of-scope record exposed: %+v", outOfScope)
		}
		blockedDelete, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: blockedUser.ID, Operation: "delete", RecordID: recordID,
			RecordScope: "all",
		})
		if err != nil {
			return err
		}
		if blockedDelete.Allowed || blockedDelete.DeleteImpact != nil {
			return fmt.Errorf("unauthorized delete returned impact: %+v", blockedDelete)
		}
		nonCascade, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "delete", RecordID: recordID,
			RecordScope: "all",
		})
		if err != nil {
			return err
		}
		if nonCascade.Allowed || nonCascade.DeleteImpact == nil ||
			nonCascade.DeleteImpact.RelationCount == 0 {
			return fmt.Errorf("non-cascade delete not blocked: %+v", nonCascade)
		}
		if err := tx.Model(relation).Update("cascade_delete", true).Error; err != nil {
			return err
		}
		businessBefore, err := simulationTableCount(tx, table)
		if err != nil {
			return err
		}
		childBefore, err := simulationTableCount(tx, childTable)
		if err != nil {
			return err
		}
		var serialBefore, auditBefore, indexBefore int64
		if err := tx.Model(&model.EntitySerial{}).
			Where("entity_id = ?", entity.ID).Count(&serialBefore).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.SystemLog{}).Count(&auditBefore).Error; err != nil {
			return err
		}
		if err := tx.Table("pg_indexes").Where("tablename = ?", table).
			Count(&indexBefore).Error; err != nil {
			return err
		}
		cascade, err := SimulateEntity(tx, actor, entity.ID, EntitySimulationInput{
			IdentityUID: user.ID, Operation: "delete", RecordID: recordID,
			RecordScope: "all",
		})
		if err != nil {
			return err
		}
		if !cascade.Allowed || cascade.DeleteImpact == nil ||
			cascade.DeleteImpact.RecordCount == 0 {
			return fmt.Errorf("cascade delete preview = %+v", cascade)
		}
		businessAfter, _ := simulationTableCount(tx, table)
		childAfter, _ := simulationTableCount(tx, childTable)
		var serialAfter, auditAfter, indexAfter int64
		_ = tx.Model(&model.EntitySerial{}).Where("entity_id = ?", entity.ID).Count(&serialAfter).Error
		_ = tx.Model(&model.SystemLog{}).Count(&auditAfter).Error
		_ = tx.Table("pg_indexes").Where("tablename = ?", table).Count(&indexAfter).Error
		if businessBefore != businessAfter || childBefore != childAfter ||
			serialBefore != serialAfter || auditBefore != auditAfter ||
			indexBefore != indexAfter {
			return fmt.Errorf(
				"simulation changed state: business %d/%d child %d/%d serial %d/%d audit %d/%d index %d/%d",
				businessBefore, businessAfter, childBefore, childAfter,
				serialBefore, serialAfter, auditBefore, auditAfter, indexBefore, indexAfter,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("simulation postgres test: %v", err)
	}
}

func simulationField(result *EntitySimulationResult, field string) SimulationField {
	for _, item := range result.Fields {
		if item.Field == field {
			return item
		}
	}
	return SimulationField{}
}

func simulationTableCount(db *gorm.DB, table string) (int64, error) {
	var count int64
	err := db.Table(table).Count(&count).Error
	return count, err
}
