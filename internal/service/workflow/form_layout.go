package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

func normalizeFormContainerLayout(raw any, rules []any) (map[string]any, error) {
	layout, ok := asMap(raw)
	if !ok {
		return nil, errors.New("form_json.designer.layout 必须是对象")
	}
	layout = cloneJSONValue(layout).(map[string]any)
	version, ok := layoutInteger(layout["version"])
	if !ok || version != 1 {
		return nil, errors.New("form_json.designer.layout.version 仅支持 1")
	}
	if rawDesktop, exists := layout["desktop"]; exists {
		desktop, ok := asMap(rawDesktop)
		if !ok {
			return nil, errors.New("form_json.designer.layout.desktop 必须是对象")
		}
		desktop = cloneJSONValue(desktop).(map[string]any)
		if rawGap, exists := desktop["gap"]; exists {
			gap, valid := layoutInteger(rawGap)
			if !valid || gap < 0 || gap > 48 {
				return nil, errors.New("form_json.designer.layout.desktop.gap 必须在 0 到 48 之间")
			}
			desktop["gap"] = gap
		}
		if rawPosition, exists := desktop["labelPosition"]; exists {
			position := strings.TrimSpace(layoutString(rawPosition))
			if position != "left" && position != "right" && position != "top" {
				return nil, errors.New("form_json.designer.layout.desktop.labelPosition 不合法")
			}
			desktop["labelPosition"] = position
		}
		if rawWidth, exists := desktop["labelWidth"]; exists {
			width, valid := layoutInteger(rawWidth)
			if !valid || width < 60 || width > 240 {
				return nil, errors.New("form_json.designer.layout.desktop.labelWidth 必须在 60 到 240 之间")
			}
			desktop["labelWidth"] = width
		}
		layout["desktop"] = desktop
	}
	mobileColumns := 1
	if rawMobile, exists := layout["mobile"]; exists {
		mobile, ok := asMap(rawMobile)
		if !ok {
			return nil, errors.New("form_json.designer.layout.mobile 必须是对象")
		}
		mobile = cloneJSONValue(mobile).(map[string]any)
		if rawColumns, exists := mobile["columns"]; exists {
			columns, valid := layoutInteger(rawColumns)
			if !valid || columns < 1 || columns > 4 {
				return nil, errors.New("form_json.designer.layout.mobile.columns 必须在 1 到 4 之间")
			}
			mobileColumns = columns
			mobile["columns"] = columns
		}
		if rawGap, exists := mobile["gap"]; exists {
			gap, valid := layoutInteger(rawGap)
			if !valid || gap < 0 || gap > 48 {
				return nil, errors.New("form_json.designer.layout.mobile.gap 必须在 0 到 48 之间")
			}
			mobile["gap"] = gap
		}
		if rawPosition, exists := mobile["labelPosition"]; exists {
			position := strings.TrimSpace(layoutString(rawPosition))
			if position != "left" && position != "right" && position != "top" {
				return nil, errors.New("form_json.designer.layout.mobile.labelPosition 不合法")
			}
			mobile["labelPosition"] = position
		}
		if rawWidth, exists := mobile["labelWidth"]; exists {
			width, valid := layoutInteger(rawWidth)
			if !valid || width < 60 || width > 240 {
				return nil, errors.New("form_json.designer.layout.mobile.labelWidth 必须在 60 到 240 之间")
			}
			mobile["labelWidth"] = width
		}
		layout["mobile"] = mobile
	}
	nodes, ok := asSlice(layout["nodes"])
	if !ok {
		return nil, errors.New("form_json.designer.layout.nodes 必须是数组")
	}
	fields := make(map[string]struct{})
	collectFormLayoutRuleFields(rules, fields)
	ids := make(map[string]struct{})
	boundFields := make(map[string]struct{})
	count := 0

	var normalizeNode func(any, int) (map[string]any, error)
	normalizeNode = func(value any, depth int) (map[string]any, error) {
		if depth > 32 {
			return nil, errors.New("表单容器布局不能超过 32 层")
		}
		count++
		if count > 2000 {
			return nil, errors.New("表单容器布局不能超过 2000 个节点")
		}
		node, ok := asMap(value)
		if !ok {
			return nil, errors.New("表单容器布局节点必须是对象")
		}
		node = cloneJSONValue(node).(map[string]any)
		id := strings.TrimSpace(layoutString(node["id"]))
		if id == "" {
			return nil, errors.New("表单容器布局节点缺少 id")
		}
		if _, duplicate := ids[id]; duplicate {
			return nil, fmt.Errorf("表单容器布局标识 %s 重复", id)
		}
		ids[id] = struct{}{}
		node["id"] = id
		span := 24
		if rawSpan, exists := node["span"]; exists {
			parsedSpan, valid := layoutInteger(rawSpan)
			if !valid || parsedSpan < 1 || parsedSpan > 24 {
				return nil, fmt.Errorf("布局节点 %s 的 span 必须在 1 到 24 之间", id)
			}
			span = parsedSpan
		}
		node["span"] = span
		if rawMobileSpan, exists := node["mobileSpan"]; exists {
			mobileSpan, valid := layoutInteger(rawMobileSpan)
			if !valid || mobileSpan < 1 || mobileSpan > mobileColumns {
				return nil, fmt.Errorf(
					"布局节点 %s 的 mobileSpan 必须在 1 到 %d 之间",
					id,
					mobileColumns,
				)
			}
			node["mobileSpan"] = mobileSpan
		}
		kind := strings.TrimSpace(layoutString(node["type"]))
		node["type"] = kind
		switch kind {
		case "field":
			field := strings.TrimSpace(layoutString(node["field"]))
			if field == "" {
				return nil, fmt.Errorf("布局节点 %s 缺少字段编码", id)
			}
			if _, exists := fields[field]; !exists {
				return nil, fmt.Errorf("布局节点 %s 引用了不存在的字段 %s", id, field)
			}
			if _, duplicate := boundFields[field]; duplicate {
				return nil, fmt.Errorf("字段 %s 在表单容器布局中重复绑定", field)
			}
			boundFields[field] = struct{}{}
			node["field"] = field
		case "grid":
			children, err := normalizeFormLayoutChildren(
				node["children"], depth, normalizeNode,
			)
			if err != nil {
				return nil, err
			}
			node["children"] = children
		case "group", "collapse":
			title := strings.TrimSpace(layoutString(node["title"]))
			if title == "" {
				return nil, fmt.Errorf("布局容器 %s 缺少标题", id)
			}
			node["title"] = title
			if kind == "collapse" {
				defaultOpen, valid := node["defaultOpen"].(bool)
				if !valid {
					return nil, fmt.Errorf("折叠面板 %s 的 defaultOpen 必须是布尔值", id)
				}
				node["defaultOpen"] = defaultOpen
			}
			children, err := normalizeFormLayoutChildren(
				node["children"], depth, normalizeNode,
			)
			if err != nil {
				return nil, err
			}
			node["children"] = children
		case "tabs", "steps":
			sections, ok := asSlice(node["sections"])
			if !ok || len(sections) == 0 {
				return nil, fmt.Errorf("布局容器 %s 至少需要一个分区", id)
			}
			normalizedSections := make([]any, 0, len(sections))
			for index, rawSection := range sections {
				section, ok := asMap(rawSection)
				if !ok {
					return nil, fmt.Errorf("布局容器 %s 第 %d 个分区必须是对象", id, index+1)
				}
				section = cloneJSONValue(section).(map[string]any)
				sectionID := strings.TrimSpace(layoutString(section["id"]))
				if sectionID == "" {
					return nil, fmt.Errorf("布局容器 %s 第 %d 个分区缺少 id", id, index+1)
				}
				if _, duplicate := ids[sectionID]; duplicate {
					return nil, fmt.Errorf("表单容器布局标识 %s 重复", sectionID)
				}
				ids[sectionID] = struct{}{}
				sectionTitle := strings.TrimSpace(layoutString(section["title"]))
				if sectionTitle == "" {
					return nil, fmt.Errorf("布局容器 %s 第 %d 个分区缺少标题", id, index+1)
				}
				children, err := normalizeFormLayoutChildren(
					section["children"], depth, normalizeNode,
				)
				if err != nil {
					return nil, err
				}
				section["id"] = sectionID
				section["title"] = sectionTitle
				section["children"] = children
				normalizedSections = append(normalizedSections, section)
			}
			node["sections"] = normalizedSections
		case "table":
			columns, ok := asSlice(node["columns"])
			if !ok || len(columns) == 0 {
				return nil, fmt.Errorf("表格布局 %s 至少需要一列", id)
			}
			normalizedColumns := make([]any, 0, len(columns))
			for index, rawColumn := range columns {
				column, ok := asMap(rawColumn)
				if !ok {
					return nil, fmt.Errorf("表格布局 %s 第 %d 列必须是对象", id, index+1)
				}
				column = cloneJSONValue(column).(map[string]any)
				columnID := strings.TrimSpace(layoutString(column["id"]))
				if columnID == "" {
					return nil, fmt.Errorf("表格布局 %s 第 %d 列缺少 id", id, index+1)
				}
				if _, duplicate := ids[columnID]; duplicate {
					return nil, fmt.Errorf("表单容器布局标识 %s 重复", columnID)
				}
				ids[columnID] = struct{}{}
				columnTitle := strings.TrimSpace(layoutString(column["title"]))
				if columnTitle == "" {
					return nil, fmt.Errorf("表格布局 %s 第 %d 列缺少标题", id, index+1)
				}
				width, valid := layoutInteger(column["width"])
				if !valid || width < 80 || width > 800 {
					return nil, fmt.Errorf("表格布局 %s 第 %d 列宽度必须在 80 到 800 之间", id, index+1)
				}
				children, err := normalizeFormLayoutChildren(
					column["children"], depth, normalizeNode,
				)
				if err != nil {
					return nil, err
				}
				column["id"] = columnID
				column["title"] = columnTitle
				column["width"] = width
				column["children"] = children
				normalizedColumns = append(normalizedColumns, column)
			}
			node["columns"] = normalizedColumns
		default:
			return nil, fmt.Errorf("不支持的布局节点类型 %s", kind)
		}
		return node, nil
	}

	normalizedNodes := make([]any, 0, len(nodes))
	for _, node := range nodes {
		normalized, err := normalizeNode(node, 1)
		if err != nil {
			return nil, err
		}
		normalizedNodes = append(normalizedNodes, normalized)
	}
	layout["version"] = 1
	layout["nodes"] = normalizedNodes
	return layout, nil
}

func normalizeFormLayoutChildren(
	raw any,
	depth int,
	normalizeNode func(any, int) (map[string]any, error),
) ([]any, error) {
	children, ok := asSlice(raw)
	if !ok {
		return nil, errors.New("容器节点的 children 必须是数组")
	}
	result := make([]any, 0, len(children))
	for _, child := range children {
		normalized, err := normalizeNode(child, depth+1)
		if err != nil {
			return nil, err
		}
		result = append(result, normalized)
	}
	return result, nil
}

func collectFormLayoutRuleFields(rules []any, fields map[string]struct{}) {
	for _, raw := range rules {
		rule, ok := asMap(raw)
		if !ok {
			continue
		}
		if field := strings.TrimSpace(layoutString(rule["field"])); field != "" {
			fields[field] = struct{}{}
		}
		if children, ok := asSlice(rule["children"]); ok {
			collectFormLayoutRuleFields(children, fields)
		}
	}
}

func layoutString(value any) string {
	text, _ := value.(string)
	return text
}

func layoutInteger(value any) (int, bool) {
	switch current := value.(type) {
	case int:
		return current, true
	case int32:
		return int(current), true
	case int64:
		converted := int(current)
		if int64(converted) != current {
			return 0, false
		}
		return converted, true
	case float64:
		if math.Trunc(current) != current {
			return 0, false
		}
		converted := int(current)
		if float64(converted) != current {
			return 0, false
		}
		return converted, true
	case json.Number:
		number, err := current.Int64()
		if err != nil {
			return 0, false
		}
		converted := int(number)
		if int64(converted) != number {
			return 0, false
		}
		return converted, true
	default:
		return 0, false
	}
}
