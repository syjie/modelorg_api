package entity

import (
	"errors"
	"fmt"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// EffectiveFieldPermission 是某用户在某操作下的最终字段状态及授权来源。
type EffectiveFieldPermission struct {
	FieldID int64    `json:"field_id"`
	Field   string   `json:"field"`
	Label   string   `json:"label"`
	State   string   `json:"state"`
	Sources []string `json:"sources"`
}

// EffectiveEntityPermission 解释某用户的有效权限和实际记录范围。
type EffectiveEntityPermission struct {
	EntityID       int64                      `json:"entity_id"`
	TargetType     string                     `json:"target_type"`
	UserID         int64                      `json:"user_id"`
	UserName       string                     `json:"user_name"`
	RoleID         int64                      `json:"role_id,omitempty"`
	RoleName       string                     `json:"role_name,omitempty"`
	Operation      string                     `json:"operation"`
	Allowed        bool                       `json:"allowed"`
	RecordScope    string                     `json:"record_scope"`
	RequestedScope string                     `json:"requested_scope"`
	ScopeOptions   []string                   `json:"scope_options"`
	ScopeAllowed   bool                       `json:"scope_allowed"`
	VisibleRecords int64                      `json:"visible_records"`
	TotalRecords   int64                      `json:"total_records"`
	Fields         []EffectiveFieldPermission `json:"fields"`
	Explanation    []string                   `json:"explanation"`
}

// GetEffectiveEntityPermission 只读解释目标用户的最终权限，不改变任何配置。
func GetEffectiveEntityPermission(
	db *gorm.DB,
	entityID, uid int64,
	operation string,
	requestedScope string,
) (*EffectiveEntityPermission, error) {
	switch operation {
	case "can_view", "can_create", "can_edit":
	default:
		return nil, fmt.Errorf("权限视角操作不合法：%s", operation)
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var user model.User
	if err := db.First(&user, uid).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("查看的用户不存在或已失效")
		}
		return nil, err
	}
	if user.Status != model.UserStatusEnabled {
		return nil, errors.New("查看的用户已失效")
	}
	requestedScope = normalizeScope(requestedScope, detail.Entity.AclMode)
	allowed := CanAccessEntity(db, detail.Entity, uid, user.IsSuper, operation) == nil
	policy, err := LoadRuntimeFieldPolicyForOperation(
		db,
		detail.Entity,
		detail.Fields,
		uid,
		user.IsSuper,
		operation,
	)
	if err != nil {
		return nil, err
	}
	roleIDs, err := UserRoleIDs(db, uid)
	if err != nil {
		return nil, err
	}
	roleNames, err := permissionRoleNames(db)
	if err != nil {
		return nil, err
	}
	eligibleRoles, err := eligibleFieldPolicyRoles(db, detail.Entity, roleIDs, operation)
	if err != nil {
		return nil, err
	}
	var grants []model.EntityFieldAcl
	if len(eligibleRoles) > 0 {
		if err := db.Where("entity_id = ? AND role_id IN ?", entityID, eligibleRoles).
			Find(&grants).Error; err != nil {
			return nil, err
		}
	}
	sourcesByField := make(map[int64][]string)
	for _, grant := range grants {
		if grant.Access == FieldAccessHidden {
			continue
		}
		sourcesByField[grant.FieldID] = append(
			sourcesByField[grant.FieldID],
			fmt.Sprintf("角色 %s：%s", roleNames[grant.RoleID], grant.Access),
		)
	}

	result := &EffectiveEntityPermission{
		EntityID:       entityID,
		TargetType:     "user",
		UserID:         uid,
		UserName:       user.Nickname,
		Operation:      operation,
		Allowed:        allowed,
		RecordScope:    detail.Entity.AclMode,
		RequestedScope: requestedScope,
		ScopeOptions:   scopeOptions(detail.Entity.AclMode),
		Explanation:    []string{},
		Fields:         make([]EffectiveFieldPermission, 0, len(detail.Fields)),
	}
	if result.UserName == "" {
		result.UserName = user.Username
	}
	for _, field := range detail.Fields {
		state := FieldAccessHidden
		if allowed {
			if policy.Restricts {
				state = policy.Access[field.Field]
				if state == "" {
					state = FieldAccessHidden
				}
			} else {
				state = FieldAccessRead
				if operation == "can_create" || operation == "can_edit" {
					state = FieldAccessEdit
				}
			}
			if operation == "can_view" && state == FieldAccessEdit {
				state = FieldAccessRead
			}
		}
		sources := sourcesByField[field.ID]
		if len(sources) == 0 {
			switch {
			case !allowed:
				sources = []string{"没有对应实体操作权限"}
			case !detail.Entity.FieldAclEnabled:
				sources = []string{"未启用字段策略，沿用旧口径"}
			default:
				sources = []string{"未授权，默认隐藏"}
			}
		}
		result.Fields = append(result.Fields, EffectiveFieldPermission{
			FieldID: field.ID,
			Field:   field.Field,
			Label:   field.Label,
			State:   state,
			Sources: sources,
		})
	}
	if err := db.Table(EntityTableName(detail.Entity.APIName)).
		Where("is_deleted = 0").
		Count(&result.TotalRecords).Error; err != nil {
		return nil, err
	}
	result.ScopeAllowed = scopeAllowed(detail.Entity.AclMode, requestedScope, user.IsSuper)
	if allowed && result.ScopeAllowed {
		query := db.Table(EntityTableName(detail.Entity.APIName)).
			Where("is_deleted = 0")
		if !user.IsSuper {
			switch requestedScope {
			case "own":
				query = query.Where("owner = ?", user.ID)
			case "dept":
				query = query.Where("owner_dept = ?", user.DeptID)
			}
		}
		if err := query.Count(&result.VisibleRecords).Error; err != nil {
			return nil, err
		}
	}
	result.Explanation = append(result.Explanation,
		fmt.Sprintf("实体操作权限：%t", allowed),
		fmt.Sprintf("记录范围沿用实体模式：%s", result.RecordScope),
		fmt.Sprintf("当前验证归属范围：%s（%t）", requestedScope, result.ScopeAllowed),
	)
	return result, nil
}

// GetEffectiveRolePermission 返回角色视角下的字段最终状态与授权来源。
func GetEffectiveRolePermission(
	db *gorm.DB,
	entityID, roleID int64,
	operation, requestedScope string,
) (*EffectiveEntityPermission, error) {
	switch operation {
	case "can_view", "can_create", "can_edit":
	default:
		return nil, fmt.Errorf("权限视角操作不合法：%s", operation)
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var role model.Role
	if err := db.First(&role, roleID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("查看的角色不存在")
		}
		return nil, err
	}
	requestedScope = normalizeScope(requestedScope, detail.Entity.AclMode)
	var acls []model.EntityAcl
	if err := db.Where("entity_id = ? AND role_id = ?", entityID, roleID).Find(&acls).Error; err != nil {
		return nil, err
	}
	allowed := len(acls) == 0
	for _, acl := range acls {
		switch operation {
		case "can_view":
			allowed = allowed || acl.CanView
		case "can_create":
			allowed = allowed || acl.CanCreate
		case "can_edit":
			allowed = allowed || acl.CanEdit
		}
	}
	var grants []model.EntityFieldAcl
	if err := db.Where("entity_id = ? AND role_id = ?", entityID, roleID).Find(&grants).Error; err != nil {
		return nil, err
	}
	accessByField := make(map[int64]string, len(grants))
	for _, grant := range grants {
		accessByField[grant.FieldID] = grant.Access
	}
	result := &EffectiveEntityPermission{
		EntityID:       entityID,
		TargetType:     "role",
		RoleID:         role.ID,
		RoleName:       role.Name,
		Operation:      operation,
		Allowed:        allowed,
		RecordScope:    detail.Entity.AclMode,
		RequestedScope: requestedScope,
		ScopeAllowed:   scopeAllowed(detail.Entity.AclMode, requestedScope, false),
		ScopeOptions:   scopeOptions(detail.Entity.AclMode),
		Fields:         make([]EffectiveFieldPermission, 0, len(detail.Fields)),
	}
	for _, field := range detail.Fields {
		state := FieldAccessHidden
		sources := []string{"没有对应实体操作权限"}
		if allowed {
			if !detail.Entity.FieldAclEnabled {
				state = FieldAccessRead
				if operation == "can_create" || operation == "can_edit" {
					state = FieldAccessEdit
				}
				sources = []string{"未启用字段策略，沿用旧口径"}
			} else if stored := accessByField[field.ID]; stored != "" {
				state = stored
				sources = []string{fmt.Sprintf("角色 %s：%s", role.Name, stored)}
			} else {
				sources = []string{"未授权，默认隐藏"}
			}
			if operation == "can_view" && state == FieldAccessEdit {
				state = FieldAccessRead
			}
		}
		result.Fields = append(result.Fields, EffectiveFieldPermission{
			FieldID: field.ID,
			Field:   field.Field,
			Label:   field.Label,
			State:   state,
			Sources: sources,
		})
	}
	if err := db.Table(EntityTableName(detail.Entity.APIName)).
		Where("is_deleted = 0").
		Count(&result.TotalRecords).Error; err != nil {
		return nil, err
	}
	result.Explanation = append(result.Explanation,
		fmt.Sprintf("角色操作权限：%t", allowed),
		"角色没有固定用户归属；记录条数需切换到用户视角验证",
	)
	return result, nil
}

func eligibleFieldPolicyRoles(
	db *gorm.DB,
	e *model.Entity,
	roleIDs []int64,
	operation string,
) ([]int64, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	var acls []model.EntityAcl
	if err := db.Where("entity_id = ?", e.ID).Find(&acls).Error; err != nil {
		return nil, err
	}
	if len(acls) == 0 {
		return roleIDs, nil
	}
	hasRole := make(map[int64]struct{}, len(acls))
	for _, acl := range acls {
		allowed := acl.CanView
		if operation == "can_create" {
			allowed = acl.CanCreate
		} else if operation == "can_edit" {
			allowed = acl.CanEdit
		}
		if allowed {
			hasRole[acl.RoleID] = struct{}{}
		}
	}
	result := make([]int64, 0, len(roleIDs))
	for _, roleID := range roleIDs {
		if _, ok := hasRole[roleID]; ok {
			result = append(result, roleID)
		}
	}
	return result, nil
}

func scopeOptions(mode string) []string {
	switch mode {
	case model.AclModePrivate:
		return []string{"own"}
	case model.AclModeDept:
		return []string{"own", "dept"}
	default:
		return []string{"own", "dept", "all"}
	}
}

func normalizeScope(scope, mode string) string {
	if scope == model.AclModePrivate {
		scope = "own"
	}
	for _, option := range scopeOptions(mode) {
		if scope == option {
			return scope
		}
	}
	if mode == model.AclModePrivate {
		return "own"
	}
	return mode
}

func scopeAllowed(mode, requested string, isSuper bool) bool {
	if isSuper {
		return true
	}
	if requested == model.AclModePrivate {
		requested = "own"
	}
	switch requested {
	case "own":
		return true
	case "dept":
		return mode == model.AclModeDept || mode == model.AclModeAll
	case "all":
		return mode == model.AclModeAll
	default:
		return false
	}
}
