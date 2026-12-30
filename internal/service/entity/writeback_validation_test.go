package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestLookupWritebackSupportsScalarBusinessColumns(t *testing.T) {
	for _, fieldType := range []string{
		"input", "textarea", "richtext", "number", "date", "datetime",
		"time", "select", "radio", "switch", "serial", "region",
		"member", "department", "dataSource",
	} {
		field := model.EntityField{
			Field: fieldType, Type: fieldType,
			Status: model.FieldStatusEnabled,
		}
		if !IsLookupRuleSource(field) {
			t.Fatalf("lookup writeback source type %s should be supported", fieldType)
		}
	}
	for name, field := range map[string]model.EntityField{
		"停用": {
			Type: "input", Status: model.FieldStatusDisabled,
		},
		"多值": {
			Type: "input", Status: model.FieldStatusEnabled,
			PropsJSON: map[string]any{"multiple": true},
		},
		"系统字段": {
			Type: "input", Status: model.FieldStatusEnabled, IsSystem: true,
		},
		"主从": {
			Type: "masterDetail", Status: model.FieldStatusEnabled,
		},
		"附件": {
			Type: "attachment", Status: model.FieldStatusEnabled,
		},
	} {
		if IsLookupRuleSource(field) {
			t.Fatalf("%s field should not be lookup writeback source", name)
		}
	}
}

func TestWritebackFieldTypesCompatibility(t *testing.T) {
	cases := []struct {
		name           string
		source, target string
		compatible     bool
	}{
		{"文本到文本", "input", "textarea", true},
		{"流水号到文本", "serial", "input", true},
		{"成员到成员", "member", "member", true},
		{"部门到部门", "department", "department", true},
		{"富文本到富文本", "richtext", "richtext", true},
		{"数据源到数据源", "dataSource", "dataSource", true},
		{"文本到数字", "input", "number", false},
		{"成员到部门", "member", "department", false},
		{"文本到流水号", "input", "serial", false},
	}
	for _, test := range cases {
		source := model.EntityField{Type: test.source}
		target := model.EntityField{Type: test.target}
		if got := writebackFieldTypesCompatible(source, target); got != test.compatible {
			t.Fatalf("%s compatibility = %v, want %v", test.name, got, test.compatible)
		}
	}
}
