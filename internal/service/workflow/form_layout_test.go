package workflow

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeFormJSONPreservesNestedContainerLayout(t *testing.T) {
	raw := map[string]any{
		"rule": []any{
			map[string]any{"type": "input", "field": "amount", "title": "金额"},
			map[string]any{
				"type": "subform", "field": "items", "title": "明细",
				"children": []any{
					map[string]any{"type": "input", "field": "line_amount", "title": "行金额"},
				},
			},
		},
		"options": map[string]any{},
		"designer": map[string]any{
			"schemaVersion": 1,
			"layout": map[string]any{
				"version": 1,
				"nodes": []any{
					map[string]any{
						"id": "layout_tabs", "type": "tabs",
						"sections": []any{
							map[string]any{
								"id": "layout_tab_main", "title": "主表",
								"children": []any{
									map[string]any{
										"id": "layout_amount", "type": "field",
										"field": "amount", "span": 12,
									},
								},
							},
							map[string]any{
								"id": "layout_tab_detail", "title": "明细",
								"children": []any{
									map[string]any{
										"id": "layout_line_amount", "type": "field",
										"field": "line_amount",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	normalized, err := normalizeFormJSON(raw)
	if err != nil {
		t.Fatalf("normalize form layout: %v", err)
	}
	rules, ok := asSlice(normalized["rule"])
	if !ok || len(rules) != 2 {
		t.Fatalf("layout must not create entity fields: %#v", normalized["rule"])
	}
	designer, ok := asMap(normalized["designer"])
	if !ok {
		t.Fatalf("designer missing: %#v", normalized["designer"])
	}
	layout, ok := asMap(designer["layout"])
	if !ok || layout["version"] != 1 {
		t.Fatalf("layout not preserved: %#v", designer["layout"])
	}
}

func TestNormalizeFormJSONRejectsInvalidContainerLayout(t *testing.T) {
	cases := []struct {
		name   string
		nodes  []any
		reason string
	}{
		{
			name: "duplicate field binding",
			nodes: []any{
				map[string]any{"id": "field_1", "type": "field", "field": "amount"},
				map[string]any{"id": "field_2", "type": "field", "field": "amount"},
			},
			reason: "重复绑定",
		},
		{
			name: "missing field",
			nodes: []any{
				map[string]any{"id": "field_1", "type": "field", "field": "missing"},
			},
			reason: "不存在的字段",
		},
		{
			name: "invalid span",
			nodes: []any{
				map[string]any{
					"id": "field_1", "type": "field", "field": "amount", "span": 25,
				},
			},
			reason: "span",
		},
		{
			name: "collapse missing defaultOpen",
			nodes: []any{
				map[string]any{
					"id": "collapse_1", "type": "collapse",
					"title": "折叠区", "children": []any{},
				},
			},
			reason: "defaultOpen",
		},
		{
			name: "collapse invalid defaultOpen",
			nodes: []any{
				map[string]any{
					"id": "collapse_1", "type": "collapse",
					"title": "折叠区", "defaultOpen": "yes", "children": []any{},
				},
			},
			reason: "defaultOpen",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := normalizeFormJSON(map[string]any{
				"rule": []any{
					map[string]any{"type": "input", "field": "amount", "title": "金额"},
				},
				"options": map[string]any{},
				"designer": map[string]any{
					"layout": map[string]any{"version": 1, "nodes": test.nodes},
				},
			})
			if !errors.Is(err, ErrFormJSONInvalid) {
				t.Fatalf("normalize error = %v, want invalid form json", err)
			}
			if !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("normalize error = %q, want reason %q", err, test.reason)
			}
		})
	}
}

func TestNormalizeFormJSONCanonicalizesContainerLayout(t *testing.T) {
	normalized, err := normalizeFormJSON(map[string]any{
		"rule": []any{
			map[string]any{"type": "input", "field": "amount", "title": "金额"},
		},
		"options": map[string]any{},
		"designer": map[string]any{
			"layout": map[string]any{
				"version": float64(1),
				"desktop": map[string]any{
					"gap": float64(20), "labelPosition": " top ", "labelWidth": float64(140),
				},
				"mobile": map[string]any{
					"columns": float64(2), "gap": float64(8),
					"labelPosition": "top", "labelWidth": float64(100),
				},
				"nodes": []any{
					map[string]any{
						"id": " field_node ", "type": " field ",
						"field": " amount ", "mobileSpan": float64(1),
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("normalize form layout: %v", err)
	}
	designer, _ := asMap(normalized["designer"])
	layout, _ := asMap(designer["layout"])
	nodes, _ := asSlice(layout["nodes"])
	node, _ := asMap(nodes[0])
	if node["id"] != "field_node" || node["type"] != "field" ||
		node["field"] != "amount" || node["span"] != 24 || node["mobileSpan"] != 1 {
		t.Fatalf("canonical node = %#v", node)
	}
	desktop, _ := asMap(layout["desktop"])
	mobile, _ := asMap(layout["mobile"])
	if desktop["gap"] != 20 || desktop["labelPosition"] != "top" ||
		desktop["labelWidth"] != 140 {
		t.Fatalf("desktop settings = %#v", desktop)
	}
	if mobile["columns"] != 2 || mobile["gap"] != 8 ||
		mobile["labelPosition"] != "top" || mobile["labelWidth"] != 100 {
		t.Fatalf("mobile settings = %#v", mobile)
	}
}

func TestNormalizeFormJSONRejectsInvalidResponsiveLayoutSettings(t *testing.T) {
	cases := []struct {
		name   string
		layout map[string]any
		reason string
	}{
		{
			name: "desktop gap",
			layout: map[string]any{
				"desktop": map[string]any{"gap": 49},
			},
			reason: "desktop.gap",
		},
		{
			name: "desktop label position",
			layout: map[string]any{
				"desktop": map[string]any{"labelPosition": "center"},
			},
			reason: "desktop.labelPosition",
		},
		{
			name: "mobile columns",
			layout: map[string]any{
				"mobile": map[string]any{"columns": 5},
			},
			reason: "mobile.columns",
		},
		{
			name: "mobile span exceeds columns",
			layout: map[string]any{
				"mobile": map[string]any{"columns": 2},
				"nodes": []any{
					map[string]any{
						"id": "field_1", "type": "field", "field": "amount", "mobileSpan": 3,
					},
				},
			},
			reason: "mobileSpan",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			layout := map[string]any{"version": 1, "nodes": []any{}}
			for key, value := range test.layout {
				layout[key] = value
			}
			_, err := normalizeFormJSON(map[string]any{
				"rule": []any{
					map[string]any{"type": "input", "field": "amount", "title": "金额"},
				},
				"options":  map[string]any{},
				"designer": map[string]any{"layout": layout},
			})
			if !errors.Is(err, ErrFormJSONInvalid) {
				t.Fatalf("normalize error = %v, want invalid form json", err)
			}
			if !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("normalize error = %q, want reason %q", err, test.reason)
			}
		})
	}
}
