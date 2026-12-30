package entity

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestScrubRuntimeSubtableJSONHidesRestrictedAndHiddenColumns(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Status: model.FieldStatusEnabled},
		{Field: "secret", Status: model.FieldStatusEnabled},
		{Field: "note", Status: model.FieldStatusEnabled},
	}
	visibility := NewFieldVisibility(
		RuntimeFieldPolicy{
			Restricts: true,
			Access: map[string]string{
				"name":   FieldAccessRead,
				"secret": FieldAccessHidden,
				"note":   FieldAccessRead,
			},
		},
		fields,
	)
	raw := map[string]any{
		"columns": []any{
			map[string]any{"field": "name", "permission": "edit"},
			map[string]any{"field": "secret", "permission": "edit"},
			map[string]any{"field": "note", "permission": "hidden"},
		},
	}
	cleaned := scrubRuntimeSubtableJSON(raw, visibility, fields)
	columns, _ := cleaned["columns"].([]map[string]any)
	if len(columns) != 1 || columns[0]["field"] != "name" || columns[0]["permission"] != FieldAccessRead {
		t.Fatalf("scrubbed columns = %#v", cleaned["columns"])
	}
	if restricted, _ := cleaned["columns_restricted"].(bool); !restricted {
		t.Fatalf("columns_restricted = %#v", cleaned["columns_restricted"])
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil || strings.Contains(string(encoded), "secret") {
		t.Fatalf("hidden field leaked into runtime subtable metadata: %s (%v)", encoded, err)
	}
}

func TestNormalizeMasterDetailSubtableConfigDefaults(t *testing.T) {
	config, err := NormalizeMasterDetailSubtableConfig(nil)
	if err != nil {
		t.Fatalf("normalize default config: %v", err)
	}
	if config.MinRows != 0 || config.MaxRows != 0 {
		t.Fatalf("row limits = %d/%d, want 0/0", config.MinRows, config.MaxRows)
	}
	if !config.AllowAdd || !config.AllowDelete ||
		!config.AllowCopy || !config.AllowSort {
		t.Fatalf("operation defaults = %+v, want all allowed", config)
	}
	if config.SummaryPosition != masterDetailSummaryBottom {
		t.Fatalf("summary position = %q, want bottom", config.SummaryPosition)
	}
	if len(config.Columns) != 0 {
		t.Fatalf("default columns = %+v, want empty", config.Columns)
	}
}

func TestNormalizeMasterDetailSubtableConfigColumns(t *testing.T) {
	config, err := NormalizeMasterDetailSubtableConfig(map[string]any{
		"min_rows":         1,
		"max_rows":         3,
		"allow_add":        false,
		"allow_delete":     false,
		"allow_copy":       false,
		"allow_sort":       false,
		"summary_position": " TOP ",
		"columns": []any{
			map[string]any{"field": " amount ", "permission": " READ "},
			map[string]any{"field": "name"},
		},
	})
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	if config.MinRows != 1 || config.MaxRows != 3 ||
		config.AllowAdd || config.AllowDelete ||
		config.AllowCopy || config.AllowSort {
		t.Fatalf("normalized config = %+v", config)
	}
	if config.SummaryPosition != masterDetailSummaryTop {
		t.Fatalf("summary position = %q, want top", config.SummaryPosition)
	}
	if len(config.Columns) != 2 ||
		config.Columns[0] != (MasterDetailColumnConfig{
			Field: "amount", Permission: MasterDetailColumnRead,
		}) ||
		config.Columns[1] != (MasterDetailColumnConfig{
			Field: "name", Permission: MasterDetailColumnEdit,
		}) {
		t.Fatalf("normalized columns = %+v", config.Columns)
	}
}

func TestNormalizeMasterDetailSubtableConfigRejectsInvalid(t *testing.T) {
	tests := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{
			name: "negative minimum",
			raw:  map[string]any{"min_rows": -1},
			want: "最少行数",
		},
		{
			name: "maximum over hard limit",
			raw:  map[string]any{"max_rows": maxMasterDetailRows + 1},
			want: "最多行数",
		},
		{
			name: "minimum over maximum",
			raw:  map[string]any{"min_rows": 3, "max_rows": 2},
			want: "不能大于",
		},
		{
			name: "unsupported summary position",
			raw:  map[string]any{"summary_position": "left"},
			want: "汇总位置",
		},
		{
			name: "empty column field",
			raw: map[string]any{"columns": []any{
				map[string]any{"field": " ", "permission": "read"},
			}},
			want: "缺少字段",
		},
		{
			name: "duplicate column",
			raw: map[string]any{"columns": []any{
				map[string]any{"field": "name", "permission": "read"},
				map[string]any{"field": "name", "permission": "edit"},
			}},
			want: "重复",
		},
		{
			name: "unsupported column permission",
			raw: map[string]any{"columns": []any{
				map[string]any{"field": "name", "permission": "write"},
			}},
			want: "权限",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NormalizeMasterDetailSubtableConfig(tt.raw)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestMasterDetailSubtableColumnPermissionsAndOrder(t *testing.T) {
	config, err := NormalizeMasterDetailSubtableConfig(map[string]any{
		"columns": []any{
			map[string]any{"field": "amount", "permission": "read"},
			map[string]any{"field": "secret", "permission": "hidden"},
			map[string]any{"field": "name", "permission": "edit"},
		},
	})
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	fields := []model.EntityField{
		{Field: "name", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "amount", Type: "number", Status: model.FieldStatusEnabled},
		{Field: "secret", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "unlisted", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "items", Type: "masterDetail", Status: model.FieldStatusEnabled},
	}
	ordered := orderedMasterDetailFields(fields, config)
	got := make([]string, 0, len(ordered))
	for _, field := range ordered {
		got = append(got, field.Field)
	}
	if strings.Join(got, ",") != "amount,name" {
		t.Fatalf("ordered fields = %v, want amount,name", got)
	}
	baseEdit := RuntimeFieldPolicy{Restricts: false}
	if access := masterDetailConfiguredFieldAccess(
		config, fields[0], masterDetailFieldAccess(baseEdit, fields[0]),
	); access != FieldAccessEdit {
		t.Fatalf("name access = %q, want edit", access)
	}
	if access := masterDetailConfiguredFieldAccess(
		config, fields[1], masterDetailFieldAccess(baseEdit, fields[1]),
	); access != FieldAccessRead {
		t.Fatalf("amount access = %q, want read", access)
	}
	if access := masterDetailConfiguredFieldAccess(
		config, fields[2], masterDetailFieldAccess(baseEdit, fields[2]),
	); access != MasterDetailColumnHidden {
		t.Fatalf("secret access = %q, want hidden", access)
	}
	if err := validateMasterDetailWritableColumns(
		config, map[string]any{"name": "合法"},
	); err != nil {
		t.Fatalf("editable column write: %v", err)
	}
	for _, field := range []string{"amount", "secret", "unlisted"} {
		err := validateMasterDetailWritableColumns(
			config, map[string]any{field: "非法"},
		)
		if !errors.Is(err, ErrNoPermission) {
			t.Fatalf("write %s error = %v, want no permission", field, err)
		}
	}
}

func TestRemoveMasterDetailHiddenFields(t *testing.T) {
	config, err := NormalizeMasterDetailSubtableConfig(map[string]any{
		"columns": []any{
			map[string]any{"field": "name", "permission": "edit"},
			map[string]any{"field": "secret", "permission": "hidden"},
		},
	})
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	fields := []model.EntityField{
		{Field: "name", Type: "input", Status: model.FieldStatusEnabled},
		{Field: "secret", Type: "lookup", Status: model.FieldStatusEnabled},
	}
	row := map[string]any{
		"name":            "可见",
		"secret":          1,
		"secret_id":       1,
		"secret_title":    "隐藏目标",
		"secret_extra":    "保留非关联字段",
		"unrelated_value": true,
	}
	removeMasterDetailHiddenFields(row, fields, config)
	for _, hidden := range []string{"secret", "secret_id", "secret_title"} {
		if _, exists := row[hidden]; exists {
			t.Fatalf("hidden field %s leaked in %#v", hidden, row)
		}
	}
	if row["name"] != "可见" || row["secret_extra"] != "保留非关联字段" {
		t.Fatalf("visible data changed: %#v", row)
	}
}

func TestVisibleMasterDetailSubtableConfigUsesEffectiveAccess(t *testing.T) {
	config := MasterDetailSubtableConfig{
		MinRows: 1,
		MaxRows: 5,
		Columns: []MasterDetailColumnConfig{
			{Field: "name", Permission: MasterDetailColumnEdit},
			{Field: "amount", Permission: MasterDetailColumnRead},
			{Field: "secret", Permission: MasterDetailColumnHidden},
		},
	}
	fields := []model.EntityField{
		{Field: "name"},
		{Field: "amount"},
	}
	visible := visibleMasterDetailSubtableConfig(
		config,
		fields,
		map[string]string{"name": FieldAccessRead, "amount": FieldAccessEdit},
	)
	if visible.MinRows != 1 || visible.MaxRows != 5 {
		t.Fatalf("limits changed: %+v", visible)
	}
	if len(visible.Columns) != 2 ||
		visible.Columns[0].Permission != MasterDetailColumnRead ||
		visible.Columns[1].Permission != MasterDetailColumnEdit {
		t.Fatalf("visible columns = %+v", visible.Columns)
	}
}

func TestValidateMasterDetailSubtableFields(t *testing.T) {
	config := MasterDetailSubtableConfig{
		Columns: []MasterDetailColumnConfig{
			{Field: "nested", Permission: MasterDetailColumnEdit},
		},
	}
	fields := []model.EntityField{
		{Field: "nested", Type: "masterDetail", Status: model.FieldStatusEnabled},
	}
	err := validateMasterDetailSubtableFields(config, fields)
	if err == nil || !strings.Contains(err.Error(), "不能再次嵌套") {
		t.Fatalf("nested column error = %v", err)
	}
	fields[0].Type = "input"
	fields[0].Status = model.FieldStatusDisabled
	err = validateMasterDetailSubtableFields(config, fields)
	if err == nil || !strings.Contains(err.Error(), "不存在或已停用") {
		t.Fatalf("disabled column error = %v", err)
	}
}
