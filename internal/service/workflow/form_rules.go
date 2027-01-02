package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

func formRulesFromDesign(form map[string]any) ([]rules.Rule, error) {
	if len(form) == 0 {
		return []rules.Rule{}, nil
	}
	designer, _ := asMap(form["designer"])
	if len(designer) == 0 {
		return []rules.Rule{}, nil
	}
	raw, exists := designer["rules"]
	if !exists || raw == nil {
		return []rules.Rule{}, nil
	}
	return rules.Decode(raw)
}

func formFormulasFromDesign(form map[string]any) ([]formula.Config, error) {
	if len(form) == 0 {
		return []formula.Config{}, nil
	}
	designer, _ := asMap(form["designer"])
	if len(designer) == 0 {
		return []formula.Config{}, nil
	}
	raw, exists := designer["formulas"]
	if !exists || raw == nil {
		return []formula.Config{}, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("表单公式元数据无法编码：%w", err)
	}
	var result []formula.Config
	if err := jsoncodec.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("表单公式元数据格式不正确：%w", err)
	}
	for index := range result {
		if strings.TrimSpace(result[index].Expression) == "" {
			return nil, fmt.Errorf("第 %d 条表单公式缺少表达式", index+1)
		}
		if result[index].FormulaVersion == 0 {
			result[index].FormulaVersion = formula.Version
		}
	}
	return result, nil
}

// formFormulaTargets distinguishes user-input fields from server-calculated targets.
func formFormulaTargets(form map[string]any) (map[string]bool, error) {
	configs, err := formFormulasFromDesign(form)
	if err != nil {
		return nil, err
	}
	targets := make(map[string]bool, len(configs))
	for _, config := range configs {
		targets[strings.TrimSpace(config.Target)] = true
	}
	return targets, nil
}

func formFieldFormulaType(spec FormFieldSpec) string {
	return entity.FormulaValueType(model.EntityField{Type: spec.EntityType})
}

// formFormulasValidationIssues 校验表单公式、实体公式单一写入者与依赖环路。
func formFormulasValidationIssues(
	form map[string]any,
	specs []FormFieldSpec,
	detail *entity.EntityDetail,
) []design.Issue {
	return formFormulasValidationIssuesWithDB(nil, form, specs, detail)
}

func formFormulasValidationIssuesWithDB(
	db *gorm.DB,
	form map[string]any,
	specs []FormFieldSpec,
	detail *entity.EntityDetail,
) []design.Issue {
	return formFormulasValidationIssuesForDefinition(
		db, 0, form, specs, detail,
	)
}

func formFormulasValidationIssuesForDefinition(
	db *gorm.DB,
	definitionID int64,
	form map[string]any,
	specs []FormFieldSpec,
	detail *entity.EntityDetail,
) []design.Issue {
	var entityRules []rules.Rule
	var relatedDefinitions []model.FlowDefinition
	var err error
	if detail != nil && detail.Entity != nil && db != nil {
		entityRules, err = entity.LoadEntityRulesForValidation(db, detail.Entity.ID)
		if err != nil {
			return []design.Issue{{
				Rule: "form.dependency_structure_invalid", Severity: design.SeverityError,
				Step: "form", Path: "form_json.designer.formulas", Message: err.Error(),
			}}
		}
		if definitionID > 0 {
			if err := db.Where(
				"entity_id = ? AND id <> ?",
				detail.Entity.ID,
				definitionID,
			).Order("id asc").Find(&relatedDefinitions).Error; err != nil {
				return []design.Issue{{
					Rule: "form.dependency_structure_invalid", Severity: design.SeverityError,
					Step: "form", Path: "form_json.designer.formulas", Message: err.Error(),
				}}
			}
		}
	}
	return formFormulasValidationIssuesWithContext(
		form, specs, detail, entityRules, relatedDefinitions...,
	)
}

func formFormulasValidationIssuesWithContext(
	form map[string]any,
	specs []FormFieldSpec,
	detail *entity.EntityDetail,
	entityRules []rules.Rule,
	relatedDefinitions ...model.FlowDefinition,
) []design.Issue {
	formulas, err := formFormulasFromDesign(form)
	if err != nil {
		return []design.Issue{{
			Rule: "form.formula_structure_invalid", Severity: design.SeverityError,
			Step: "form", Path: "form_json.designer.formulas", Message: err.Error(),
		}}
	}
	ruleList, ruleErr := formRulesFromDesign(form)
	if len(formulas) == 0 && len(entityRules) == 0 &&
		(ruleErr != nil || len(ruleList) == 0) {
		return nil
	}
	specByField := make(map[string]FormFieldSpec, len(specs))
	fieldTypes := make(map[string]string, len(specs))
	for _, spec := range specs {
		if spec.Field == "" {
			continue
		}
		specByField[spec.Field] = spec
		fieldTypes[spec.Field] = formFieldFormulaType(spec)
	}
	entityFields := make(map[string]model.EntityField)
	if detail != nil {
		for _, field := range detail.Fields {
			entityFields[field.Field] = field
		}
	}
	issues := make([]design.Issue, 0)
	edges := make(map[string][]string)
	writers := make(map[string][]string)
	relatedWriters := make(map[string]bool)
	addEdge := func(read, write string) {
		if read == "" || write == "" || read == write {
			return
		}
		for _, existing := range edges[read] {
			if existing == write {
				return
			}
		}
		edges[read] = append(edges[read], write)
	}
	addWriter := func(target, source string) {
		if target == "" || source == "" {
			return
		}
		for _, existing := range writers[target] {
			if existing == source {
				return
			}
		}
		writers[target] = append(writers[target], source)
	}
	if detail != nil {
		for _, relation := range detail.Relations {
			lookupField := ""
			for _, field := range detail.Fields {
				if field.ID == relation.FieldID && field.Status == model.FieldStatusEnabled {
					lookupField = field.Field
					break
				}
			}
			for target, rawSource := range relation.WritebackJSON {
				source, ok := formValidationWritebackSource(rawSource)
				if !ok {
					continue
				}
				addWriter(target, fmt.Sprintf("relation:%d", relation.ID))
				if lookupField != "" {
					addEdge(lookupField, target)
				}
				_ = source
			}
		}
		for _, field := range detail.Fields {
			if field.Status != model.FieldStatusEnabled || !entity.IsComputedField(field) {
				continue
			}
			config, ok, configErr := entity.FieldFormula(field)
			if configErr != nil || !ok {
				continue
			}
			addWriter(field.Field, "entity_formula:"+field.Field)
			for _, dependency := range config.Dependencies() {
				addEdge(dependency, field.Field)
			}
		}
	}
	for _, rule := range entityRules {
		if !rule.Enabled {
			continue
		}
		reads := make([]string, 0)
		collectConditionFields(rule.When, &reads)
		writes := make([]string, 0)
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.LookupField != "" {
				reads = append(reads, action.LookupField)
			}
			if action.Action != rules.ActionSet && action.Action != rules.ActionClear &&
				action.Action != rules.ActionFillLookup {
				continue
			}
			if action.Target == "" {
				continue
			}
			writes = append(writes, action.Target)
			addWriter(action.Target, "entity_rule:"+rule.ID)
		}
		for _, read := range reads {
			for _, write := range writes {
				addEdge(read, write)
			}
		}
	}
	for _, definition := range relatedDefinitions {
		prefix := fmt.Sprintf("flow:%d:", definition.ID)
		relatedFormulas, relatedFormulaErr := formFormulasFromDesign(
			map[string]any(definition.FormJSON),
		)
		if relatedFormulaErr != nil {
			issues = append(issues, design.Issue{
				Rule: "form.dependency_structure_invalid", Severity: design.SeverityError,
				Step: "form", Path: "form_json.designer.formulas",
				Message: fmt.Sprintf(
					"关联流程 %s 的表单公式元数据无效：%v",
					definition.Name,
					relatedFormulaErr,
				),
			})
		}
		for _, config := range relatedFormulas {
			target := strings.TrimSpace(config.Target)
			if target == "" {
				continue
			}
			writerID := prefix + "form_formula:" + target
			addWriter(target, writerID)
			relatedWriters[writerID] = true
			for _, dependency := range config.Dependencies() {
				addEdge(dependency, target)
			}
		}
		relatedRules, relatedRuleErr := formRulesFromDesign(
			map[string]any(definition.FormJSON),
		)
		if relatedRuleErr != nil {
			issues = append(issues, design.Issue{
				Rule: "form.dependency_structure_invalid", Severity: design.SeverityError,
				Step: "form", Path: "form_json.designer.rules",
				Message: fmt.Sprintf(
					"关联流程 %s 的表单联动元数据无效：%v",
					definition.Name,
					relatedRuleErr,
				),
			})
		}
		for index, rule := range relatedRules {
			if !rule.Enabled {
				continue
			}
			reads := make([]string, 0)
			collectConditionFields(rule.When, &reads)
			writes := make([]string, 0)
			ruleID := strings.TrimSpace(rule.ID)
			if ruleID == "" {
				ruleID = fmt.Sprintf("%d", index+1)
			}
			for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
				if action.LookupField != "" {
					reads = append(reads, action.LookupField)
				}
				if action.Action != rules.ActionSet && action.Action != rules.ActionClear &&
					action.Action != rules.ActionFillLookup {
					continue
				}
				if action.Target == "" {
					continue
				}
				writes = append(writes, action.Target)
				writerID := prefix + "form_rule:" + ruleID
				addWriter(action.Target, writerID)
				relatedWriters[writerID] = true
			}
			for _, read := range reads {
				for _, write := range writes {
					addEdge(read, write)
				}
			}
		}
	}
	targets := make(map[string]struct{}, len(formulas))
	for index, config := range formulas {
		path := fmt.Sprintf("form_json.designer.formulas[%d]", index)
		target := strings.TrimSpace(config.Target)
		if target == "" {
			issues = append(issues, design.Issue{
				Rule: "form.formula_target_missing", Severity: design.SeverityError,
				Step: "form", Path: path + ".target", Message: "表单公式缺少目标字段",
			})
			continue
		}
		if _, exists := targets[target]; exists {
			issues = append(issues, design.Issue{
				Rule: "form.formula_duplicate_target", Severity: design.SeverityError,
				Step: "form", Field: target, Path: path + ".target",
				Message: fmt.Sprintf("目标字段 %s 配置了多条表单公式", target),
			})
		}
		targets[target] = struct{}{}
		spec, exists := specByField[target]
		if !exists {
			issues = append(issues, design.Issue{
				Rule: "form.formula_target_missing", Severity: design.SeverityError,
				Step: "form", Field: target, Path: path + ".target",
				Message: fmt.Sprintf("表单公式目标字段 %s 不存在", target),
			})
			continue
		}
		if detailField, exists := entityFields[target]; exists && entity.IsComputedField(detailField) {
			issues = append(issues, design.Issue{
				Rule: "form.formula_conflicts_entity", Severity: design.SeverityError,
				Step: "form", Field: target, Path: path + ".target",
				Message: fmt.Sprintf(
					"字段 %s 已由实体计算公式写入，表单只能调整显示格式，不能重复配置公式",
					target,
				),
			})
		}
		addWriter(target, "form_formula:"+target)
		expectedType := formFieldFormulaType(spec)
		if config.ResultType == "" {
			config.ResultType = expectedType
			formulas[index] = config
		}
		if config.ResultType != expectedType {
			issues = append(issues, design.Issue{
				Rule: "form.formula_result_type", Severity: design.SeverityError,
				Step: "form", Field: target, Path: path + ".result_type",
				Message: fmt.Sprintf("表单公式结果类型 %s 与字段类型 %s 不兼容", config.ResultType, expectedType),
			})
		}
		for _, formulaIssue := range formula.ValidateConfig(config, fieldTypes) {
			issues = append(issues, design.Issue{
				Rule: formulaIssue.Code, Severity: design.SeverityError,
				Step: "form", Field: target, Path: path + ".expression",
				Message: formulaIssue.Message,
			})
		}
		for _, dependency := range config.Dependencies() {
			if dependency == target {
				issues = append(issues, design.Issue{
					Rule: "form.formula_self_reference", Severity: design.SeverityError,
					Step: "form", Field: target, Path: path + ".expression",
					Message: "表单公式不能引用目标字段自身",
				})
				continue
			}
			if _, exists := specByField[dependency]; exists {
				addEdge(dependency, target)
			}
		}
	}
	if ruleErr == nil {
		for ruleIndex, rule := range ruleList {
			if !rule.Enabled {
				continue
			}
			reads := make([]string, 0)
			collectConditionFields(rule.When, &reads)
			writes := make([]string, 0)
			for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
				if action.Action == rules.ActionSet || action.Action == rules.ActionClear ||
					action.Action == rules.ActionFillLookup {
					writes = append(writes, action.Target)
					addWriter(action.Target, fmt.Sprintf("form_rule:%d:%s", ruleIndex, rule.ID))
				}
				if action.LookupField != "" {
					reads = append(reads, action.LookupField)
				}
			}
			for _, read := range reads {
				for _, write := range writes {
					addEdge(read, write)
				}
			}
		}
	}
	targetNames := make([]string, 0, len(writers))
	for target := range writers {
		targetNames = append(targetNames, target)
	}
	sort.Strings(targetNames)
	for _, target := range targetNames {
		ids := writers[target]
		if len(ids) <= 1 {
			continue
		}
		hasLocalWriter := false
		for _, id := range ids {
			if !relatedWriters[id] {
				hasLocalWriter = true
				break
			}
		}
		if !hasLocalWriter {
			continue
		}
		sort.Strings(ids)
		issues = append(issues, design.Issue{
			Rule: "form.multiple_writers", Severity: design.SeverityError,
			Step: "form", Field: target,
			Path:    "form_json.designer.formulas",
			Message: fmt.Sprintf("字段 %s 存在多个赋值者：%s", target, strings.Join(ids, "、")),
		})
	}
	for _, cycle := range entity.FindDependencyCycles(edges) {
		issues = append(issues, design.Issue{
			Rule: "form.formula_dependency_cycle", Severity: design.SeverityError,
			Step: "form", Field: cycle[0], Path: "form_json.designer.formulas",
			Message: "表单公式与联动赋值存在完整环路：" + strings.Join(cycle, " → "),
		})
	}
	return issues
}

func formValidationWritebackSource(raw any) (string, bool) {
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		return text, text != ""
	}
	values, ok := raw.(map[string]any)
	if !ok {
		return "", false
	}
	for _, key := range []string{"source", "source_field", "field"} {
		if text, ok := values[key].(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text), true
		}
	}
	return "", false
}

func collectConditionFields(condition rules.Condition, out *[]string) {
	if condition.Field != "" {
		*out = append(*out, condition.Field)
	}
	if condition.RightField != "" {
		*out = append(*out, condition.RightField)
	}
	if condition.Left != nil && condition.Left.Field != "" {
		*out = append(*out, condition.Left.Field)
	}
	if condition.Right != nil && condition.Right.Field != "" {
		*out = append(*out, condition.Right.Field)
	}
	for _, child := range condition.All {
		collectConditionFields(child, out)
	}
	for _, child := range condition.Any {
		collectConditionFields(child, out)
	}
}

func formRulesValidationIssues(form map[string]any, specs []FormFieldSpec) []design.Issue {
	ruleList, err := formRulesFromDesign(form)
	if err != nil {
		return []design.Issue{{
			Rule: "form.rule_structure_invalid", Severity: design.SeverityError,
			Step: "form", Path: "form_json.designer.rules", Message: err.Error(),
		}}
	}
	fields := make(map[string]rules.FieldSpec, len(specs))
	for _, spec := range specs {
		if spec.Field == "" {
			continue
		}
		var lookupSources map[string]rules.LookupSourceSpec
		if spec.EntityType == "lookup" && spec.LookupFields != nil {
			lookupSources = make(map[string]rules.LookupSourceSpec, len(spec.LookupFields))
			for _, field := range spec.LookupFields {
				lookupSources[field.Field] = rules.LookupSourceSpec{
					Type:      field.Type,
					Supported: entity.IsLookupRuleSource(field),
				}
			}
		}
		fields[spec.Field] = rules.FieldSpec{
			Field: spec.Field, Type: spec.EntityType,
			Writable: formRuleFieldWritable(spec), LookupSources: lookupSources,
		}
	}
	issues := rules.Validate(rules.ValidateInput{
		Rules: ruleList, Fields: fields, Mode: "form", Step: "form_json.designer.rules",
	})
	result := make([]design.Issue, 0, len(issues))
	for _, issue := range issues {
		result = append(result, design.Issue{
			Rule: issue.Code, Severity: issue.Severity, Step: "form",
			Field: issue.Field, Path: issue.Path, Message: issue.Message,
		})
	}
	return result
}

func formRuleFieldWritable(spec FormFieldSpec) bool {
	switch spec.DesignType {
	case "masterDetail", "subform", "stat", "calculate", "serial", "attachment",
		"signature", "electronicSignature":
		return false
	default:
		return spec.EntityType != "masterDetail"
	}
}

func evaluateFormRulesForCreate(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	uid, deptID int64,
	isSuper bool,
	values map[string]any,
	node *FlowNodeDTO,
) (map[string]any, error) {
	result, err := evaluateFormRulesForCreateDetailed(
		tx, form, detail, uid, deptID, isSuper, values, node,
	)
	if err != nil {
		return nil, err
	}
	return result.Effective, nil
}

func evaluateFormRulesForCreateDetailed(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	uid, deptID int64,
	isSuper bool,
	values map[string]any,
	node *FlowNodeDTO,
) (*appliedFormRules, error) {
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		tx, detail.Entity, detail.Fields, uid, isSuper, "can_create",
	)
	if err != nil {
		return nil, err
	}
	return evaluateFormRulesForCreateDetailedWithPolicy(
		tx, form, detail, policy, uid, deptID, isSuper, values, node,
	)
}

func evaluateFormRulesForCreateDetailedWithPolicy(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	uid, deptID int64,
	isSuper bool,
	values map[string]any,
	node *FlowNodeDTO,
) (*appliedFormRules, error) {
	return evaluateFormRulesForCreateDetailedWithPolicyAndGuard(
		tx, form, detail, policy, uid, deptID, isSuper, values, node, nil,
	)
}

func evaluateFormRulesForCreateDetailedWithPolicyAndGuard(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	uid, deptID int64,
	isSuper bool,
	values map[string]any,
	node *FlowNodeDTO,
	lookupGuard entity.LookupReadGuard,
) (*appliedFormRules, error) {
	var nodeAllowed map[string]string
	if node != nil {
		permissions := nodeFieldPermissionMap(*node)
		if len(permissions) > 0 {
			nodeAllowed = make(map[string]string, len(permissions))
			for field, permission := range permissions {
				nodeAllowed[field] = permission
			}
		}
	}
	if err := validateSubmittedFormCreate(
		form, detail, policy, nodeAllowed, values,
	); err != nil {
		return nil, err
	}
	result, err := applyFormRulesDetailedWithLookupGuard(
		tx, form, detail, policy, values, nil, nodeAllowed,
		uid, deptID, isSuper, lookupGuard,
	)
	if err != nil {
		return nil, err
	}
	result.Effective = cloneFormMap(result.Effective)
	removeEntityComputedFields(detail, result.Effective)
	return result, nil
}

func evaluateFormRulesForUpdate(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	uid, deptID int64,
	isSuper bool,
	record map[string]any,
	patch map[string]any,
	node *FlowNodeDTO,
) (map[string]any, error) {
	result, err := evaluateFormRulesForUpdateDetailed(
		tx, form, detail, uid, deptID, isSuper, record, patch, node,
	)
	if err != nil {
		return nil, err
	}
	return result.Effective, nil
}

func evaluateFormRulesForUpdateDetailed(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	uid, deptID int64,
	isSuper bool,
	record map[string]any,
	patch map[string]any,
	node *FlowNodeDTO,
) (*appliedFormRules, error) {
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		tx, detail.Entity, detail.Fields, uid, isSuper, "can_edit",
	)
	if err != nil {
		return nil, err
	}
	return evaluateFormRulesForUpdateDetailedWithPolicy(
		tx, form, detail, policy, uid, deptID, isSuper,
		record, patch, node,
	)
}

func evaluateFormRulesForUpdateDetailedWithPolicy(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	uid, deptID int64,
	isSuper bool,
	record map[string]any,
	patch map[string]any,
	node *FlowNodeDTO,
) (*appliedFormRules, error) {
	return evaluateFormRulesForUpdateDetailedWithPolicyAndGuard(
		tx, form, detail, policy, uid, deptID, isSuper,
		record, patch, node, nil,
	)
}

func evaluateFormRulesForUpdateDetailedWithPolicyAndGuard(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	uid, deptID int64,
	isSuper bool,
	record map[string]any,
	patch map[string]any,
	node *FlowNodeDTO,
	lookupGuard entity.LookupReadGuard,
) (*appliedFormRules, error) {
	merged := make(map[string]any, len(detail.Fields))
	for _, field := range detail.Fields {
		if value, exists := record[field.Field]; exists {
			merged[field.Field] = value
		}
	}
	for field := range patch {
		merged[field] = patch[field]
	}
	var nodeAllowed map[string]string
	if node != nil {
		permissions := nodeFieldPermissionMap(*node)
		if len(permissions) > 0 {
			nodeAllowed = make(map[string]string, len(permissions))
			for field, permission := range permissions {
				nodeAllowed[field] = permission
			}
		}
	}
	if err := validateSubmittedFormUpdate(
		form, detail, policy, nodeAllowed, record, patch,
	); err != nil {
		return nil, err
	}
	result, err := applyFormRulesDetailedWithLookupGuard(
		tx, form, detail, policy, merged, record, nodeAllowed,
		uid, deptID, isSuper, lookupGuard,
	)
	if err != nil {
		return nil, err
	}
	effective := cloneFormMap(patch)
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		if !sameFormValue(merged[field.Field], result.Values[field.Field]) {
			effective[field.Field] = result.Values[field.Field]
		}
	}
	removeEntityComputedFields(detail, effective)
	result.Effective = effective
	return result, nil
}

func shouldEvaluateFormRulesForUpdate(
	form map[string]any,
	patch map[string]any,
	record map[string]any,
) bool {
	if len(form) == 0 || len(patch) == 0 {
		return false
	}
	for field, value := range patch {
		if !sameFormValue(record[field], value) {
			return true
		}
	}
	return false
}

func removeEntityComputedFields(detail *entity.EntityDetail, values map[string]any) {
	for _, field := range detail.Fields {
		if field.Status == model.FieldStatusEnabled && entity.IsComputedField(field) {
			delete(values, field.Field)
		}
	}
}

func formBaseStates(
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	nodeAllowed map[string]string,
) (map[string]rules.State, error) {
	specs, _, err := collectFormFields(form)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	formulaTargets, err := formFormulaTargets(form)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	specByField := make(map[string]FormFieldSpec, len(specs))
	for _, spec := range specs {
		specByField[spec.Field] = spec
	}
	base := make(map[string]rules.State, len(detail.Fields))
	visibility := entity.NewFieldVisibility(policy, detail.Fields)
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		visible := visibility.CanRead(field.Field)
		editable := visibility.CanWrite(field.Field)
		if permission, restricted := nodeAllowed[field.Field]; nodeAllowed != nil && restricted {
			if permission == "H" {
				visible = false
			}
			editable = false
			if permission == "E" {
				editable = visibility.CanWrite(field.Field)
			}
		} else if nodeAllowed != nil {
			editable = false
		}
		spec, bound := specByField[field.Field]
		// A calculate control is never editable by users. Node read-only keeps
		// it visible but permits its configured server formula to persist.
		// Unspecified node fields use the existing read-only fallback. Hidden
		// node fields and entity-field access still take priority;
		// validateSubmittedFormCreate/Update reject user-supplied formula values.
		formulaCalculate := bound && spec.DesignType == "calculate" &&
			field.Type == "number" && !field.IsSystem && !entity.IsComputedField(field) &&
			formulaTargets[field.Field]
		if formulaCalculate && visible && nodeAllowed[field.Field] != "H" &&
			visibility.CanWrite(field.Field) {
			editable = true
		}
		if field.Type != "signature" && !entity.IsRuleWritableField(field) && !formulaCalculate {
			editable = false
		}
		if bound && !formRuleFieldWritable(spec) && !formulaCalculate && !(field.Type == "signature" && spec.EntityType == "signature") || !bound && len(specByField) > 0 && !field.IsSystem {
			editable = false
		}
		base[field.Field] = rules.State{
			Visible: visible, Readonly: !editable,
			Required: isTruthy(field.ValidateJSON["required"]) ||
				isTruthy(field.ValidateJSON["require"]) ||
				editable && (isTruthy(spec.Validate["required"]) || isTruthy(spec.Validate["require"])),
		}
	}
	return base, nil
}

func validateSubmittedFormCreate(
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	nodeAllowed map[string]string,
	values map[string]any,
) error {
	base, err := formBaseStates(form, detail, policy, nodeAllowed)
	if err != nil {
		return err
	}
	targets, err := formFormulaTargets(form)
	if err != nil {
		return fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	for field := range values {
		if targets[field] {
			return fmt.Errorf("%w：不能提交计算字段 %s", entity.ErrNoPermission, field)
		}
		if field == "title" {
			continue
		}
		state, exists := base[field]
		if exists && (!state.Visible || state.Readonly) {
			return fmt.Errorf("%w：不能提交隐藏或只读字段 %s", entity.ErrNoPermission, field)
		}
	}
	return nil
}

func validateSubmittedFormUpdate(
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	nodeAllowed map[string]string,
	record map[string]any,
	patch map[string]any,
) error {
	base, err := formBaseStates(form, detail, policy, nodeAllowed)
	if err != nil {
		return err
	}
	targets, err := formFormulaTargets(form)
	if err != nil {
		return fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	for field, value := range patch {
		if targets[field] && !sameFormValue(record[field], value) {
			return fmt.Errorf("%w：不能修改计算字段 %s", entity.ErrNoPermission, field)
		}
		if field == "title" {
			continue
		}
		state, exists := base[field]
		if !exists || (state.Visible && !state.Readonly) {
			continue
		}
		if !sameFormValue(record[field], value) {
			return fmt.Errorf("%w：不能修改隐藏或只读字段 %s", entity.ErrNoPermission, field)
		}
	}
	return nil
}

const (
	formConvergenceRuleStage      = "rule"
	formConvergenceFormulaStage   = "formula"
	formConvergenceStabilityStage = "stability"
	formConvergenceMaxPasses      = 4
)

type formConvergenceError struct {
	stage string
	err   error
}

type formLookupSystemError struct {
	err error
}

func (failure *formConvergenceError) Error() string {
	return failure.err.Error()
}

func (failure *formConvergenceError) Unwrap() error {
	return failure.err
}

func (failure *formLookupSystemError) Error() string {
	return failure.err.Error()
}

func (failure *formLookupSystemError) Unwrap() error {
	return failure.err
}

func evaluateConvergentFormRules(
	detail *entity.EntityDetail,
	ruleList []rules.Rule,
	triggers []string,
	formulas []formula.Config,
	base map[string]rules.State,
	values map[string]any,
	uid, deptID int64,
	now time.Time,
	variables map[string]any,
	formulaReadable func(string) bool,
	lookup func(rules.Action, map[string]any) (any, bool, error),
) (rules.Evaluation, map[string]any, error) {
	fieldByCode := make(map[string]model.EntityField, len(detail.Fields))
	for _, field := range detail.Fields {
		if field.Status == model.FieldStatusEnabled {
			fieldByCode[field.Field] = field
		}
	}
	current := cloneFormMap(values)
	var evaluation rules.Evaluation
	traces := make([]rules.Trace, 0)
	stable := false
	for pass := 0; pass < formConvergenceMaxPasses; pass++ {
		if len(ruleList) > 0 {
			contextValues := make(map[string]any, len(base))
			for code := range base {
				contextValues[code] = current[code]
			}
			var err error
			evaluation, err = rules.EvaluateForTriggersWithContext(
				contextValues,
				base,
				ruleList,
				triggers,
				variables,
				lookup,
			)
			if err != nil {
				return rules.Evaluation{}, nil, &formConvergenceError{
					stage: formConvergenceRuleStage, err: err,
				}
			}
		} else {
			evaluation = rules.Evaluation{
				Values: map[string]any{}, States: base, Trace: []rules.Trace{},
			}
			for code := range base {
				evaluation.Values[code] = current[code]
			}
		}
		traces = append(traces, evaluation.Trace...)
		next, err := evaluateFormAndEntityFormulas(
			detail, formulas, evaluation.Values, base, evaluation.States,
			uid, deptID, now, variables,
		)
		if err != nil {
			return rules.Evaluation{}, nil, &formConvergenceError{
				stage: formConvergenceFormulaStage, err: err,
			}
		}
		formulaSensitive := formulaTargetsDependingOnHidden(
			detail, formulas, formulaReadable,
		)
		mergedNext := cloneFormMap(current)
		for code, state := range base {
			if state.Visible {
				if formulaSensitive[code] {
					if field, exists := fieldByCode[code]; !exists ||
						!entity.IsComputedField(field) {
						continue
					}
				}
				mergedNext[code] = next[code]
			}
		}
		if sameFormValue(current, mergedNext) {
			current = mergedNext
			stable = true
			break
		}
		current = mergedNext
	}
	if !stable {
		return rules.Evaluation{}, nil, &formConvergenceError{
			stage: formConvergenceStabilityStage,
			err: errors.New(
				"规则与公式在 4 轮内未收敛，请检查依赖环路",
			),
		}
	}
	evaluation.Values = current
	evaluation.Trace = traces
	return evaluation, current, nil
}

func applyFormRules(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	values map[string]any,
	original map[string]any,
	nodeAllowed map[string]string,
	uid, deptID int64,
	isSuper bool,
) (map[string]any, error) {
	result, err := applyFormRulesDetailed(
		tx, form, detail, policy, values, original, nodeAllowed,
		uid, deptID, isSuper,
	)
	if err != nil {
		return nil, err
	}
	return result.Effective, nil
}

type appliedFormRules struct {
	Effective  map[string]any
	Values     map[string]any
	Base       map[string]rules.State
	Evaluation rules.Evaluation
}

func applyFormRulesDetailed(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	values map[string]any,
	original map[string]any,
	nodeAllowed map[string]string,
	uid, deptID int64,
	isSuper bool,
) (*appliedFormRules, error) {
	return applyFormRulesDetailedWithLookupGuard(
		tx, form, detail, policy, values, original, nodeAllowed,
		uid, deptID, isSuper, nil,
	)
}

func applyFormRulesDetailedWithLookupGuard(
	tx *gorm.DB,
	form map[string]any,
	detail *entity.EntityDetail,
	policy entity.RuntimeFieldPolicy,
	values map[string]any,
	original map[string]any,
	nodeAllowed map[string]string,
	uid, deptID int64,
	isSuper bool,
	lookupGuard entity.LookupReadGuard,
) (*appliedFormRules, error) {
	ruleList, err := formRulesFromDesign(form)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	formulas, err := formFormulasFromDesign(form)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
	}
	base, err := formBaseStates(form, detail, policy, nodeAllowed)
	if err != nil {
		return nil, err
	}
	if len(ruleList) == 0 && len(formulas) == 0 {
		for _, field := range detail.Fields {
			state := base[field.Field]
			if state.Visible && !state.Readonly && state.Required && isEmptyPreviewValue(values[field.Field]) {
				if _, submitted := values[field.Field]; !submitted && field.DefaultSource != "" {
					continue
				}
				return nil, fmt.Errorf("%w：%s 为必填字段", entity.ErrValidateFailed, field.Label)
			}
		}
		return &appliedFormRules{Effective: values, Values: values}, nil
	}
	fieldByCode := make(map[string]model.EntityField, len(detail.Fields))
	for _, field := range detail.Fields {
		if field.Status == model.FieldStatusEnabled {
			fieldByCode[field.Field] = field
		}
	}
	now := apptime.FromDB(tx)
	variables, err := entity.RuleVariablesAt(tx, uid, deptID, now)
	if err != nil {
		return nil, err
	}
	current := cloneFormMap(values)
	visibility := entity.NewFieldVisibility(policy, detail.Fields)
	readableRules := make([]rules.Rule, 0, len(ruleList))
	for _, rule := range ruleList {
		allowed := true
		for _, field := range rules.ReadFields(rule) {
			if state, exists := base[field]; !exists || !state.Visible {
				allowed = false
				break
			}
		}
		if !allowed {
			continue
		}
		for _, field := range rules.WriteFields(rule) {
			state, exists := base[field]
			if !exists {
				allowed = false
				break
			}
			if !state.Visible {
				return nil, fmt.Errorf(
					"%w：规则不能写入隐藏字段",
					entity.ErrNoPermission,
				)
			}
		}
		if allowed {
			readableRules = append(readableRules, rule)
		}
	}
	evaluation, current, err := evaluateConvergentFormRules(
		detail,
		readableRules,
		[]string{rules.TriggerSubmit},
		formulas,
		base,
		current,
		uid,
		deptID,
		now,
		variables,
		func(name string) bool {
			if state, exists := base[name]; exists {
				return state.Visible
			}
			return visibility.CanRead(name)
		},
		func(action rules.Action, current map[string]any) (any, bool, error) {
			return resolveFormLookupValueWithGuard(
				tx, detail, action, current, uid, deptID, isSuper, lookupGuard,
			)
		},
	)
	if err != nil {
		var convergenceErr *formConvergenceError
		if errors.As(err, &convergenceErr) {
			var systemErr *formLookupSystemError
			if errors.As(convergenceErr.err, &systemErr) {
				return nil, systemErr.err
			}
			if errors.Is(convergenceErr.err, entity.ErrNoPermission) {
				return nil, convergenceErr.err
			}
			if convergenceErr.stage == formConvergenceRuleStage ||
				convergenceErr.stage == formConvergenceStabilityStage {
				return nil, fmt.Errorf(
					"%w：%v", entity.ErrValidateFailed, convergenceErr.err,
				)
			}
			return nil, convergenceErr.err
		}
		return nil, err
	}
	for code, state := range evaluation.States {
		field, exists := fieldByCode[code]
		if !exists {
			continue
		}
		baseState := base[code]
		submittedChanged := !sameFormValue(original[code], values[code])
		changed := !sameFormValue(values[code], current[code])
		if submittedChanged && !entity.IsComputedField(field) &&
			(!state.Visible || state.Readonly) {
			return nil, fmt.Errorf(
				"%w：不能提交联动隐藏或只读字段 %s",
				entity.ErrNoPermission,
				code,
			)
		}
		if changed && !entity.IsComputedField(field) &&
			(field.Type == "signature" || !baseState.Visible || baseState.Readonly) {
			return nil, fmt.Errorf("%w：联动规则尝试写入只读字段 %s", entity.ErrNoPermission, code)
		}
		if !state.Visible {
			continue
		}
		value := current[code]
		if field.Type == "signature" && entity.IsProvisionalWorkflowRecord(tx) {
			continue
		}
		if state.Required && isEmptyPreviewValue(value) {
			return nil, fmt.Errorf("%w：%s 为联动必填字段", entity.ErrValidateFailed, field.Label)
		}
		if state.Options != nil && !isEmptyPreviewValue(value) &&
			!optionAllowed(state.Options, value) {
			return nil, fmt.Errorf("%w：%s 的选项不在联动允许范围内", entity.ErrValidateFailed, field.Label)
		}
		fieldCopy := field
		fieldCopy.ValidateJSON = cloneFormMap(field.ValidateJSON)
		if state.Required {
			fieldCopy.ValidateJSON["required"] = true
		}
		if field.Type == "signature" && !isEmptyPreviewValue(value) {
			if err := entity.ValidateSignatureCandidate(value); err != nil {
				return nil, fmt.Errorf("%w：%s %v", entity.ErrValidateFailed, field.Label, err)
			}
			continue
		}
		if err := entity.ValidateFieldValue(&fieldCopy, value); err != nil {
			return nil, err
		}
	}
	return &appliedFormRules{
		Effective: current, Values: current, Base: base, Evaluation: evaluation,
	}, nil
}

func formulaTargetsDependingOnHidden(
	detail *entity.EntityDetail,
	formConfigs []formula.Config,
	readable func(string) bool,
) map[string]bool {
	configs := make(map[string]*formula.Config)
	formTargets := make(map[string]bool)
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		config, ok, err := entity.FieldFormula(field)
		if err == nil && ok {
			configs[field.Field] = config
		}
	}
	for index := range formConfigs {
		target := strings.TrimSpace(formConfigs[index].Target)
		if target == "" {
			continue
		}
		config := formConfigs[index]
		configs[target] = &config
		formTargets[target] = true
	}
	sensitive := make(map[string]bool)
	visiting := make(map[string]bool)
	var visit func(string) bool
	visit = func(name string) bool {
		if result, cached := sensitive[name]; cached {
			return result
		}
		if !readable(name) || visiting[name] {
			sensitive[name] = true
			return true
		}
		config, exists := configs[name]
		if !exists {
			sensitive[name] = false
			return false
		}
		visiting[name] = true
		defer delete(visiting, name)
		for _, dependency := range config.Dependencies() {
			if entity.IsSystemFormulaVariable(dependency) {
				continue
			}
			if !readable(dependency) || visit(dependency) {
				sensitive[name] = true
				return true
			}
		}
		sensitive[name] = false
		return false
	}
	result := make(map[string]bool)
	for target := range formTargets {
		if visit(target) {
			result[target] = true
		}
	}
	return result
}

func evaluateFormAndEntityFormulas(
	detail *entity.EntityDetail,
	formConfigs []formula.Config,
	values map[string]any,
	base map[string]rules.State,
	states map[string]rules.State,
	uid, deptID int64,
	now time.Time,
	variables map[string]any,
) (map[string]any, error) {
	fieldByName := make(map[string]model.EntityField, len(detail.Fields))
	fieldTypes := make(map[string]string, len(detail.Fields))
	configs := make(map[string]*formula.Config)
	entityComputed := make(map[string]bool)
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		fieldByName[field.Field] = field
		fieldTypes[field.Field] = entity.FormulaValueType(field)
		if entity.IsComputedField(field) {
			config, exists, err := entity.NormalizedFieldFormula(field)
			if err != nil {
				return nil, fmt.Errorf("%w：字段 %s 公式元数据损坏：%v", entity.ErrValidateFailed, field.Label, err)
			}
			if exists {
				entityComputed[field.Field] = true
				configs[field.Field] = config
			}
		}
	}
	for index := range formConfigs {
		config := formConfigs[index]
		target := strings.TrimSpace(config.Target)
		if target == "" {
			return nil, fmt.Errorf("%w：第 %d 条表单公式缺少目标字段", entity.ErrValidateFailed, index+1)
		}
		field, exists := fieldByName[target]
		if !exists {
			return nil, fmt.Errorf("%w：表单公式目标字段 %s 不存在", entity.ErrValidateFailed, target)
		}
		if entityComputed[target] || entity.IsComputedField(field) {
			return nil, fmt.Errorf(
				"%w：字段 %s 已由实体计算公式写入，不能被表单公式重复赋值",
				entity.ErrValidateFailed, field.Label,
			)
		}
		state, hasState := states[target]
		if !hasState {
			state = base[target]
		}
		if !state.Visible || state.Readonly {
			return nil, fmt.Errorf("%w：表单公式尝试写入只读字段 %s", entity.ErrNoPermission, field.Label)
		}
		if strings.TrimSpace(config.ResultType) == "" {
			if resultType, ok := entity.FormulaFieldType(field); ok {
				config.ResultType = resultType
			}
		}
		if field.Type == "number" && config.Scale == nil {
			config.Scale = formula.Int(entity.NumberFieldScale(field.PropsJSON))
		}
		if config.Target == "" {
			config.Target = target
		}
		configs[target] = &config
	}
	if len(configs) == 0 {
		return cloneFormMap(values), nil
	}
	order := make([]string, 0, len(configs))
	visiting := make(map[string]bool, len(configs))
	visited := make(map[string]bool, len(configs))
	var visit func(string) error
	visit = func(name string) error {
		if visited[name] {
			return nil
		}
		if visiting[name] {
			return fmt.Errorf("公式存在循环依赖：%s", name)
		}
		visiting[name] = true
		config := configs[name]
		for _, dependency := range config.Dependencies() {
			if _, isFormula := configs[dependency]; isFormula {
				if err := visit(dependency); err != nil {
					return err
				}
			}
		}
		delete(visiting, name)
		visited[name] = true
		order = append(order, name)
		return nil
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, fmt.Errorf("%w：%v", entity.ErrValidateFailed, err)
		}
	}
	result := cloneFormMap(values)
	_ = uid
	_ = deptID
	for _, name := range order {
		evaluated, err := formula.EvaluateConfig(*configs[name], formula.Context{
			Values:     result,
			Variables:  variables,
			FieldTypes: fieldTypes,
			Now:        now,
			Location:   now.Location(),
		})
		if err != nil {
			label := name
			if field, exists := fieldByName[name]; exists && field.Label != "" {
				label = field.Label
			}
			return nil, fmt.Errorf(
				"%w：字段 %s 公式计算失败：%v",
				entity.ErrValidateFailed, label, err,
			)
		}
		result[name] = evaluated.Value
	}
	return result, nil
}

func resolveFormLookupValue(
	tx *gorm.DB,
	detail *entity.EntityDetail,
	action rules.Action,
	values map[string]any,
	uid, deptID int64,
	isSuper bool,
) (any, bool, error) {
	return resolveFormLookupValueWithGuard(
		tx, detail, action, values, uid, deptID, isSuper, nil,
	)
}

func resolveFormLookupValueWithGuard(
	tx *gorm.DB,
	detail *entity.EntityDetail,
	action rules.Action,
	values map[string]any,
	uid, deptID int64,
	isSuper bool,
	lookupGuard entity.LookupReadGuard,
) (any, bool, error) {
	lookupID, _ := int64Of(values[action.LookupField])
	if lookupID <= 0 {
		return nil, false, nil
	}
	var lookupField model.EntityField
	found := false
	for _, field := range detail.Fields {
		if field.Field == action.LookupField && field.Status == model.FieldStatusEnabled {
			lookupField = field
			found = true
			break
		}
	}
	if !found {
		return nil, false, fmt.Errorf("关联字段 %s 不存在或已停用", action.LookupField)
	}
	var relation model.EntityRelation
	if err := tx.Where(
		"entity_id = ? AND field_id = ? AND type = ?",
		detail.Entity.ID, lookupField.ID, "lookup",
	).First(&relation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, fmt.Errorf("字段 %s 未配置查找关联", action.LookupField)
		}
		return nil, false, &formLookupSystemError{err: err}
	}
	if err := entity.ValidateLookupSelection(tx, detail, lookupField, lookupID, uid, deptID, isSuper); err != nil {
		if errors.Is(err, entity.ErrValidateFailed) || errors.Is(err, entity.ErrNoPermission) {
			return nil, false, err
		}
		return nil, false, &formLookupSystemError{err: err}
	}
	target, err := entity.GetEntity(tx, relation.TargetEntityID)
	if err != nil {
		if errors.Is(err, entity.ErrEntityNotFound) {
			return nil, false, fmt.Errorf("关联目标实体不存在")
		}
		return nil, false, &formLookupSystemError{err: err}
	}
	if target.Entity.Status != model.EntityStatusPublished {
		return nil, false, fmt.Errorf("关联目标实体已停用")
	}
	validSource := false
	for _, field := range target.Fields {
		if field.Field == action.SourceField && entity.IsLookupRuleSource(field) {
			validSource = true
			break
		}
	}
	if !validSource {
		return nil, false, fmt.Errorf("%w：关联带出来源必须是可读取的业务单值列", entity.ErrNoPermission)
	}
	if lookupGuard != nil {
		if err := lookupGuard(target.Entity, lookupID, action.SourceField); err != nil {
			if !errors.Is(err, entity.ErrNoPermission) {
				err = &formLookupSystemError{err: err}
			}
			return nil, false, err
		}
	}
	row, err := entity.GetRecord(
		tx, target.Entity, target.Fields, target.Relations,
		lookupID, uid, deptID, isSuper,
	)
	if err != nil {
		if errors.Is(err, entity.ErrRecordNotFound) {
			return nil, false, fmt.Errorf(
				"%w：关联记录不存在或当前账号不可见", entity.ErrNoPermission,
			)
		}
		if !errors.Is(err, entity.ErrNoPermission) {
			return nil, false, &formLookupSystemError{err: err}
		}
		return nil, false, err
	}
	value, exists := row[action.SourceField]
	if !exists {
		return nil, false, fmt.Errorf(
			"%w：关联带出来源字段不存在或当前账号不可读",
			entity.ErrNoPermission,
		)
	}
	return value, true, nil
}

func sameFormValue(left, right any) bool {
	leftText, _ := jsonText(left)
	rightText, _ := jsonText(right)
	return leftText == rightText
}

func cloneFormMap(input map[string]any) map[string]any {
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func optionAllowed(options []string, value any) bool {
	allowed := make(map[string]struct{}, len(options))
	for _, option := range options {
		allowed[option] = struct{}{}
	}
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if _, ok := allowed[fmt.Sprint(item)]; !ok {
				return false
			}
		}
		return true
	case []string:
		for _, item := range typed {
			if _, ok := allowed[item]; !ok {
				return false
			}
		}
		return true
	default:
		_, ok := allowed[fmt.Sprint(value)]
		return ok
	}
}
