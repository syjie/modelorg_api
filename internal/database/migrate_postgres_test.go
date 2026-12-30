package database

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestMigrateExistingDetailTable(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("migration_test_%d", time.Now().UnixNano())
	for _, statement := range []string{
		"CREATE SCHEMA " + schema,
		"SET LOCAL search_path TO " + schema,
		"CREATE TABLE ya_entity_old_detail (master_id bigint)",
		"INSERT INTO ya_entity_old_detail VALUES (1)",
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := Migrate(tx); err != nil {
			t.Fatal(err)
		}
	}
	var order int64
	if err := tx.Table("ya_entity_old_detail").Select("sort_no").Row().Scan(&order); err != nil || order != 0 {
		t.Fatalf("existing sort_no = %d, err = %v", order, err)
	}
}

func TestAutomationTargetLockBackfillMigration(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("target_lock_migration_test_%d", time.Now().UnixNano())
	if err := tx.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`CREATE TABLE ya_entity_automation_run_action (
		id bigint PRIMARY KEY,
		action_type text NOT NULL,
		config_json jsonb NOT NULL,
		target_locked boolean NOT NULL DEFAULT false
	)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO ya_entity_automation_run_action
		(id, action_type, config_json, target_locked) VALUES
		(1, 'update_record', '{"record_ref":"field:owner"}', false),
		(2, 'update_record', '{"record_ref":"current"}', false),
		(3, 'update_record', '{"record_ref":"id:7"}', false),
		(4, 'send_message', '{"record_ref":"field:owner"}', false)`).Error; err != nil {
		t.Fatal(err)
	}
	raw, err := migrationFS.ReadFile("migrations/038_automation_field_target_lock_backfill.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	var locked []int64
	if err := tx.Table("ya_entity_automation_run_action").
		Where("target_locked = true").Order("id").Pluck("id", &locked).Error; err != nil {
		t.Fatal(err)
	}
	if len(locked) != 1 || locked[0] != 1 {
		t.Fatalf("backfilled locked actions = %v, want [1]", locked)
	}
}
