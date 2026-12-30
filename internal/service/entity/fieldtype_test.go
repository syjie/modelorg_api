package entity

import (
	"encoding/json"
	"testing"
	"time"

	"modelorg-api/internal/model"
)

func TestNumberPrecisionScaleAcceptsJSONNumbers(t *testing.T) {
	precision, scale := numberPrecisionScale(map[string]any{
		"precision": json.Number("20"),
		"scale":     json.Number("4"),
	})
	if precision != 20 || scale != 4 {
		t.Fatalf("precision/scale = (%d,%d), want (20,4)", precision, scale)
	}
}

func field(t, field string, props map[string]any) *model.EntityField {
	return &model.EntityField{Field: field, Type: t, PropsJSON: props}
}

func TestColumnSpecsAllFieldTypes(t *testing.T) {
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
		{"datetimerange", nil, []string{`"ff_start" timestamptz`, `"ff_end" timestamptz`}},
		{"select", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"radio", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"switch", nil, []string{`"ff" boolean NOT NULL DEFAULT false`}},
		{"checkbox", nil, []string{`"ff" varchar(64)[]`}},
		{"cascader", nil, []string{`"ff" varchar(64)[]`}},
		{"member", nil, []string{`"ff" bigint NOT NULL DEFAULT 0`}},
		{"member", map[string]any{"multiple": true}, []string{`"ff" bigint[]`}},
		{"department", nil, []string{`"ff" bigint NOT NULL DEFAULT 0`}},
		{"department", map[string]any{"multiple": true}, []string{`"ff" bigint[]`}},
		{"region", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"region", map[string]any{"multiple": true}, []string{`"ff" varchar(64)[]`}},
		{"location", nil, []string{`"ff_lng" numeric(10,6)`, `"ff_lat" numeric(10,6)`}},
		{"serial", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"dataSource", nil, []string{`"ff" varchar(64) NOT NULL DEFAULT ''`}},
		{"dataSource", map[string]any{"multiple": true}, []string{`"ff" varchar(64)[]`}},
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

func TestComputeDefaultReferenceAliases(t *testing.T) {
	department := &model.EntityField{
		Type:          "department",
		PropsJSON:     map[string]any{"multiple": true},
		DefaultSource: "填单人部门",
	}
	got := ComputeDefault(department, 7, 12)
	ids, ok := got.([]int64)
	if !ok || len(ids) != 1 || ids[0] != 12 {
		t.Fatalf("multiple filler dept = %#v, want []int64{12}", got)
	}

	member := &model.EntityField{Type: "member", DefaultSource: "当前用户"}
	if got := ComputeDefault(member, 7, 12); got != int64(7) {
		t.Fatalf("current user = %#v, want 7", got)
	}

	fixed := &model.EntityField{
		Type:          "input",
		PropsJSON:     map[string]any{"default_value": "默认值"},
		DefaultSource: "固定值",
	}
	if got := ComputeDefault(fixed, 7, 12); got != "默认值" {
		t.Fatalf("fixed default = %#v, want 默认值", got)
	}
}

func TestNormalizeDefaultSourceReferenceAliases(t *testing.T) {
	cases := map[string]string{
		"":        "",
		"无":       "",
		"固定值":     DefaultSourceFixed,
		"自定义":     DefaultSourceFixed,
		"特定日期":    DefaultSourceFixed,
		"当前用户":    DefaultSourceUser,
		"填单人":     DefaultSourceUser,
		"当前部门":    DefaultSourceDept,
		"填单人部门":   DefaultSourceFillerDept,
		"填写当天":    DefaultSourceDate,
		"填写前一天":   DefaultSourceDatePrev,
		"填写后一天":   DefaultSourceDateNext,
		"当天时间":    DefaultSourceTime,
		"填写当时":    DefaultSourceDatetime,
		"提单时间":    DefaultSourceDatetime,
		"fill er": "invalid",
	}
	for raw, want := range cases {
		got, ok := NormalizeDefaultSource(raw)
		if want == "invalid" {
			if ok {
				t.Fatalf("NormalizeDefaultSource(%q) = %q, want invalid", raw, got)
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("NormalizeDefaultSource(%q) = %q, ok=%v, want %q", raw, got, ok, want)
		}
	}
}

func TestComputeDefaultFixedKeyCompatibility(t *testing.T) {
	cases := []struct {
		name  string
		props map[string]any
		want  string
	}{
		{name: "default_value", props: map[string]any{"default_value": "A"}, want: "A"},
		{name: "customDefaultValue", props: map[string]any{"customDefaultValue": "B"}, want: "B"},
		{name: "defaultValue", props: map[string]any{"defaultValue": "C"}, want: "C"},
		{
			name:  "default_value wins over stale customDefaultValue",
			props: map[string]any{"default_value": "NEW", "customDefaultValue": "OLD"},
			want:  "NEW",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := &model.EntityField{Type: "input", DefaultSource: DefaultSourceFixed, PropsJSON: tt.props}
			if got := ComputeDefault(f, 1, 2); got != tt.want {
				t.Fatalf("ComputeDefault = %#v, want %s", got, tt.want)
			}
		})
	}
}

func TestComputeDefaultTemporalSources(t *testing.T) {
	now := time.Now()
	dateField := &model.EntityField{Type: "date", DefaultSource: "填写当天"}
	if got := ComputeDefault(dateField, 1, 2); got != now.Format("2006-01-02") {
		t.Fatalf("date default = %#v", got)
	}
	prev := &model.EntityField{Type: "date", DefaultSource: "填写前一天"}
	if got := ComputeDefault(prev, 1, 2); got != now.AddDate(0, 0, -1).Format("2006-01-02") {
		t.Fatalf("date prev default = %#v", got)
	}
	next := &model.EntityField{Type: "date", DefaultSource: "填写后一天"}
	if got := ComputeDefault(next, 1, 2); got != now.AddDate(0, 0, 1).Format("2006-01-02") {
		t.Fatalf("date next default = %#v", got)
	}
	timeField := &model.EntityField{Type: "time", DefaultSource: "当天时间"}
	gotTime, ok := ComputeDefault(timeField, 1, 2).(string)
	if !ok || len(gotTime) != len("15:04:05") {
		t.Fatalf("time default = %#v", gotTime)
	}
	datetimeField := &model.EntityField{Type: "datetime", DefaultSource: "提单时间"}
	if got, ok := ComputeDefault(datetimeField, 1, 2).(time.Time); !ok || got.IsZero() {
		t.Fatalf("datetime default = %#v", got)
	}
}
