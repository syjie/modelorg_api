package entity

import (
	"errors"
	"testing"
)

// 校验顺序：lookup 缺关联关系必须先于缺 label 报错。
func TestValidateFieldInputBasicsRelationBeforeLabel(t *testing.T) {
	in := FieldInput{
		Field: "f1",
		Type:  "lookup",
		// Label 为空，Relation 也为空
	}
	err := validateFieldInputBasics(in)
	if !errors.Is(err, ErrRelationRequired) {
		t.Fatalf("lookup 缺 relation 应先报 ErrRelationRequired，got %v", err)
	}
}

func TestValidateFieldInputBasicsLabelRequired(t *testing.T) {
	in := FieldInput{
		Field:    "f1",
		Type:     "input",
		Label:    "",
		Relation: &RelationInput{TargetEntityID: 3},
	}
	err := validateFieldInputBasics(in)
	if !errors.Is(err, ErrLabelRequired) {
		t.Fatalf("普通字段缺 label 应报 ErrLabelRequired，got %v", err)
	}
}

func TestValidateRelationRequired(t *testing.T) {
	if err := validateRelationRequired("lookup", nil); !errors.Is(err, ErrRelationRequired) {
		t.Fatalf("lookup nil relation 应报错，got %v", err)
	}
	if err := validateRelationRequired("masterDetail", &RelationInput{TargetEntityID: 0}); !errors.Is(err, ErrRelationRequired) {
		t.Fatalf("masterDetail 缺 target 应报错，got %v", err)
	}
	if err := validateRelationRequired("input", nil); err != nil {
		t.Fatalf("input 不要求 relation，got %v", err)
	}
	if err := validateRelationRequired("lookup", &RelationInput{TargetEntityID: 3}); err != nil {
		t.Fatalf("lookup 非法：%v", err)
	}
}

func TestValidateFieldInputBasicsRejectsInvalidPattern(t *testing.T) {
	in := FieldInput{
		Field:        "code",
		Type:         "input",
		Label:        "编码",
		ValidateJSON: map[string]any{"pattern": "["},
	}
	if err := validateFieldInputBasics(in); err == nil {
		t.Fatal("非法正则应在字段保存时被拒绝")
	}
	in.ValidateJSON = map[string]any{"pattern": `^[A-Z]+$`}
	if err := validateFieldInputBasics(in); err != nil {
		t.Fatalf("合法正则应通过：%v", err)
	}
}
