package entity

import (
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// RuntimeFieldPolicy 是当前账号在实体字段策略下的有效访问上限。
type RuntimeFieldPolicy struct {
	Restricts bool
	Access    map[string]string
}

func intersectRuntimeFieldPolicies(
	policies ...RuntimeFieldPolicy,
) RuntimeFieldPolicy {
	result := RuntimeFieldPolicy{Access: map[string]string{}}
	keys := map[string]struct{}{}
	for _, policy := range policies {
		if policy.Restricts {
			result.Restricts = true
		}
		for key := range policy.Access {
			keys[key] = struct{}{}
		}
	}
	rank := func(access string) int {
		switch access {
		case FieldAccessEdit:
			return 2
		case FieldAccessRead:
			return 1
		default:
			return 0
		}
	}
	for key := range keys {
		effectiveRank := 2
		for _, policy := range policies {
			if !policy.Restricts {
				continue
			}
			if current := rank(policy.Access[key]); current < effectiveRank {
				effectiveRank = current
			}
		}
		switch effectiveRank {
		case 2:
			result.Access[key] = FieldAccessEdit
		case 1:
			result.Access[key] = FieldAccessRead
		default:
			result.Access[key] = FieldAccessHidden
		}
	}
	return result
}

// CanRead 判断字段是否允许出现在响应、筛选、排序和导出中。
func (p RuntimeFieldPolicy) CanRead(field string) bool {
	if !p.Restricts {
		return true
	}
	access := p.Access[field]
	return access == FieldAccessRead || access == FieldAccessEdit
}

// CanWrite 判断字段是否允许由当前请求写入。
func (p RuntimeFieldPolicy) CanWrite(field string) bool {
	if !p.Restricts {
		return true
	}
	return p.Access[field] == FieldAccessEdit
}

// ReadableFields 仅返回当前账号可以查看的字段元数据。
func (p RuntimeFieldPolicy) ReadableFields(fields []model.EntityField) []model.EntityField {
	if !p.Restricts {
		return fields
	}
	allowed := make([]model.EntityField, 0, len(fields))
	for _, field := range fields {
		if p.CanRead(field.Field) {
			allowed = append(allowed, field)
		}
	}
	return allowed
}

type formulaVisibility struct {
	configs map[string]*formula.Config
	broken  map[string]bool
}

// FieldVisibility 将直接字段授权与实体公式的传递依赖合并为最终读取边界。
type FieldVisibility struct {
	policy  RuntimeFieldPolicy
	formula formulaVisibility
}

func newFieldVisibility(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
) FieldVisibility {
	return FieldVisibility{
		policy:  policy,
		formula: formulaVisibilityForFields(fields),
	}
}

// NewFieldVisibility 构造可直接复用的字段值可见性判断。
func NewFieldVisibility(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
) FieldVisibility {
	return newFieldVisibility(policy, fields)
}

// CanRead 判断字段值、查询条件和响应元数据是否可对当前账号展示。
func (visibility FieldVisibility) CanRead(field string) bool {
	return visibility.formula.readable(visibility.policy, field)
}

// Restricts 判断当前可见性是否启用了字段级限制。
func (visibility FieldVisibility) Restricts() bool {
	return visibility.policy.Restricts
}

// CanWrite 判断字段值是否可由当前账号写入。
func (visibility FieldVisibility) CanWrite(field string) bool {
	return visibility.policy.CanWrite(field) && visibility.CanRead(field)
}

// ReadableFields 返回通过直接授权和公式依赖过滤后的字段元数据。
func (visibility FieldVisibility) ReadableFields(
	fields []model.EntityField,
) []model.EntityField {
	if !visibility.policy.Restricts {
		return fields
	}
	readable := make([]model.EntityField, 0, len(fields))
	for _, field := range fields {
		if visibility.CanRead(field.Field) {
			readable = append(readable, field)
		}
	}
	return readable
}

func formulaVisibilityForFields(fields []model.EntityField) formulaVisibility {
	visibility := formulaVisibility{
		configs: make(map[string]*formula.Config),
		broken:  make(map[string]bool),
	}
	for _, field := range fields {
		config, ok, err := FieldFormula(field)
		if err != nil {
			visibility.broken[field.Field] = true
			continue
		}
		if ok {
			visibility.configs[field.Field] = config
		}
	}
	return visibility
}

func (visibility formulaVisibility) readable(policy RuntimeFieldPolicy, field string) bool {
	if !policy.CanRead(field) || visibility.broken[field] {
		return false
	}
	if !policy.Restricts {
		return true
	}
	visiting := make(map[string]bool)
	var visit func(string) bool
	visit = func(name string) bool {
		config, computed := visibility.configs[name]
		if !computed {
			return true
		}
		if visiting[name] {
			return false
		}
		visiting[name] = true
		defer delete(visiting, name)
		for _, dependency := range config.Dependencies() {
			if IsSystemFormulaVariable(dependency) {
				continue
			}
			if !policy.CanRead(dependency) || !visit(dependency) {
				return false
			}
		}
		return true
	}
	return visit(field)
}

// FieldValueReadable 判断字段及其实体公式依赖是否都可见。
func FieldValueReadable(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
	field string,
) bool {
	return newFieldVisibility(policy, fields).CanRead(field)
}

// FieldOrTitleReadable 判断业务字段或系统标题列是否可读。
func FieldOrTitleReadable(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
	field string,
) bool {
	if !policy.Restricts {
		return true
	}
	if field == "" || field == "title" {
		return false
	}
	return FieldValueReadable(policy, fields, field)
}

// EntityTitleReadable 判断实体实例的展示标题是否不会反推隐藏字段。
func EntityTitleReadable(
	policy RuntimeFieldPolicy,
	e *model.Entity,
	fields []model.EntityField,
) bool {
	if !policy.Restricts {
		return true
	}
	if e == nil {
		return false
	}
	return FieldOrTitleReadable(policy, fields, e.TitleField)
}

// CanViewEntityTitle 判断账号是否可访问实体且不会通过实例标题反推隐藏字段。
func CanViewEntityTitle(
	db *gorm.DB,
	entityID, uid int64,
	isSuper bool,
) (bool, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return false, nil
		}
		return false, err
	}
	if err := CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
		if errors.Is(err, ErrNoPermission) {
			return false, nil
		}
		return false, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, uid, isSuper, "can_view",
	)
	if err != nil {
		return false, err
	}
	return EntityTitleReadable(policy, detail.Entity, detail.Fields), nil
}

// LoadRuntimeFieldPolicy 汇总用户所有角色的字段授权，多个角色按最高权限合并。
func LoadRuntimeFieldPolicy(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid int64,
	isSuper bool,
) (RuntimeFieldPolicy, error) {
	return LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_view")
}

// LoadRuntimeFieldPolicyForOperation 只汇总拥有指定实体操作权的角色字段授权。
func LoadRuntimeFieldPolicyForOperation(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid int64,
	isSuper bool,
	operation string,
) (RuntimeFieldPolicy, error) {
	if isSuper || !e.FieldAclEnabled {
		return RuntimeFieldPolicy{Restricts: false}, nil
	}
	switch operation {
	case "can_view", "can_create", "can_edit", "can_delete":
	default:
		return RuntimeFieldPolicy{}, fmt.Errorf("字段策略操作类型不合法：%s", operation)
	}
	policy := RuntimeFieldPolicy{
		Restricts: true,
		Access:    make(map[string]string, len(fields)),
	}
	for _, field := range fields {
		policy.Access[field.Field] = FieldAccessHidden
	}
	roleIDs, err := UserRoleIDs(db, uid)
	if err != nil {
		return policy, err
	}
	if len(roleIDs) == 0 {
		return policy, nil
	}
	var acls []model.EntityAcl
	if err := db.Where("entity_id = ?", e.ID).Find(&acls).Error; err != nil {
		return policy, err
	}
	allowedRoles := make(map[int64]struct{}, len(roleIDs))
	if len(acls) == 0 {
		for _, roleID := range roleIDs {
			allowedRoles[roleID] = struct{}{}
		}
	} else {
		for _, acl := range acls {
			allowed := acl.CanView
			switch operation {
			case "can_create":
				allowed = acl.CanCreate
			case "can_edit":
				allowed = acl.CanEdit
			case "can_delete":
				allowed = acl.CanDelete
			}
			if allowed {
				allowedRoles[acl.RoleID] = struct{}{}
			}
		}
	}
	eligibleRoles := make([]int64, 0, len(allowedRoles))
	for _, roleID := range roleIDs {
		if _, ok := allowedRoles[roleID]; ok {
			eligibleRoles = append(eligibleRoles, roleID)
		}
	}
	if len(eligibleRoles) == 0 {
		return policy, nil
	}
	var grants []model.EntityFieldAcl
	if err := db.Where("entity_id = ? AND role_id IN ?", e.ID, eligibleRoles).Find(&grants).Error; err != nil {
		return policy, err
	}
	fieldName := make(map[int64]string, len(fields))
	for _, field := range fields {
		fieldName[field.ID] = field.Field
	}
	rank := func(access string) int {
		switch access {
		case FieldAccessEdit:
			return 2
		case FieldAccessRead:
			return 1
		default:
			return 0
		}
	}
	for _, grant := range grants {
		name, ok := fieldName[grant.FieldID]
		if !ok {
			continue
		}
		if rank(grant.Access) > rank(policy.Access[name]) {
			policy.Access[name] = grant.Access
		}
	}
	return restrictFormulaFieldAccess(policy, fields), nil
}

func restrictFormulaFieldAccess(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
) RuntimeFieldPolicy {
	if !policy.Restricts {
		return policy
	}
	visibility := newFieldVisibility(policy, fields)
	restricted := policy
	restricted.Access = make(map[string]string, len(policy.Access))
	for field, access := range policy.Access {
		restricted.Access[field] = access
	}
	for _, field := range fields {
		if policy.CanRead(field.Field) && !visibility.CanRead(field.Field) {
			restricted.Access[field.Field] = FieldAccessHidden
		}
	}
	return restricted
}

func validateWritablePatch(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
	patch map[string]any,
	e *model.Entity,
) error {
	for key := range patch {
		if isDisplaySystemColumn(key) {
			return ErrNoPermission
		}
	}
	if !policy.Restricts {
		return nil
	}
	byName := fieldIndex(fields)
	for key := range patch {
		if key == "title" {
			if e.TitleField == "" || e.TitleField == "title" {
				continue
			}
			if !policy.CanWrite(e.TitleField) {
				return ErrNoPermission
			}
			continue
		}
		if _, exists := byName[key]; exists && !policy.CanWrite(key) {
			return ErrNoPermission
		}
	}
	return nil
}

func validateQueryFieldAccess(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
	filters map[string]any,
	sort string,
	e *model.Entity,
) error {
	if !policy.Restricts {
		return nil
	}
	visibility := newFieldVisibility(policy, fields)
	known := fieldIndex(fields)
	titleRestricted := !EntityTitleReadable(policy, e, fields)
	for key := range filters {
		if _, exists := known[key]; exists && !visibility.CanRead(key) {
			return ErrNoPermission
		}
		if key == "title" && titleRestricted {
			return ErrNoPermission
		}
	}
	for _, raw := range strings.Split(sort, ",") {
		name := strings.TrimPrefix(raw, "-")
		if _, exists := known[name]; exists && !visibility.CanRead(name) {
			return ErrNoPermission
		}
		if name == "title" && titleRestricted {
			return ErrNoPermission
		}
	}
	return nil
}

func removeRestrictedFields(
	policy RuntimeFieldPolicy,
	fields []model.EntityField,
	row map[string]any,
) {
	if !policy.Restricts {
		return
	}
	visibility := newFieldVisibility(policy, fields)
	for _, field := range fields {
		if visibility.CanRead(field.Field) {
			continue
		}
		if columns, err := ColumnSpecs(&field); err == nil {
			for _, column := range columns {
				delete(row, column.Name)
			}
		}
		delete(row, field.Field)
		delete(row, field.Field+"_id")
		delete(row, field.Field+"_title")
		if labels, ok := row["__organization_labels"].(map[string]any); ok {
			delete(labels, field.Field)
		}
		if refs, ok := row["__lookup_references"].(map[string]any); ok {
			delete(refs, field.Field)
		}
	}
}
