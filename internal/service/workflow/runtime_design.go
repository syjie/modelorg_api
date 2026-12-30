package workflow

import (
	"errors"
	"strings"

	formulaPkg "modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	rulepkg "modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// GetRuntimeDefinitionDetail 返回按当前操作者字段策略裁剪后的应用端流程定义。
func GetRuntimeDefinitionDetail(
	db *gorm.DB,
	actor Actor,
	id int64,
) (*DefinitionDetail, error) {
	detail, err := GetDefinitionDetail(db, id)
	if err != nil {
		return nil, err
	}
	if err := entity.CanAccessEntity(db, detail.Entity, actor.UID, actor.IsSuper, "can_view"); err != nil {
		return nil, err
	}
	runtimeEntity, err := entity.GetRuntimeEntity(db, detail.Entity.ID, actor.UID, actor.IsSuper)
	if err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		db,
		runtimeEntity.Entity,
		runtimeEntity.Fields,
		actor.UID,
		actor.IsSuper,
		"can_view",
	)
	if err != nil {
		return nil, err
	}
	visibility := entity.NewFieldVisibility(policy, detail.Fields)
	lookupPolicies, err := runtimeLookupFieldPolicies(
		db, runtimeEntity, actor.UID, actor.IsSuper,
	)
	if err != nil {
		return nil, err
	}
	form := runtimeFilteredValueWithVisibility(
		map[string]any(detail.FormJSON), visibility, lookupPolicies,
	)
	fill := runtimeFilteredValueWithVisibility(
		map[string]any(detail.FillJSON), visibility, lookupPolicies,
	)
	runtimeFlow := filterRuntimeFlow(detail.FlowJSON, visibility, lookupPolicies)
	detail.Entity = runtimeEntity.Entity
	detail.Fields = runtimeEntity.Fields
	detail.Relations = runtimeEntity.Relations
	detail.Layouts = runtimeEntity.Layouts
	detail.FormJSON = JSONMap(asMapOrEmpty(form))
	detail.FillJSON = JSONMap(asMapOrEmpty(fill))
	detail.FlowJSON = runtimeFlow
	detail.Definition.FormJSON = detail.FormJSON
	detail.Definition.FillJSON = detail.FillJSON
	detail.Definition.FlowJSON = runtimeFlow
	detail.Nodes = filterRuntimeNodes(detail.Nodes, visibility, lookupPolicies)
	return detail, nil
}

func filterRuntimeFlow(
	flow []map[string]any,
	visibility entity.FieldVisibility,
	lookupPolicies map[string]map[string]bool,
) []map[string]any {
	result := make([]map[string]any, 0, len(flow))
	for _, node := range flow {
		cleaned := runtimeFilteredValueWithVisibility(
			node, visibility, lookupPolicies,
		)
		if item, ok := cleaned.(map[string]any); ok {
			result = append(result, item)
		}
	}
	return result
}

func filterRuntimeNodes(
	nodes []FlowNodeDTO,
	visibility entity.FieldVisibility,
	lookupPolicies map[string]map[string]bool,
) []FlowNodeDTO {
	result := make([]FlowNodeDTO, 0, len(nodes))
	for _, node := range nodes {
		copyNode := node
		if copyNode.ConditionJSON != nil && !visibility.CanRead(copyNode.ConditionJSON.Field) {
			copyNode.ConditionJSON = nil
		}
		if copyNode.NodePropertyJSON != nil {
			cleaned := runtimeFilteredValueWithVisibility(
				copyNode.NodePropertyJSON, visibility, lookupPolicies,
			)
			copyNode.NodePropertyJSON, _ = cleaned.(map[string]any)
		}
		if copyNode.EdgeJSON != nil {
			cleaned := runtimeFilteredValueWithVisibility(
				copyNode.EdgeJSON, visibility, lookupPolicies,
			)
			copyNode.EdgeJSON, _ = cleaned.(map[string]any)
		}
		result = append(result, copyNode)
	}
	return result
}

func runtimeFilteredValue(value any, policy entity.RuntimeFieldPolicy) any {
	return runtimeFilteredValueWithLookups(value, policy, nil)
}

func runtimeFilteredValueWithLookups(
	value any,
	policy entity.RuntimeFieldPolicy,
	lookupPolicies map[string]map[string]bool,
) any {
	return runtimeFilteredValueWithVisibility(
		value, entity.NewFieldVisibility(policy, nil), lookupPolicies,
	)
}

func runtimeFilteredValueWithVisibility(
	value any,
	visibility entity.FieldVisibility,
	lookupPolicies map[string]map[string]bool,
) any {
	context := runtimeFilterContext{
		visibility: visibility, lookupPolicies: lookupPolicies,
	}
	return context.filter(value)
}

type runtimeFilterContext struct {
	visibility     entity.FieldVisibility
	lookupPolicies map[string]map[string]bool
}

func (context runtimeFilterContext) readableExpression(expression string) bool {
	dependencies, err := formulaPkg.Dependencies(expression)
	if err != nil {
		return false
	}
	for _, field := range dependencies {
		if !entity.IsSystemFormulaVariable(field) && !context.visibility.CanRead(field) {
			return false
		}
	}
	return true
}

func (context runtimeFilterContext) filter(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		if runtimeValueIsRule(typed) &&
			!runtimeRuleAccessible(typed, context.visibility, context.lookupPolicies) {
			return nil
		}
		if context.visibility.Restricts() {
			if expression, target, ok := runtimeFormulaValue(typed); ok {
				if target != "" && !context.visibility.CanRead(target) {
					return nil
				}
				if !context.readableExpression(expression) {
					return runtimeRedactedFormula(typed)
				}
			}
			if runtimeMapReferencesHidden(typed, context.visibility) {
				return nil
			}
		}
		redactedFormulas := map[int]bool{}
		if raw, exists := typed["formulas"]; exists {
			redactedFormulas = runtimeSensitiveFormulaIndexes(
				runtimeFormulaItems(raw), context.visibility,
			)
		}
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if context.visibility.Restricts() {
				switch key {
				case "formDeptFieldId", "form_dept_field_id":
					if cleaned := context.filterFieldIdentifier(child); cleaned != nil {
						out[key] = cleaned
					}
					continue
				case "formula", "expression":
					if expression, ok := child.(string); ok && expression != "" && !context.readableExpression(expression) {
						continue
					}
				case "record_ref":
					if value, ok := child.(string); ok {
						if field, bound := strings.CutPrefix(value, "field:"); bound && !context.visibility.CanRead(field) {
							continue
						}
					}
				case "formMemberFieldIds", "form_member_field_ids", "requiredFields":
					out[key] = context.filterFieldIdentifierList(child)
					continue
				case "copyerConditionConfig":
					out[key] = context.filterCopyerConditionConfig(child)
					continue
				}
			}
			if key == "formulas" && len(redactedFormulas) > 0 {
				out[key] = context.filterFormulas(child, redactedFormulas)
				continue
			}
			cleaned := context.filter(child)
			if cleaned != nil {
				out[key] = cleaned
			}
		}
		return out
	case model.JSONObject:
		return context.filter(map[string]any(typed))
	case []any:
		out := make([]any, 0, len(typed))
		for _, child := range typed {
			cleaned := context.filter(child)
			if cleaned != nil {
				out = append(out, cleaned)
			}
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, child := range typed {
			cleaned := context.filter(child)
			if cleaned != nil {
				out = append(out, cleaned)
			}
		}
		return out
	case model.JSONArray:
		return context.filter([]map[string]any(typed))
	default:
		return value
	}
}

func (context runtimeFilterContext) filterFieldIdentifier(value any) any {
	if field, ok := value.(string); ok {
		if field == "" || context.visibility.CanRead(field) {
			return value
		}
		return nil
	}
	return context.filter(value)
}

func (context runtimeFilterContext) filterFieldIdentifierList(value any) any {
	switch typed := value.(type) {
	case []any:
		out := make([]any, 0, len(typed))
		for _, child := range typed {
			cleaned := context.filterFieldIdentifier(child)
			if cleaned != nil {
				out = append(out, cleaned)
			}
		}
		return out
	case []string:
		out := make([]any, 0, len(typed))
		for _, child := range typed {
			if cleaned := context.filterFieldIdentifier(child); cleaned != nil {
				out = append(out, cleaned)
			}
		}
		return out
	default:
		return context.filter(value)
	}
}

func (context runtimeFilterContext) filterCopyerConditionConfig(value any) any {
	var config map[string]any
	switch typed := value.(type) {
	case map[string]any:
		config = typed
	case model.JSONObject:
		config = map[string]any(typed)
	default:
		return context.filter(value)
	}
	out := make(map[string]any, len(config))
	for key, child := range config {
		if key == "fields" {
			out[key] = context.filterFieldIdentifierList(child)
			continue
		}
		if key == "values" {
			out[key] = context.filterFieldValueMap(child)
			continue
		}
		if cleaned := context.filter(child); cleaned != nil {
			out[key] = cleaned
		}
	}
	return out
}

func (context runtimeFilterContext) filterFieldValueMap(value any) any {
	var values map[string]any
	switch typed := value.(type) {
	case map[string]any:
		values = typed
	case model.JSONObject:
		values = map[string]any(typed)
	default:
		return context.filter(value)
	}
	out := make(map[string]any, len(values))
	for field, child := range values {
		if field != "" && !context.visibility.CanRead(field) {
			continue
		}
		if cleaned := context.filter(child); cleaned != nil {
			out[field] = cleaned
		}
	}
	return out
}

func runtimeFormulaItems(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		result := make([]any, len(typed))
		for index := range typed {
			result[index] = typed[index]
		}
		return result
	case model.JSONArray:
		result := make([]any, len(typed))
		for index := range typed {
			result[index] = map[string]any(typed[index])
		}
		return result
	default:
		return nil
	}
}

func runtimeSensitiveFormulaIndexes(
	items []any,
	visibility entity.FieldVisibility,
) map[int]bool {
	configs := make(map[string]string)
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			if value, exists := item.(model.JSONObject); exists {
				entry = map[string]any(value)
			} else {
				continue
			}
		}
		expression, target, ok := runtimeFormulaValue(entry)
		if ok && target != "" {
			if _, exists := configs[target]; !exists {
				configs[target] = expression
			}
		}
	}
	sensitive := make(map[string]bool)
	visiting := make(map[string]bool)
	var expressionSensitive func(string, string) bool
	var visit func(string) bool
	expressionSensitive = func(expression, currentTarget string) bool {
		dependencies, err := formulaPkg.Dependencies(expression)
		if err != nil {
			return true
		}
		for _, dependency := range dependencies {
			if entity.IsSystemFormulaVariable(dependency) {
				continue
			}
			if dependency == currentTarget {
				continue
			}
			_, isFormula := configs[dependency]
			if !visibility.CanRead(dependency) || (isFormula && visit(dependency)) {
				return true
			}
		}
		return false
	}
	visit = func(target string) bool {
		if result, cached := sensitive[target]; cached {
			return result
		}
		expression, exists := configs[target]
		if !exists {
			return false
		}
		if visiting[target] {
			sensitive[target] = true
			return true
		}
		visiting[target] = true
		defer delete(visiting, target)
		if expressionSensitive(expression, target) {
			sensitive[target] = true
			return true
		}
		sensitive[target] = false
		return false
	}
	result := make(map[int]bool)
	for index, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			if value, exists := item.(model.JSONObject); exists {
				entry = map[string]any(value)
			} else {
				continue
			}
		}
		expression, target, ok := runtimeFormulaValue(entry)
		if ok && target != "" && visibility.CanRead(target) &&
			expressionSensitive(expression, target) {
			result[index] = true
		}
	}
	return result
}

func (context runtimeFilterContext) filterFormulas(
	value any,
	redacted map[int]bool,
) any {
	items := runtimeFormulaItems(value)
	result := make([]any, 0, len(items))
	for index, item := range items {
		if redacted[index] {
			if entry, ok := item.(map[string]any); ok {
				item = runtimeRedactedFormula(entry)
			} else if entry, ok := item.(model.JSONObject); ok {
				item = runtimeRedactedFormula(map[string]any(entry))
			}
		}
		cleaned := context.filter(item)
		if cleaned != nil {
			result = append(result, cleaned)
		}
	}
	return result
}

func runtimeRuleAccessible(
	value map[string]any,
	visibility entity.FieldVisibility,
	lookupPolicies map[string]map[string]bool,
) bool {
	decoded, err := rulepkg.Decode([]any{value})
	if err != nil || len(decoded) != 1 {
		return false
	}
	rule := decoded[0]
	for _, field := range rulepkg.ReadFields(rule) {
		if field != "" && !visibility.CanRead(field) {
			return false
		}
	}
	for _, action := range append(append([]rulepkg.Action{}, rule.Then...), rule.Else...) {
		if action.Target != "" && !visibility.CanRead(action.Target) {
			return false
		}
		if action.Action != rulepkg.ActionFillLookup || action.SourceField == "" ||
			lookupPolicies == nil {
			continue
		}
		targetFields, exists := lookupPolicies[action.LookupField]
		if !exists || !targetFields[action.SourceField] {
			return false
		}
	}
	return true
}

func runtimeValueIsRule(value map[string]any) bool {
	if _, hasWhen := value["when"]; !hasWhen {
		return false
	}
	_, hasThen := value["then"]
	_, hasElse := value["else"]
	return hasThen || hasElse
}

func runtimeFormulaValue(value map[string]any) (string, string, bool) {
	expression, hasExpression := value["expression"].(string)
	if !hasExpression {
		return "", "", false
	}
	target, _ := value["target"].(string)
	_, hasResultType := value["result_type"]
	_, hasVersion := value["formula_version"]
	_, hasRedacted := value["redacted"]
	if target == "" && !hasResultType && !hasVersion && !hasRedacted {
		return "", "", false
	}
	return expression, target, true
}

func runtimeMapReferencesHidden(value map[string]any, visibility entity.FieldVisibility) bool {
	for key, child := range value {
		if key == "formDeptFieldId" || key == "form_dept_field_id" ||
			key == "formMemberFieldIds" ||
			key == "form_member_field_ids" {
			continue
		}
		if !entity.IsMetadataFieldKey(key) {
			continue
		}
		if field, ok := child.(string); ok && field != "" &&
			!visibility.CanRead(field) {
			return true
		}
	}
	return false
}

func runtimeRedactedFormula(value map[string]any) any {
	redacted := make(map[string]any, 7)
	for _, key := range []string{
		"target", "result_type", "scale",
		"null_policy", "formula_version",
	} {
		if child, exists := value[key]; exists {
			redacted[key] = child
		}
	}
	redacted["expression"] = ""
	redacted["redacted"] = true
	return redacted
}

func runtimeLookupFieldPolicies(
	db *gorm.DB,
	detail *entity.EntityDetail,
	uid int64,
	isSuper bool,
) (map[string]map[string]bool, error) {
	result := make(map[string]map[string]bool)
	for _, relation := range detail.Relations {
		if relation.Type != "lookup" {
			continue
		}
		lookupField := ""
		for _, field := range detail.Fields {
			if field.ID == relation.FieldID {
				lookupField = field.Field
				break
			}
		}
		if lookupField == "" {
			continue
		}
		readable := make(map[string]bool)
		result[lookupField] = readable
		target, err := entity.GetEntity(db, relation.TargetEntityID)
		if err != nil {
			return nil, err
		}
		if target.Entity.Status != model.EntityStatusPublished {
			continue
		}
		if err := entity.CanAccessEntity(
			db, target.Entity, uid, isSuper, "can_view",
		); err != nil {
			if errors.Is(err, entity.ErrNoPermission) {
				continue
			}
			return nil, err
		}
		fields := make([]model.EntityField, 0, len(target.Fields))
		for _, field := range target.Fields {
			if field.Status == model.FieldStatusEnabled {
				fields = append(fields, field)
			}
		}
		targetPolicy, err := entity.LoadRuntimeFieldPolicy(
			db, target.Entity, fields, uid, isSuper,
		)
		if err != nil {
			return nil, err
		}
		visibility := entity.NewFieldVisibility(targetPolicy, fields)
		for _, field := range fields {
			readable[field.Field] = entity.IsLookupRuleSource(field) && visibility.CanRead(field.Field)
		}
	}
	return result, nil
}

func asMapOrEmpty(value any) map[string]any {
	result, _ := value.(map[string]any)
	if result == nil {
		return map[string]any{}
	}
	return result
}
