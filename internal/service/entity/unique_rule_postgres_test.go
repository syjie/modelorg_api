package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

func TestUniqueConcurrentCreateAndRestoreAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	var e model.Entity
	var fields []model.EntityField
	if err := transaction(func(tx *gorm.DB) error {
		current, err := CreateEntity(tx, 1, CreateInput{Name: "唯一并发", APIName: "unique_race", AclMode: model.AclModeAll})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, 1, current.ID, FieldInput{Field: "code", Label: "业务编码", Type: "input"}); err != nil {
			return err
		}
		if _, err := AddField(tx, nil, 1, current.ID, FieldInput{Field: "enabled", Label: "开关", Type: "switch"}); err != nil {
			return err
		}
		if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
			return err
		}
		if _, err := SaveUniqueRule(tx, 1, current.ID, UniqueRuleInput{RuleKey: "uk_code", Name: "防重", Fields: []string{"code", "enabled"}, IgnoreEmpty: true, Enabled: true}); err != nil {
			return err
		}
		if err := tx.First(&e, current.ID).Error; err != nil {
			return err
		}
		return tx.Where("entity_id = ?", e.ID).Find(&fields).Error
	}); err != nil {
		t.Fatal(err)
	}
	create := func(tx *gorm.DB) (int64, error) {
		return CreateRecord(tx, &e, fields, 1, 1, true, map[string]any{"code": "A"})
	}
	type result struct {
		id  int64
		err error
	}
	results := make(chan result, 2)
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			var r result
			r.err = transaction(func(tx *gorm.DB) error {
				ready <- struct{}{}
				<-start
				id, err := create(tx)
				r.id = id
				return err
			})
			results <- r
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
			close(start)
			t.Fatal("waiting for concurrent transactions")
		}
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || first.id == 0 {
		t.Fatalf("expected a successful write: %v / %v", first.err, second.err)
	}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrUniqueConflict) || !strings.Contains(err.Error(), "防重（业务编码、开关）") {
			t.Errorf("expected localized conflict, got %v", err)
		}
	}
	check(second.err)
	if err := transaction(func(tx *gorm.DB) error {
		detail := &EntityDetail{Entity: &e, Fields: fields}
		issues, err := simulationUniqueIssues(tx, detail, map[string]any{"code": "A"}, 0, "create")
		if err != nil {
			return err
		}
		if len(issues) != 1 || issues[0].Rule != "unique.conflict" {
			t.Errorf("omitted switch did not match false: %+v", issues)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(transaction(func(tx *gorm.DB) error {
		if err := DeleteRecord(tx, &e, 1, 1, true, first.id); err != nil {
			return err
		}
		if _, err := create(tx); err != nil {
			return err
		}
		return RestoreRecord(tx, &e, 1, 1, true, first.id)
	}))
}

func createUniqueRuleTestTable(tx *gorm.DB, apiName string) error {
	return tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
		id BIGSERIAL PRIMARY KEY,
		title VARCHAR(255) NOT NULL DEFAULT '',
		is_deleted SMALLINT NOT NULL DEFAULT 0,
		code VARCHAR(128) NOT NULL DEFAULT '',
		customer_id_id BIGINT NOT NULL DEFAULT 0,
		member_id BIGINT NOT NULL DEFAULT 0,
		department_id BIGINT NOT NULL DEFAULT 0,
		amount NUMERIC(18,4),
		due DATE,
		started TIMESTAMPTZ
	)`, EntityTableName(apiName))).Error
}

func uniqueIndexTestFields() []model.EntityField {
	return []model.EntityField{
		{ID: 1, Field: "code", Type: "input", Label: "编码", Status: 1},
		{ID: 2, Field: "customer_id", Type: "lookup", Label: "客户", Status: 1},
		{ID: 3, Field: "member_id", Type: "member", Label: "成员", Status: 1},
		{ID: 4, Field: "department_id", Type: "department", Label: "部门", Status: 1},
	}
}

func expectUniqueViolation(t *testing.T, tx *gorm.DB, statement string, args ...any) {
	t.Helper()
	err := tx.Transaction(func(savepoint *gorm.DB) error {
		return savepoint.Exec(statement, args...).Error
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("statement error = %v, want PostgreSQL 23505", err)
	}
}

func TestUniqueRuleSaveRoundTripAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	current, err := CreateEntity(tx, 1, CreateInput{
		Name: "唯一规则保存", APIName: fmt.Sprintf("uq_save_%d", time.Now().UnixNano()), AclMode: model.AclModeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"code", "region_code"} {
		if _, err := AddField(tx, nil, 1, current.ID, FieldInput{Field: name, Label: name, Type: "input"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
		t.Fatal(err)
	}
	input := UniqueRuleInput{RuleKey: "uk_code", Name: "编码", Fields: []string{"code"}, Enabled: true}
	for _, ignoreEmpty := range []bool{false, true, false} {
		input.IgnoreEmpty = ignoreEmpty
		saved, err := SaveUniqueRule(tx, 1, current.ID, input)
		if err != nil {
			t.Fatal(err)
		}
		var stored model.EntityUniqueRule
		if err := tx.First(&stored, saved.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.IgnoreEmpty != input.IgnoreEmpty || !sameJSONValue(stored.FieldsJSON, input.Fields) {
			t.Errorf("saved rule mismatch: %+v, expected %+v", stored, input)
		}
		input.ID = saved.ID
		input.Fields = []string{"code", "region_code"}
	}
}

func TestUniqueRuleIndexSemanticsAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	fields := uniqueIndexTestFields()

	for _, field := range []model.EntityField{
		{Field: "due", Type: "date", Status: 1},
		{Field: "started", Type: "datetime", Status: 1},
	} {
		t.Run(field.Type, func(t *testing.T) {
			tx := db.Begin()
			defer tx.Rollback()
			entity := &model.Entity{ID: 77, APIName: fmt.Sprintf("uq_dates_%d", time.Now().UnixNano()), Status: model.EntityStatusPublished}
			if err := createUniqueRuleTestTable(tx, entity.APIName); err != nil {
				t.Fatal(err)
			}
			table := EntityTableName(entity.APIName)
			input := UniqueRuleInput{RuleKey: "dates", Name: "日期", Fields: []string{field.Field}, Enabled: true}
			items, err := uniqueRuleFields([]model.EntityField{field}, input.Fields)
			if err != nil {
				t.Fatal(err)
			}
			insert := "INSERT INTO " + table + " (" + field.Field + ") VALUES (?)"
			for _, value := range []any{nil, "2026-01-01", "2026-01-02"} {
				if err := tx.Exec(insert, value).Error; err != nil {
					t.Fatal(err)
				}
			}
			check := func(groups, rows int64) {
				t.Helper()
				result, err := CheckUniqueRule(tx, entity, []model.EntityField{field}, input, 5)
				if err != nil || result.ConflictCount != groups || result.RecordCount != rows || int64(len(result.Samples)) != rows {
					t.Errorf("unexpected preflight: %+v, %v", result, err)
				}
			}
			check(0, 0)
			if err := tx.Exec(uniqueIndexSQL(entity, input, items)).Error; err != nil {
				t.Fatal(err)
			}
			expectUniqueViolation(t, tx, insert, nil)
			expectUniqueViolation(t, tx, insert, "2026-01-01")
			if err := tx.Exec("DROP INDEX " + uniqueRuleIndexName(entity.ID, input.RuleKey)).Error; err != nil {
				t.Fatal(err)
			}
			if err := tx.Exec(insert, "2026-01-01").Error; err != nil {
				t.Fatal(err)
			}
			check(1, 2)
		})
	}

	t.Run("case and empty semantics", func(t *testing.T) {
		rollback := errors.New("rollback")
		err := db.Transaction(func(tx *gorm.DB) error {
			apiName := fmt.Sprintf("uq_case_%d", time.Now().UnixNano())
			table := EntityTableName(apiName)
			if err := createUniqueRuleTestTable(tx, apiName); err != nil {
				return err
			}
			items, err := uniqueRuleFields(fields, []string{"code"})
			if err != nil {
				return err
			}
			sql := uniqueIndexSQL(
				&model.Entity{ID: 1, APIName: apiName},
				UniqueRuleInput{
					RuleKey: "code_case", Name: "编码", Fields: []string{"code"},
					IgnoreEmpty: true, IgnoreCase: true, Enabled: true,
				},
				items,
			)
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
			if err := tx.Exec(
				`INSERT INTO ` + table + ` (title, code, is_deleted) VALUES ('a', 'Abc', 0)`,
			).Error; err != nil {
				return err
			}
			expectUniqueViolation(
				t, tx,
				`INSERT INTO `+table+` (title, code, is_deleted) VALUES ('b', 'abc', 0)`,
			)
			if err := tx.Exec(
				`INSERT INTO ` + table + ` (title, code, is_deleted) VALUES ('empty-1', '', 0), ('empty-2', '', 0)`,
			).Error; err != nil {
				return err
			}
			if err := tx.Exec(
				`INSERT INTO ` + table + ` (title, code, is_deleted) VALUES ('deleted', 'ABC', 1)`,
			).Error; err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) && err != nil {
			t.Fatalf("transaction error = %v", err)
		}
	})

	t.Run("empty values participate when not ignored", func(t *testing.T) {
		rollback := errors.New("rollback")
		err := db.Transaction(func(tx *gorm.DB) error {
			apiName := fmt.Sprintf("uq_empty_%d", time.Now().UnixNano())
			table := EntityTableName(apiName)
			if err := createUniqueRuleTestTable(tx, apiName); err != nil {
				return err
			}
			items, err := uniqueRuleFields(fields, []string{"code", "customer_id"})
			if err != nil {
				return err
			}
			sql := uniqueIndexSQL(
				&model.Entity{ID: 1, APIName: apiName},
				UniqueRuleInput{
					RuleKey: "code_customer", Name: "组合", Fields: []string{"code", "customer_id"},
					IgnoreEmpty: false, IncludeDeleted: true, Enabled: true,
				},
				items,
			)
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
			if err := tx.Exec(
				`INSERT INTO ` + table + ` (title, code, customer_id_id) VALUES ('a', '', 0), ('b', 'same', 7)`,
			).Error; err != nil {
				return err
			}
			expectUniqueViolation(
				t, tx,
				`INSERT INTO `+table+` (title, code, customer_id_id) VALUES ('c', '', 0)`,
			)
			expectUniqueViolation(
				t, tx,
				`INSERT INTO `+table+` (title, code, customer_id_id) VALUES ('d', 'same', 7)`,
			)
			return rollback
		})
		if !errors.Is(err, rollback) && err != nil {
			t.Fatalf("transaction error = %v", err)
		}
	})

	t.Run("deleted rows participate when requested", func(t *testing.T) {
		rollback := errors.New("rollback")
		err := db.Transaction(func(tx *gorm.DB) error {
			apiName := fmt.Sprintf("uq_deleted_%d", time.Now().UnixNano())
			table := EntityTableName(apiName)
			if err := createUniqueRuleTestTable(tx, apiName); err != nil {
				return err
			}
			items, err := uniqueRuleFields(fields, []string{"code"})
			if err != nil {
				return err
			}
			sql := uniqueIndexSQL(
				&model.Entity{ID: 1, APIName: apiName},
				UniqueRuleInput{
					RuleKey: "code_deleted", Name: "含删除", Fields: []string{"code"},
					IgnoreEmpty: true, IncludeDeleted: true, Enabled: true,
				},
				items,
			)
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
			if err := tx.Exec(
				`INSERT INTO ` + table + ` (title, code, is_deleted) VALUES ('deleted', 'same', 1)`,
			).Error; err != nil {
				return err
			}
			expectUniqueViolation(
				t, tx,
				`INSERT INTO `+table+` (title, code, is_deleted) VALUES ('active', 'same', 0)`,
			)
			return rollback
		})
		if !errors.Is(err, rollback) && err != nil {
			t.Fatalf("transaction error = %v", err)
		}
	})
}
