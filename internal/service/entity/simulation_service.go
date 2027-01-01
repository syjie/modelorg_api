package entity

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
)

// SimulationActor 是发起模拟的真实操作者。
type SimulationActor struct {
	UID     int64
	DeptID  int64
	IsSuper bool
}

// EntitySimulationInput 是实体只读模拟的选择项。
type EntitySimulationInput struct {
	IdentityUID int64          `json:"identity_uid"`
	Operation   string         `json:"operation"`
	RecordID    int64          `json:"record_id"`
	Sample      map[string]any `json:"sample"`
	RecordScope string         `json:"record_scope"`
	FixedTime   string         `json:"fixed_time"`
}

// SimulationIdentity 是本次模拟采用的固定身份。
type SimulationIdentity struct {
	UID     int64  `json:"uid"`
	Name    string `json:"name"`
	DeptID  int64  `json:"dept_id"`
	IsSuper bool   `json:"is_super"`
}

// SimulationCheck 解释一项权限或业务边界检查。
type SimulationCheck struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Allowed bool   `json:"allowed"`
	Message string `json:"message"`
}

// SimulationField 是一个字段在模拟中的权限与分阶段值。
type SimulationField struct {
	Field        string   `json:"field"`
	Title        string   `json:"title"`
	Type         string   `json:"type"`
	Visible      bool     `json:"visible"`
	Editable     bool     `json:"editable"`
	Required     bool     `json:"required"`
	Reasons      []string `json:"reasons"`
	HasInput     bool     `json:"has_input"`
	Input        any      `json:"input,omitempty"`
	Default      any      `json:"default,omitempty"`
	RuleValue    any      `json:"rule_value,omitempty"`
	FormulaValue any      `json:"formula_value,omitempty"`
	Final        any      `json:"final,omitempty"`
	Diff         any      `json:"diff,omitempty"`
	Generated    string   `json:"generated,omitempty"`
	Validation   []string `json:"validation"`
}

// SimulationRelationCheck 是关联选择校验结果。
type SimulationRelationCheck struct {
	RelationID   int64  `json:"relation_id"`
	Field        string `json:"field"`
	TargetEntity int64  `json:"target_entity_id"`
	Allowed      bool   `json:"allowed"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

// SimulationRelationImpact 是删除操作可能影响的一项关系。
type SimulationRelationImpact struct {
	RelationID     int64  `json:"relation_id"`
	ParentRecordID int64  `json:"parent_record_id"`
	Type           string `json:"type"`
	Name           string `json:"name"`
	Direction      string `json:"direction"`
	Count          int64  `json:"count"`
	Cascade        bool   `json:"cascade"`
	Message        string `json:"message"`
}

// SimulationDeleteImpact 汇总删除预览。
type SimulationDeleteImpact struct {
	RelationCount int64                      `json:"relation_count"`
	RecordCount   int64                      `json:"record_count"`
	Relations     []SimulationRelationImpact `json:"relations"`
}

// SimulationRecordScope 解释测试身份对所选归属范围的记录级权限。
type SimulationRecordScope struct {
	Configured string `json:"configured"`
	Requested  string `json:"requested"`
	Allowed    bool   `json:"allowed"`
	Message    string `json:"message"`
}

// EntitySimulationResult 是实体模拟返回，不包含真实写入能力。
type EntitySimulationResult struct {
	EntityID       int64                     `json:"entity_id"`
	Operation      string                    `json:"operation"`
	Identity       SimulationIdentity        `json:"identity"`
	Allowed        bool                      `json:"allowed"`
	FixedTime      string                    `json:"fixed_time"`
	RecordScope    SimulationRecordScope     `json:"record_scope"`
	GeneratedTitle string                    `json:"generated_title,omitempty"`
	TitleRedacted  bool                      `json:"title_redacted,omitempty"`
	Checks         []SimulationCheck         `json:"checks"`
	Fields         []SimulationField         `json:"fields"`
	Relations      []SimulationRelationCheck `json:"relations"`
	DeleteImpact   *SimulationDeleteImpact   `json:"delete_impact,omitempty"`
	Validation     design.Result             `json:"validation"`
	PreviewOnly    bool                      `json:"preview_only"`
}

// SimulateEntity 在只读会话中解释实体操作、字段写入和关联影响。
func SimulateEntity(
	db *gorm.DB,
	actor SimulationActor,
	entityID int64,
	input EntitySimulationInput,
) (*EntitySimulationResult, error) {
	operation := strings.TrimSpace(input.Operation)
	permission, ok := simulationOperationPermission(operation)
	if !ok {
		return nil, fmt.Errorf("模拟操作类型不合法：%s", operation)
	}
	fixedTime, err := simulationFixedTime(input.FixedTime)
	if err != nil {
		return nil, err
	}
	db = apptime.WithDB(db, fixedTime)
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	identityUID := input.IdentityUID
	if identityUID <= 0 {
		identityUID = actor.UID
	}
	var user model.User
	if err := db.First(&user, identityUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("模拟身份不存在")
		}
		return nil, err
	}
	if user.Status != model.UserStatusEnabled {
		return nil, errors.New("模拟身份已失效")
	}
	if actor.UID == identityUID {
		user.IsSuper = actor.IsSuper
	}
	result := &EntitySimulationResult{
		EntityID:  entityID,
		Operation: operation,
		Identity: SimulationIdentity{
			UID: user.ID, Name: firstNonEmpty(user.Nickname, user.Username),
			DeptID: user.DeptID, IsSuper: user.IsSuper,
		},
		FixedTime:   fixedTime.Format(time.RFC3339),
		Checks:      []SimulationCheck{},
		Fields:      []SimulationField{},
		Relations:   []SimulationRelationCheck{},
		PreviewOnly: true,
	}
	issues := make([]design.Issue, 0)
	addIssue := func(rule, field, path, message string) {
		issues = append(issues, design.Issue{
			Rule: rule, Severity: design.SeverityError, Step: "runtime",
			EntityID: entityID, Field: field, Path: path, Message: message,
		})
	}
	statusOK := detail.Entity.Status == model.EntityStatusPublished
	result.Checks = append(result.Checks, SimulationCheck{
		Kind: "entity_status", Code: "entity.published", Allowed: statusOK,
		Message: simulationAllowedText(statusOK, "实体已发布", "实体未发布，与真实运行不一致"),
	})
	if !statusOK {
		addIssue("entity.not_published", "", "status", "实体未发布，不能模拟真实运行")
	}

	menuAllowed, err := simulationMenuAllowed(db, identityUID, user.IsSuper, entityID)
	if err != nil {
		return nil, err
	}
	operatorMenuAllowed := true
	if actor.UID != identityUID && !actor.IsSuper && actor.UID > 0 {
		operatorMenuAllowed, err = simulationMenuAllowed(db, actor.UID, false, entityID)
		if err != nil {
			return nil, err
		}
	}
	menuAllowed = menuAllowed && operatorMenuAllowed
	result.Checks = append(result.Checks, SimulationCheck{
		Kind: "menu", Code: "menu.entity_target", Allowed: menuAllowed,
		Message: simulationAllowedText(menuAllowed, "测试身份和操作者均可进入实体", "菜单未授权或超出当前操作者权限"),
	})
	if !menuAllowed {
		addIssue("menu.not_authorized", "", "menu", "没有该实体的应用菜单权限")
	}

	roleErr := CanAccessEntity(db, detail.Entity, identityUID, user.IsSuper, permission)
	roleAllowed := roleErr == nil
	if roleErr != nil && !errors.Is(roleErr, ErrNoPermission) {
		return nil, roleErr
	}
	operatorRoleAllowed := true
	if actor.UID != identityUID && !actor.IsSuper && actor.UID > 0 {
		operatorErr := CanAccessEntity(db, detail.Entity, actor.UID, false, permission)
		operatorRoleAllowed = operatorErr == nil
		if operatorErr != nil && !errors.Is(operatorErr, ErrNoPermission) {
			return nil, operatorErr
		}
	}
	roleAllowed = roleAllowed && operatorRoleAllowed
	result.Checks = append(result.Checks, SimulationCheck{
		Kind: "role", Code: "role." + permission, Allowed: roleAllowed,
		Message: simulationAllowedText(roleAllowed, "角色授权允许该操作", "角色未授予该实体操作权限，或超出当前操作者上限"),
	})
	if !roleAllowed {
		addIssue("role.not_authorized", "", "acl", "角色不允许执行该实体操作")
	}

	policy, err := LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, identityUID, user.IsSuper, permission,
	)
	if err != nil {
		return nil, err
	}
	viewPolicy, err := LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, identityUID, user.IsSuper, "can_view",
	)
	if err != nil {
		return nil, err
	}
	if actor.UID != identityUID && !actor.IsSuper && actor.UID > 0 {
		actorPolicy, policyErr := LoadRuntimeFieldPolicyForOperation(
			db, detail.Entity, detail.Fields, actor.UID, false, permission,
		)
		if policyErr != nil {
			return nil, policyErr
		}
		policy = restrictSimulationPolicy(policy, actorPolicy)
		actorViewPolicy, viewErr := LoadRuntimeFieldPolicyForOperation(
			db, detail.Entity, detail.Fields, actor.UID, false, "can_view",
		)
		if viewErr != nil {
			return nil, viewErr
		}
		viewPolicy = restrictSimulationPolicy(viewPolicy, actorViewPolicy)
	}

	rawRecord, recordFound, err := loadSimulationRecord(db, detail.Entity, input.RecordID)
	if err != nil {
		return nil, err
	}
	needsRecord := operation == "view" || operation == "edit" || operation == "delete"
	if input.RecordID > 0 && !recordFound && needsRecord {
		addIssue("record.not_found", "", "record_id", "模拟记录不存在或已删除")
		result.Checks = append(result.Checks, SimulationCheck{
			Kind: "record_scope", Code: "record.not_found", Allowed: false,
			Message: "模拟记录不存在或已删除",
		})
	}
	if input.RecordID <= 0 && (operation == "view" || operation == "edit" || operation == "delete") {
		addIssue("record.required", "", "record_id", "该操作必须选择一条记录")
	}
	requestedScope := strings.TrimSpace(input.RecordScope)
	if requestedScope == "" {
		requestedScope = simulationDefaultScope(detail.Entity.AclMode)
	}
	scopeAllowed, scopeMessage := simulationRecordScope(
		detail.Entity, user, requestedScope, rawRecord, recordFound,
	)
	if scopeAllowed && actor.UID != identityUID && !actor.IsSuper && actor.UID > 0 {
		actorUser := model.User{ID: actor.UID, DeptID: actor.DeptID}
		scopeAllowed, scopeMessage = simulationRecordScope(
			detail.Entity, actorUser, requestedScope, rawRecord, recordFound,
		)
	}
	result.RecordScope = SimulationRecordScope{
		Configured: detail.Entity.AclMode, Requested: requestedScope,
		Allowed: scopeAllowed, Message: scopeMessage,
	}
	result.Checks = append(result.Checks, SimulationCheck{
		Kind: "record_scope", Code: "record." + requestedScope, Allowed: scopeAllowed,
		Message: scopeMessage,
	})
	if !scopeAllowed {
		addIssue("record.out_of_scope", "", "record_scope", scopeMessage)
	}
	permissionAllowed := statusOK && menuAllowed && roleAllowed && scopeAllowed
	if (operation == "view" || operation == "edit" || operation == "delete") &&
		(!recordFound || input.RecordID <= 0) {
		permissionAllowed = false
	}
	result.Allowed = permissionAllowed

	fieldsByCode := fieldIndex(detail.Fields)
	sample := cloneMap(input.Sample)
	if sample == nil {
		sample = map[string]any{}
	}
	inputProvided := make(map[string]bool, len(sample))
	for name := range sample {
		inputProvided[name] = true
		if name == "title" {
			continue
		}
		if _, exists := fieldsByCode[name]; !exists {
			addIssue("field.unknown", name, "sample."+name, fmt.Sprintf("字段 %s 不存在或已停用", name))
		}
	}
	if inputProvided["title"] && detail.Entity.TitleField != "" &&
		detail.Entity.TitleField != "title" && !policy.CanWrite(detail.Entity.TitleField) {
		addIssue("field.readonly", "title", "sample.title", "没有生成标题字段的写权限")
		delete(sample, "title")
	}

	oldValues := map[string]any{}
	if operation == "view" || operation == "edit" || operation == "delete" {
		oldValues = recordRuleValues(detail.Fields, rawRecord)
	}
	working := cloneMap(oldValues)
	defaults := map[string]any{}
	fieldValuesValid := true
	if operation == "create" || operation == "import" {
		working = cloneMap(sample)
		for index := range detail.Fields {
			field := &detail.Fields[index]
			if field.Status != model.FieldStatusEnabled || field.Type == "masterDetail" ||
				field.Type == "serial" {
				continue
			}
			if value, exists := working[field.Field]; exists && !isEmpty(value) {
				continue
			}
			defaultValue := ComputeDefaultAt(field, identityUID, user.DeptID, fixedTime)
			if defaultValue != nil {
				defaults[field.Field] = defaultValue
				working[field.Field] = defaultValue
			}
		}
	} else if operation == "edit" {
		if recordFound || !needsRecord {
			for name, value := range sample {
				if _, exists := fieldsByCode[name]; exists {
					working[name] = value
				}
			}
		}
	}

	if permissionAllowed && (operation == "create" || operation == "edit" || operation == "import") {
		for name := range sample {
			field, exists := fieldsByCode[name]
			if !exists {
				continue
			}
			if !IsRuleWritableField(field) {
				if operation == "import" &&
					(field.Type == "masterDetail" || field.Type == "serial" || IsComputedField(field)) {
					delete(working, name)
					continue
				}
				addIssue("field.readonly", name, "sample."+name,
					fmt.Sprintf("%s 不可由当前写入入口手写", field.Label))
				delete(working, name)
				continue
			}
			if !policy.CanWrite(name) {
				addIssue("field.readonly", name, "sample."+name,
					fmt.Sprintf("没有字段 %s 的写权限", field.Label))
				if operation == "edit" {
					if oldValue, exists := oldValues[name]; exists {
						working[name] = oldValue
					} else {
						delete(working, name)
					}
				} else {
					delete(working, name)
				}
			}
		}
	}

	ruleValues := cloneMap(working)
	finalValues := cloneMap(working)
	if permissionAllowed && (operation == "create" || operation == "edit" || operation == "import") {
		submittedChanges := make(map[string]bool, len(detail.Fields))
		var evaluationChanges map[string]bool
		if operation == "edit" {
			evaluationChanges = make(map[string]bool, len(detail.Fields))
		}
		for _, field := range detail.Fields {
			if field.Status != model.FieldStatusEnabled || !policy.CanWrite(field.Field) ||
				!IsRuleWritableField(field) {
				continue
			}
			current, exists := working[field.Field]
			if !exists {
				continue
			}
			if operation == "edit" {
				if !sameJSONValue(oldValues[field.Field], current) {
					submittedChanges[field.Field] = true
					evaluationChanges[field.Field] = true
				}
				continue
			}
			if inputProvided[field.Field] {
				submittedChanges[field.Field] = true
				continue
			}
			if exists {
				submittedChanges[field.Field] = true
			}
		}
		variables, variableErr := RuleVariablesAt(db, identityUID, user.DeptID, fixedTime)
		if variableErr != nil {
			return nil, variableErr
		}
		ruleValues, err = ApplyEntityRulesAt(
			db, detail, policy, working, identityUID, user.DeptID,
			submittedChanges, fixedTime, variables,
		)
		if err != nil {
			addIssue("rule.evaluation_failed", "", "rules", err.Error())
			ruleValues = cloneMap(working)
			finalValues = cloneMap(working)
		} else {
			finalValues, err = EvaluateEntityValues(
				db, detail, policy, working, identityUID, user.DeptID,
				user.IsSuper, evaluationChanges,
			)
			if err != nil {
				addIssue("rule.evaluation_failed", "", "rules", err.Error())
				finalValues = cloneMap(ruleValues)
			}
		}
	}

	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		readable := viewPolicy.CanRead(field.Field) && FieldValueReadable(viewPolicy, detail.Fields, field.Field)
		if operation != "view" {
			readable = readable || (policy.CanRead(field.Field) && FieldValueReadable(policy, detail.Fields, field.Field))
		}
		if !permissionAllowed {
			readable = false
		}
		editable := permissionAllowed && operation != "view" && operation != "delete" &&
			policy.CanWrite(field.Field) && IsRuleWritableField(field)
		required := ruleBool(field.ValidateJSON, "required") || ruleBool(field.ValidateJSON, "require")
		reasons := []string{}
		if !viewPolicy.CanRead(field.Field) && !policy.CanRead(field.Field) {
			reasons = append(reasons, "字段策略未授权")
		} else if readable {
			reasons = append(reasons, "字段策略允许查看")
		} else {
			reasons = append(reasons, "公式依赖的源字段不可见，结果按受限处理")
		}
		if IsComputedField(field) {
			editable = false
			reasons = append(reasons, "计算字段由服务端公式生成")
		} else if !IsRuleWritableField(field) {
			editable = false
			reasons = append(reasons, "系统字段、流水号或明细字段只读")
		} else if !editable && operation != "view" && operation != "delete" {
			reasons = append(reasons, "字段只读或角色无写权限")
		}
		item := SimulationField{
			Field: field.Field, Title: field.Label, Type: field.Type,
			Visible: readable, Editable: editable, Required: required,
			Reasons: reasons, Validation: []string{},
		}
		if inputProvided[field.Field] && readable {
			item.HasInput = true
			item.Input = normalizeSimulationValue(field, sample[field.Field])
		}
		if value, exists := defaults[field.Field]; exists && readable {
			item.Default = normalizeSimulationValue(field, value)
		}
		if value, exists := ruleValues[field.Field]; exists && readable &&
			!sameJSONValue(working[field.Field], value) {
			item.RuleValue = normalizeSimulationValue(field, value)
		}
		if value, exists := finalValues[field.Field]; exists && readable {
			if IsComputedField(field) && !sameJSONValue(ruleValues[field.Field], value) {
				item.FormulaValue = normalizeSimulationValue(field, value)
			}
			item.Final = normalizeSimulationValue(field, value)
			if operation == "edit" && !sameJSONValue(oldValues[field.Field], value) {
				item.Diff = map[string]any{
					"before": normalizeSimulationValue(field, oldValues[field.Field]),
					"after":  normalizeSimulationValue(field, value),
				}
			}
		}
		if field.Type == "serial" && (operation == "create" || operation == "import") && readable {
			item.Generated = "提交时由流水号服务生成；本次模拟不查询或占用序号"
		}
		skipFieldValidation := field.Type == "masterDetail" || field.Type == "serial" ||
			(operation == "import" && IsComputedField(field))
		if permissionAllowed && isSimulationMutation(operation) && !skipFieldValidation {
			if validationErr := validateFieldValue(&field, finalValues[field.Field]); validationErr != nil {
				fieldValuesValid = false
				item.Validation = append(item.Validation, validationErr.Error())
				addIssue("field.validation_failed", field.Field, "sample."+field.Field, validationErr.Error())
			}
		}
		result.Fields = append(result.Fields, item)
	}

	result.Relations, err = simulationRelationChecks(
		db, detail, actor, identityUID, user.DeptID, user.IsSuper,
		permissionAllowed, operation, inputProvided, oldValues, finalValues, policy,
	)
	if err != nil {
		return nil, err
	}
	relationsValid := true
	for _, relation := range result.Relations {
		if !relation.Allowed {
			relationsValid = false
			addIssue("relation.invalid", relation.Field, "relations."+fmt.Sprint(relation.RelationID), relation.Message)
		}
	}
	if operation == "delete" && recordFound && permissionAllowed {
		var deleteIssues []design.Issue
		result.DeleteImpact, deleteIssues, err = simulationDeleteImpact(
			db, detail, actor, identityUID, user.DeptID, user.IsSuper, input.RecordID,
		)
		if err != nil {
			return nil, err
		}
		issues = append(issues, deleteIssues...)
		if len(deleteIssues) > 0 {
			relationsValid = false
		}
	}
	if !relationsValid && isSimulationMutation(operation) {
		for index := range result.Fields {
			result.Fields[index].RuleValue = nil
			result.Fields[index].FormulaValue = nil
			result.Fields[index].Final = nil
			result.Fields[index].Diff = nil
		}
		result.Allowed = false
	}
	if !relationsValid && operation == "delete" {
		result.Allowed = false
	}
	if permissionAllowed && relationsValid && fieldValuesValid && isSimulationMutation(operation) {
		uniqueIssues, uniqueErr := simulationUniqueIssues(
			db, detail, finalValues, input.RecordID, operation,
		)
		if uniqueErr != nil {
			return nil, uniqueErr
		}
		if len(uniqueIssues) > 0 {
			issues = append(issues, uniqueIssues...)
		}
	}
	if permissionAllowed && relationsValid && fieldValuesValid && isSimulationMutation(operation) {
		title := simulationGeneratedTitle(
			detail, sample, finalValues, rawRecord, operation,
		)
		if len([]rune(title)) > 255 {
			addIssue("title.too_long", "", "title", ErrTitleTooLong.Error())
			result.Allowed = false
		}
		if !simulationTitleReadable(viewPolicy, policy, detail) {
			result.TitleRedacted = true
		} else {
			result.GeneratedTitle = title
		}
	}
	relationCheck := SimulationCheck{
		Kind: "relation", Code: "relation.valid", Allowed: true,
		Message: "本次操作未发现阻断性的关联问题",
	}
	if !permissionAllowed {
		relationCheck = SimulationCheck{
			Kind: "relation", Code: "relation.not_evaluated", Allowed: false,
			Message: "操作权限未通过，不计算或返回关联诊断",
		}
	} else if !relationsValid {
		relationCheck = SimulationCheck{
			Kind: "relation", Code: "relation.invalid", Allowed: false,
			Message: "存在不可提交的关联选择或删除影响",
		}
	}
	result.Checks = append(result.Checks, relationCheck)
	result.Validation = design.NormalizeResult(issues)
	if !result.Validation.Valid {
		result.Allowed = false
		result.GeneratedTitle = ""
		if isSimulationMutation(operation) {
			for index := range result.Fields {
				result.Fields[index].RuleValue = nil
				result.Fields[index].FormulaValue = nil
				result.Fields[index].Final = nil
				result.Fields[index].Diff = nil
			}
		}
	}
	return result, nil
}

func isSimulationMutation(operation string) bool {
	return operation == "create" || operation == "edit" || operation == "import"
}

func simulationOperationPermission(operation string) (string, bool) {
	switch operation {
	case "view":
		return "can_view", true
	case "create", "import":
		return "can_create", true
	case "edit":
		return "can_edit", true
	case "delete":
		return "can_delete", true
	default:
		return "", false
	}
}

func simulationFixedTime(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return apptime.Now(), nil
	}
	fixed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, errors.New("fixed_time 必须是 RFC3339 时间")
	}
	return fixed.In(apptime.Location), nil
}

func simulationMenuAllowed(
	db *gorm.DB,
	uid int64,
	isSuper bool,
	entityID int64,
) (bool, error) {
	if isSuper {
		return true, nil
	}
	roleIDs, err := UserRoleIDs(db, uid)
	if err != nil || len(roleIDs) == 0 {
		return false, err
	}
	var count int64
	err = db.Table("ya_menu AS m").
		Joins("JOIN ya_role_menu AS rm ON rm.menu_id = m.id").
		Joins("JOIN ya_role AS r ON r.id = rm.role_id").
		Where("rm.role_id IN ? AND r.status = ? AND m.status = ? AND m.target_type = ? AND m.target_id = ?",
			roleIDs, 1, 1, model.MenuTargetTypeEntity, entityID).
		Count(&count).Error
	return count > 0, err
}

func restrictSimulationPolicy(base, cap RuntimeFieldPolicy) RuntimeFieldPolicy {
	if !base.Restricts && !cap.Restricts {
		return base
	}
	keys := make(map[string]struct{}, len(base.Access)+len(cap.Access))
	for key := range base.Access {
		keys[key] = struct{}{}
	}
	for key := range cap.Access {
		keys[key] = struct{}{}
	}
	result := RuntimeFieldPolicy{Restricts: true, Access: make(map[string]string, len(keys))}
	rank := func(value string) int {
		switch value {
		case FieldAccessEdit:
			return 2
		case FieldAccessRead:
			return 1
		default:
			return 0
		}
	}
	value := func(access string) string {
		switch access {
		case FieldAccessEdit:
			return FieldAccessEdit
		case FieldAccessRead:
			return FieldAccessRead
		default:
			return FieldAccessHidden
		}
	}
	for key := range keys {
		baseValue, capValue := base.Access[key], cap.Access[key]
		if !base.Restricts {
			baseValue = FieldAccessEdit
		}
		if !cap.Restricts {
			capValue = FieldAccessEdit
		}
		if rank(baseValue) <= rank(capValue) {
			result.Access[key] = value(baseValue)
		} else {
			result.Access[key] = value(capValue)
		}
	}
	return result
}

func loadSimulationRecord(
	db *gorm.DB,
	e *model.Entity,
	recordID int64,
) (map[string]any, bool, error) {
	if recordID <= 0 {
		return map[string]any{}, false, nil
	}
	var row map[string]any
	err := db.Table(EntityTableName(e.APIName)).
		Where("id = ? AND is_deleted = 0", recordID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return map[string]any{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func simulationRecordScope(
	e *model.Entity,
	user model.User,
	requested string,
	row map[string]any,
	recordFound bool,
) (bool, string) {
	switch requested {
	case "own", "dept", "all":
	default:
		return false, fmt.Sprintf("归属范围 %q 不合法，只支持 own、dept、all", requested)
	}
	if !scopeAllowed(e.AclMode, requested, false) {
		return false, fmt.Sprintf("实体按 %s 限制归属，测试身份不能访问所选 %s 范围", e.AclMode, requested)
	}
	if !recordFound {
		return true, fmt.Sprintf("未选择真实记录；样例按 %s 归属范围解释", requested)
	}
	if user.IsSuper {
		return true, "测试身份为超级管理员，不受记录归属限制"
	}
	owner, _ := toInt64Safe(row["owner"])
	ownerDept, _ := toInt64Safe(row["owner_dept"])
	switch e.AclMode {
	case model.AclModePrivate:
		if owner != user.ID {
			return false, "记录归属其他用户，实体按 private 模式拒绝访问"
		}
	case model.AclModeDept:
		if ownerDept != user.DeptID {
			return false, "记录归属其他部门，实体按 dept 模式拒绝访问"
		}
	}
	switch requested {
	case "own":
		if owner != user.ID {
			return false, "所选 own 范围只允许记录归属测试身份本人"
		}
	case "dept":
		if ownerDept != user.DeptID {
			return false, "所选 dept 范围只允许记录归属测试身份所在部门"
		}
	}
	return true, "记录归属满足实体、测试身份和所选范围"
}

func simulationDefaultScope(mode string) string {
	switch mode {
	case model.AclModePrivate:
		return "own"
	case model.AclModeDept:
		return "dept"
	default:
		return "all"
	}
}

func simulationAllowedText(allowed bool, yes, no string) string {
	if allowed {
		return yes
	}
	return no
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func normalizeSimulationValue(field model.EntityField, value any) any {
	if field.Type == "number" && value != nil {
		if normalized, err := formula.NormalizeNumber(value); err == nil {
			return normalized
		}
	}
	return value
}

func simulationGeneratedTitle(
	detail *EntityDetail,
	sample, values, oldRecord map[string]any,
	operation string,
) string {
	if operation == "edit" {
		if title, sync := updatedRecordTitle(detail.Entity, detail.Fields, values, sample); sync {
			return title
		}
		if title, exists := sample["title"]; exists && !isEmpty(title) {
			return toStr(title)
		}
		if title, exists := oldRecord["title"]; exists {
			return toStr(title)
		}
		return ""
	}
	return titleOf(values, detail.Fields, map[string]any{}, detail.Entity)
}

func simulationTitleReadable(
	viewPolicy, operationPolicy RuntimeFieldPolicy,
	detail *EntityDetail,
) bool {
	return EntityTitleReadable(viewPolicy, detail.Entity, detail.Fields) ||
		EntityTitleReadable(operationPolicy, detail.Entity, detail.Fields)
}

func simulationRelationChecks(
	db *gorm.DB,
	detail *EntityDetail,
	actor SimulationActor,
	uid, deptID int64,
	isSuper bool,
	evaluate bool,
	operation string,
	inputProvided map[string]bool,
	oldValues, values map[string]any,
	policy RuntimeFieldPolicy,
) ([]SimulationRelationCheck, error) {
	result := make([]SimulationRelationCheck, 0)
	for _, relation := range detail.Relations {
		if relation.Type != "lookup" {
			continue
		}
		field, exists := fieldsByID(detail.Fields)[relation.FieldID]
		if !exists || field.Status != model.FieldStatusEnabled {
			continue
		}
		if operation == "delete" {
			continue
		}
		expose := policy.CanRead(field.Field) &&
			FieldValueReadable(policy, detail.Fields, field.Field)
		relevant := false
		switch operation {
		case "view":
			relevant = expose
		case "create", "import", "edit":
			relevant = (inputProvided[field.Field] && policy.CanWrite(field.Field)) ||
				!sameJSONValue(oldValues[field.Field], values[field.Field])
		default:
			continue
		}
		if !relevant {
			continue
		}
		check := SimulationRelationCheck{
			RelationID: relation.ID, Field: field.Field,
			TargetEntity: relation.TargetEntityID, Allowed: true,
			Code: "relation.not_selected", Message: "未选择关联记录",
		}
		raw, selected := values[field.Field]
		if !selected || isEmpty(raw) {
			if expose {
				result = append(result, check)
			}
			continue
		}
		if !evaluate {
			if expose {
				check.Allowed = false
				check.Code = "relation.not_evaluated"
				check.Message = "操作权限未通过，不能判断关联记录是否可提交"
				result = append(result, check)
			}
			continue
		}
		err := validateLookupReferences(
			db, detail.Entity, detail.Fields, uid, deptID, isSuper,
			map[string]any{field.Field: raw},
		)
		if err == nil && actor.UID != uid && !actor.IsSuper && actor.UID > 0 {
			err = validateLookupReferences(
				db, detail.Entity, detail.Fields, actor.UID, actor.DeptID, false,
				map[string]any{field.Field: raw},
			)
		}
		if err != nil {
			if errors.Is(err, ErrNoPermission) || errors.Is(err, ErrValidateFailed) {
				check.Allowed = false
				check.Code = "relation.invalid"
				check.Message = err.Error()
				if !expose {
					check = SimulationRelationCheck{
						Allowed: false, Code: "relation.invalid",
						Message: "服务端规则生成的隐藏关联不满足关联约束",
					}
				}
			} else {
				return nil, err
			}
		} else {
			if !expose {
				continue
			}
			check.Code = "relation.valid"
			check.Message = "关联目标存在、可读且满足范围与过滤条件"
		}
		result = append(result, check)
	}
	return result, nil
}

func fieldsByID(fields []model.EntityField) map[int64]model.EntityField {
	result := make(map[int64]model.EntityField, len(fields))
	for _, field := range fields {
		result[field.ID] = field
	}
	return result
}

// CheckSimulatedWrite 在内存规则求值后复核关联范围和新记录唯一键，不占用实际键值。
func CheckSimulatedWrite(
	db *gorm.DB, detail *EntityDetail, actor, principal SimulationActor, policy RuntimeFieldPolicy,
	oldValues, values map[string]any, changed map[string]bool,
) ([]design.Issue, error) {
	checks, err := simulationRelationChecks(db, detail, actor, principal.UID, principal.DeptID,
		principal.IsSuper, true, "create", changed, oldValues, values, policy)
	if err != nil {
		return nil, err
	}
	var issues []design.Issue
	for _, check := range checks {
		if !check.Allowed {
			issues = append(issues, design.Issue{
				Rule: check.Code, Severity: design.SeverityError, Field: check.Field,
				Path: "form." + check.Field, Message: check.Message,
			})
		}
	}
	if detail.Entity.Status == model.EntityStatusDraft {
		return issues, nil
	}
	conflicts, err := simulationUniqueIssues(db, detail, values, 0, "create")
	if err != nil {
		return nil, err
	}
	for _, conflict := range conflicts {
		conflict.Message = "模拟记录未通过实体唯一性检查"
		issues = append(issues, conflict)
	}
	return issues, nil
}

func simulationUniqueIssues(
	db *gorm.DB,
	detail *EntityDetail,
	values map[string]any,
	recordID int64,
	operation string,
) ([]design.Issue, error) {
	var rules []model.EntityUniqueRule
	if err := db.Where("entity_id = ? AND enabled = true", detail.Entity.ID).
		Order("id ASC").Find(&rules).Error; err != nil {
		return nil, err
	}
	issues := make([]design.Issue, 0)
	for _, rule := range rules {
		items, itemErr := uniqueRuleFields(detail.Fields, rule.FieldsJSON)
		if itemErr != nil {
			issues = append(issues, design.Issue{
				Rule: "unique_rule.invalid", Severity: design.SeverityError, Step: "validation",
				EntityID: detail.Entity.ID, Path: "unique_rules." + rule.RuleKey,
				Message: itemErr.Error(),
			})
			continue
		}
		if rule.IgnoreEmpty {
			skip := false
			for _, item := range items {
				if simulationUniqueValueEmpty(item, simulatedColumnInput(values[item.field.Field])) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		query := db.Table(EntityTableName(detail.Entity.APIName))
		if !rule.IncludeDeleted {
			query = query.Where("is_deleted = 0")
		}
		if operation == "edit" && recordID > 0 {
			query = query.Where("id <> ?", recordID)
		}
		for _, item := range items {
			value := simulatedColumnInput(values[item.field.Field])
			condition, arg, conditionErr := simulationUniqueCondition(
				item, value, rule.IgnoreCase,
			)
			if conditionErr != nil {
				query = nil
				issues = append(issues, design.Issue{
					Rule: "unique.preview_invalid", Severity: design.SeverityError,
					Step: "validation", EntityID: detail.Entity.ID, Field: item.field.Field,
					Path: "unique_rules." + rule.RuleKey, Message: conditionErr.Error(),
				})
				break
			}
			if arg == nil {
				query = query.Where(condition)
			} else {
				query = query.Where(condition, arg)
			}
		}
		if query == nil {
			continue
		}
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			issues = append(issues, design.Issue{
				Rule: "unique.conflict", Severity: design.SeverityError, Step: "validation",
				EntityID: detail.Entity.ID, Path: "unique_rules." + rule.RuleKey,
				Message: fmt.Sprintf("违反唯一规则“%s”，已有 %d 条匹配记录", rule.Name, count),
			})
		}
	}
	return issues, nil
}

// 模拟写入先按 CreateRecord 的空值口径转换，已存文本的索引比较仍保留空格。
func simulatedColumnInput(value any) any {
	if isEmpty(value) {
		return nil
	}
	return value
}

func simulationUniqueValueEmpty(item uniqueRuleField, value any) bool {
	if item.field.Type == "switch" {
		return false // 未填或清空时实际列写入 false。
	}
	if value == nil {
		return true
	}
	switch item.field.Type {
	case "input", "textarea", "richtext", "select", "radio", "serial", "dataSource", "region":
		return toStr(value) == ""
	case "lookup", "member", "department":
		id, err := toInt64Safe(value)
		return err == nil && id == 0
	default:
		return false
	}
}

func simulationUniqueCondition(
	item uniqueRuleField,
	value any,
	ignoreCase bool,
) (string, any, error) {
	column := quoteEntityColumn(item.column)
	if simulationUniqueValueEmpty(item, value) {
		switch {
		case item.isText:
			return "(" + column + " IS NULL OR " + column + " = '')", nil, nil
		case item.field.Type == "lookup" || item.field.Type == "member" ||
			item.field.Type == "department":
			return "(" + column + " IS NULL OR " + column + " = 0)", nil, nil
		default:
			return column + " IS NULL", nil, nil
		}
	}
	converted, err := convertForInsert(&item.field, value)
	if err != nil {
		return "", nil, err
	}
	physical, exists := converted[item.column]
	if !exists {
		return "", nil, fmt.Errorf("唯一字段 %s 无法映射到物理列", item.field.Field)
	}
	if ignoreCase && item.isText {
		return "LOWER(CAST(" + column + " AS TEXT)) = LOWER(?)",
			toStr(physical), nil
	}
	return column + " = ?", physical, nil
}

func quoteEntityColumn(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func simulationDeleteImpact(
	db *gorm.DB,
	detail *EntityDetail,
	actor SimulationActor,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
) (*SimulationDeleteImpact, []design.Issue, error) {
	result := &SimulationDeleteImpact{Relations: []SimulationRelationImpact{}}
	if recordID <= 0 {
		return result, nil, nil
	}
	issues := make([]design.Issue, 0)
	if err := simulationCollectDeleteImpact(
		db, detail.Entity.ID, recordID, actor, uid, deptID, isSuper, 1, result, &issues,
	); err != nil {
		return nil, nil, err
	}
	var incoming []model.EntityRelation
	if err := db.Where("target_entity_id = ? AND type = ?", detail.Entity.ID, "lookup").
		Find(&incoming).Error; err != nil {
		return nil, nil, err
	}
	for _, relation := range incoming {
		var source model.Entity
		if err := db.First(&source, relation.EntityID).Error; err != nil {
			return nil, nil, err
		}
		if source.Status == model.EntityStatusDraft {
			continue
		}
		var field model.EntityField
		if err := db.First(&field, relation.FieldID).Error; err != nil {
			return nil, nil, err
		}
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		var count int64
		if err := db.Table(EntityTableName(source.APIName)).
			Where(quoteEntityColumn(field.Field+"_id")+" = ? AND is_deleted = 0", recordID).
			Count(&count).Error; err != nil {
			return nil, nil, err
		}
		if count == 0 {
			continue
		}
		result.Relations = append(result.Relations, SimulationRelationImpact{
			RelationID: relation.ID, ParentRecordID: recordID,
			Type: relation.Type, Name: relation.RelationName,
			Direction: "incoming", Count: count, Cascade: false,
			Message: fmt.Sprintf("%s 中有 %d 条记录引用该记录，删除不会解除引用", source.Name, count),
		})
		result.RelationCount++
		result.RecordCount += count
	}
	sort.SliceStable(result.Relations, func(i, j int) bool {
		if result.Relations[i].Direction != result.Relations[j].Direction {
			return result.Relations[i].Direction < result.Relations[j].Direction
		}
		if result.Relations[i].RelationID != result.Relations[j].RelationID {
			return result.Relations[i].RelationID < result.Relations[j].RelationID
		}
		return result.Relations[i].ParentRecordID < result.Relations[j].ParentRecordID
	})
	return result, issues, nil
}

func simulationCollectDeleteImpact(
	db *gorm.DB,
	parentEntityID, parentRecordID int64,
	actor SimulationActor,
	uid, deptID int64,
	isSuper bool,
	depth int,
	result *SimulationDeleteImpact,
	issues *[]design.Issue,
) error {
	if depth > 8 {
		*issues = append(*issues, design.Issue{
			Rule: "relation.delete_blocked", Severity: design.SeverityError,
			Step: "delete", Path: "delete_impact",
			Message: "主从级联删除超过允许层级",
		})
		return nil
	}
	var relations []model.EntityRelation
	if err := db.Where(
		"entity_id = ? AND type IN ?",
		parentEntityID, MasterDetailRelationTypes(),
	).
		Order("id ASC").Find(&relations).Error; err != nil {
		return err
	}
	for _, relation := range relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		var child model.Entity
		if err := db.First(&child, relation.TargetEntityID).Error; err != nil {
			return err
		}
		if child.Status == model.EntityStatusDraft {
			continue
		}
		var childIDs []int64
		if err := db.Table(EntityTableName(child.APIName)).
			Where("master_id = ? AND is_deleted = 0", parentRecordID).
			Pluck("id", &childIDs).Error; err != nil {
			return err
		}
		if len(childIDs) == 0 {
			continue
		}
		count := int64(len(childIDs))
		message := fmt.Sprintf("%s 的 %d 条明细将受影响", child.Name, count)
		blocked := false
		if !relation.CascadeDelete {
			blocked = true
			message += "；未启用级联删除"
			*issues = append(*issues, design.Issue{
				Rule: "relation.delete_blocked", Severity: design.SeverityError,
				Step: "delete", EntityID: parentEntityID, RelationID: relation.ID,
				Path:    "delete_impact." + fmt.Sprint(relation.ID),
				Message: fmt.Sprintf("存在 %d 条主从明细，未启用级联删除", count),
			})
		} else {
			if err := simulationCanDeleteEntity(db, &child, actor, uid, isSuper); err != nil {
				blocked = true
				message += "；" + err.Error()
				*issues = append(*issues, design.Issue{
					Rule: "relation.delete_blocked", Severity: design.SeverityError,
					Step: "delete", EntityID: child.ID, RelationID: relation.ID,
					Path:    "delete_impact." + fmt.Sprint(relation.ID),
					Message: fmt.Sprintf("无权级联删除明细 %s：%v", child.Name, err),
				})
			}
			if !blocked {
				accessible, err := simulationAccessibleChildCount(
					db, &child, childIDs, uid, deptID, isSuper,
				)
				if err != nil {
					return err
				}
				if accessible != count {
					blocked = true
					message += "；部分明细不在测试身份可删除范围内"
					*issues = append(*issues, design.Issue{
						Rule: "relation.delete_blocked", Severity: design.SeverityError,
						Step: "delete", EntityID: child.ID, RelationID: relation.ID,
						Path:    "delete_impact." + fmt.Sprint(relation.ID),
						Message: "部分明细不在测试身份可删除范围内",
					})
				}
			}
			if !blocked && actor.UID != uid && !actor.IsSuper && actor.UID > 0 {
				accessible, err := simulationAccessibleChildCount(
					db, &child, childIDs, actor.UID, actor.DeptID, false,
				)
				if err != nil {
					return err
				}
				if accessible != count {
					blocked = true
					message += "；部分明细超出当前操作者可删除范围"
					*issues = append(*issues, design.Issue{
						Rule: "relation.delete_blocked", Severity: design.SeverityError,
						Step: "delete", EntityID: child.ID, RelationID: relation.ID,
						Path:    "delete_impact." + fmt.Sprint(relation.ID),
						Message: "部分明细超出当前操作者可删除范围",
					})
				}
			}
		}
		result.Relations = append(result.Relations, SimulationRelationImpact{
			RelationID: relation.ID, ParentRecordID: parentRecordID,
			Type: relation.Type, Name: relation.RelationName,
			Direction: "outgoing", Count: count, Cascade: relation.CascadeDelete,
			Message: message,
		})
		result.RelationCount++
		result.RecordCount += count
		if blocked || !relation.CascadeDelete {
			continue
		}
		for _, childID := range childIDs {
			if err := simulationCollectDeleteImpact(
				db, child.ID, childID, actor, uid, deptID, isSuper,
				depth+1, result, issues,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func simulationCanDeleteEntity(
	db *gorm.DB,
	child *model.Entity,
	actor SimulationActor,
	uid int64,
	isSuper bool,
) error {
	if err := CanAccessEntity(db, child, uid, isSuper, "can_delete"); err != nil {
		return err
	}
	if actor.UID != uid && !actor.IsSuper && actor.UID > 0 {
		return CanAccessEntity(db, child, actor.UID, false, "can_delete")
	}
	return nil
}

func simulationAccessibleChildCount(
	db *gorm.DB,
	child *model.Entity,
	childIDs []int64,
	uid, deptID int64,
	isSuper bool,
) (int64, error) {
	var count int64
	err := recordScope(db, child, uid, deptID, isSuper).
		Table(EntityTableName(child.APIName)).
		Where("id IN ? AND is_deleted = 0", childIDs).
		Count(&count).Error
	return count, err
}
