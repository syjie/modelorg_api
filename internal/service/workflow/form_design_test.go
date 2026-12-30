package workflow

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestResolveFormFieldType(t *testing.T) {
	cases := []struct {
		name       string
		rule       map[string]any
		design     string
		entityType string
		dataField  bool
	}{
		{name: "input", rule: map[string]any{"type": "input"}, design: "input", entityType: "input", dataField: true},
		{name: "text alias", rule: map[string]any{"type": "text"}, design: "input", entityType: "input", dataField: true},
		{name: "email", rule: map[string]any{"type": "email"}, design: "email", entityType: "input", dataField: true},
		{name: "phone", rule: map[string]any{"type": "phone"}, design: "phone", entityType: "input", dataField: true},
		{name: "telephone", rule: map[string]any{"type": "telephone"}, design: "telephone", entityType: "input", dataField: true},
		{name: "textarea", rule: map[string]any{"type": "textarea"}, design: "textarea", entityType: "textarea", dataField: true},
		{name: "richtext", rule: map[string]any{"type": "richtext"}, design: "richtext", entityType: "richtext", dataField: true},
		{name: "number alias", rule: map[string]any{"type": "inputNumber"}, design: "number", entityType: "number", dataField: true},
		{name: "select", rule: map[string]any{"type": "elSelect"}, design: "select", entityType: "select", dataField: true},
		{name: "radio", rule: map[string]any{"type": "elRadioGroup"}, design: "radio", entityType: "radio", dataField: true},
		{name: "checkbox", rule: map[string]any{"type": "elCheckboxGroup"}, design: "checkbox", entityType: "checkbox", dataField: true},
		{name: "image radio", rule: map[string]any{"type": "imageRadio"}, design: "imageRadio", entityType: "radio", dataField: true},
		{name: "image checkbox", rule: map[string]any{"type": "imageCheckbox"}, design: "imageCheckbox", entityType: "checkbox", dataField: true},
		{name: "cascader", rule: map[string]any{"type": "cascader"}, design: "cascader", entityType: "cascader", dataField: true},
		{name: "switch", rule: map[string]any{"type": "elSwitch"}, design: "switch", entityType: "switch", dataField: true},
		{name: "date", rule: map[string]any{"type": "datePicker"}, design: "date", entityType: "date", dataField: true},
		{
			name:   "date with datetime prop",
			rule:   map[string]any{"type": "datePicker", "props": map[string]any{"type": "datetime"}},
			design: "datetime", entityType: "datetime", dataField: true,
		},
		{name: "datetime", rule: map[string]any{"type": "dateTimePicker"}, design: "datetime", entityType: "datetime", dataField: true},
		{name: "datetime range", rule: map[string]any{"type": "datetimerange"}, design: "datetimerange", entityType: "datetimerange", dataField: true},
		{name: "time", rule: map[string]any{"type": "timePicker"}, design: "time", entityType: "time", dataField: true},
		{name: "rate", rule: map[string]any{"type": "rate"}, design: "rate", entityType: "number", dataField: true},
		{name: "scan", rule: map[string]any{"type": "scan"}, design: "scan", entityType: "input", dataField: true},
		{name: "stat", rule: map[string]any{"type": "stat"}, design: "stat", entityType: "number", dataField: true},
		{name: "calculate", rule: map[string]any{"type": "calculate"}, design: "calculate", entityType: "number", dataField: true},
		{name: "member", rule: map[string]any{"type": "member"}, design: "member", entityType: "member", dataField: true},
		{name: "department", rule: map[string]any{"type": "department"}, design: "department", entityType: "department", dataField: true},
		{name: "data source", rule: map[string]any{"type": "dataSource"}, design: "dataSource", entityType: "dataSource", dataField: true},
		{name: "region", rule: map[string]any{"type": "region"}, design: "region", entityType: "region", dataField: true},
		{name: "location", rule: map[string]any{"type": "location"}, design: "location", entityType: "location", dataField: true},
		{name: "serial", rule: map[string]any{"type": "serial"}, design: "serial", entityType: "serial", dataField: true},
		{name: "attachment", rule: map[string]any{"type": "attachment"}, design: "attachment", entityType: "attachment", dataField: true},
		{name: "upload alias", rule: map[string]any{"type": "upload"}, design: "attachment", entityType: "attachment", dataField: true},
		{name: "file alias", rule: map[string]any{"type": "file"}, design: "attachment", entityType: "attachment", dataField: true},
		{
			name:   "electronic signature alias",
			rule:   map[string]any{"type": "electronicSignature"},
			design: "electronicSignature", entityType: "attachment", dataField: true,
		},
		{name: "handwritten signature", rule: map[string]any{"type": "signature"}, design: "signature", entityType: "attachment", dataField: true},
		{
			name:   "form field type prop wins",
			rule:   map[string]any{"type": "input", "props": map[string]any{"formFieldType": "electronic_signature"}},
			design: "electronicSignature", entityType: "attachment", dataField: true,
		},
		{name: "lookup", rule: map[string]any{"type": "lookup"}, design: "lookup", entityType: "lookup", dataField: true},
		{name: "formLink", rule: map[string]any{"type": "formLink"}, design: "formLink", entityType: "lookup", dataField: true},
		{name: "masterDetail", rule: map[string]any{"type": "masterDetail"}, design: "masterDetail", entityType: "masterDetail", dataField: true},
		{name: "subform", rule: map[string]any{"type": "subform"}, design: "subform", entityType: "masterDetail", dataField: true},
		{name: "divider", rule: map[string]any{"type": "divider"}, design: "divider", dataField: false},
		{name: "desc", rule: map[string]any{"type": "desc"}, design: "desc", dataField: false},
		{name: "unknown", rule: map[string]any{"type": "rating"}, design: "rating", dataField: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveFormFieldType(tt.rule)
			if got.designType != tt.design || got.entityType != tt.entityType || got.dataField != tt.dataField {
				t.Fatalf("resolveFormFieldType() = %+v, want design=%s entity=%s data=%v",
					got, tt.design, tt.entityType, tt.dataField)
			}
		})
	}
}

func TestNormalizeFormJSONSupportsJSONMap(t *testing.T) {
	raw := JSONMap{
		"rule": []any{
			map[string]any{
				"field":    "total_amount",
				"type":     "number",
				"title":    "金额",
				"props":    map[string]any{"min": float64(0)},
				"validate": `{"required":true,"min":2}`,
			},
			map[string]any{
				"field": "status",
				"type":  "select",
				"title": "状态",
				"props": map[string]any{
					"options": []any{
						"open",
						map[string]any{"label": "关闭", "value": "closed", "color": "red"},
					},
				},
			},
			map[string]any{"type": "divider", "title": "分节"},
			map[string]any{
				"type":  "group",
				"title": "明细",
				"children": []any{
					map[string]any{"field": "item_name", "type": "input", "title": "名称"},
				},
			},
		},
		"options": map[string]any{"form": map[string]any{"labelWidth": float64(100)}},
	}
	normalized, err := normalizeFormJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFormJSON(JSONMap) error = %v", err)
	}
	rules, ok := asSlice(normalized["rule"])
	if !ok || len(rules) != 4 {
		t.Fatalf("rules = %#v", normalized["rule"])
	}
	first, _ := asMap(rules[0])
	firstProps, _ := asMap(first["props"])
	if first["field"] != "total_amount" || first["title"] != "金额" || firstProps["formFieldType"] != "number" {
		t.Fatalf("first rule = %+v", first)
	}
	validate, _ := asMap(first["validate"])
	if validate["required"] != true || validate["min"] != json.Number("2") {
		t.Fatalf("decoded validate = %+v", validate)
	}
	second, _ := asMap(rules[1])
	secondProps, _ := asMap(second["props"])
	options, _ := asSlice(secondProps["options"])
	if len(options) != 2 {
		t.Fatalf("options = %+v", secondProps["options"])
	}
	opt0, _ := asMap(options[0])
	opt1, _ := asMap(options[1])
	if opt0["label"] != "open" || opt0["value"] != "open" || opt1["value"] != "closed" || opt1["color"] != "red" {
		t.Fatalf("normalized options = %+v", options)
	}
	third, _ := asMap(rules[2])
	if third["title"] != "分节" {
		t.Fatalf("divider title = %+v", third)
	}
	fourth, _ := asMap(rules[3])
	children, _ := asSlice(fourth["children"])
	if len(children) != 1 {
		t.Fatalf("children = %+v", fourth["children"])
	}
	child, _ := asMap(children[0])
	if child["field"] != "item_name" || child["title"] != "名称" {
		t.Fatalf("child = %+v", child)
	}
}

func TestNormalizeFormJSONFieldsAliasAndEmpty(t *testing.T) {
	normalized, err := normalizeFormJSON(map[string]any{
		"fields": []map[string]any{{"field": "name", "type": "input"}},
	})
	if err != nil {
		t.Fatalf("normalize fields alias error = %v", err)
	}
	rules, _ := asSlice(normalized["rule"])
	if len(rules) != 1 {
		t.Fatalf("rules = %+v", rules)
	}
	rule, _ := asMap(rules[0])
	if rule["title"] != "name" {
		t.Fatalf("title fallback to field = %+v", rule)
	}
	empty, err := normalizeFormJSON(nil)
	if err != nil {
		t.Fatalf("normalize nil error = %v", err)
	}
	emptyRules, _ := asSlice(empty["rule"])
	if len(emptyRules) != 0 {
		t.Fatalf("nil rules = %+v", empty["rule"])
	}
	emptyOptions, _ := asMap(empty["options"])
	if emptyOptions == nil {
		t.Fatal("nil form options should be a map")
	}
}

func TestNormalizeFormJSONPreservesDesignerExtensions(t *testing.T) {
	normalized, err := normalizeFormJSON(map[string]any{
		"fields": []map[string]any{{"field": "amount", "type": "number", "title": "金额"}},
		"designer": map[string]any{
			"rules": []any{map[string]any{"id": "r1", "name": "金额联动"}},
			"formulas": []any{map[string]any{
				"target": "total", "expression": "amount * 2", "result_type": "number",
			}},
			"layout": map[string]any{"columns": 2},
		},
	})
	if err != nil {
		t.Fatalf("normalizeFormJSON error = %v", err)
	}
	designer, ok := asMap(normalized["designer"])
	if !ok {
		t.Fatalf("designer missing: %+v", normalized)
	}
	rulesList, _ := asSlice(designer["rules"])
	formulas, _ := asSlice(designer["formulas"])
	layout, _ := asMap(designer["layout"])
	if len(rulesList) != 1 || len(formulas) != 1 || layout["columns"] == nil {
		t.Fatalf("designer = %+v", designer)
	}
	formulaItem, _ := asMap(formulas[0])
	if formulaItem["expression"] != "amount * 2" {
		t.Fatalf("formula = %+v", formulaItem)
	}
}

func TestNormalizeFormJSONErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  any
	}{
		{name: "bad json string", raw: "{"},
		{name: "wrong root type", raw: 123},
		{name: "rule not array", raw: map[string]any{"rule": "x"}},
		{name: "rule item not object", raw: map[string]any{"rule": []any{"x"}}},
		{name: "missing field", raw: map[string]any{"rule": []any{map[string]any{"type": "input"}}}},
		{
			name: "invalid field name",
			raw:  map[string]any{"rule": []any{map[string]any{"type": "input", "field": "BadName"}}},
		},
		{
			name: "duplicate field",
			raw: map[string]any{"rule": []any{
				map[string]any{"type": "input", "field": "amount"},
				map[string]any{"type": "textarea", "field": "amount"},
			}},
		},
		{
			name: "children not array",
			raw: map[string]any{"rule": []any{
				map[string]any{"type": "group", "children": "x"},
			}},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := normalizeFormJSON(tt.raw); !errors.Is(err, ErrFormJSONInvalid) {
				t.Fatalf("error = %v, want ErrFormJSONInvalid", err)
			}
		})
	}
}

func TestCollectFormFields(t *testing.T) {
	form := map[string]any{
		"options": map[string]any{"form": map[string]any{"labelWidth": float64(120)}},
		"rule": []any{
			map[string]any{"field": "title", "type": "input", "title": "标题", "validate": []any{map[string]any{"required": true}}},
			map[string]any{"field": "amount", "type": "number", "title": "金额", "validate": map[string]any{"required": true, "min_length": float64(1)}},
			map[string]any{"type": "divider", "title": "分节"},
			map[string]any{
				"type": "group", "title": "明细",
				"children": []any{
					map[string]any{"field": "item_name", "type": "input", "title": "名称"},
				},
			},
			map[string]any{"field": "approver_member", "type": "input", "title": "审批人", "props": map[string]any{"formFieldType": "member"}},
			map[string]any{"field": "dept_ref", "type": "input", "title": "部门", "props": map[string]any{"formFieldType": "department"}},
			map[string]any{"field": "files", "type": "upload", "title": "附件"},
			map[string]any{"field": "owner", "type": "lookup", "title": "负责人", "props": map[string]any{"related_entity_id": float64(88)}},
			map[string]any{"field": "custom_note", "type": "rating", "title": "评分"},
		},
	}
	specs, names, err := collectFormFields(form)
	if err != nil {
		t.Fatalf("collectFormFields error = %v", err)
	}
	if !names["title"] || !names["amount"] || !names["item_name"] || !names["custom_note"] {
		t.Fatalf("names = %+v", names)
	}
	wantFields := []string{"title", "amount", "item_name", "approver_member", "dept_ref", "files", "owner"}
	if len(specs) != len(wantFields) {
		t.Fatalf("specs len = %d, want %d: %+v", len(specs), len(wantFields), specs)
	}
	for i, spec := range specs {
		if spec.Field != wantFields[i] || spec.Sort != i+1 {
			t.Fatalf("spec[%d] = %+v, want field=%s sort=%d", i, spec, wantFields[i], i+1)
		}
	}
	byField := make(map[string]FormFieldSpec, len(specs))
	for _, spec := range specs {
		byField[spec.Field] = spec
	}
	if byField["title"].Sync {
		t.Fatal("system field title must not sync to entity columns")
	}
	if byField["amount"].EntityType != "number" || !byField["amount"].Sync || byField["amount"].Validate["required"] != true {
		t.Fatalf("amount spec = %+v", byField["amount"])
	}
	if byField["approver_member"].EntityType != "member" || byField["approver_member"].DesignType != "member" {
		t.Fatalf("member spec = %+v", byField["approver_member"])
	}
	if byField["dept_ref"].EntityType != "department" || byField["files"].EntityType != "attachment" ||
		byField["owner"].EntityType != "lookup" {
		t.Fatalf("typed specs = %+v", byField)
	}
	if byField["item_name"].Sort != 3 || byField["owner"].Sort != 7 {
		t.Fatalf("nested sort order = %+v", byField)
	}
}

func TestEntitySyncSpecsFiltersSystemFields(t *testing.T) {
	specs := []FormFieldSpec{
		{Field: "title", Title: "标题", DesignType: "input", EntityType: "input", Sync: false},
		{
			Field: "amount", Title: "金额", DesignType: "number", EntityType: "number", Sync: true,
			Validate: map[string]any{"required": true}, Options: []map[string]any{{"label": "一", "value": "1"}},
			Props: map[string]any{"placeholder": "请输入"}, Sort: 1,
		},
		{
			Field: "owner", Title: "负责人", DesignType: "lookup", EntityType: "lookup", Sync: true,
			Sort: 2, Relation: &entity.RelationInput{TargetEntityID: 88},
		},
	}
	out := entitySyncSpecs(specs)
	if len(out) != 2 {
		t.Fatalf("entitySyncSpecs len = %d, want 2: %+v", len(out), out)
	}
	if out[0].Field != "amount" || out[0].Type != "number" || out[0].Label != "金额" ||
		out[0].ValidateJSON["required"] != true || len(out[0].OptionsJSON) != 1 ||
		out[0].PropsJSON["placeholder"] != "请输入" || out[0].Sort != 1 {
		t.Fatalf("amount sync spec = %+v", out[0])
	}
	if out[1].Field != "owner" || out[1].Relation == nil || out[1].Relation.TargetEntityID != 88 {
		t.Fatalf("owner sync spec = %+v", out[1])
	}
}

func TestResolveFormRelation(t *testing.T) {
	if rel, err := resolveFormRelation(nil, FormFieldSpec{Field: "amount", EntityType: "number"}); err != nil || rel != nil {
		t.Fatalf("non-relation field = %+v, %v", rel, err)
	}
	if _, err := resolveFormRelation(nil, FormFieldSpec{Field: "owner", EntityType: "lookup"}); !errors.Is(err, ErrFormFieldRelationRequired) {
		t.Fatalf("missing related_entity_id error = %v, want ErrFormFieldRelationRequired", err)
	}

	spec := FormFieldSpec{
		Field: "owner", EntityType: "lookup",
		Props: map[string]any{
			"related_entity_id":     float64(42),
			"relation_name":         "owner_rel",
			"inverse_relation_name": "form_owner",
			"title_field":           "name",
			"cascade_delete":        true,
			"display_fields":        []any{"name", map[string]any{"field": "code"}},
			"field_filters":         map[string]any{"status": "enabled"},
			"formLinkConfig": map[string]any{"operations": []any{
				map[string]any{"sourceField": "name", "targetField": "copy", "operator": "replace"},
				map[string]any{"sourceField": "amount", "targetField": "total", "operator": "increase"},
			}},
		},
	}
	rel, err := resolveFormRelation(nil, spec)
	if err != nil {
		t.Fatalf("resolveFormRelation error = %v", err)
	}
	if rel.TargetEntityID != 42 || rel.RelationName != "owner_rel" || rel.InverseRelationName != "form_owner" ||
		rel.TitleField != "name" || !rel.CascadeDelete ||
		!reflect.DeepEqual(rel.DisplayFieldsJSON, []string{"name", "code"}) ||
		rel.FieldFiltersJSON["status"] != "enabled" {
		t.Fatalf("relation = %+v", rel)
	}
	if _, legacy := rel.WritebackJSON["operations"]; legacy {
		t.Fatalf("legacy operations key leaked into writeback map: %+v", rel.WritebackJSON)
	}
	copyMapping, _ := asMap(rel.WritebackJSON["copy"])
	totalMapping, _ := asMap(rel.WritebackJSON["total"])
	if copyMapping["source"] != "name" || copyMapping["operator"] != "replace" ||
		copyMapping["overwrite"] != true ||
		totalMapping["source"] != "amount" || totalMapping["operator"] != "increase" {
		t.Fatalf("converted writeback = %+v", rel.WritebackJSON)
	}

	cfgSpec := FormFieldSpec{
		Field: "related", EntityType: "lookup",
		Props: map[string]any{
			"formLinkConfig": map[string]any{
				"relatedForm":  map[string]any{"entity_id": "77"},
				"relationName": "cfg_rel",
				"titleField":   "title",
			},
		},
	}
	rel, err = resolveFormRelation(nil, cfgSpec)
	if err != nil {
		t.Fatalf("formLinkConfig relation error = %v", err)
	}
	if rel.TargetEntityID != 77 || rel.RelationName != "cfg_rel" || rel.TitleField != "title" {
		t.Fatalf("formLinkConfig relation = %+v", rel)
	}
}

func TestSubtableConfigRoundTripsFormRelation(t *testing.T) {
	subtable := map[string]any{
		"min_rows":         float64(1),
		"max_rows":         float64(5),
		"allow_add":        false,
		"allow_delete":     true,
		"allow_copy":       false,
		"allow_sort":       true,
		"summary_position": "top",
		"columns": []any{
			map[string]any{"field": "name", "permission": "edit"},
			map[string]any{"field": "amount", "permission": "read"},
		},
	}
	relation, err := resolveFormRelation(nil, FormFieldSpec{
		Field: "items", EntityType: "masterDetail",
		Props: map[string]any{
			"related_entity_id": float64(42),
			"subtable_config":   subtable,
		},
	})
	if err != nil {
		t.Fatalf("resolve master detail relation: %v", err)
	}
	if relation.TargetEntityID != 42 ||
		relation.SubtableJSON["min_rows"] != float64(1) ||
		relation.SubtableJSON["allow_add"] != false ||
		relation.SubtableJSON["summary_position"] != "top" {
		t.Fatalf("resolved subtable relation = %+v", relation)
	}
	_, err = resolveFormRelation(nil, FormFieldSpec{
		Field: "items", EntityType: "masterDetail",
		Props: map[string]any{
			"related_entity_id": float64(42),
			"subtable_config": map[string]any{
				"min_rows": float64(3),
				"max_rows": float64(2),
			},
		},
	})
	if !errors.Is(err, ErrFormJSONInvalid) {
		t.Fatalf("invalid subtable range error = %v", err)
	}
	_, err = resolveFormRelation(nil, FormFieldSpec{
		Field: "items", EntityType: "masterDetail",
		Props: map[string]any{
			"related_entity_id": float64(42),
			"subtable_config":   "invalid",
		},
	})
	if !errors.Is(err, ErrFormJSONInvalid) {
		t.Fatalf("invalid subtable shape error = %v", err)
	}

	form := formJSONFromEntity(&entity.EntityDetail{
		Fields: []model.EntityField{
			{
				ID: 7, Field: "items", Label: "明细",
				Type: "masterDetail", Status: model.FieldStatusEnabled,
			},
		},
		Relations: []model.EntityRelation{{
			FieldID:      7,
			Type:         entity.RelationTypeMasterDetail,
			SubtableJSON: model.JSONObject(subtable),
		}},
	})
	rules, _ := asSlice(form["rule"])
	if len(rules) != 1 {
		t.Fatalf("rules = %+v", rules)
	}
	rule, _ := asMap(rules[0])
	props, _ := asMap(rule["props"])
	roundTrip, ok := asMap(props["subtable_config"])
	if !ok ||
		roundTrip["max_rows"] != float64(5) ||
		roundTrip["summary_position"] != "top" {
		t.Fatalf("form subtable config = %+v", props["subtable_config"])
	}
}

func TestBuildFormFieldSpecsMissingRelation(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{"field": "owner", "type": "formLink", "title": "关联"},
		},
	}
	if _, _, err := buildFormFieldSpecs(nil, form); !errors.Is(err, ErrFormFieldRelationRequired) {
		t.Fatalf("error = %v, want ErrFormFieldRelationRequired", err)
	}
}

func TestFormJSONFromEntity(t *testing.T) {
	ed := &entity.EntityDetail{
		Fields: []model.EntityField{
			{
				ID: 1, Field: "title", Label: "标题", Type: "input", Status: model.FieldStatusEnabled,
				ValidateJSON: map[string]any{"required": true}, PropsJSON: map[string]any{"placeholder": "请输入标题"},
			},
			{ID: 2, Field: "start_date", Label: "开始日期", Type: "date", Status: model.FieldStatusEnabled},
			{ID: 3, Field: "files", Label: "附件", Type: "attachment", Status: model.FieldStatusEnabled},
			{
				ID: 4, Field: "owner", Label: "负责人", Type: "lookup", Status: model.FieldStatusEnabled,
				PropsJSON: map[string]any{"related_entity_id": float64(999)},
			},
			{ID: 5, Field: "old_field", Label: "停用", Type: "input", Status: model.FieldStatusDisabled},
		},
		Relations: []model.EntityRelation{
			{
				FieldID: 4, TargetEntityID: 88, RelationName: "owner_rel", TitleField: "name",
				DisplayFieldsJSON: []string{"name", "code"},
			},
		},
	}
	form := formJSONFromEntity(ed)
	rules, _ := asSlice(form["rule"])
	if len(rules) != 4 {
		t.Fatalf("rules len = %d, want 4: %+v", len(rules), rules)
	}
	byField := make(map[string]map[string]any, len(rules))
	for _, item := range rules {
		m, _ := asMap(item)
		byField[m["field"].(string)] = m
	}
	if _, exists := byField["old_field"]; exists {
		t.Fatal("disabled field should not be exported")
	}
	titleRule := byField["title"]
	titleProps, _ := asMap(titleRule["props"])
	if titleRule["type"] != "input" || titleProps["formFieldType"] != "input" || titleProps["placeholder"] != "请输入标题" {
		t.Fatalf("title rule = %+v", titleRule)
	}
	titleValidate, _ := asSlice(titleRule["validate"])
	if len(titleValidate) != 1 {
		t.Fatalf("title validate = %+v", titleRule["validate"])
	}

	dateRule := byField["start_date"]
	if dateRule["type"] != "datePicker" {
		t.Fatalf("date rule = %+v", dateRule)
	}
	dateProps, _ := asMap(dateRule["props"])
	if dateProps["formFieldType"] != "date" || dateProps["type"] != "date" {
		t.Fatalf("date props = %+v", dateProps)
	}
	filesProps, _ := asMap(byField["files"]["props"])
	if byField["files"]["type"] != "attachment" || filesProps["multiple"] != true {
		t.Fatalf("files rule = %+v", byField["files"])
	}
	ownerProps, _ := asMap(byField["owner"]["props"])
	if ownerProps["related_entity_id"] != int64(88) || ownerProps["target_entity_id"] != int64(88) ||
		ownerProps["relation_name"] != "owner_rel" || ownerProps["title_field"] != "name" {
		t.Fatalf("owner props = %+v", ownerProps)
	}
	display, ok := ownerProps["display_fields"].([]string)
	if !ok || len(display) != 2 || display[0] != "name" || display[1] != "code" {
		t.Fatalf("owner display fields = %+v", ownerProps["display_fields"])
	}
}

func TestFormFieldTypes(t *testing.T) {
	specs := []FormFieldSpec{
		{Field: "amount", DesignType: "number"},
		{Field: "approver_member", DesignType: "member"},
		{Field: "dept_ref", DesignType: "department"},
		{Field: "submitter_dept", DesignType: "input"},
	}
	types := formFieldTypesFromSpecs(specs)
	if types["amount"] != "number" || types["approver_member"] != "member" ||
		types["dept_ref"] != "department" || types["submitter_dept"] != "input" ||
		types["submitter"] != "member" || types["title"] != "input" {
		t.Fatalf("formFieldTypesFromSpecs = %+v", types)
	}
	entityTypes := formFieldTypesFromEntity([]model.EntityField{
		{Field: "start_date", Type: "date", Status: model.FieldStatusEnabled},
		{Field: "files", Type: "attachment", Status: model.FieldStatusEnabled},
		{Field: "old", Type: "input", Status: model.FieldStatusDisabled},
	})
	if entityTypes["start_date"] != "date" || entityTypes["files"] != "attachment" {
		t.Fatalf("formFieldTypesFromEntity = %+v", entityTypes)
	}
	if _, exists := entityTypes["old"]; exists {
		t.Fatal("disabled field should not be in type map")
	}
}

func TestFormJSONFromEntityPreservesDesignComponent(t *testing.T) {
	ed := &entity.EntityDetail{
		Fields: []model.EntityField{
			{
				Field: "picture_choice", Type: "radio", Label: "图片单选", Status: model.FieldStatusEnabled,
				PropsJSON: map[string]any{"formFieldType": "imageRadio"},
			},
			{
				Field: "score", Type: "number", Label: "评分", Status: model.FieldStatusEnabled,
				PropsJSON: map[string]any{"formFieldType": "rate", "rateMax": float64(5)},
			},
			{
				Field: "signed_file", Type: "attachment", Label: "手写签名", Status: model.FieldStatusEnabled,
				PropsJSON: map[string]any{"formFieldType": "signature"},
			},
			{
				Field: "period", Type: "datetimerange", Label: "日期范围", Status: model.FieldStatusEnabled,
			},
		},
	}
	form := formJSONFromEntity(ed)
	rules, _ := asSlice(form["rule"])
	byField := make(map[string]map[string]any, len(rules))
	for _, item := range rules {
		rule, _ := asMap(item)
		byField[rule["field"].(string)] = rule
	}
	expected := map[string]string{
		"picture_choice": "imageRadio",
		"score":          "rate",
		"signed_file":    "signature",
		"period":         "datetimerange",
	}
	for field, want := range expected {
		props, _ := asMap(byField[field]["props"])
		if props["formFieldType"] != want {
			t.Fatalf("%s props = %+v, want formFieldType=%s", field, props, want)
		}
	}
	if byField["period"]["type"] != "datePicker" {
		t.Fatalf("period rule = %+v", byField["period"])
	}
}

func TestCollectSubformChildrenAsLayoutOnly(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{
				"field": "items", "type": "subform", "title": "明细",
				"props": map[string]any{"related_entity_id": float64(12)},
				"children": []any{
					map[string]any{"field": "item_name", "type": "input", "title": "名称"},
				},
			},
		},
	}
	specs, _, err := buildFormFieldSpecs(nil, form)
	if err != nil {
		t.Fatalf("buildFormFieldSpecs error = %v", err)
	}
	byField := make(map[string]FormFieldSpec, len(specs))
	for _, spec := range specs {
		byField[spec.Field] = spec
	}
	items, ok := byField["items"]
	if !ok || items.EntityType != "masterDetail" || !items.Sync || items.DesignType != "subform" {
		t.Fatalf("subform spec = %+v", byField["items"])
	}
	child, ok := byField["item_name"]
	if !ok {
		t.Fatal("subform child should remain available as layout metadata")
	}
	if child.Sync {
		t.Fatalf("subform child must not sync to parent entity: %+v", child)
	}
}

func TestCollectFormFieldsFormatsAndDefaultSources(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{
				"field": "email", "type": "email", "title": "邮箱",
				"validate": []any{map[string]any{"required": true, "message": "请填写邮箱"}},
				"props":    map[string]any{"defaultValueSource": "自定义", "customDefaultValue": "a@b.com"},
			},
			map[string]any{
				"field": "mobile", "type": "phone", "title": "手机号",
				"validate": []any{map[string]any{"format": "phone"}},
			},
			map[string]any{"field": "telephone", "type": "telephone", "title": "电话"},
			map[string]any{"field": "dept", "type": "department", "title": "部门", "props": map[string]any{"defaultValueSource": "填单人部门"}},
			map[string]any{"field": "day", "type": "date", "title": "日期", "props": map[string]any{"defaultValueSource": "填写当天"}},
			map[string]any{"field": "prev", "type": "date", "title": "前一天", "props": map[string]any{"defaultValueSource": "填写前一天"}},
			map[string]any{"field": "next", "type": "date", "title": "后一天", "props": map[string]any{"defaultValueSource": "填写后一天"}},
			map[string]any{"field": "at", "type": "time", "title": "时间", "props": map[string]any{"defaultValueSource": "当天时间"}},
			map[string]any{"field": "moment", "type": "datetime", "title": "时刻", "props": map[string]any{"defaultValueSource": "提单时间"}},
			map[string]any{"field": "rule_value", "type": "input", "title": "规则值", "value": "from-rule"},
			map[string]any{"field": "none_value", "type": "input", "title": "无", "props": map[string]any{"defaultValueSource": "无", "default_value": "stale"}},
		},
	}
	specs, _, err := collectFormFields(form)
	if err != nil {
		t.Fatalf("collectFormFields error = %v", err)
	}
	byField := make(map[string]FormFieldSpec, len(specs))
	for _, spec := range specs {
		byField[spec.Field] = spec
	}

	if byField["email"].Validate["format"] != "email" || byField["email"].Validate["required"] != true ||
		byField["email"].Validate["custom_tip_text"] != "请填写邮箱" {
		t.Fatalf("email validate = %+v", byField["email"].Validate)
	}
	if byField["mobile"].Validate["format"] != "phone" || byField["telephone"].Validate["format"] != "phone" {
		t.Fatalf("phone validate = mobile:%+v telephone:%+v", byField["mobile"].Validate, byField["telephone"].Validate)
	}
	wantSources := map[string]string{
		"email":      entity.DefaultSourceFixed,
		"dept":       entity.DefaultSourceFillerDept,
		"day":        entity.DefaultSourceDate,
		"prev":       entity.DefaultSourceDatePrev,
		"next":       entity.DefaultSourceDateNext,
		"at":         entity.DefaultSourceTime,
		"moment":     entity.DefaultSourceDatetime,
		"rule_value": entity.DefaultSourceFixed,
		"none_value": "",
	}
	for field, want := range wantSources {
		if got := byField[field].DefaultSource; got != want {
			t.Fatalf("field %s DefaultSource = %q, want %q", field, got, want)
		}
	}
	if byField["email"].Props["default_value"] != "a@b.com" ||
		byField["email"].Props["customDefaultValue"] != "a@b.com" {
		t.Fatalf("email fixed default props = %+v", byField["email"].Props)
	}
	if byField["rule_value"].Props["default_value"] != "from-rule" {
		t.Fatalf("rule.value fallback props = %+v", byField["rule_value"].Props)
	}

	syncSpecs := entitySyncSpecs(specs)
	syncByField := make(map[string]entity.FieldSyncSpec, len(syncSpecs))
	for _, spec := range syncSpecs {
		syncByField[spec.Field] = spec
	}
	if syncByField["dept"].DefaultSource != entity.DefaultSourceFillerDept {
		t.Fatalf("dept sync DefaultSource = %q", syncByField["dept"].DefaultSource)
	}
	if syncByField["email"].ValidateJSON["format"] != "email" {
		t.Fatalf("email sync validate = %+v", syncByField["email"].ValidateJSON)
	}
	if syncByField["moment"].DefaultSource != entity.DefaultSourceDatetime {
		t.Fatalf("moment sync DefaultSource = %q", syncByField["moment"].DefaultSource)
	}
}

func TestCollectFormFieldsRejectsInvalidDefaultSource(t *testing.T) {
	form := map[string]any{
		"rule": []any{
			map[string]any{
				"field": "name", "type": "input", "title": "姓名",
				"props": map[string]any{"defaultValueSource": "not-supported"},
			},
		},
	}
	if _, _, err := collectFormFields(form); !errors.Is(err, ErrFormJSONInvalid) {
		t.Fatalf("error = %v, want ErrFormJSONInvalid", err)
	}
}

func TestFormJSONFromEntityRestoresFixedDefault(t *testing.T) {
	ed := &entity.EntityDetail{
		Fields: []model.EntityField{
			{
				Field: "dept", Label: "部门", Type: "department", Status: model.FieldStatusEnabled,
				DefaultSource: entity.DefaultSourceFillerDept,
			},
			{
				Field: "name", Label: "名称", Type: "input", Status: model.FieldStatusEnabled,
				DefaultSource: entity.DefaultSourceFixed,
				PropsJSON:     map[string]any{"customDefaultValue": "默认名称"},
			},
		},
	}
	form := formJSONFromEntity(ed)
	rules, _ := asSlice(form["rule"])
	byField := make(map[string]map[string]any, len(rules))
	for _, item := range rules {
		m, _ := asMap(item)
		byField[m["field"].(string)] = m
	}
	deptProps, _ := asMap(byField["dept"]["props"])
	if deptProps["defaultValueSource"] != entity.DefaultSourceFillerDept {
		t.Fatalf("dept defaultValueSource = %#v", deptProps["defaultValueSource"])
	}
	nameProps, _ := asMap(byField["name"]["props"])
	if nameProps["defaultValueSource"] != entity.DefaultSourceFixed ||
		nameProps["customDefaultValue"] != "默认名称" || byField["name"]["value"] != "默认名称" {
		t.Fatalf("fixed name rule = %+v", byField["name"])
	}
}
