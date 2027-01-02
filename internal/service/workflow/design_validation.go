package workflow

import (
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// DesignCheckInput 是统一检查与预览使用的未保存设计副本。
type DesignCheckInput struct {
	SaveDefinitionDesignInput
	ClientRevision int64 `json:"client_revision"`
}

// PreviewInput 在未保存设计上指定身份、节点和试填值。
type PreviewInput struct {
	Details []entity.MasterDetailChange `json:"details,omitempty"`
	DesignCheckInput
	IdentityUID int64          `json:"identity_uid"`
	NodeID      string         `json:"node_id"`
	Operation   string         `json:"operation"`
	TestData    map[string]any `json:"test_data"`
	Device      string         `json:"device"`
}

// PreviewField 是权限交集后的字段最终状态及原因。
type PreviewField struct {
	AllowedOptions *[]string `json:"allowed_options,omitempty"`
	Field          string    `json:"field"`
	Title          string    `json:"title"`
	Type           string    `json:"type"`
	State          string    `json:"state"`
	Visible        bool      `json:"visible"`
	Editable       bool      `json:"editable"`
	Required       bool      `json:"required"`
	Reasons        []string  `json:"reasons"`
	Value          any       `json:"value,omitempty"`
}

// PreviewResult 是试填预览返回。
type PreviewResult struct {
	ClientRevision  int64          `json:"client_revision"`
	Device          string         `json:"device"`
	IdentityUID     int64          `json:"identity_uid"`
	NodeID          string         `json:"node_id"`
	FlowType        int            `json:"flow_type"`
	ExpectedOutcome string         `json:"expected_outcome"`
	BusinessTime    string         `json:"business_time"`
	Timezone        string         `json:"timezone"`
	Fields          []PreviewField `json:"fields"`
	Validation      design.Result  `json:"validation"`
	RuleTrace       []rules.Trace  `json:"rule_trace"`
}

type designSnapshot struct {
	definition model.FlowDefinition
	entity     *entity.EntityDetail
	form       map[string]any
	fill       map[string]any
	flow       []map[string]any
	specs      []FormFieldSpec
}

// ValidateFlowDesign 收集流程设计中的独立问题，不写入设计或版本。
func ValidateFlowDesign(
	db *gorm.DB,
	actor Actor,
	id int64,
	input DesignCheckInput,
) (design.Result, error) {
	snapshot, normalizeIssues, err := loadDesignSnapshot(db, actor, id, input.SaveDefinitionDesignInput)
	if err != nil {
		return design.Result{}, err
	}
	issues := append([]design.Issue{}, normalizeIssues...)
	formBroken := hasStructureIssue(issues, "form.structure_invalid", "form.field_invalid")
	flowBroken := hasStructureIssue(issues, "flow.structure_invalid")
	if snapshot.definition.Type != model.FlowKindNormal && len(snapshot.flow) > 0 && !flowBroken {
		var fieldTypes map[string]string
		if !formBroken {
			fieldTypes = formFieldTypesFromSpecs(snapshot.specs)
		}
		issues = append(issues, collectFlowIssues(snapshot.flow, fieldTypes)...)
		if !formBroken {
			issues = append(
				issues,
				collectFlowDataFlowIssues(
					snapshot.flow, snapshot.specs, snapshot.definition.EntityID,
				)...,
			)
		}
		issues = append(
			issues,
			collectAdvancedFlowIssuesForDefinition(
				db, snapshot.definition.ID, snapshot.definition.EntityID, snapshot.flow,
			)...,
		)
	}
	if !formBroken {
		issues = append(issues, collectFormIssues(snapshot.form)...)
		issues = append(issues, formRulesValidationIssues(snapshot.form, snapshot.specs)...)
		issues = append(issues, formFormulasValidationIssuesForDefinition(
			db, snapshot.definition.ID, snapshot.form, snapshot.specs, snapshot.entity,
		)...)
	}
	issues = dedupeAndSortIssues(issues)
	return design.NormalizeResult(issues), nil
}

// PreviewFlowDesign 按实体字段策略与节点权限交集返回可见字段、原因和试填结果。
func PreviewFlowDesign(
	db *gorm.DB,
	actor Actor,
	id int64,
	input PreviewInput,
) (*PreviewResult, error) {
	snapshot, normalizeIssues, err := loadDesignSnapshot(db, actor, id, input.DesignCheckInput.SaveDefinitionDesignInput)
	if err != nil {
		return nil, err
	}
	// 自建表单的未保存字段只在内存预览中补齐；不写实体元数据、物理列或权限。
	if snapshot.definition.FormMode == model.FlowFormModeSelf && snapshot.entity != nil {
		snapshot.entity = previewSelfFormFields(snapshot.entity, snapshot.specs)
	}
	identityUID := input.IdentityUID
	if identityUID == 0 {
		identityUID = actor.UID
	}
	var user model.User
	if err := db.First(&user, identityUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("预览身份不存在或已失效")
		}
		return nil, err
	}
	if user.Status != model.UserStatusEnabled {
		return nil, errors.New("预览身份已失效")
	}
	if user.ID == actor.UID {
		user.IsSuper = actor.IsSuper
	}
	identitySuper := user.IsSuper
	displayName := strings.TrimSpace(user.Nickname)
	if displayName == "" {
		displayName = strings.TrimSpace(user.Username)
	}
	if snapshot.entity == nil {
		return nil, errors.New("流程未绑定实体，无法试填")
	}
	session := flowSimulationSession{
		db: db, actor: actor, snapshot: snapshot,
		identity: FlowSimulationIdentity{
			UID: user.ID, Name: displayName,
			DeptID: user.DeptID, ApplicantDeptID: user.DeptID,
			IsSuper: identitySuper,
		},
	}
	lookupGuard := session.actorLookupReadGuard()
	viewPolicy, err := session.operationPolicy("can_view")
	if err != nil {
		return nil, err
	}
	viewVisibility := entity.NewFieldVisibility(viewPolicy, snapshot.entity.Fields)
	entityViewAllowed, err := session.operationAllowedAs(session.applicantPrincipal(), "can_view")
	if err != nil {
		return nil, err
	}
	if input.NodeID == "" && input.Operation == "can_create" {
		for _, node := range snapshot.flow {
			if flowNodeTypeOf(node) == FlowNodeTypeNumStart {
				input.NodeID = flowNodeIDOf(node)
				break
			}
		}
	}
	operation := strings.TrimSpace(input.Operation)
	if operation == "" {
		switch snapshotNodeType(snapshot, input.NodeID) {
		case FlowNodeTypeNumStart:
			operation = "can_create"
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
			operation = "can_edit"
		default:
			operation = "can_view"
		}
	}
	if operation != "can_view" && operation != "can_create" && operation != "can_edit" {
		return nil, fmt.Errorf("预览操作类型不合法：%s", operation)
	}
	operationAllowed, err := session.operationAllowedAs(session.applicantPrincipal(), operation)
	if err != nil {
		return nil, err
	}
	operationPolicy, err := session.operationPolicy(operation)
	if err != nil {
		return nil, err
	}
	operationVisibility := entity.NewFieldVisibility(
		operationPolicy, snapshot.entity.Fields,
	)
	formulaTargets, _ := formFormulaTargets(snapshot.form)
	inputTestData := input.TestData
	if inputTestData == nil {
		inputTestData = map[string]any{}
	}
	fieldByCode := make(map[string]model.EntityField, len(snapshot.entity.Fields))
	for _, field := range snapshot.entity.Fields {
		fieldByCode[field.Field] = field
	}
	nodePermissions, nodeFound := previewNodePermissions(snapshot, input.NodeID)
	if input.NodeID != "" && !nodeFound {
		return nil, fmt.Errorf("预览节点不存在：%s", input.NodeID)
	}
	device := strings.TrimSpace(input.Device)
	if device == "" {
		device = "desktop"
	}
	expectedOutcome := "approval"
	if snapshot.definition.Type == model.FlowKindNormal {
		expectedOutcome = "direct_complete"
	}
	result := &PreviewResult{
		ClientRevision:  input.ClientRevision,
		Device:          device,
		IdentityUID:     identityUID,
		NodeID:          input.NodeID,
		FlowType:        snapshot.definition.Type,
		ExpectedOutcome: expectedOutcome,
		Fields:          make([]PreviewField, 0, len(snapshot.specs)),
	}
	validationIssues := append([]design.Issue{}, normalizeIssues...)
	initialValues := make(map[string]any, len(snapshot.specs))
	hasInitialValue := make(map[string]bool, len(snapshot.specs))
	ruleBase := make(map[string]rules.State, len(snapshot.specs))
	previewNow := apptime.Now()
	for _, spec := range snapshot.specs {
		if spec.Field == "" {
			continue
		}
		readable := entityViewAllowed && viewVisibility.CanRead(spec.Field) ||
			(operationAllowed && operationVisibility.CanRead(spec.Field))
		editable := operation != "can_view" && operationAllowed &&
			operationVisibility.CanWrite(spec.Field)
		if input.NodeID != "" {
			permission, exists := nodePermissions[spec.Field]
			switch {
			case permission == FieldStateHidden:
				readable = false
				editable = false
			case permission == FieldStateRead:
				editable = false
			case !exists && (len(nodePermissions) > 0 || snapshotNodeType(snapshot, input.NodeID) != FlowNodeTypeNumStart):
				editable = false
			}
		}
		ruleBase[spec.Field] = rules.State{
			Visible:  readable,
			Readonly: !editable,
			Required: isTruthy(spec.Validate["required"]) ||
				isTruthy(spec.Validate["require"]),
		}
		if entityField, exists := fieldByCode[spec.Field]; exists && entity.IsComputedField(entityField) {
			ruleBase[spec.Field] = rules.State{
				Visible:  readable,
				Readonly: true,
				Required: ruleBase[spec.Field].Required,
			}
		}
		if !readable {
			continue
		}
		if raw, exists := inputTestData[spec.Field]; exists && !entity.IsComputedField(fieldByCode[spec.Field]) && !formulaTargets[spec.Field] {
			if entityField, ok := fieldByCode[spec.Field]; ok && entityField.Type == "number" && raw != nil {
				if normalized, normalizeErr := formula.NormalizeNumber(raw); normalizeErr == nil {
					raw = normalized
				}
			}
			initialValues[spec.Field] = raw
			hasInitialValue[spec.Field] = true
		} else if entityField, exists := fieldByCode[spec.Field]; exists && !formulaTargets[spec.Field] {
			value := entity.ComputeDefaultAt(&entityField, identityUID, user.DeptID, previewNow)
			initialValues[spec.Field] = value
			hasInitialValue[spec.Field] = value != nil
		}
	}
	if len(input.Details) > 0 {
		if !operationAllowed || operation != "can_create" || input.NodeID != "" && snapshotNodeType(snapshot, input.NodeID) != FlowNodeTypeNumStart {
			return nil, entity.ErrNoPermission
		}
		for _, change := range input.Details {
			for _, relation := range snapshot.entity.Relations {
				if relation.ID != change.RelationID {
					continue
				}
				for _, field := range snapshot.entity.Fields {
					if field.ID == relation.FieldID {
						state := ruleBase[field.Field]
						if !state.Visible || state.Readonly {
							return nil, entity.ErrNoPermission
						}
					}
				}
			}
		}
		sampled, err := entity.WithDetailSamples(
			db, snapshot.entity, operationPolicy, input.Details,
			identityUID, user.DeptID, identitySuper,
			actor.UID, actor.IsSuper, previewNow, lookupGuard,
		)
		if err != nil {
			return nil, err
		}
		for name, state := range ruleBase {
			if value, ok := sampled.SampleAggregate(name); ok && state.Visible && operationPolicy.CanRead(name) {
				initialValues[name] = value
				hasInitialValue[name] = true
			}
		}
	}
	ruleIssues := formRulesValidationIssues(snapshot.form, snapshot.specs)
	ruleIssues = append(ruleIssues, formFormulasValidationIssuesForDefinition(
		db, snapshot.definition.ID, snapshot.form, snapshot.specs, snapshot.entity,
	)...)
	validationIssues = append(validationIssues, ruleIssues...)
	var ruleEvaluation rules.Evaluation
	var formulaConfigs []formula.Config
	ruleDesignValid := true
	for _, issue := range ruleIssues {
		if issue.Severity == design.SeverityError {
			ruleDesignValid = false
			break
		}
	}
	ruleList, ruleErr := formRulesFromDesign(snapshot.form)
	previewVariables, variablesErr := entity.RuleVariablesAt(
		db, identityUID, user.DeptID, previewNow,
	)
	if variablesErr != nil {
		return nil, variablesErr
	}
	formulaReadable := func(name string) bool {
		if state, exists := ruleBase[name]; exists {
			return state.Visible
		}
		return entityViewAllowed && viewVisibility.CanRead(name) ||
			(operationAllowed && operationVisibility.CanRead(name))
	}
	if ruleDesignValid && ruleErr == nil {
		var formulaErr error
		formulaConfigs, formulaErr = formFormulasFromDesign(snapshot.form)
		if formulaErr != nil {
			validationIssues = append(validationIssues, design.Issue{
				Rule: "form.formula_structure_invalid", Severity: design.SeverityError,
				Step: "form", Path: "form_json.designer.formulas", Message: formulaErr.Error(),
			})
			ruleDesignValid = false
		}
	}
	if ruleDesignValid && ruleErr == nil {
		lookupPolicies, lookupErr := runtimeLookupFieldPolicies(
			db, snapshot.entity, identityUID, identitySuper,
		)
		if lookupErr != nil {
			return nil, lookupErr
		}
		visibleRules := previewReadableRules(ruleList, ruleBase, lookupPolicies)
		ruleEvaluation, _, ruleErr = evaluateConvergentFormRules(
			snapshot.entity,
			visibleRules,
			// 试填应与发起/审批运行态一致：模拟页面加载、字段变更与提交，
			// 不执行仅按钮触发的动作。正式写入仍保持提交规则入口。
			[]string{rules.TriggerPageLoad, rules.TriggerFieldChange, rules.TriggerSubmit},
			formulaConfigs,
			ruleBase,
			initialValues,
			identityUID,
			user.DeptID,
			previewNow,
			previewVariables,
			formulaReadable,
			func(action rules.Action, current map[string]any) (any, bool, error) {
				return resolveFormLookupValueWithGuard(
					db, snapshot.entity, action, current,
					identityUID, user.DeptID, identitySuper, lookupGuard,
				)
			},
		)
		if ruleErr != nil {
			var convergenceErr *formConvergenceError
			issueRule := "form.rule_evaluation_invalid"
			issuePath := "form_json.designer.rules"
			message := ruleErr.Error()
			if errors.As(ruleErr, &convergenceErr) {
				message = convergenceErr.err.Error()
				switch convergenceErr.stage {
				case formConvergenceFormulaStage:
					issueRule = "form.formula_evaluation_invalid"
					issuePath = "form_json.designer.formulas"
				case formConvergenceStabilityStage:
					issueRule = "form.dependency_not_converged"
					issuePath = "form_json.designer"
				}
			}
			validationIssues = append(validationIssues, design.Issue{
				Rule: issueRule, Severity: design.SeverityError,
				Step: "form", Path: issuePath, Message: message,
			})
			ruleDesignValid = false
		} else {
			result.RuleTrace = ruleEvaluation.Trace
		}
	}
	formulaSensitive := map[string]bool{}
	if ruleDesignValid {
		formulaSensitive = formulaTargetsDependingOnHidden(
			snapshot.entity, formulaConfigs, formulaReadable,
		)
	}
	for _, spec := range snapshot.specs {
		if spec.Field == "" {
			continue
		}
		readable := entityViewAllowed && viewVisibility.CanRead(spec.Field) ||
			(operationAllowed && operationVisibility.CanRead(spec.Field))
		if !readable {
			continue
		}
		entityState := FieldStateRead
		entityReason := "当前身份对该操作只读"
		if operation != "can_view" && operationAllowed && operationVisibility.CanWrite(spec.Field) {
			entityState = FieldStateEdit
			entityReason = "实体操作权限与字段策略允许编辑"
		} else if operationPolicy.Restricts {
			entityState = FieldStateRead
			entityReason = "实体字段策略只读"
		}
		nodeState := FieldStateEdit
		nodeReason := "旧节点未配置字段权限，沿用旧口径"
		if input.NodeID != "" {
			if permission, exists := nodePermissions[spec.Field]; exists {
				nodeState = permission
				nodeReason = fmt.Sprintf("节点权限为 %s", permission)
			} else if len(nodePermissions) > 0 || snapshotNodeType(snapshot, input.NodeID) != FlowNodeTypeNumStart {
				nodeState = FieldStateRead
				nodeReason = "节点未单独放开该字段，按只读处理"
			}
		}
		state := lowerFieldState(entityState, nodeState)
		if !entityViewAllowed && !(operationAllowed && operationVisibility.CanRead(spec.Field)) {
			state = FieldStateHidden
			entityReason = "当前身份没有实体查看权限"
		}
		required := isTruthy(spec.Validate["required"]) || isTruthy(spec.Validate["require"])
		reasons := []string{entityReason, nodeReason}
		dynamicState, dynamic := ruleEvaluation.States[spec.Field]
		if ruleDesignValid && dynamic {
			if !dynamicState.Visible {
				state = FieldStateHidden
				reasons = append(reasons, "联动规则隐藏字段")
			}
			if dynamicState.Readonly && state == FieldStateEdit {
				state = FieldStateRead
				reasons = append(reasons, "联动规则设为只读")
			}
			if dynamicState.Required {
				required = true
				reasons = append(reasons, "联动规则设为必填")
			}
			if dynamicState.Hint != "" {
				reasons = append(reasons, "提示："+dynamicState.Hint)
			}
		}
		effectiveValue := initialValues[spec.Field]
		hasValue := hasInitialValue[spec.Field]
		if ruleDesignValid {
			if value, exists := ruleEvaluation.Values[spec.Field]; exists {
				entityField, isEntityField := fieldByCode[spec.Field]
				computed := isEntityField && entity.IsComputedField(entityField)
				if !computed && !sameFormValue(initialValues[spec.Field], value) && state != FieldStateEdit {
					validationIssues = append(validationIssues, design.Issue{
						Rule: "preview.rule_write_forbidden", Severity: design.SeverityError,
						Step: "form", Field: spec.Field, Path: "form_json.designer.rules",
						Message: fmt.Sprintf("联动规则尝试写入只读字段 %s", spec.Title),
					})
				} else {
					effectiveValue = value
					hasValue = true
				}
			}
		}
		if entityField, exists := fieldByCode[spec.Field]; exists &&
			entityField.Type == "number" && effectiveValue != nil {
			if normalized, normalizeErr := formula.NormalizeNumber(effectiveValue); normalizeErr == nil {
				effectiveValue = normalized
			}
		}
		if formulaTargets[spec.Field] || entity.IsComputedField(fieldByCode[spec.Field]) {
			if state == FieldStateEdit {
				state = FieldStateRead
			}
			reasons = append(reasons, "计算字段由公式生成，只读")
		}
		if formulaSensitive[spec.Field] {
			effectiveValue = initialValues[spec.Field]
			hasValue = hasInitialValue[spec.Field]
		}
		field := PreviewField{
			Field:    spec.Field,
			Title:    spec.Title,
			Type:     spec.EntityType,
			State:    state,
			Visible:  state != FieldStateHidden,
			Editable: state == FieldStateEdit,
			Required: required && state != FieldStateHidden,
			Reasons:  reasons,
		}
		if field.Visible {
			if ruleDesignValid && dynamicState.Options != nil {
				field.AllowedOptions = &dynamicState.Options
				if hasValue && !isEmptyPreviewValue(effectiveValue) && !optionAllowed(dynamicState.Options, effectiveValue) {
					validationIssues = append(validationIssues, design.Issue{
						Rule: "preview.option_invalid", Severity: design.SeverityError,
						Step: "form", Field: spec.Field, Path: "form_json.designer.rules",
						Message: fmt.Sprintf("%s 的选项不在联动允许范围内，请重新选择", spec.Title),
					})
				}
			}
			if hasValue {
				field.Value = effectiveValue
			}
		}
		if field.Visible && hasValue && !isEmptyPreviewValue(effectiveValue) {
			if entityField, exists := fieldByCode[spec.Field]; exists {
				if validationErr := entity.ValidateFieldValue(&entityField, effectiveValue); validationErr != nil {
					validationIssues = append(validationIssues, design.Issue{
						Rule:     "preview.field_invalid",
						Severity: design.SeverityError,
						Step:     "form",
						Field:    spec.Field,
						Path:     "form_json.rule." + spec.Field,
						Message:  validationErr.Error(),
					})
				}
			}
		}
		if field.Visible && field.Editable && required && isEmptyPreviewValue(effectiveValue) {
			validationIssues = append(validationIssues, design.Issue{
				Rule:       "preview.field_required",
				Severity:   design.SeverityError,
				Step:       "form",
				Field:      spec.Field,
				Path:       "form_json.rule." + spec.Field,
				Message:    fmt.Sprintf("必填字段 %s 尚未填写", spec.Title),
				Suggestion: "填写预览字段或切换到可填写节点",
			})
		}
		result.Fields = append(result.Fields, field)
	}
	result.Validation = design.NormalizeResult(dedupeAndSortIssues(validationIssues))
	result.BusinessTime = previewNow.UTC().Format(time.RFC3339Nano)
	result.Timezone = apptime.Location.String()
	return result, nil
}

func previewReadableRules(
	ruleList []rules.Rule,
	base map[string]rules.State,
	lookupPolicies map[string]map[string]bool,
) []rules.Rule {
	visible := make([]rules.Rule, 0, len(ruleList))
	for _, rule := range ruleList {
		allowed := true
		for _, field := range rules.ReadFields(rule) {
			state, exists := base[field]
			if !exists || !state.Visible {
				allowed = false
				break
			}
		}
		if !allowed {
			continue
		}
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.Target == "" {
				allowed = false
				break
			}
			state, exists := base[action.Target]
			if !exists || !state.Visible {
				allowed = false
				break
			}
			if action.Action == rules.ActionFillLookup &&
				action.SourceField != "" && lookupPolicies != nil {
				targetFields, exists := lookupPolicies[action.LookupField]
				if !exists || !targetFields[action.SourceField] {
					allowed = false
					break
				}
			}
		}
		if allowed {
			visible = append(visible, rule)
		}
	}
	return visible
}

const (
	FieldStateHidden = "hidden"
	FieldStateRead   = "read"
	FieldStateEdit   = "edit"
)

// previewSelfFormFields supplies new draft-only scalar metadata for validation and
// formula evaluation. Existing (including disabled) fields keep their persisted
// identity and authorization; new relational fields need a saved relation.
func previewSelfFormFields(detail *entity.EntityDetail, specs []FormFieldSpec) *entity.EntityDetail {
	copyDetail := *detail
	copyDetail.Fields = append([]model.EntityField(nil), detail.Fields...)
	existing := make(map[string]bool, len(detail.Fields))
	for _, field := range detail.Fields {
		existing[field.Field] = true
	}
	for _, spec := range specs {
		if !spec.Sync || existing[spec.Field] || spec.Relation != nil {
			continue
		}
		copyDetail.Fields = append(copyDetail.Fields, model.EntityField{
			EntityID: detail.Entity.ID, Field: spec.Field, Type: spec.EntityType,
			Label: spec.Title, PropsJSON: spec.Props, ValidateJSON: spec.Validate,
			OptionsJSON: spec.Options, DefaultSource: spec.DefaultSource,
			Sort: spec.Sort, Status: model.FieldStatusEnabled,
		})
		existing[spec.Field] = true
	}
	return &copyDetail
}

func loadDesignSnapshot(
	db *gorm.DB,
	actor Actor,
	id int64,
	input SaveDefinitionDesignInput,
) (*designSnapshot, []design.Issue, error) {
	modelDefinition, err := loadDefinitionByID(db, id)
	if err != nil {
		return nil, nil, err
	}
	if err := requireDefinitionManage(modelDefinition, actor); err != nil {
		return nil, nil, err
	}
	detail, err := GetDefinitionDetail(db, id)
	if err != nil {
		return nil, nil, err
	}
	snapshot := &designSnapshot{definition: *modelDefinition}
	if input.FormJSON != nil {
		snapshot.form = input.FormJSON
	} else if len(detail.FormJSON) > 0 {
		snapshot.form = detail.FormJSON
	} else {
		snapshot.form = map[string]any(detail.Definition.FormJSON)
	}
	if input.FillJSON != nil {
		snapshot.fill = input.FillJSON
	} else if len(detail.FillJSON) > 0 {
		snapshot.fill = detail.FillJSON
	} else {
		snapshot.fill = map[string]any(detail.Definition.FillJSON)
	}
	if input.FlowJSON != nil {
		snapshot.flow = input.FlowJSON
	} else if len(detail.Definition.FlowJSON) > 0 {
		snapshot.flow = detail.Definition.FlowJSON
	}
	if input.Type != nil {
		snapshot.definition.Type = *input.Type
	}
	entityDetail, err := entity.GetEntity(db, snapshot.definition.EntityID)
	if err != nil {
		return nil, nil, err
	}
	snapshot.entity = entityDetail
	issues := make([]design.Issue, 0)
	if len(snapshot.form) > 0 {
		normalized, normalizeErr := normalizeFormJSON(snapshot.form)
		if normalizeErr != nil {
			issues = append(issues, design.Issue{
				Rule:     "form.structure_invalid",
				Severity: design.SeverityError,
				Step:     "form",
				Path:     "form_json",
				Message:  normalizeErr.Error(),
			})
		} else {
			snapshot.form = normalized
			specs, _, specErr := buildFormFieldSpecsForEntity(
				db, snapshot.definition.EntityID, normalized,
			)
			if specErr != nil {
				issues = append(issues, design.Issue{
					Rule:     "form.field_invalid",
					Severity: design.SeverityError,
					Step:     "form",
					Path:     "form_json.rule",
					Message:  specErr.Error(),
				})
			} else {
				snapshot.specs = specs
			}
		}
	} else if len(entityDetail.Fields) > 0 {
		filtered := make([]model.EntityField, 0, len(entityDetail.Fields))
		for _, field := range entityDetail.Fields {
			if field.Status == model.FieldStatusEnabled {
				filtered = append(filtered, field)
			}
		}
		copyDetail := *entityDetail
		copyDetail.Fields = filtered
		snapshot.form = formJSONFromEntity(&copyDetail)
		specs, _, specErr := buildFormFieldSpecsForEntity(
			db, snapshot.definition.EntityID, snapshot.form,
		)
		if specErr != nil {
			return nil, nil, specErr
		}
		snapshot.specs = specs
	}
	if len(snapshot.fill) > 0 {
		cfg := NormalizeFillConfig(snapshot.fill)
		if validateErr := ValidateFillConfig(cfg); validateErr != nil {
			issues = append(issues, design.Issue{
				Rule:     "fill.config_invalid",
				Severity: design.SeverityError,
				Step:     "fill",
				Path:     "fill_json",
				Message:  validateErr.Error(),
			})
		}
	}
	if len(snapshot.flow) > 0 && snapshot.definition.Type != model.FlowKindNormal {
		normalized, normalizeErr := normalizeFlowJSON(snapshot.flow)
		if normalizeErr != nil {
			issues = append(issues, design.Issue{
				Rule:     "flow.structure_invalid",
				Severity: design.SeverityError,
				Step:     "flow",
				Path:     "flow_json",
				Message:  normalizeErr.Error(),
			})
		} else {
			snapshot.flow = normalized
		}
	}
	return snapshot, issues, nil
}

func collectFlowIssues(nodes []map[string]any, fieldTypes map[string]string) []design.Issue {
	issues := make([]design.Issue, 0)
	byID := make(map[string]map[string]any, len(nodes))
	startIDs := make([]string, 0, 1)
	approvalCount, endCount := 0, 0
	for index, node := range nodes {
		id := flowNodeIDOf(node)
		if id == "" {
			issues = append(issues, design.Issue{
				Rule:     "node.key_missing",
				Severity: design.SeverityError,
				Step:     "flow",
				Path:     fmt.Sprintf("flow_json[%d].nodeId", index),
				Message:  "节点缺少稳定标识",
			})
			continue
		}
		if _, duplicate := byID[id]; duplicate {
			issues = append(issues, design.Issue{
				Rule:     "node.key_duplicate",
				Severity: design.SeverityError,
				Step:     "flow",
				NodeID:   id,
				Path:     fmt.Sprintf("flow_json[%d].nodeId", index),
				Message:  fmt.Sprintf("节点标识 %s 重复", id),
			})
			continue
		}
		byID[id] = node
		nodeType := flowNodeTypeOf(node)
		if !validFlowNodeTypeNumbers[nodeType] {
			issues = append(issues, design.Issue{
				Rule:     "node.type_invalid",
				Severity: design.SeverityError,
				Step:     "flow",
				NodeID:   id,
				Path:     fmt.Sprintf("flow_json[%d].nodeType", index),
				Message:  fmt.Sprintf("节点 %s 类型缺失或不受支持", id),
			})
		}
		switch nodeType {
		case FlowNodeTypeNumStart:
			startIDs = append(startIDs, id)
		case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle:
			approvalCount++
		case FlowNodeTypeNumEnd:
			endCount++
		}
	}
	if len(startIDs) == 0 {
		issues = append(issues, design.Issue{
			Rule:     "flow.start_missing",
			Severity: design.SeverityError,
			Step:     "flow",
			Message:  "流程缺少发起节点",
		})
	} else if len(startIDs) > 1 {
		issues = append(issues, design.Issue{
			Rule:     "flow.start_multiple",
			Severity: design.SeverityError,
			Step:     "flow",
			NodeID:   startIDs[1],
			Message:  "流程只能有一个发起节点",
		})
	}
	if approvalCount == 0 {
		issues = append(issues, design.Issue{
			Rule:     "flow.approval_missing",
			Severity: design.SeverityError,
			Step:     "flow",
			Message:  "审批流程缺少审批节点",
		})
	}
	if endCount == 0 {
		issues = append(issues, design.Issue{
			Rule:     "flow.end_missing",
			Severity: design.SeverityError,
			Step:     "flow",
			Message:  "流程缺少结束节点",
		})
	}
	titleSeen := make(map[string]string)
	for index, node := range nodes {
		id := flowNodeIDOf(node)
		title := strings.TrimSpace(firstString(node, "nodeName", "node_name"))
		if title != "" {
			if previous, duplicate := titleSeen[title]; duplicate && previous != id {
				issues = append(issues, design.Issue{
					Rule:       "node.name_duplicate",
					Severity:   design.SeveritySuggestion,
					Step:       "flow",
					NodeID:     id,
					Path:       fmt.Sprintf("flow_json[%d].nodeName", index),
					Message:    fmt.Sprintf("节点名称“%s”重复", title),
					Suggestion: "使用能区分职责的节点名称",
				})
			}
			titleSeen[title] = id
		}
		for _, target := range flowNodeOutgoingTargets(node) {
			if _, exists := byID[target]; !exists {
				issues = append(issues, design.Issue{
					Rule:       "flow.edge_target_missing",
					Severity:   design.SeverityError,
					Step:       "flow",
					NodeID:     id,
					Path:       fmt.Sprintf("flow_json[%d].nodeTo", index),
					Message:    fmt.Sprintf("节点 %s 指向不存在的节点 %s", id, target),
					Suggestion: "重新选择后续节点",
				})
			}
		}
		nodeType := flowNodeTypeOf(node)
		if nodeType != FlowNodeTypeNumEnd && len(normalizeNodeToValue(node["nodeTo"])) == 0 {
			issues = append(issues, design.Issue{
				Rule:       "flow.next_missing",
				Severity:   design.SeverityError,
				Step:       "flow",
				NodeID:     id,
				Path:       fmt.Sprintf("flow_json[%d].nodeTo", index),
				Message:    fmt.Sprintf("节点 %s 缺少后续节点", id),
				Suggestion: "连接后续节点或在结束节点终止",
			})
		}
		prop := flowNodePropertyOf(node)
		if rawPerms, exists := prop["fieldPrems"]; exists && rawPerms != nil {
			permissions, ok := asSlice(rawPerms)
			if !ok {
				issues = append(issues, design.Issue{
					Rule:     "node.field_permission_invalid",
					Severity: design.SeverityError,
					Step:     "flow",
					NodeID:   id,
					Path:     fmt.Sprintf("flow_json[%d].nodeProperty.fieldPrems", index),
					Message:  "节点字段权限必须是数组",
				})
			} else {
				seenPermissions := map[string]struct{}{}
				for permissionIndex, rawPermission := range permissions {
					permission, ok := asMap(rawPermission)
					if !ok {
						issues = append(issues, design.Issue{
							Rule:     "node.field_permission_invalid",
							Severity: design.SeverityError,
							Step:     "flow",
							NodeID:   id,
							Path: fmt.Sprintf(
								"flow_json[%d].nodeProperty.fieldPrems[%d]",
								index, permissionIndex,
							),
							Message: "节点字段权限项不合法",
						})
						continue
					}
					field := firstString(permission, "fieldId", "field", "fieldKey")
					if field == "" {
						issues = append(issues, design.Issue{
							Rule:     "node.field_permission_invalid",
							Severity: design.SeverityError,
							Step:     "flow",
							NodeID:   id,
							Path: fmt.Sprintf(
								"flow_json[%d].nodeProperty.fieldPrems[%d].fieldId",
								index, permissionIndex,
							),
							Message: "节点字段权限缺少字段标识",
						})
						continue
					}
					if _, duplicate := seenPermissions[field]; duplicate {
						issues = append(issues, design.Issue{
							Rule:     "node.field_permission_duplicate",
							Severity: design.SeverityError,
							Step:     "flow",
							NodeID:   id,
							Field:    field,
							Path: fmt.Sprintf(
								"flow_json[%d].nodeProperty.fieldPrems[%d].fieldId",
								index, permissionIndex,
							),
							Message: fmt.Sprintf("节点字段权限重复配置 %s", field),
						})
					}
					seenPermissions[field] = struct{}{}
					if fieldTypes != nil {
						if _, exists := fieldTypes[field]; !exists {
							issues = append(issues, design.Issue{
								Rule:     "node.field_permission_field_invalid",
								Severity: design.SeverityError,
								Step:     "flow",
								NodeID:   id,
								Field:    field,
								Path: fmt.Sprintf(
									"flow_json[%d].nodeProperty.fieldPrems[%d].fieldId",
									index, permissionIndex,
								),
								Message: fmt.Sprintf("节点字段权限引用了不存在字段 %s", field),
							})
						}
					}
					permissionValue := strings.ToUpper(firstString(permission, "perm"))
					if permissionValue != "E" && permissionValue != "R" && permissionValue != "H" {
						issues = append(issues, design.Issue{
							Rule:     "node.field_permission_invalid",
							Severity: design.SeverityError,
							Step:     "flow",
							NodeID:   id,
							Field:    field,
							Path: fmt.Sprintf(
								"flow_json[%d].nodeProperty.fieldPrems[%d].perm",
								index, permissionIndex,
							),
							Message: fmt.Sprintf("字段 %s 的节点权限值不合法", field),
						})
					}
				}
			}
		}
		switch nodeType {
		case FlowNodeTypeNumCondition:
			defaultTarget := strings.TrimSpace(firstString(prop, "defaultTransitionNodeId", "defaultNodeId", "elseNodeId"))
			if defaultTarget == "" {
				issues = append(issues, design.Issue{
					Rule:       "condition.default_missing",
					Severity:   design.SeverityError,
					Step:       "flow",
					NodeID:     id,
					Path:       fmt.Sprintf("flow_json[%d].nodeProperty.defaultTransitionNodeId", index),
					Message:    fmt.Sprintf("条件节点 %s 缺少默认出口", id),
					Suggestion: "选择所有条件均未命中时的下一节点",
				})
			} else if _, exists := byID[defaultTarget]; !exists {
				issues = append(issues, design.Issue{
					Rule:       "condition.default_target_missing",
					Severity:   design.SeverityError,
					Step:       "flow",
					NodeID:     id,
					Path:       fmt.Sprintf("flow_json[%d].nodeProperty.defaultTransitionNodeId", index),
					Message:    fmt.Sprintf("条件节点 %s 的默认出口指向不存在节点 %s", id, defaultTarget),
					Suggestion: "重新选择默认出口",
				})
			}
			groups, _ := asSlice(prop["groupConditions"])
			issues = append(issues, conditionOverlapIssues(id, groups)...)
			for groupIndex, rawGroup := range groups {
				group, _ := asMap(rawGroup)
				target := strings.TrimSpace(firstString(group, "targetNodeId", "nodeTo"))
				if target == "" {
					issues = append(issues, design.Issue{
						Rule:     "condition.target_missing",
						Severity: design.SeverityError,
						Step:     "flow",
						NodeID:   id,
						Path: fmt.Sprintf(
							"flow_json[%d].nodeProperty.groupConditions[%d].targetNodeId",
							index, groupIndex,
						),
						Message: "条件组缺少流转目标",
					})
				} else if _, exists := byID[target]; !exists {
					issues = append(issues, design.Issue{
						Rule:     "condition.target_invalid",
						Severity: design.SeverityError,
						Step:     "flow",
						NodeID:   id,
						Path: fmt.Sprintf(
							"flow_json[%d].nodeProperty.groupConditions[%d].targetNodeId",
							index, groupIndex,
						),
						Message: fmt.Sprintf("条件组流转目标 %s 不存在", target),
					})
				}
				conditions, _ := asSlice(group["conditionList"])
				if len(conditions) == 0 {
					issues = append(issues, design.Issue{
						Rule:       "condition.group_empty",
						Severity:   design.SeveritySuggestion,
						Step:       "flow",
						NodeID:     id,
						Path:       fmt.Sprintf("flow_json[%d].nodeProperty.groupConditions[%d]", index, groupIndex),
						Message:    "条件组尚无条件",
						Suggestion: "补充条件或删除空分组",
					})
				}
				for conditionIndex, rawCondition := range conditions {
					condition, _ := asMap(rawCondition)
					field := firstString(condition, "field")
					op := firstString(condition, "op")
					if field == "" {
						continue
					}
					if fieldTypes != nil {
						if _, exists := fieldTypes[field]; !exists {
							issues = append(issues, design.Issue{
								Rule:     "condition.field_invalid",
								Severity: design.SeverityError,
								Step:     "flow",
								NodeID:   id,
								Field:    field,
								Path: fmt.Sprintf(
									"flow_json[%d].nodeProperty.groupConditions[%d].conditionList[%d].field",
									index, groupIndex, conditionIndex,
								),
								Message: fmt.Sprintf("条件引用了不存在的字段 %s", field),
							})
						}
					}
					if !validConditionOps[op] {
						issues = append(issues, design.Issue{
							Rule:     "condition.operator_invalid",
							Severity: design.SeverityError,
							Step:     "flow",
							NodeID:   id,
							Field:    field,
							Path: fmt.Sprintf(
								"flow_json[%d].nodeProperty.groupConditions[%d].conditionList[%d].op",
								index, groupIndex, conditionIndex,
							),
							Message: fmt.Sprintf("条件操作符 %s 不受支持", op),
						})
					}
				}
			}
		case FlowNodeTypeNumApproval:
			if !approvalNodeHasHandler(prop) {
				issues = append(issues, design.Issue{
					Rule:     "approval.assignee_missing",
					Severity: design.SeverityError,
					Step:     "flow",
					NodeID:   id,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.assigneeList", index,
					),
					Message:    fmt.Sprintf("审批节点 %s 未配置审批人", id),
					Suggestion: "选择人员、角色、部门负责人或表单人员来源",
				})
			}
		case FlowNodeTypeNumCC:
			assignees := normalizeAssigneeSafe(prop["assigneeList"])
			if len(assignees) == 0 {
				assignees = normalizeAssigneeSafe(prop["copyerAssigneeList"])
			}
			if len(assignees) == 0 {
				issues = append(issues, design.Issue{
					Rule:     "cc.assignee_missing",
					Severity: design.SeverityError,
					Step:     "flow",
					NodeID:   id,
					Path: fmt.Sprintf(
						"flow_json[%d].nodeProperty.copyerAssigneeList", index,
					),
					Message:    fmt.Sprintf("抄送节点 %s 未配置抄送对象", id),
					Suggestion: "选择抄送人员或角色",
				})
			}
		case FlowNodeTypeNumHandle, FlowNodeTypeNumUpdate:
			if err := validateAdvancedNodeConfig(FlowNodeDTO{
				NodeKey:          id,
				Type:             nodeTypeStringFromNum(nodeType),
				NodePropertyJSON: prop,
			}); err != nil {
				issues = append(issues, design.Issue{
					Rule:     "node.advanced_config_invalid",
					Severity: design.SeverityError,
					Step:     "flow",
					NodeID:   id,
					Path:     fmt.Sprintf("flow_json[%d].nodeProperty", index),
					Message:  err.Error(),
				})
			}
		}
	}
	if cycle := findFlowCycle(nodes); len(cycle) > 0 {
		issues = append(issues, design.Issue{
			Rule:       "flow.cycle",
			Severity:   design.SeverityError,
			Step:       "flow",
			NodeID:     cycle[0],
			Path:       "flow_json.nodeTo",
			Message:    "流程存在环路：" + strings.Join(cycle, " → "),
			Suggestion: "移除构成环路的连线",
		})
	}
	reachable := make(map[string]struct{}, len(nodes))
	queue := append([]string{}, startIDs...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if _, seen := reachable[id]; seen {
			continue
		}
		reachable[id] = struct{}{}
		for _, target := range flowNodeOutgoingTargets(byID[id]) {
			if _, exists := byID[target]; exists {
				queue = append(queue, target)
			}
		}
	}
	for index, node := range nodes {
		id := flowNodeIDOf(node)
		if _, ok := reachable[id]; !ok {
			issues = append(issues, design.Issue{
				Rule:     "flow.node_unreachable",
				Severity: design.SeverityError,
				Step:     "flow",
				NodeID:   id,
				Path:     fmt.Sprintf("flow_json[%d].nodeTo", index),
				Message:  fmt.Sprintf("节点 %s 无法从发起节点到达", id),
			})
		}
	}
	return issues
}

var validFlowNodeTypeNumbers = map[int]bool{
	FlowNodeTypeNumStart:     true,
	FlowNodeTypeNumApproval:  true,
	FlowNodeTypeNumCC:        true,
	FlowNodeTypeNumCondition: true,
	FlowNodeTypeNumHandle:    true,
	FlowNodeTypeNumUpdate:    true,
	FlowNodeTypeNumFork:      true,
	FlowNodeTypeNumJoin:      true,
	FlowNodeTypeNumDelay:     true,
	FlowNodeTypeNumSubflow:   true,
	FlowNodeTypeNumExternal:  true,
	FlowNodeTypeNumEnd:       true,
}

func hasStructureIssue(issues []design.Issue, rules ...string) bool {
	for _, issue := range issues {
		for _, rule := range rules {
			if issue.Rule == rule {
				return true
			}
		}
	}
	return false
}

func collectFormIssues(form map[string]any) []design.Issue {
	issues := make([]design.Issue, 0)
	rules, _ := asSlice(form["rule"])
	seen := make(map[string]struct{}, len(rules))
	for index, raw := range rules {
		rule, _ := asMap(raw)
		field := firstString(rule, "field")
		if field == "" {
			issues = append(issues, design.Issue{
				Rule:       "form.field_missing",
				Severity:   design.SeverityError,
				Step:       "form",
				Path:       fmt.Sprintf("form_json.rule[%d].field", index),
				Message:    "表单控件缺少字段标识",
				Suggestion: "选择或绑定实体字段",
			})
			continue
		}
		if _, duplicate := seen[field]; duplicate {
			issues = append(issues, design.Issue{
				Rule:     "form.field_duplicate",
				Severity: design.SeverityError,
				Step:     "form",
				Field:    field,
				Path:     fmt.Sprintf("form_json.rule[%d].field", index),
				Message:  fmt.Sprintf("表单字段 %s 重复绑定", field),
			})
		}
		seen[field] = struct{}{}
	}
	return issues
}

func issueFromFlowError(err error) design.Issue {
	issue := design.Issue{
		Severity: design.SeverityError,
		Step:     "flow",
		Message:  err.Error(),
		Rule:     "flow.invalid",
	}
	var validationErr *FlowValidationError
	if errors.As(err, &validationErr) {
		issue.Rule = validationErr.ErrorType
		if len(validationErr.Nodes) > 0 {
			issue.NodeID = validationErr.Nodes[0].NodeID
		}
	}
	return issue
}

func approvalNodeHasHandler(prop map[string]any) bool {
	handlerType, _ := intOf(prop["handlerType"])
	switch handlerType {
	case 1, 2, 3:
		return true
	case 4:
		return len(normalizeAssigneeSafe(prop["assigneeList"])) > 0
	case 6:
		return len(normalizeNodeToValue(prop["formMemberFieldIds"])) > 0
	default:
		return len(normalizeAssigneeSafe(prop["assigneeList"])) > 0
	}
}

func findFlowCycle(nodes []map[string]any) []string {
	adj := make(map[string][]string, len(nodes))
	for _, node := range nodes {
		adj[flowNodeIDOf(node)] = flowNodeOutgoingTargets(node)
	}
	state := map[string]int{}
	stack := make([]string, 0)
	var visit func(string) []string
	visit = func(id string) []string {
		state[id] = 1
		stack = append(stack, id)
		for _, next := range adj[id] {
			if state[next] == 0 {
				if cycle := visit(next); len(cycle) > 0 {
					return cycle
				}
			} else if state[next] == 1 {
				for index, item := range stack {
					if item == next {
						return append(append([]string{}, stack[index:]...), next)
					}
				}
			}
		}
		state[id] = 2
		stack = stack[:len(stack)-1]
		return nil
	}
	for _, node := range nodes {
		id := flowNodeIDOf(node)
		if state[id] == 0 {
			if cycle := visit(id); len(cycle) > 0 {
				return cycle
			}
		}
	}
	return nil
}

func conditionOverlapIssues(nodeID string, groups []any) []design.Issue {
	issues := make([]design.Issue, 0)
	parsed := make([]conditionDomain, 0, len(groups))
	for _, rawGroup := range groups {
		group, _ := asMap(rawGroup)
		conditions, _ := asSlice(group["conditionList"])
		parsed = append(parsed, buildConditionDomain(conditions))
	}
	for left := range parsed {
		for right := left + 1; right < len(parsed); right++ {
			a, b := parsed[left], parsed[right]
			if a.field == "" || a.field != b.field {
				continue
			}
			if !a.supported || !b.supported {
				issues = append(issues, design.Issue{
					Rule:       "condition.overlap_unknown",
					Severity:   design.SeverityWarning,
					Step:       "flow",
					NodeID:     nodeID,
					Field:      a.field,
					Path:       "nodeProperty.groupConditions",
					Message:    fmt.Sprintf("字段 %s 的条件组 %d 与 %d 含复杂表达式，无法静态确定是否重叠", a.field, left+1, right+1),
					Suggestion: "人工核对条件并覆盖试跑",
				})
				continue
			}
			if a.impossible || b.impossible {
				continue
			}
			if conditionDomainsOverlap(a, b) {
				issues = append(issues, design.Issue{
					Rule:       "condition.possibly_overlap",
					Severity:   design.SeverityWarning,
					Step:       "flow",
					NodeID:     nodeID,
					Field:      a.field,
					Path:       "nodeProperty.groupConditions",
					Message:    fmt.Sprintf("字段 %s 的条件组 %d 与 %d 区间可能重叠", a.field, left+1, right+1),
					Suggestion: "确认权重和条件范围，避免分流歧义",
				})
			}
		}
	}
	return issues
}

type conditionDomain struct {
	field      string
	supported  bool
	impossible bool
	values     map[any]struct{}
	excluded   map[any]struct{}
	hasRange   bool
	min        *big.Rat
	max        *big.Rat
	minInclude bool
	maxInclude bool
	emptyOnly  bool
	nonNull    bool
}

type conditionScalar struct {
	kind  string
	value string
}

func buildConditionDomain(conditions []any) conditionDomain {
	domain := conditionDomain{supported: true}
	for _, rawCondition := range conditions {
		condition, ok := asMap(rawCondition)
		if !ok {
			domain.supported = false
			return domain
		}
		field := firstString(condition, "field")
		if field == "" || (domain.field != "" && domain.field != field) {
			domain.supported = false
			return domain
		}
		domain.field = field
		op := firstString(condition, "op")
		switch op {
		case "empty":
			domain.emptyOnly = true
			if domain.nonNull || domain.hasRange {
				domain.impossible = true
			}
		case "not_empty":
			domain.nonNull = true
			if domain.emptyOnly {
				domain.impossible = true
			}
		case "eq":
			domain.intersectValues([]any{condition["value"]})
		case "in":
			values, ok := asSlice(condition["value"])
			if !ok {
				domain.supported = false
				return domain
			}
			domain.intersectValues(values)
		case "ne", "neq":
			if domain.excluded == nil {
				domain.excluded = make(map[any]struct{})
			}
			domain.excluded[canonicalConditionValue(condition["value"])] = struct{}{}
			domain.pruneExcludedValues()
		case "gt", "gte", "lt", "lte":
			value, numeric := decimal.Parse(condition["value"])
			if !numeric {
				domain.supported = false
				return domain
			}
			domain.addRange(op, value)
		default:
			domain.supported = false
			return domain
		}
		if domain.emptyOnly && domain.values != nil || domain.nonNull && domain.emptyOnly {
			domain.impossible = true
		}
	}
	if domain.field == "" ||
		(!domain.hasRange && domain.values == nil && domain.excluded == nil && !domain.emptyOnly && !domain.nonNull) {
		domain.supported = false
	}
	return domain
}

func (domain *conditionDomain) pruneExcludedValues() {
	if domain.values == nil || len(domain.excluded) == 0 {
		return
	}
	for value := range domain.values {
		if _, excluded := domain.excluded[value]; excluded {
			delete(domain.values, value)
		}
	}
	if len(domain.values) == 0 {
		domain.impossible = true
	}
}

func (domain *conditionDomain) intersectValues(values []any) {
	current := make(map[any]struct{}, len(values))
	for _, value := range values {
		current[canonicalConditionValue(value)] = struct{}{}
	}
	if domain.values == nil {
		domain.values = current
		return
	}
	for value := range domain.values {
		if _, exists := current[value]; !exists {
			delete(domain.values, value)
		}
	}
	if len(domain.values) == 0 || domain.emptyOnly {
		domain.impossible = true
	}
}

func (domain *conditionDomain) addRange(op string, value *big.Rat) {
	domain.hasRange = true
	domain.nonNull = true
	switch op {
	case "gt", "gte":
		include := op == "gte"
		if domain.min == nil || value.Cmp(domain.min) > 0 {
			domain.min = new(big.Rat).Set(value)
			domain.minInclude = include
		} else if value.Cmp(domain.min) == 0 {
			domain.minInclude = domain.minInclude && include
		}
	case "lt", "lte":
		include := op == "lte"
		if domain.max == nil || value.Cmp(domain.max) < 0 {
			domain.max = new(big.Rat).Set(value)
			domain.maxInclude = include
		} else if value.Cmp(domain.max) == 0 {
			domain.maxInclude = domain.maxInclude && include
		}
	}
	if domain.emptyOnly ||
		(domain.min != nil && domain.max != nil &&
			(domain.min.Cmp(domain.max) > 0 ||
				(domain.min.Cmp(domain.max) == 0 && !(domain.minInclude && domain.maxInclude)))) {
		domain.impossible = true
	}
}

func canonicalConditionValue(value any) any {
	if numeric, ok := decimal.Normalize(value); ok {
		return conditionScalar{kind: "number", value: numeric}
	}
	if scalar, ok := value.(conditionScalar); ok {
		return scalar
	}
	return conditionScalar{kind: fmt.Sprintf("%T", value), value: fmt.Sprint(value)}
}

func conditionDomainAccepts(domain conditionDomain, value any) bool {
	if domain.emptyOnly && value != nil {
		return false
	}
	if domain.nonNull && value == nil {
		return false
	}
	if domain.values != nil {
		if _, exists := domain.values[canonicalConditionValue(value)]; !exists {
			return false
		}
	}
	if domain.excluded != nil {
		if _, excluded := domain.excluded[canonicalConditionValue(value)]; excluded {
			return false
		}
	}
	if domain.hasRange {
		numeric, ok := decimal.Parse(value)
		if !ok {
			return false
		}
		if domain.min != nil &&
			(numeric.Cmp(domain.min) < 0 ||
				(numeric.Cmp(domain.min) == 0 && !domain.minInclude)) {
			return false
		}
		if domain.max != nil &&
			(numeric.Cmp(domain.max) > 0 ||
				(numeric.Cmp(domain.max) == 0 && !domain.maxInclude)) {
			return false
		}
	}
	return true
}

func conditionDomainsOverlap(left, right conditionDomain) bool {
	if left.values != nil {
		for value := range left.values {
			if conditionDomainAccepts(right, value) {
				return true
			}
		}
		return false
	}
	if right.values != nil {
		for value := range right.values {
			if conditionDomainAccepts(left, value) {
				return true
			}
		}
		return false
	}
	if left.emptyOnly {
		return conditionDomainAccepts(right, nil)
	}
	if right.emptyOnly {
		return conditionDomainAccepts(left, nil)
	}
	if !left.hasRange || !right.hasRange {
		return true
	}
	if left.min != nil && right.max != nil &&
		(left.min.Cmp(right.max) > 0 ||
			(left.min.Cmp(right.max) == 0 && !(left.minInclude && right.maxInclude))) {
		return false
	}
	if right.min != nil && left.max != nil &&
		(right.min.Cmp(left.max) > 0 ||
			(right.min.Cmp(left.max) == 0 && !(right.minInclude && left.maxInclude))) {
		return false
	}
	return true
}

func previewNodePermissions(snapshot *designSnapshot, nodeID string) (map[string]string, bool) {
	if nodeID == "" {
		return map[string]string{}, true
	}
	for _, node := range snapshot.flow {
		if flowNodeIDOf(node) != nodeID {
			continue
		}
		prop := flowNodePropertyOf(node)
		raw, exists := prop["fieldPrems"]
		if !exists || raw == nil {
			return map[string]string{}, true
		}
		result := make(map[string]string)
		items, _ := asSlice(raw)
		for _, rawItem := range items {
			item, _ := asMap(rawItem)
			field := firstString(item, "fieldId", "field", "fieldKey")
			if field == "" {
				continue
			}
			permission := strings.ToLower(firstString(item, "perm"))
			switch permission {
			case "e":
				result[field] = FieldStateEdit
			case "r":
				result[field] = FieldStateRead
			case "h":
				result[field] = FieldStateHidden
			}
		}
		return result, true
	}
	return map[string]string{}, false
}

func snapshotNodeType(snapshot *designSnapshot, nodeID string) int {
	for _, node := range snapshot.flow {
		if flowNodeIDOf(node) == nodeID {
			return flowNodeTypeOf(node)
		}
	}
	return 0
}

func lowerFieldState(left, right string) string {
	rank := map[string]int{
		FieldStateHidden: 0,
		FieldStateRead:   1,
		FieldStateEdit:   2,
	}
	if rank[right] < rank[left] {
		return right
	}
	return left
}

func isTruthy(value any) bool {
	converted, _ := value.(bool)
	return converted
}

func isEmptyPreviewValue(value any) bool {
	if value == nil {
		return true
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	}
	return reflect.ValueOf(value).Kind() == reflect.Slice && reflect.ValueOf(value).Len() == 0
}

func dedupeAndSortIssues(issues []design.Issue) []design.Issue {
	return design.NormalizeIssues(issues)
}
