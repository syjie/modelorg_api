package entity

import (
	"fmt"
	"gorm.io/gorm"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"testing"
	"time"
)

func TestRenderSerialTemplate(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.Local)
	got := renderSerialTemplate("{YYYY}{MM}{DD}-{seq}-{SEQ}-{submitter}", now, 7, 4, true)
	want := "20261216-0007-7-{submitter}"
	if got != want {
		t.Fatalf("renderSerialTemplate() = %q, want %q", got, want)
	}
}

func TestSerialNumberSettingsAndFormatting(t *testing.T) {
	digits, autoFill := serialNumberSettings(nil)
	if digits != 4 || !autoFill {
		t.Fatalf("defaults = (%d, %v), want (4, true)", digits, autoFill)
	}
	digits, autoFill = serialNumberSettings(map[string]any{"digits": 20, "autoFillDigits": false})
	if digits != 14 || autoFill {
		t.Fatalf("configured = (%d, %v), want (14, false)", digits, autoFill)
	}
	if got := formatSerialSeq(7, 4, true); got != "0007" {
		t.Fatalf("padded serial = %q, want 0007", got)
	}
	if got := formatSerialSeq(7, 4, false); got != "7" {
		t.Fatalf("plain serial = %q, want 7", got)
	}
	if got := formatSerialSeq(12345, 4, true); got != "12345" {
		t.Fatalf("overflow serial = %q, want 12345", got)
	}
}

func TestSerialWithoutDateContinuesAcrossYears(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&model.EntitySerial{EntityID: 1, Field: "number", Year: 2025, Seq: 7}).Error; err != nil {
			return err
		}
		props := map[string]any{"date_format": "", "digits": 4}
		first, err := NextSerial(apptime.WithDB(tx, time.Date(2026, 12, 31, 23, 0, 0, 0, apptime.Location)), 1, "number", props)
		if err != nil {
			return err
		}
		second, err := NextSerial(apptime.WithDB(tx, time.Date(2027, 1, 1, 1, 0, 0, 0, apptime.Location)), 1, "number", props)
		if err != nil {
			return err
		}
		if first != "0008" || second != "0009" {
			return fmt.Errorf("serial continuity: %s, %s", first, second)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
