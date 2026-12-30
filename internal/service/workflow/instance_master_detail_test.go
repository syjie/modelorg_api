package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"modelorg-api/internal/service/entity"
)

func TestFlowInstanceDetailSerializesMasterDetailResult(t *testing.T) {
	detail := FlowInstanceDetail{
		MasterDetail: &entity.MasterDetailSaveResult{
			ID: 88,
			Details: []entity.MasterDetailSavedRelation{{
				RelationID: 7,
				Created: []entity.MasterDetailCreatedRow{{
					ClientRowID: "tmp-1",
					ID:          501,
				}},
			}},
		},
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `"master_detail"`) ||
		!strings.Contains(text, `"client_row_id":"tmp-1"`) ||
		!strings.Contains(text, `"id":501`) {
		t.Fatalf("master_detail mapping missing: %s", text)
	}
	plain, err := json.Marshal(FlowInstanceDetail{})
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if strings.Contains(string(plain), "master_detail") {
		t.Fatalf("empty master_detail must be omitted: %s", plain)
	}
}

func TestLoadFlowMasterDetailResultSkipsBlankKey(t *testing.T) {
	result, err := loadFlowMasterDetailResult(
		nil, 0, 0, "  ", flowMasterDetailOperationCreate,
		entity.MasterDetailWriteScope{},
	)
	if err != nil || result != nil {
		t.Fatalf("blank key must skip lookup: result=%+v err=%v", result, err)
	}
}

func TestActionRecordExpectTime(t *testing.T) {
	record := map[string]any{"update_time": "2026-12-24T10:00:00+08:00"}
	if got := actionRecordExpectTime(record, nil); got != record["update_time"] {
		t.Fatalf("nil override = %v, want record version", got)
	}
	if got := actionRecordExpectTime(record, " "); got != record["update_time"] {
		t.Fatalf("blank override = %v, want record version", got)
	}
	override := "2026-12-24T10:05:00+08:00"
	if got := actionRecordExpectTime(record, override); got != override {
		t.Fatalf("override = %v, want %q", got, override)
	}
}
