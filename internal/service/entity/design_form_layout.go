package entity

import (
	"encoding/json"
	"fmt"
	"modelorg-api/internal/model"
	"strings"
)

// validateEntityFormTree ensures the canvas tree and the legacy flat projection
// describe exactly the same visible fields before either is exposed to runtime.
func validateEntityFormTree(raw any, flat []map[string]any) error {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var tree struct {
		Version int        `json:"version"`
		Nodes   []formNode `json:"nodes"`
		Mobile  struct {
			Columns int `json:"columns"`
		} `json:"mobile"`
	}
	if err := json.Unmarshal(encoded, &tree); err != nil || tree.Version != 1 || tree.Nodes == nil || tree.Mobile.Columns > 1 {
		return fmt.Errorf("%w：画布格式或手机布局无效", ErrLayoutFieldInvalid)
	}
	expected := make([]string, 0)
	for _, entry := range flat {
		if entry["visible"] == true {
			expected = append(expected, entry["field"].(string))
		}
	}
	ids := make(map[string]bool)
	actual := make([]string, 0, len(expected))
	var walk func([]formNode, string, int) error
	walk = func(nodes []formNode, parent string, depth int) error {
		if depth > 4 {
			return fmt.Errorf("%w：画布容器嵌套过深", ErrLayoutFieldInvalid)
		}
		for _, node := range nodes {
			if strings.TrimSpace(node.ID) == "" || ids[node.ID] || node.Span < 0 || node.Span > 24 || node.MobileSpan < 0 || node.MobileSpan > 1 {
				return fmt.Errorf("%w：画布节点标识或宽度不合法", ErrLayoutFieldInvalid)
			}
			ids[node.ID] = true
			if node.Reference != nil && (node.Type != "group" || node.Description == nil || len(node.Children) != 0 || node.Reference.LookupField == "" || node.Reference.SourceField == "") {
				return fmt.Errorf("%w：实时引用节点格式无效", ErrLayoutFieldInvalid)
			}
			switch node.Type {
			case "field":
				if node.Field == "" || len(node.Children) != 0 || len(node.Sections) != 0 {
					return fmt.Errorf("%w：画布字段节点不合法", ErrLayoutFieldInvalid)
				}
				actual = append(actual, node.Field)
			case "group", "collapse":
				if parent != "" && parent != "tab" {
					return fmt.Errorf("%w：分组不能嵌套在分组内", ErrLayoutFieldInvalid)
				}
				if node.Description != nil && len(node.Children) > 0 {
					return fmt.Errorf("%w：说明文字不能包含字段", ErrLayoutFieldInvalid)
				}
				if strings.TrimSpace(node.Title) == "" {
					return fmt.Errorf("%w：分组名称不能为空", ErrLayoutFieldInvalid)
				}
				if err := walk(node.Children, "group", depth+1); err != nil {
					return err
				}
			case "tabs":
				if parent != "" || len(node.Sections) == 0 {
					return fmt.Errorf("%w：标签页仅能放在表单外层", ErrLayoutFieldInvalid)
				}
				for _, section := range node.Sections {
					if section.ID == "" || ids[section.ID] || strings.TrimSpace(section.Title) == "" {
						return fmt.Errorf("%w：标签页标识或名称不合法", ErrLayoutFieldInvalid)
					}
					ids[section.ID] = true
					if err := walk(section.Children, "tab", depth+1); err != nil {
						return err
					}
				}
			default:
				return fmt.Errorf("%w：不支持的画布节点 %s", ErrLayoutFieldInvalid, node.Type)
			}
		}
		return nil
	}
	if err := walk(tree.Nodes, "", 1); err != nil {
		return err
	}
	if len(expected) != len(actual) {
		return fmt.Errorf("%w：画布和字段布局不一致", ErrLayoutFieldInvalid)
	}
	for index, field := range expected {
		if field != actual[index] {
			return fmt.Errorf("%w：画布和字段顺序不一致", ErrLayoutFieldInvalid)
		}
	}
	return nil
}

type formNode struct {
	ID          string  `json:"id"`
	Type        string  `json:"type"`
	Field       string  `json:"field"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Reference   *struct {
		LookupField string `json:"lookup_field"`
		SourceField string `json:"source_field"`
	} `json:"reference"`
	Span       int        `json:"span"`
	MobileSpan int        `json:"mobileSpan"`
	Children   []formNode `json:"children"`
	Sections   []struct {
		ID       string     `json:"id"`
		Title    string     `json:"title"`
		Children []formNode `json:"children"`
	} `json:"sections"`
}

// validateLayoutReferences verifies that a live reference is backed by an
// enabled lookup and its explicit source projection metadata.
func validateLayoutReferences(raw any, fields map[string]model.EntityField) error {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var layout struct {
		Nodes []formNode `json:"nodes"`
	}
	if err := json.Unmarshal(encoded, &layout); err != nil {
		return err
	}
	var walk func([]formNode) error
	walk = func(nodes []formNode) error {
		for _, node := range nodes {
			if node.Reference != nil {
				lookup, exists := fields[node.Reference.LookupField]
				if !exists || lookup.Type != "lookup" || lookup.Status != model.FieldStatusEnabled {
					return fmt.Errorf("%w：实时引用的关联字段不存在或已停用", ErrLayoutFieldInvalid)
				}
				found := false
				for _, code := range lookupReferenceCodes(lookup) {
					if code == node.Reference.SourceField {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("%w：实时引用来源没有配置在关联记录中", ErrLayoutFieldInvalid)
				}
			}
			if err := walk(node.Children); err != nil {
				return err
			}
			for _, section := range node.Sections {
				if err := walk(section.Children); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(layout.Nodes)
}
