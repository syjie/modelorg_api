package entity

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

func formulaMetadata(t *testing.T, config formula.Config) map[string]any {
	t.Helper()
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal formula config: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("unmarshal formula metadata: %v", err)
	}
	return result
}

func numberField(code, label string, scale int, config *formula.Config) model.EntityField {
	field := model.EntityField{
		ID: int64(len(code) + len(label) + scale + 1), EntityID: 1,
		Field: code, Type: "number", Label: label, Status: model.FieldStatusEnabled,
		PropsJSON: map[string]any{"precision": 16, "scale": scale},
	}
	if config != nil {
		data, _ := json.Marshal(config)
		_ = json.Unmarshal(data, &field.FormulaJSON)
	}
	return field
}

func TestValidateEntityFormulaSetOrdersAndDetectsConflicts(t *testing.T) {
	totalFormula := &formula.Config{
		Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
	}
	taxFormula := &formula.Config{
		Expression: "total * 0.1", ResultType: "number", Scale: formula.Int(2),
	}
	fields := []model.EntityField{
		numberField("price", "单价", 2, nil),
		numberField("qty", "数量", 0, nil),
		numberField("total", "合计", 2, totalFormula),
		numberField("tax", "税额", 2, taxFormula),
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	if issues := ValidateEntityFormulaSet(detail, nil); len(issues) != 0 {
		t.Fatalf("valid formula set issues = %+v", issues)
	}
	ruleList := []rules.Rule{{
		ID: "r1", Name: "覆盖合计", Enabled: true, Priority: 1, Trigger: rules.TriggerSubmit,
		When: rules.Condition{Field: "qty", Op: "gt", Value: 10},
		Then: []rules.Action{{Target: "total", Action: rules.ActionSet, Value: 0}},
	}}
	issues := ValidateEntityFormulaSet(detail, ruleList)
	found := false
	for _, issue := range issues {
		if issue.Rule == "rule.computed_field_write" && issue.Field == "total" {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want rule.computed_field_write for total", issues)
	}
}

func TestFormulaTypesRejectSerialTargetAndNormalizeIdentifierSources(t *testing.T) {
	serial := model.EntityField{
		ID: 1, EntityID: 1, Field: "serial_no", Type: "serial",
		Label: "流水号", Status: model.FieldStatusEnabled,
	}
	config := formula.Config{Expression: "1", ResultType: "string"}
	data, _ := json.Marshal(config)
	_ = json.Unmarshal(data, &serial.FormulaJSON)
	issues := ValidateFieldFormula(&serial, []model.EntityField{serial})
	if len(issues) != 1 || issues[0].Code != "formula.target_type_unsupported" {
		t.Fatalf("serial target issues = %+v", issues)
	}
	for _, fieldType := range []string{"lookup", "member", "department"} {
		field := model.EntityField{
			Field: fieldType + "_value", Type: fieldType, Status: model.FieldStatusEnabled,
		}
		if got := formulaFieldTypesForValidation([]model.EntityField{field}, false)[field.Field]; got != "number" {
			t.Errorf("%s formula source type = %q, want number", fieldType, got)
		}
	}
}

func TestValidateEntityFormulaSetDetectsFormulaAndRuleCycle(t *testing.T) {
	fields := []model.EntityField{
		numberField("price", "单价", 2, nil),
		numberField("qty", "数量", 0, nil),
		numberField("total", "合计", 2, &formula.Config{
			Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
		}),
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	ruleList := []rules.Rule{{
		ID: "r1", Name: "按合计调价", Enabled: true, Priority: 1, Trigger: rules.TriggerSubmit,
		When: rules.Condition{Field: "total", Op: "gt", Value: 100},
		Then: []rules.Action{{Target: "price", Action: rules.ActionSet, Value: 1}},
	}}
	issues := ValidateEntityFormulaSet(detail, ruleList)
	foundCycle := false
	for _, issue := range issues {
		if issue.Rule == "formula.dependency_cycle" {
			foundCycle = true
			if !strings.Contains(issue.Message, "total") || !strings.Contains(issue.Message, "price") {
				t.Fatalf("cycle message = %q, want total and price", issue.Message)
			}
		}
	}
	if !foundCycle {
		t.Fatalf("issues = %+v, want formula.dependency_cycle", issues)
	}
	pureCycle := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			numberField("a", "A", 2, &formula.Config{
				Expression: "b + 1", ResultType: "number", Scale: formula.Int(2),
			}),
			numberField("b", "B", 2, &formula.Config{
				Expression: "a + 1", ResultType: "number", Scale: formula.Int(2),
			}),
		},
	}
	cycleIssues := ValidateEntityFormulaSet(pureCycle, nil)
	if len(cycleIssues) == 0 || cycleIssues[0].Rule != "formula.dependency_cycle" {
		t.Fatalf("pure formula cycle issues = %+v", cycleIssues)
	}
}

func TestValidateEntityFormulaSetTreatsThenAndElseOfOneRuleAsOneWriter(t *testing.T) {
	fields := []model.EntityField{
		numberField("price", "单价", 2, nil),
		numberField("discount", "折扣", 2, nil),
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	ruleList := []rules.Rule{{
		ID: "branch_discount", Name: "分支折扣", Enabled: true, Priority: 1,
		Trigger: rules.TriggerSubmit,
		When:    rules.Condition{Field: "price", Op: "gt", Value: 100},
		Then: []rules.Action{{
			Target: "discount", Action: rules.ActionSet, Value: 0.9,
		}},
		Else: []rules.Action{{
			Target: "discount", Action: rules.ActionSet, Value: 1,
		}},
	}}
	for _, issue := range ValidateEntityFormulaSet(detail, ruleList) {
		if issue.Rule == "rule.multiple_writers" && issue.Field == "discount" {
			t.Fatalf("same rule then/else reported as multiple writers: %+v", issue)
		}
	}
}

func TestValidateEntityFormulaSetDetectsRelationWriterConflict(t *testing.T) {
	fields := []model.EntityField{
		{
			ID: 1, EntityID: 1, Field: "customer", Type: "lookup",
			Label: "客户", Status: model.FieldStatusEnabled,
		},
		numberField("discount", "折扣", 2, nil),
	}
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: fields,
		Relations: []model.EntityRelation{{
			ID: 7, FieldID: 1, Type: "lookup",
			WritebackJSON: map[string]any{
				"discount": map[string]any{
					"source_field": "customer_discount",
					"overwrite":    true,
				},
			},
		}},
	}
	ruleList := []rules.Rule{{
		ID: "auto_discount", Name: "自动折扣", Enabled: true, Priority: 1,
		Trigger: rules.TriggerSubmit,
		When:    rules.Condition{Field: "customer", Op: "not_empty"},
		Then: []rules.Action{{
			Target: "discount", Action: rules.ActionSet, Value: 0.9,
		}},
	}}
	issues := ValidateEntityFormulaSet(detail, ruleList)
	found := false
	for _, issue := range issues {
		if issue.Rule == "rule.multiple_writers" && issue.Field == "discount" &&
			strings.Contains(issue.Message, "relation:7") &&
			strings.Contains(issue.Message, "auto_discount") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want relation/rule multiple writer conflict", issues)
	}
}

func TestFieldFormulaCandidateRejectsLookupWritebackToComputedField(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			numberField("discount", "折扣", 2, &formula.Config{
				Expression: "1", ResultType: "number", Scale: formula.Int(2),
			}),
		},
	}
	candidate := model.EntityField{
		EntityID: 1, Field: "customer", Type: "lookup",
		Label: "客户", Status: model.FieldStatusEnabled,
	}
	candidateRelation := &model.EntityRelation{
		EntityID: 1, Type: "lookup", TargetEntityID: 2,
		WritebackJSON: map[string]any{
			"discount": map[string]any{
				"source_field": "customer_discount",
				"overwrite":    true,
			},
		},
	}
	merged := entityDetailWithFieldCandidate(detail, candidate, candidateRelation)
	found := false
	for _, issue := range ValidateEntityFormulaSet(merged, nil) {
		if issue.Rule == "relation.writeback_computed_field" && issue.Field == "discount" {
			found = true
		}
	}
	if !found {
		t.Fatalf("候选 lookup 回写计算字段未被阻断：%+v", ValidateEntityFormulaSet(merged, nil))
	}
}

func TestFieldFormulaCandidateRejectsWritebackToDisabledField(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{{
			ID: 7, EntityID: 1, Field: "discount", Type: "number",
			Label: "折扣", Status: model.FieldStatusDisabled,
		}},
	}
	candidate := model.EntityField{
		EntityID: 1, Field: "customer", Type: "lookup",
		Label: "客户", Status: model.FieldStatusEnabled,
	}
	candidateRelation := &model.EntityRelation{
		EntityID: 1, Type: "lookup", TargetEntityID: 2,
		WritebackJSON: map[string]any{
			"discount": map[string]any{
				"source_field": "customer_discount",
			},
		},
	}
	merged := entityDetailWithFieldCandidate(
		detail, candidate, candidateRelation,
	)
	found := false
	for _, issue := range ValidateEntityDependencySet(merged, nil, nil) {
		if issue.Rule == "relation.writeback_target_disabled" &&
			issue.Field == "discount" {
			found = true
		}
	}
	if !found {
		t.Fatalf(
			"回写已停用目标字段未被阻断：%+v",
			ValidateEntityDependencySet(merged, nil, nil),
		)
	}
}

func TestFieldFormulaCandidateRejectsComputedFieldTargetedByExistingWriteback(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{{
			ID: 1, EntityID: 1, Field: "customer", Type: "lookup",
			Label: "客户", Status: model.FieldStatusEnabled,
		}},
		Relations: []model.EntityRelation{{
			ID: 7, EntityID: 1, FieldID: 1, Type: "lookup",
			WritebackJSON: map[string]any{
				"total": map[string]any{
					"source_field": "customer_total",
					"overwrite":    true,
				},
			},
		}},
	}
	candidate := numberField("total", "合计", 2, &formula.Config{
		Expression: "1", ResultType: "number", Scale: formula.Int(2),
	})
	merged := entityDetailWithFieldCandidate(detail, candidate, nil)
	found := false
	for _, issue := range ValidateEntityFormulaSet(merged, nil) {
		if issue.Rule == "relation.writeback_computed_field" && issue.Field == "total" {
			found = true
		}
	}
	if !found {
		t.Fatalf("候选计算字段命中已有回写未被阻断：%+v", ValidateEntityFormulaSet(merged, nil))
	}
}

func TestFieldFormulaCandidateLinksZeroIDRelationToCandidateField(t *testing.T) {
	detail := &EntityDetail{
		Entity: &model.Entity{ID: 1},
		Fields: []model.EntityField{
			numberField("discount", "折扣", 2, nil),
		},
	}
	candidate := model.EntityField{
		EntityID: 1, Field: "customer", Type: "lookup",
		Label: "客户", Status: model.FieldStatusEnabled,
	}
	candidateRelation := &model.EntityRelation{
		EntityID: 1, Type: "lookup", TargetEntityID: 2,
		WritebackJSON: map[string]any{
			"discount": map[string]any{
				"source_field": "customer_discount",
				"overwrite":    true,
			},
		},
	}
	merged := entityDetailWithFieldCandidate(
		detail, candidate, candidateRelation,
	)
	ruleList := []rules.Rule{{
		ID: "customer_by_discount", Enabled: true, Priority: 1,
		When: rules.Condition{Field: "discount", Op: "gt", Value: 0},
		Then: []rules.Action{{
			Target: "customer", Action: rules.ActionSet, Value: 1,
		}},
	}}
	found := false
	for _, issue := range ValidateEntityDependencySet(
		merged, ruleList, nil,
	) {
		if issue.Rule == "formula.dependency_cycle" &&
			strings.Contains(issue.Message, "customer") &&
			strings.Contains(issue.Message, "discount") {
			found = true
		}
	}
	if !found {
		t.Fatalf(
			"零 ID 候选关系未形成字段依赖边：%+v",
			ValidateEntityDependencySet(merged, ruleList, nil),
		)
	}
}

func TestFormulaFlowWriterIDsAreDeduplicatedAndStable(t *testing.T) {
	ids := formulaFlowWriterIDs("total", map[string][]string{
		"total": {
			"form_rule:2:set_total",
			"form_formula:1:total",
			"form_rule:2:set_total",
		},
	})
	if len(ids) != 2 ||
		ids[0] != "form_formula:1:total" ||
		ids[1] != "form_rule:2:set_total" {
		t.Fatalf("flow writer ids = %#v", ids)
	}
}

func TestApplyEntityFormulasUsesDependencyOrderAndNullPolicy(t *testing.T) {
	fields := []model.EntityField{
		numberField("price", "单价", 2, nil),
		numberField("qty", "数量", 0, nil),
		numberField("total", "合计", 2, &formula.Config{
			Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
		}),
		numberField("tax", "税额", 2, &formula.Config{
			Expression: "total * 0.1", ResultType: "number", Scale: formula.Int(2),
		}),
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	values, err := applyEntityFormulas(detail, map[string]any{"price": 12.5, "qty": 3}, 1, 2, now)
	if err != nil {
		t.Fatalf("applyEntityFormulas error = %v", err)
	}
	if values["total"] != "37.5" {
		t.Fatalf("total = %v, want 37.5", values["total"])
	}
	if values["tax"] != "3.75" {
		t.Fatalf("tax = %v, want 3.75", values["tax"])
	}
	nullValues, err := applyEntityFormulas(
		detail, map[string]any{"price": nil, "qty": 3}, 1, 2, now,
	)
	if err != nil {
		t.Fatalf("null applyEntityFormulas error = %v", err)
	}
	if nullValues["total"] != nil || nullValues["tax"] != nil {
		t.Fatalf("null propagation total=%v tax=%v", nullValues["total"], nullValues["tax"])
	}
}

func TestApplyEntityFormulasKeepsSystemVariablesUnderFieldPolicy(t *testing.T) {
	fields := []model.EntityField{
		numberField("user_total", "用户合计", 0, &formula.Config{
			Expression: "current_user_id + current_dept_id", ResultType: "number",
		}),
		{
			Field: "today_text", Type: "input", Label: "今天", Status: model.FieldStatusEnabled,
			FormulaJSON: map[string]any{
				"expression": "today", "result_type": "string",
			},
		},
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	policy := &RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"user_total": FieldAccessRead,
			"today_text": FieldAccessRead,
		},
	}
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	values, err := applyEntityFormulasWithVariables(
		detail,
		map[string]any{},
		11,
		7,
		now,
		map[string]any{
			"current_user_id": int64(11),
			"current_dept_id": int64(7),
			"today":           now.Format("2006-01-02"),
		},
		policy,
	)
	if err != nil {
		t.Fatalf("applyEntityFormulasWithVariables error = %v", err)
	}
	if values["user_total"] != "18" {
		t.Fatalf("user_total formula = %v, want 18", values["user_total"])
	}
	if values["today_text"] != "2026-03-01" {
		t.Fatalf("today formula = %v, want 2026-03-01", values["today_text"])
	}
}

func TestApplyEntityFormulasComputesHiddenDependenciesAndTargets(t *testing.T) {
	fields := []model.EntityField{
		numberField("price", "单价", 2, nil),
		numberField("qty", "数量", 0, nil),
		numberField("total", "合计", 2, &formula.Config{
			Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
		}),
	}
	detail := &EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields}
	policy := &RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"price": FieldAccessHidden,
			"qty":   FieldAccessEdit,
			"total": FieldAccessHidden,
		},
	}
	values, err := applyEntityFormulasWithVariables(
		detail,
		map[string]any{"price": "12.5", "qty": "3"},
		11, 7, time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC),
		map[string]any{"current_user_id": 11, "current_dept_id": 7},
		policy,
	)
	if err != nil {
		t.Fatalf("applyEntityFormulasWithVariables error = %v", err)
	}
	if values["total"] != "37.5" {
		t.Fatalf("hidden formula total = %v, want 37.5", values["total"])
	}
}

func TestRejectComputedFieldPatch(t *testing.T) {
	fields := []model.EntityField{
		numberField("total", "合计", 2, &formula.Config{
			Expression: "1 + 1", ResultType: "number", Scale: formula.Int(2),
		}),
	}
	err := rejectComputedFieldPatch(fields, map[string]any{"total": 3})
	if !errors.Is(err, ErrComputedFieldReadonly) {
		t.Fatalf("error = %v, want ErrComputedFieldReadonly", err)
	}
	if err := rejectComputedFieldPatch(fields, map[string]any{"other": 1}); err != nil {
		t.Fatalf("unrelated patch error = %v", err)
	}
}

func TestRejectGeneratedFieldPatch(t *testing.T) {
	fields := []model.EntityField{
		{
			Field: "serial_no", Label: "流水号", Type: "input",
			Status:    model.FieldStatusEnabled,
			PropsJSON: map[string]any{"formFieldType": "serial"},
		},
		{
			Field: "stat_total", Label: "统计值", Type: "number",
			Status:    model.FieldStatusEnabled,
			PropsJSON: map[string]any{"formFieldType": "stat"},
		},
		{
			Field: "calculated", Label: "计算式", Type: "number",
			Status:    model.FieldStatusEnabled,
			PropsJSON: map[string]any{"formFieldType": "calculate"},
		},
	}
	for _, field := range fields {
		if IsRuleWritableField(field) {
			t.Fatalf("%s should not be writable by rules", field.Field)
		}
		if err := rejectComputedFieldPatch(
			fields, map[string]any{field.Field: "forged"},
		); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("%s patch error = %v, want ErrValidateFailed", field.Field, err)
		}
		for _, empty := range []any{"", nil} {
			if err := rejectComputedFieldPatch(
				fields, map[string]any{field.Field: empty},
			); !errors.Is(err, ErrValidateFailed) {
				t.Fatalf("%s empty patch %#v error = %v", field.Field, empty, err)
			}
		}
	}
}

func TestLookupWritebackObjectMapping(t *testing.T) {
	source, overwrite, ok := lookupWritebackMapping(map[string]any{
		"source_field": "source_amount",
		"overwrite":    true,
	})
	if !ok || source != "source_amount" || !overwrite {
		t.Fatalf("mapping = (%q, %v, %v)", source, overwrite, ok)
	}
	source, overwrite, ok = lookupWritebackMapping("source_name")
	if !ok || source != "source_name" || overwrite {
		t.Fatalf("legacy mapping = (%q, %v, %v)", source, overwrite, ok)
	}
}

func TestUniqueRuleInputAndIndexSQL(t *testing.T) {
	input, err := normalizeUniqueRuleInput(UniqueRuleInput{
		RuleKey: "order_no", Name: "订单号唯一", Fields: []string{" order_no ", "tenant"},
		IgnoreEmpty: true, IgnoreCase: true, Enabled: true,
	})
	if err != nil {
		t.Fatalf("normalize error = %v", err)
	}
	if input.RuleKey != "order_no" || len(input.Fields) != 2 || input.Fields[0] != "order_no" {
		t.Fatalf("normalized = %+v", input)
	}
	if _, err := normalizeUniqueRuleInput(UniqueRuleInput{
		RuleKey: "Bad Key", Name: "x", Fields: []string{"a"},
	}); err == nil {
		t.Fatal("invalid rule key was accepted")
	}
	if _, err := normalizeUniqueRuleInput(UniqueRuleInput{
		RuleKey: "dup", Name: "x", Fields: []string{"a", "a"},
	}); err == nil {
		t.Fatal("duplicate fields were accepted")
	}
	fields := []model.EntityField{
		{ID: 1, EntityID: 1, Field: "order_no", Type: "input", Label: "订单号", Status: 1},
		{ID: 2, EntityID: 1, Field: "customer_id", Type: "lookup", Label: "客户", Status: 1},
	}
	items, err := uniqueRuleFields(fields, []string{"order_no", "customer_id"})
	if err != nil {
		t.Fatalf("uniqueRuleFields error = %v", err)
	}
	if items[1].column != "customer_id_id" {
		t.Fatalf("lookup column = %s, want customer_id_id", items[1].column)
	}
	entity := &model.Entity{ID: 7, APIName: "sales_order"}
	sql := uniqueIndexSQL(entity, input, items)
	for _, needle := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS "uk_ent_7_order_no"`,
		`LOWER(COALESCE("order_no"::text, ''))`,
		`COALESCE("customer_id_id"::text, '')`,
		`"is_deleted" = 0`,
		`"order_no" <> ''`,
		`"customer_id_id" <> 0`,
	} {
		if !strings.Contains(sql, needle) {
			t.Fatalf("index SQL = %s, missing %q", sql, needle)
		}
	}
	multiple := []model.EntityField{{
		ID: 3, EntityID: 1, Field: "tags", Type: "checkbox", Label: "标签", Status: 1,
		PropsJSON: map[string]any{"multiple": true},
	}}
	if _, err := uniqueRuleFields(multiple, []string{"tags"}); err == nil {
		t.Fatal("multi-value field was accepted in unique rule")
	}
}

func TestUniqueRuleEmptyAndCaseSemantics(t *testing.T) {
	fields := []model.EntityField{
		{ID: 1, EntityID: 1, Field: "code", Type: "input", Label: "编码", Status: 1},
		{ID: 2, EntityID: 1, Field: "owner_id", Type: "lookup", Label: "负责人", Status: 1},
		{ID: 3, EntityID: 1, Field: "dept_id", Type: "department", Label: "部门", Status: 1},
		{ID: 4, EntityID: 1, Field: "owner_member", Type: "member", Label: "成员", Status: 1},
	}
	items, err := uniqueRuleFields(
		fields,
		[]string{"code", "owner_id", "dept_id", "owner_member"},
	)
	if err != nil {
		t.Fatalf("uniqueRuleFields error = %v", err)
	}

	ignoreEmpty := UniqueRuleInput{
		RuleKey: "unique_code", Name: "编码唯一", Fields: []string{"code"},
		IgnoreEmpty: true, IgnoreCase: true, IncludeDeleted: false,
	}
	sql := uniqueIndexSQL(&model.Entity{ID: 7, APIName: "orders"}, ignoreEmpty, items[:1])
	if !strings.Contains(sql, `WHERE "is_deleted" = 0 AND "code" IS NOT NULL AND "code" <> ''`) {
		t.Fatalf("ignore-empty predicate = %s", sql)
	}
	if !strings.Contains(sql, `LOWER(COALESCE("code"::text, ''))`) ||
		strings.Contains(sql, `("code" IS NULL OR "code" = '')`) {
		t.Fatalf("ignore-empty expression = %s", sql)
	}

	includeEmpty := ignoreEmpty
	includeEmpty.RuleKey = "full_code"
	includeEmpty.IgnoreEmpty = false
	includeEmpty.IncludeDeleted = true
	sql = uniqueIndexSQL(&model.Entity{ID: 7, APIName: "orders"}, includeEmpty, items[:1])
	if !strings.Contains(sql, `("code" IS NULL OR "code" = ''), LOWER(COALESCE("code"::text, ''))`) {
		t.Fatalf("not-ignore-empty expression = %s", sql)
	}
	if !strings.Contains(sql, `WHERE TRUE`) || strings.Contains(sql, `"is_deleted" = 0`) {
		t.Fatalf("include-deleted predicate = %s", sql)
	}

	referenceItems := items[1:]
	referenceSQL := uniqueIndexSQL(
		&model.Entity{ID: 7, APIName: "orders"},
		UniqueRuleInput{
			RuleKey: "reference_ids", Name: "引用唯一", Fields: []string{
				"owner_id", "dept_id", "owner_member",
			},
			IgnoreEmpty: true, Enabled: true,
		},
		referenceItems,
	)
	for _, needle := range []string{
		`"owner_id_id" IS NOT NULL AND "owner_id_id" <> 0`,
		`"dept_id" IS NOT NULL AND "dept_id" <> 0`,
		`"owner_member" IS NOT NULL AND "owner_member" <> 0`,
	} {
		if !strings.Contains(referenceSQL, needle) {
			t.Fatalf("reference empty predicate = %s, missing %q", referenceSQL, needle)
		}
	}
}

func TestStampFormulaActivation(t *testing.T) {
	firstAt := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	nextAt := firstAt.Add(time.Hour)
	config := formula.Config{
		Expression: "price * qty", ResultType: "number", Scale: formula.Int(2),
	}
	initial := formulaMetadata(t, config)
	first := stampFormulaActivation(nil, initial, firstAt)
	if first["activated_at"] != "2026-03-01T08:00:00Z" {
		t.Fatalf("first activation = %v", first)
	}

	renamed := cloneMap(first)
	renamed["name"] = "仅修改名称"
	same := stampFormulaActivation(first, renamed, nextAt)
	if same["activated_at"] != first["activated_at"] {
		t.Fatalf("non-signature change reset activation: %v", same)
	}

	changed := cloneMap(first)
	changed["expression"] = "price * qty * 2"
	updated := stampFormulaActivation(first, changed, nextAt)
	if updated["activated_at"] != "2026-03-01T09:00:00Z" {
		t.Fatalf("expression change activation = %v", updated)
	}
	fractionalAt := time.Date(2026, 3, 1, 10, 0, 0, 950000000, time.UTC)
	changedAgain := cloneMap(changed)
	changedAgain["expression"] = "price * qty * 3"
	fractional := stampFormulaActivation(updated, changedAgain, fractionalAt)
	serialized, _ := fractional["activated_at"].(string)
	parsed, err := time.Parse(time.RFC3339Nano, serialized)
	if err != nil || !parsed.Equal(fractionalAt) {
		t.Fatalf("fractional activation = %q, parsed=%v, err=%v", serialized, parsed, err)
	}

	for _, empty := range []map[string]any{nil, {}, {"expression": "  "}} {
		if got := stampFormulaActivation(first, empty, nextAt); got != nil {
			t.Fatalf("removed formula activation = %v, want nil", got)
		}
	}
}

func TestMaintenanceTaskTypeMatchesComputedField(t *testing.T) {
	computed := numberField("total", "合计", 2, &formula.Config{
		Expression: "1 + 1", ResultType: "number",
	})
	plain := numberField("quantity", "数量", 0, nil)
	if err := validateMaintenanceTaskField(computed, "recalculate_formula"); err != nil {
		t.Fatalf("computed formula recalculation rejected: %v", err)
	}
	if err := validateMaintenanceTaskField(plain, "recalculate_formula"); !errors.Is(
		err, ErrValidateFailed,
	) {
		t.Fatalf("plain field recalculation error = %v", err)
	}
	if err := validateMaintenanceTaskField(computed, "fill_empty"); !errors.Is(
		err, ErrValidateFailed,
	) {
		t.Fatalf("computed direct fill error = %v", err)
	}
}
