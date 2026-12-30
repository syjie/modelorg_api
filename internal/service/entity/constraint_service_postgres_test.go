package entity

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestConstraintTighteningDetectsIntegerWidthLossAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		apiName := fmt.Sprintf("constraint_precision_%d", time.Now().UnixNano())
		table := EntityTableName(apiName)
		if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
			id BIGSERIAL PRIMARY KEY,
			title VARCHAR(255) NOT NULL DEFAULT '',
			is_deleted SMALLINT NOT NULL DEFAULT 0,
			amount NUMERIC(18,2)
		)`, table)).Error; err != nil {
			return err
		}
		if err := tx.Exec(
			`INSERT INTO ` + table + ` (title, amount) VALUES ('kept', 9999.00), ('lost', 10000.00)`,
		).Error; err != nil {
			return err
		}
		check, err := CheckFieldConstraintTightening(
			tx,
			&model.Entity{ID: 1, APIName: apiName, Status: model.EntityStatusPublished},
			[]model.EntityField{{
				ID: 9, EntityID: 1, Field: "amount", Label: "金额", Type: "number",
				Status:    model.FieldStatusEnabled,
				PropsJSON: map[string]any{"precision": float64(18), "scale": float64(2)},
			}},
			9,
			ConstraintCandidate{
				PropsJSON: map[string]any{"precision": float64(4), "scale": float64(0)},
			},
		)
		if err != nil {
			return err
		}
		if check.PrecisionIncompatibleCount != 1 {
			t.Fatalf("precision incompatible count = %d, want 1", check.PrecisionIncompatibleCount)
		}
		if len(check.Samples) != 1 || check.Samples[0]["title"] != "lost" {
			t.Fatalf("samples = %+v, want integer-width violation", check.Samples)
		}
		return rollback
	})
	if !errors.Is(err, rollback) && err != nil {
		t.Fatalf("transaction error = %v", err)
	}
}

func TestEmptyFieldPredicateSupportsCompositeAndArrayColumnsAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		apiName := fmt.Sprintf("constraint_empty_%d", time.Now().UnixNano())
		table := EntityTableName(apiName)
		if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
			id BIGSERIAL PRIMARY KEY,
			title VARCHAR(255) NOT NULL DEFAULT '',
			is_deleted SMALLINT NOT NULL DEFAULT 0,
			window_start TIMESTAMPTZ,
			window_end TIMESTAMPTZ,
			geo_lng NUMERIC(10,6),
			geo_lat NUMERIC(10,6),
			owners BIGINT[],
			tags VARCHAR(64)[],
			cover BIGINT[]
		)`, table)).Error; err != nil {
			return err
		}
		if err := tx.Exec(
			`INSERT INTO ` + table + ` (
				title, window_start, window_end, geo_lng, geo_lat, owners, tags, cover
			) VALUES
				('empty', NULL, NULL, NULL, NULL, '{}', '{}', '{}'),
				('present', now(), now(), 1, 2, ARRAY[1]::bigint[], ARRAY['a'], ARRAY[3]::bigint[])`,
		).Error; err != nil {
			return err
		}
		fields := []model.EntityField{
			{Field: "window", Type: "datetimerange"},
			{Field: "geo", Type: "location"},
			{Field: "owners", Type: "member", PropsJSON: map[string]any{"multiple": true}},
			{Field: "tags", Type: "checkbox"},
			{Field: "cover", Type: "attachment"},
		}
		for _, field := range fields {
			var count int64
			if err := tx.Table(table).Where(`"is_deleted" = 0`).
				Where(emptyFieldPredicate(field)).Count(&count).Error; err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("%s empty count = %d, want 1", field.Type, count)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) && err != nil {
		t.Fatalf("transaction error = %v", err)
	}
}
