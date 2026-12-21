package entity

import (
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
