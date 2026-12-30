package entity

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
)

func TestSubtableRuntimeRestrictions(t *testing.T) {
	if _, err := NormalizeMasterDetailSubtableConfig(map[string]any{"columns_restricted": true}); err == nil {
		t.Fatal("accepted runtime marker in design config")
	}
	config := MasterDetailSubtableConfig{Columns: []MasterDetailColumnConfig{
		{Field: "amount", Permission: MasterDetailColumnEdit},
	}}
	for _, title := range []string{"", "title"} {
		child := &EntityDetail{Entity: &model.Entity{TitleField: title}}
		if got := readableMasterDetailTitleField(model.EntityRelation{}, child, nil, RuntimeFieldPolicy{}, config); got != "" {
			t.Fatalf("strict whitelist exposed %q", got)
		}
	}
}

func TestValidateMasterDetailWriteRequest(t *testing.T) {
	now := "2026-12-24T10:00:00+08:00"
	tests := []struct {
		name      string
		requestID string
		changes   []MasterDetailChange
		wantErr   bool
	}{
		{
			name:      "create row",
			requestID: "req-create",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "tmp-1",
					Fields:      map[string]any{"name": "明细一"},
				}},
			}},
		},
		{
			name:      "empty rows mean unchanged",
			requestID: "req-noop",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows:       []MasterDetailRow{},
			}},
		},
		{
			name:    "missing request id",
			changes: []MasterDetailChange{{RelationID: 11}},
			wantErr: true,
		},
		{
			name:      "duplicate relation",
			requestID: "req-relation",
			changes: []MasterDetailChange{
				{RelationID: 11},
				{RelationID: 11},
			},
			wantErr: true,
		},
		{
			name:      "duplicate client row id",
			requestID: "req-client",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{
					{Operation: "create", ClientRowID: "tmp"},
					{Operation: "create", ClientRowID: "tmp"},
				},
			}},
			wantErr: true,
		},
		{
			name:      "update requires id",
			requestID: "req-update-id",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{{
					Operation:  "update",
					UpdateTime: now,
				}},
			}},
			wantErr: true,
		},
		{
			name:      "delete requires version",
			requestID: "req-delete-version",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{{
					Operation: "delete",
					ID:        7,
				}},
			}},
			wantErr: true,
		},
		{
			name:      "delete cannot carry fields",
			requestID: "req-delete-fields",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{{
					Operation:  "delete",
					ID:         7,
					UpdateTime: now,
					Fields:     map[string]any{"name": "不合法"},
				}},
			}},
			wantErr: true,
		},
		{
			name:      "direct master ownership is forbidden",
			requestID: "req-master",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "tmp",
					Fields:      map[string]any{"master_id": 99},
				}},
			}},
			wantErr: true,
		},
		{
			name:      "different operations cannot target same row",
			requestID: "req-row-conflict",
			changes: []MasterDetailChange{{
				RelationID: 11,
				Rows: []MasterDetailRow{
					{Operation: "update", ID: 7, UpdateTime: now, Fields: map[string]any{}},
					{Operation: "delete", ID: 7, UpdateTime: now},
				},
			}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateMasterDetailWriteRequest(tt.requestID, tt.changes)
			if tt.wantErr &&
				!errors.Is(err, ErrMasterDetailRequest) &&
				!errors.Is(err, ErrMasterDetailReadOnly) {
				t.Fatalf(
					"error = %v, want request validation error", err,
				)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error = %v", err)
			}
		})
	}
}

func TestMasterDetailFieldAccessMatchesWritableRules(t *testing.T) {
	policy := RuntimeFieldPolicy{Restricts: false}
	for _, field := range []model.EntityField{
		{Field: "stat_value", Type: "stat"},
		{Field: "calculated", Type: "calculate"},
		{Field: "serial_text", Type: "input", PropsJSON: map[string]any{
			"formFieldType": "serial",
		}},
		{Field: "system", Type: "input", IsSystem: true},
	} {
		if got := masterDetailFieldAccess(policy, field); got != FieldAccessRead {
			t.Fatalf("field %s access = %s, want read", field.Field, got)
		}
	}
	if got := masterDetailFieldAccess(
		policy, model.EntityField{Field: "name", Type: "input"},
	); got != FieldAccessEdit {
		t.Fatalf("writable field access = %s, want edit", got)
	}
	if got := masterDetailEffectiveFieldAccess(
		false,
		policy,
		model.EntityField{Field: "name", Type: "input"},
	); got != FieldAccessRead {
		t.Fatalf("entity without edit permission access = %s, want read", got)
	}
	readOnly := RuntimeFieldPolicy{
		Restricts: true,
		Access:    map[string]string{"name": FieldAccessRead},
	}
	if got := masterDetailFieldAccess(
		readOnly, model.EntityField{Field: "name", Type: "input"},
	); got != FieldAccessRead {
		t.Fatalf("field-policy read-only access = %s, want read", got)
	}
}

func TestRejectMasterOwnershipKey(t *testing.T) {
	for _, values := range []map[string]any{
		nil,
		{},
		{"name": "正常字段"},
	} {
		if err := rejectMasterOwnershipKey(values); err != nil {
			t.Fatalf("values %#v should pass, got %v", values, err)
		}
	}
	if err := rejectMasterOwnershipKey(map[string]any{
		"master_id": nil,
	}); !errors.Is(err, ErrMasterDetailReadOnly) {
		t.Fatalf("master_id should be rejected, got %v", err)
	}
	if err := rejectMasterOwnershipKey(map[string]any{
		"sort_no": 1,
	}); !errors.Is(err, ErrMasterDetailReadOnly) {
		t.Fatalf("sort_no should be rejected, got %v", err)
	}
}

func TestMasterDetailDigestIncludesOwnershipAndPayload(t *testing.T) {
	baseFields := map[string]any{"name": "原值"}
	baseChanges := []MasterDetailChange{{
		RelationID: 11,
		Rows: []MasterDetailRow{{
			Operation:   "create",
			ClientRowID: "tmp-1",
			Fields:      map[string]any{"amount": 10},
		}},
	}}
	base, err := masterDetailDigest(
		masterDetailOperationCreate,
		3,
		7,
		0,
		baseFields,
		nil,
		baseChanges,
	)
	if err != nil {
		t.Fatalf("digest error = %v", err)
	}
	reordered, err := masterDetailDigest(
		masterDetailOperationCreate,
		3,
		7,
		0,
		map[string]any{"name": "原值"},
		nil,
		baseChanges,
	)
	if err != nil {
		t.Fatalf("digest error = %v", err)
	}
	if base != reordered {
		t.Fatal("map insertion order must not change the digest")
	}
	changed, err := masterDetailDigest(
		masterDetailOperationCreate,
		3,
		7,
		0,
		map[string]any{"name": "新值"},
		nil,
		baseChanges,
	)
	if err != nil {
		t.Fatalf("digest error = %v", err)
	}
	if base == changed {
		t.Fatal("changed payload must change the digest")
	}
	otherUser, err := masterDetailDigest(
		masterDetailOperationCreate,
		3,
		8,
		0,
		baseFields,
		nil,
		baseChanges,
	)
	if err != nil {
		t.Fatalf("digest error = %v", err)
	}
	if base == otherUser {
		t.Fatal("request owner must be covered by the digest")
	}
}

func TestMasterDetailResultIsDeterministic(t *testing.T) {
	created := map[int64][]MasterDetailCreatedRow{
		12: {{ClientRowID: "b", ID: 2}, {ClientRowID: "a", ID: 1}},
		11: {{ClientRowID: "x", ID: 3}},
	}
	result := masterDetailResult(9, nil, created)
	if len(result.Details) != 2 {
		t.Fatalf("details length = %d, want 2", len(result.Details))
	}
	if result.Details[0].RelationID != 11 ||
		result.Details[1].RelationID != 12 {
		t.Fatalf("relation order = %+v", result.Details)
	}
	if result.Details[1].Created[0].ClientRowID != "a" ||
		result.Details[1].Created[1].ClientRowID != "b" {
		t.Fatalf("created row order = %+v", result.Details[1].Created)
	}
}

func TestReadableMasterDetailTitleFieldDoesNotLeakHiddenField(t *testing.T) {
	child := &EntityDetail{
		Entity: &model.Entity{TitleField: "name"},
		Fields: []model.EntityField{
			{
				Field:  "name",
				Status: model.FieldStatusEnabled,
			},
			{
				Field:  "secret_title",
				Status: model.FieldStatusEnabled,
			},
		},
	}
	readable := []model.EntityField{{Field: "name", Status: model.FieldStatusEnabled}}
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"name":         FieldAccessRead,
			"secret_title": FieldAccessHidden,
		},
	}
	got := readableMasterDetailTitleField(
		model.EntityRelation{TitleField: "secret_title"},
		child,
		readable,
		policy,
		MasterDetailSubtableConfig{},
	)
	if got != "name" {
		t.Fatalf("safe title field = %q, want name", got)
	}
	if got := readableMasterDetailTitleField(
		model.EntityRelation{TitleField: "secret_title"},
		&EntityDetail{
			Entity: &model.Entity{TitleField: "secret_title"},
			Fields: child.Fields,
		},
		readable,
		policy,
		MasterDetailSubtableConfig{},
	); got != "" {
		t.Fatalf("hidden title leaked as %q", got)
	}
	config := MasterDetailSubtableConfig{
		Columns: []MasterDetailColumnConfig{
			{Field: "name", Permission: MasterDetailColumnHidden},
		},
	}
	if got := readableMasterDetailTitleField(
		model.EntityRelation{TitleField: "name"},
		child,
		readable,
		policy,
		config,
	); got != "" {
		t.Fatalf("subtable hidden title leaked as %q", got)
	}
}

func TestFindMasterDetailSaveResultSkipsIncompleteKey(t *testing.T) {
	result, ok, err := FindMasterDetailSaveResult(nil, 1, 2, "   ", 0, "create")
	if err != nil || ok || result != nil {
		t.Fatalf("blank request key must skip lookup: result=%+v ok=%v err=%v", result, ok, err)
	}
	result, ok, err = FindMasterDetailSaveResult(nil, 0, 2, "req", 0, "create")
	if err != nil || ok || result != nil {
		t.Fatalf("missing entity must skip lookup: result=%+v ok=%v err=%v", result, ok, err)
	}
}

func TestMasterDetailProtocolRequestedDistinguishesNilAndEmpty(t *testing.T) {
	if masterDetailProtocolRequested(nil, "") {
		t.Fatal("omitted details without request_id must stay on legacy path")
	}
	if !masterDetailProtocolRequested([]MasterDetailChange{}, "") {
		t.Fatal("explicit empty details must enter master-detail protocol")
	}
	if !masterDetailProtocolRequested(nil, "req-1") {
		t.Fatal("request_id alone must enter master-detail protocol")
	}
}
