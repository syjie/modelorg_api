package automation

import (
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestResolveAutomationRecordRef(t *testing.T) {
	tests := []struct {
		name   string
		record string
		row    map[string]any
		want   int64
		bad    bool
	}{
		{name: "fixed id", record: "id:42", want: 42},
		{name: "lookup field", record: "field:owner_id", row: map[string]any{"owner_id": float64(7)}, want: 7},
		{name: "numeric field", record: "field:record_id", row: map[string]any{"record_id": "9"}, want: 9},
		{name: "empty target", record: "field:owner_id", row: map[string]any{}, bad: true},
		{name: "invalid fixed id", record: "id:0", bad: true},
		{name: "unsupported", record: "current", bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveAutomationRecordRef(tt.record, tt.row)
			if tt.bad {
				if err == nil {
					t.Fatalf("resolve %q = %d, want error", tt.record, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("resolve %q = %d, %v; want %d", tt.record, got, err, tt.want)
			}
		})
	}
}

func TestResolveAutomationUpdateTargetUsesLockedSnapshot(t *testing.T) {
	run := model.EntityAutomationRun{EntityID: 1, RecordID: 10}
	config := entity.AutomationActionConfig{TargetEntityID: 2, RecordRef: "field:owner"}
	row := map[string]any{"owner": float64(42)}
	if target, err := resolveAutomationUpdateTarget(0, true, run, config, row); err == nil || target != 0 {
		t.Fatalf("locked empty snapshot resolved to %d, %v; want target error", target, err)
	}
	if target, err := resolveAutomationUpdateTarget(7, true, run, config, row); err != nil || target != 7 {
		t.Fatalf("locked snapshot resolved to %d, %v; want 7", target, err)
	}
	if target, err := resolveAutomationUpdateTarget(0, false, run, config, row); err != nil || target != 42 {
		t.Fatalf("legacy unlocked target resolved to %d, %v; want 42", target, err)
	}
}
