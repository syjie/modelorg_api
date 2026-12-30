package entity

import (
	"math/big"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/decimal"
)

func TestFieldMasterDetailAggregateConfig(t *testing.T) {
	field := model.EntityField{
		Field: "total",
		Type:  "number",
		PropsJSON: model.JSONObject{
			"aggregate": map[string]any{
				"relation_field": "items",
				"source_field":   "amount",
				"function":       " SUM ",
			},
		},
	}
	config, ok, err := FieldMasterDetailAggregate(field)
	if err != nil || !ok {
		t.Fatalf("config = %#v, %v", config, err)
	}
	if config.RelationField != "items" ||
		config.SourceField != "amount" ||
		config.Function != "sum" {
		t.Fatalf("normalized config = %+v", config)
	}
	if !IsComputedField(field) {
		t.Fatal("aggregate target must be treated as a computed field")
	}
}

func TestCalculateMasterDetailAggregate(t *testing.T) {
	numbers := []*big.Rat{
		new(big.Rat).SetInt64(10),
		new(big.Rat).SetInt64(20),
		new(big.Rat).SetInt64(30),
	}
	for function, want := range map[string]string{
		"sum": "60",
		"avg": "20",
		"max": "30",
		"min": "10",
	} {
		got, err := calculateMasterDetailAggregate(function, numbers)
		if err != nil {
			t.Fatalf("%s error = %v", function, err)
		}
		if !decimal.Equal(got, want) {
			t.Fatalf("%s = %v, want %s", function, got, want)
		}
	}
	sum, err := calculateMasterDetailAggregate("sum", nil)
	if err != nil || !decimal.Equal(sum, 0) {
		t.Fatalf("empty sum = %v, %v", sum, err)
	}
	for _, function := range []string{"avg", "max", "min"} {
		got, err := calculateMasterDetailAggregate(function, nil)
		if err != nil || got != nil {
			t.Fatalf("empty %s = %v, %v", function, got, err)
		}
	}
}

func TestFormatAggregateNumberUsesTargetScale(t *testing.T) {
	target := model.EntityField{
		Field: "total",
		Type:  "number",
		Label: "合计",
		PropsJSON: model.JSONObject{
			"precision": 12,
			"scale":     2,
		},
	}
	value, err := formatAggregateNumber(
		new(big.Rat).SetFrac64(1, 3),
		target,
	)
	if err != nil {
		t.Fatalf("format error = %v", err)
	}
	if !decimal.Equal(value, "0.33") {
		t.Fatalf("formatted value = %#v, want 0.33", value)
	}
}

func TestMasterDetailAggregateSourceVisible(t *testing.T) {
	fields := []model.EntityField{
		{Field: "amount", Status: model.FieldStatusEnabled},
		{Field: "off", Status: 0},
	}
	visible := NewFieldVisibility(RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": FieldAccessRead,
			"off":    FieldAccessRead,
		},
	}, fields)
	hidden := NewFieldVisibility(RuntimeFieldPolicy{
		Restricts: true,
		Access:    map[string]string{},
	}, fields)
	editable := MasterDetailSubtableConfig{
		Columns: []MasterDetailColumnConfig{
			{Field: "amount", Permission: MasterDetailColumnEdit},
			{Field: "off", Permission: MasterDetailColumnEdit},
		},
	}
	cases := []struct {
		name       string
		config     *MasterDetailAggregateConfig
		visibility FieldVisibility
		subtable   MasterDetailSubtableConfig
		want       bool
	}{
		{
			name:       "readable column",
			config:     &MasterDetailAggregateConfig{SourceField: "amount"},
			visibility: visible,
			subtable:   editable,
			want:       true,
		},
		{
			name:       "field hidden by policy",
			config:     &MasterDetailAggregateConfig{SourceField: "amount"},
			visibility: hidden,
			subtable:   editable,
			want:       false,
		},
		{
			name:       "column hidden by subtable",
			config:     &MasterDetailAggregateConfig{SourceField: "amount"},
			visibility: visible,
			subtable: MasterDetailSubtableConfig{
				Columns: []MasterDetailColumnConfig{
					{Field: "amount", Permission: MasterDetailColumnHidden},
				},
			},
			want: false,
		},
		{
			name:       "disabled field",
			config:     &MasterDetailAggregateConfig{SourceField: "off"},
			visibility: visible,
			subtable:   editable,
			want:       false,
		},
		{
			name:       "missing field",
			config:     &MasterDetailAggregateConfig{SourceField: "gone"},
			visibility: visible,
			subtable:   editable,
			want:       false,
		},
		{
			name:       "row count without source",
			config:     &MasterDetailAggregateConfig{Function: "count"},
			visibility: hidden,
			subtable: MasterDetailSubtableConfig{
				Columns: []MasterDetailColumnConfig{
					{Field: "amount", Permission: MasterDetailColumnHidden},
				},
			},
			want: true,
		},
	}
	for _, testCase := range cases {
		got := masterDetailAggregateSourceVisible(
			testCase.config, fields, testCase.visibility, testCase.subtable,
		)
		if got != testCase.want {
			t.Fatalf("%s visible = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}
