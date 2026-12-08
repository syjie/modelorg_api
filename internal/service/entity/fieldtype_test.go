package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func field(t, field string, props map[string]any) *model.EntityField {
	return &model.EntityField{Field: field, Type: t, PropsJSON: props}
}

func TestColumnSpecsAll19Types(t *testing.T) {
	cases := []struct {
		ftype  string
		props  map[string]any
		expect []string
	}{
		{"input", nil, []string{`"ff" varchar(255) NOT NULL DEFAULT ''`}},
		{"textarea", nil, []string{`"ff" text`}},
		{"richtext", nil, []string{`"ff" text`}},
		{"number", nil, []string{`"ff" numeric(16,2)`}},
		{"number", map[string]any{"precision": float64(10), "scale": float64(4)}, []string{`"ff" numeric(10,4)`}},
		{"date", nil, []string{`"ff" date`}},
		{"datetime", nil, []string{`"ff" timestamptz`}},
		{"time", nil, []string{`"ff" time`}},
		{"select", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"radio", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"switch", nil, []string{`"ff" boolean NOT NULL DEFAULT false`}},
		{"checkbox", nil, []string{`"ff" varchar(64)[]`}},
		{"member", nil, []string{`"ff" bigint NOT NULL DEFAULT 0`}},
		{"member", map[string]any{"multiple": true}, []string{`"ff" bigint[]`}},
		{"department", nil, []string{`"ff" bigint NOT NULL DEFAULT 0`}},
		{"department", map[string]any{"multiple": true}, []string{`"ff" bigint[]`}},
		{"region", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"region", map[string]any{"multiple": true}, []string{`"ff" varchar(64)[]`}},
		{"location", nil, []string{`"ff_lng" numeric(10,6)`, `"ff_lat" numeric(10,6)`}},
		{"serial", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"attachment", nil, []string{`"ff" bigint[]`}},
		{"lookup", nil, []string{`"ff_id" bigint NOT NULL DEFAULT 0`}},
		{"masterDetail", nil, nil},
	}
	for _, tc := range cases {
		f := field(tc.ftype, "ff", tc.props)
		cols, err := ColumnSpecs(f)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.ftype, err)
		}
		if len(cols) != len(tc.expect) {
			t.Fatalf("%s: got %d columns, want %d (%v)", tc.ftype, len(cols), len(tc.expect), cols)
		}
		for i := range cols {
			if cols[i].DDL != tc.expect[i] {
				t.Errorf("%s col %d: got %q, want %q", tc.ftype, i, cols[i].DDL, tc.expect[i])
			}
		}
		if tc.ftype == "lookup" && !cols[0].Index {
			t.Error("lookup 物理列应带索引")
		}
	}
}

func TestFieldNameValidation(t *testing.T) {
	valid := []string{"name", "user_name", "a1", "x_2"}
	for _, n := range valid {
		if err := IsValidFieldName(n); err != nil {
			t.Errorf("expected valid: %s, got %v", n, err)
		}
	}
	invalid := []string{"", "Name", "_x", "a", "a-b", "中文", "id", "title", "owner", "create_time", "master_id"}
	for _, n := range invalid {
		if err := IsValidFieldName(n); err == nil {
			t.Errorf("expected invalid: %s", n)
		}
	}
}

func TestColumnSignatureChange(t *testing.T) {
	single := field("member", "mm", nil)
	multi := field("member", "mm", map[string]any{"multiple": true})
	if ColumnSignature(single) == ColumnSignature(multi) {
		t.Fatal("单选与多选 member 签名应不同")
	}
	plain := field("input", "ii", nil)
	rich := field("textarea", "ii", nil)
	if ColumnSignature(plain) == ColumnSignature(rich) {
		t.Fatal("input 与 textarea 签名应不同")
	}
	num := field("number", "nn", nil)
	num2 := field("number", "nn", map[string]any{"precision": float64(10), "scale": float64(0)})
	if ColumnSignature(num) == ColumnSignature(num2) {
		t.Fatal("number 精度变化应影响签名")
	}
}

func TestIsValidFieldType(t *testing.T) {
	for _, ft := range FieldTypes {
		if !IsValidFieldType(ft) {
			t.Errorf("白名单类型应合法: %s", ft)
		}
	}
	for _, ft := range []string{"formula", "score", "stat", "unknown"} {
		if IsValidFieldType(ft) {
			t.Errorf("二期类型不应合法: %s", ft)
		}
	}
}

func TestNumberPrecisionGuard(t *testing.T) {
	f := field("number", "nn", map[string]any{"precision": float64(99), "scale": float64(50)})
	cols, err := ColumnSpecs(f)
	if err != nil {
		t.Fatal(err)
	}
	if cols[0].DDL != `"nn" numeric(16,2)` {
		t.Errorf("超界 precision/scale 应回退默认: %s", cols[0].DDL)
	}
}

func TestEntityTableName(t *testing.T) {
	if EntityTableName("customer") != "ya_entity_customer" {
		t.Fatal("表名规则错误")
	}
}
