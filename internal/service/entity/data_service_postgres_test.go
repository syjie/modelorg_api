package entity

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openEntityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	return db
}

func TestRecordRequiredAndDefaultsAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback test transaction")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		apiName := fmt.Sprintf("a6a7_%d", suffix)
		table := EntityTableName(apiName)
		ddl := fmt.Sprintf(`CREATE TABLE %s (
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
			email varchar(255) NOT NULL DEFAULT '',
			code varchar(255) NOT NULL DEFAULT '',
			amount numeric(16,2),
			dept_id bigint NOT NULL DEFAULT 0,
			tags varchar(64)[],
			day date,
			moment timestamptz,
			remark text
		)`, table)
		if err := tx.Exec(ddl).Error; err != nil {
			return err
		}
		e := &model.Entity{
			Name:    "A6A7 测试实体",
			APIName: apiName,
			Status:  model.EntityStatusPublished,
			AclMode: model.AclModeAll,
		}
		fields := []model.EntityField{
			{
				Field: "name", Type: "input", Label: "姓名", Status: model.FieldStatusEnabled,
				ValidateJSON: map[string]any{"required": true},
			},
			{
				Field: "email", Type: "input", Label: "邮箱", Status: model.FieldStatusEnabled,
				ValidateJSON: map[string]any{"format": "email"},
			},
			{
				Field: "code", Type: "input", Label: "编号", Status: model.FieldStatusEnabled,
				ValidateJSON:  map[string]any{"required": true},
				DefaultSource: DefaultSourceFixed,
				PropsJSON:     map[string]any{"customDefaultValue": "AUTO"},
			},
			{Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled},
			{
				Field: "dept_id", Type: "department", Label: "部门", Status: model.FieldStatusEnabled,
				DefaultSource: "填单人部门",
			},
			{Field: "tags", Type: "checkbox", Label: "标签", Status: model.FieldStatusEnabled},
			{
				Field: "day", Type: "date", Label: "日期", Status: model.FieldStatusEnabled,
				DefaultSource: "填写当天",
			},
			{
				Field: "moment", Type: "datetime", Label: "时间", Status: model.FieldStatusEnabled,
				DefaultSource: "提单时间",
			},
			{Field: "remark", Type: "textarea", Label: "备注", Status: model.FieldStatusEnabled},
		}

		if _, err := CreateRecord(tx, e, fields, 7, 12, true, map[string]any{
			"email": "missing-required@example.com",
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("missing required name error = %v, want ErrValidateFailed", err)
		}
		if _, err := CreateRecord(tx, e, fields, 7, 12, true, map[string]any{
			"name": "   ",
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("blank required name error = %v, want ErrValidateFailed", err)
		}
		if _, err := CreateRecord(tx, e, fields, 7, 12, true, map[string]any{
			"name": "张三", "email": "not-an-email",
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid email error = %v, want ErrValidateFailed", err)
		}

		id, err := CreateRecord(tx, e, fields, 7, 12, true, map[string]any{
			"name": "张三", "email": "zhangsan@example.com",
		})
		if err != nil {
			return err
		}
		var title string
		var code string
		var deptID int64
		var dayText string
		var momentNotNull bool
		if err := tx.Raw("SELECT title FROM "+table+" WHERE id = ?", id).Scan(&title).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT code FROM "+table+" WHERE id = ?", id).Scan(&code).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT dept_id FROM "+table+" WHERE id = ?", id).Scan(&deptID).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT to_char(day, 'YYYY-MM-DD') FROM "+table+" WHERE id = ?", id).Scan(&dayText).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT moment IS NOT NULL FROM "+table+" WHERE id = ?", id).Scan(&momentNotNull).Error; err != nil {
			return err
		}
		if title != "张三" || code != "AUTO" || deptID != 12 || dayText != time.Now().Format("2006-01-02") || !momentNotNull {
			return fmt.Errorf("created defaults = title:%q code:%q dept:%d day:%q moment:%v", title, code, deptID, dayText, momentNotNull)
		}

		emptyValuesID, err := CreateRecord(tx, e, fields, 7, 12, true, map[string]any{
			"name": "赵六", "email": "zhaoliu@example.com",
			"code": "", "dept_id": nil, "day": "", "moment": "",
		})
		if err != nil {
			return fmt.Errorf("create with empty values should fall back to defaults: %w", err)
		}
		var emptyValueDefaults struct {
			Code        string
			DeptID      int64
			DayText     string
			MomentValid bool
		}
		if err := tx.Raw(`SELECT code, dept_id, to_char(day, 'YYYY-MM-DD') AS day_text,
			moment IS NOT NULL AS moment_valid
			FROM `+table+` WHERE id = ?`, emptyValuesID).Scan(&emptyValueDefaults).Error; err != nil {
			return err
		}
		if emptyValueDefaults.Code != "AUTO" || emptyValueDefaults.DeptID != 12 ||
			emptyValueDefaults.DayText != time.Now().Format("2006-01-02") ||
			!emptyValueDefaults.MomentValid {
			return fmt.Errorf("empty values did not resolve defaults: %+v", emptyValueDefaults)
		}

		emptyDefaultFields := append([]model.EntityField{}, fields...)
		emptyDefaultFields = append(emptyDefaultFields, model.EntityField{
			Field: "must_fill", Type: "input", Label: "必填空默认", Status: model.FieldStatusEnabled,
			ValidateJSON:  map[string]any{"required": true},
			DefaultSource: DefaultSourceFixed,
			PropsJSON:     map[string]any{"default_value": ""},
		})
		if _, err := CreateRecord(tx, e, emptyDefaultFields, 7, 12, true, map[string]any{
			"name": "王五", "email": "wangwu@example.com",
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("required field with empty fixed default error = %v, want ErrValidateFailed", err)
		}

		recordVersion := func() time.Time {
			var version time.Time
			if err := tx.Raw("SELECT update_time FROM "+table+" WHERE id = ?", id).Scan(&version).Error; err != nil {
				t.Fatalf("load record version: %v", err)
			}
			return version
		}

		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{"name": ""}, recordVersion()); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("clear required name error = %v, want ErrValidateFailed", err)
		}
		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{"name": " "}, recordVersion()); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("blank required name update error = %v, want ErrValidateFailed", err)
		}
		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{"email": "bad"}, recordVersion()); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid email update error = %v, want ErrValidateFailed", err)
		}

		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{
			"name":    "李四",
			"email":   "lisi@example.com",
			"amount":  nil,
			"dept_id": nil,
			"tags":    []any{},
			"day":     nil,
			"moment":  nil,
			"remark":  nil,
		}, recordVersion()); err != nil {
			return err
		}
		var cleared struct {
			Name        string
			Email       string
			AmountNull  bool
			DeptID      int64
			TagCount    int
			DayNull     bool
			MomentNull  bool
			RemarkValue string
		}
		if err := tx.Raw(`SELECT name, email, amount IS NULL AS amount_null, dept_id,
			COALESCE(array_length(tags, 1), 0) AS tag_count, day IS NULL AS day_null,
			moment IS NULL AS moment_null, remark AS remark_value
			FROM `+table+` WHERE id = ?`, id).Scan(&cleared).Error; err != nil {
			return err
		}
		if cleared.Name != "李四" || cleared.Email != "lisi@example.com" || !cleared.AmountNull ||
			cleared.DeptID != 0 || cleared.TagCount != 0 || !cleared.DayNull || !cleared.MomentNull ||
			cleared.RemarkValue != "" {
			return fmt.Errorf("cleared row = %+v", cleared)
		}

		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{
			"tags":   []any{"a", "b"},
			"moment": "2026-12-17 10:00:00+08:00",
		}, recordVersion()); err != nil {
			return err
		}
		var tagCount int
		var momentNotNullAfter bool
		if err := tx.Raw("SELECT COALESCE(array_length(tags, 1), 0) FROM "+table+" WHERE id = ?", id).Scan(&tagCount).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT moment IS NOT NULL FROM "+table+" WHERE id = ?", id).Scan(&momentNotNullAfter).Error; err != nil {
			return err
		}
		if tagCount != 2 || !momentNotNullAfter {
			return fmt.Errorf("array/datetime update = tags:%d moment:%v", tagCount, momentNotNullAfter)
		}
		e.TitleField = "name"
		if err := UpdateRecord(tx, e, fields, 7, 12, true, id, map[string]any{"name": "打印纸A4", "title": "旧标题"}, recordVersion()); err != nil {
			return err
		}
		var savedTitle string
		if err := tx.Table(table).Where("id = ?", id).Pluck("title", &savedTitle).Error; err != nil {
			return err
		}
		if savedTitle != "打印纸A4" {
			return fmt.Errorf("updated record title = %q, want 打印纸A4", savedTitle)
		}
		if err := UpdateRecordByAutomation(tx, e, fields, 7, 12, true, id, map[string]any{"name": "会议室打印纸"}); err != nil {
			return err
		}
		if err := tx.Table(table).Where("id = ?", id).Pluck("title", &savedTitle).Error; err != nil {
			return err
		}
		if savedTitle != "会议室打印纸" {
			return fmt.Errorf("automated record title = %q", savedTitle)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("record required/default test error = %v", err)
	}
}

func TestUpdateRecordOptimisticLockAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	suffix := time.Now().UnixNano()
	apiName := fmt.Sprintf("record_lock_%d", suffix)
	table := EntityTableName(apiName)
	if err := db.Exec(fmt.Sprintf(`CREATE TABLE %s (
		id bigserial PRIMARY KEY,
		title varchar(255) NOT NULL DEFAULT '',
		name varchar(255),
		owner bigint NOT NULL DEFAULT 0,
		owner_dept bigint NOT NULL DEFAULT 0,
		is_deleted smallint NOT NULL DEFAULT 0,
		create_uid bigint NOT NULL DEFAULT 0,
		update_uid bigint NOT NULL DEFAULT 0,
		create_time timestamptz NOT NULL DEFAULT now(),
		update_time timestamptz NOT NULL DEFAULT now()
	)`, table)).Error; err != nil {
		t.Fatalf("create record lock table: %v", err)
	}
	e := &model.Entity{
		Name: "并发更新测试", APIName: apiName, TitleField: "title",
		Status: model.EntityStatusPublished, AclMode: model.AclModeAll,
	}
	if err := db.Create(e).Error; err != nil {
		t.Fatalf("create record lock entity: %v", err)
	}
	fields := []model.EntityField{
		{EntityID: e.ID, Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
	}
	if err := db.Create(&fields).Error; err != nil {
		t.Fatalf("create record lock fields: %v", err)
	}
	version := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	var recordID int64
	if err := db.Raw(
		"INSERT INTO "+table+" (title, name, is_deleted, update_time, create_time) VALUES (?, ?, 0, ?, ?) RETURNING id",
		"并发记录", "initial", version, version,
	).Scan(&recordID).Error; err != nil {
		t.Fatalf("insert record lock row: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DROP TABLE IF EXISTS " + table)
		db.Where("entity_id = ?", e.ID).Delete(&model.EntityField{})
		db.Where("id = ?", e.ID).Delete(&model.Entity{})
		db.Where("table_name = ? AND pk_id = ?", table, recordID).Delete(&model.SystemLog{})
	})

	if err := UpdateRecord(db, e, fields, 1, 0, true, recordID, map[string]any{
		"name": "missing version",
	}, nil); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("missing update_time error = %v, want ErrValidateFailed", err)
	}

	const attempts = 20
	start := make(chan struct{})
	results := make(chan error, attempts)
	for index := 0; index < attempts; index++ {
		go func(value string) {
			<-start
			results <- UpdateRecord(db, e, fields, 1, 0, true, recordID, map[string]any{
				"name": value,
			}, version)
		}(fmt.Sprintf("value-%d", index))
	}
	close(start)
	successes, conflicts := 0, 0
	for index := 0; index < attempts; index++ {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrVersionConflict):
			conflicts++
		default:
			t.Fatalf("concurrent update error = %v", err)
		}
	}
	if successes != 1 || conflicts != attempts-1 {
		t.Fatalf("concurrent update results = %d success, %d conflict; want 1 and %d",
			successes, conflicts, attempts-1)
	}
}

func TestListEntitiesReturnsEmptyArrayAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback test transaction")
	err := db.Transaction(func(tx *gorm.DB) error {
		result, err := ListEntities(tx, 1, 20, fmt.Sprintf("no_such_entity_%d", time.Now().UnixNano()), -1, 1, nil, true)
		if err != nil {
			return err
		}
		if result.Total != 0 {
			return fmt.Errorf("total = %d, want 0", result.Total)
		}
		if result.List == nil {
			return errors.New("list is nil, want empty JSON array")
		}
		if len(result.List) != 0 {
			return fmt.Errorf("list length = %d, want 0", len(result.List))
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("ListEntities empty result: %v", err)
	}
}

func TestSyncFieldsValidationAndDefaultSourceAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback test transaction")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		e := model.Entity{
			Name:    "表单同步测试实体",
			APIName: fmt.Sprintf("form_sync_%d", suffix),
			Status:  model.EntityStatusDraft,
			AclMode: model.AclModeAll,
		}
		if err := tx.Create(&e).Error; err != nil {
			return err
		}
		specs := []FieldSyncSpec{
			{
				Field: "email", Type: "input", Label: "邮箱", Sort: 1,
				ValidateJSON: map[string]any{"format": "email", "pattern": `^[^@]+@[^@]+$`},
			},
			{
				Field: "dept", Type: "department", Label: "部门", Sort: 2,
				DefaultSource: "填单人部门",
			},
			{
				Field: "day", Type: "date", Label: "日期", Sort: 3,
				DefaultSource: "填写当天",
			},
		}
		if err := SyncFields(tx, 7, e.ID, specs); err != nil {
			return err
		}
		var stored []model.EntityField
		if err := tx.Where("entity_id = ?", e.ID).Order("sort asc").Find(&stored).Error; err != nil {
			return err
		}
		if len(stored) != 3 {
			return fmt.Errorf("stored fields = %d, want 3", len(stored))
		}
		if stored[0].ValidateJSON["format"] != "email" || stored[0].ValidateJSON["pattern"] != `^[^@]+@[^@]+$` {
			return fmt.Errorf("email validate_json = %+v", stored[0].ValidateJSON)
		}
		if stored[1].DefaultSource != DefaultSourceFillerDept || stored[2].DefaultSource != DefaultSourceDate {
			return fmt.Errorf("default sources = %q/%q", stored[1].DefaultSource, stored[2].DefaultSource)
		}

		bad := []FieldSyncSpec{
			{
				Field: "bad_pattern", Type: "input", Label: "非法正则",
				ValidateJSON: map[string]any{"pattern": "["},
			},
		}
		if err := SyncFields(tx, 7, e.ID, bad); err == nil {
			return errors.New("invalid pattern should fail before persisting fields")
		}
		var count int64
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", e.ID, "bad_pattern").Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("invalid field persisted, count = %d", count)
		}

		cleared := []FieldSyncSpec{
			{
				Field: "email", Type: "input", Label: "邮箱", Sort: 1,
				ValidateJSON: map[string]any{"format": "email"},
			},
			{
				Field: "dept", Type: "department", Label: "部门", Sort: 2,
				DefaultSource: "无", DefaultSourceSet: true,
			},
			{
				Field: "day", Type: "date", Label: "日期", Sort: 3,
				DefaultSource: "填写当天", DefaultSourceSet: true,
			},
		}
		if err := SyncFields(tx, 7, e.ID, cleared); err != nil {
			return err
		}
		var deptField model.EntityField
		if err := tx.Where("entity_id = ? AND field = ?", e.ID, "dept").First(&deptField).Error; err != nil {
			return err
		}
		if deptField.DefaultSource != "" {
			return fmt.Errorf("explicit 无 should clear default source, got %q", deptField.DefaultSource)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("sync fields postgres test error = %v", err)
	}
}
