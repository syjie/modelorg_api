package entity

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// ErrPermissionRevisionConflict 表示权限配置已被其他管理员更新。
var ErrPermissionRevisionConflict = errors.New("权限配置已更新，请刷新后重试")

const (
	FieldAccessHidden = "hidden"
	FieldAccessRead   = "read"
	FieldAccessEdit   = "edit"
)

// RolePermission 是角色对实体的操作授权。
type RolePermission struct {
	RoleID    int64  `json:"role_id"`
	RoleName  string `json:"role_name,omitempty"`
	CanView   bool   `json:"can_view"`
	CanCreate bool   `json:"can_create"`
	CanEdit   bool   `json:"can_edit"`
	CanDelete bool   `json:"can_delete"`
}

// FieldPermission 是角色对单个字段的访问上限。
type FieldPermission struct {
	RoleID   int64  `json:"role_id"`
	FieldID  int64  `json:"field_id"`
	Field    string `json:"field,omitempty"`
	RoleName string `json:"role_name,omitempty"`
	Access   string `json:"access"`
}

// PermissionImpact 描述启用字段策略后相对旧口径发生变化的一项。
type PermissionImpact struct {
	RoleID     int64  `json:"role_id"`
	RoleName   string `json:"role_name,omitempty"`
	FieldID    int64  `json:"field_id"`
	Field      string `json:"field"`
	Before     string `json:"before"`
	After      string `json:"after"`
	WillLocked bool   `json:"will_locked"`
}

// EntityPermissions 是权限页读取和保存的完整配置。
type EntityPermissions struct {
	EntityID         int64              `json:"entity_id"`
	DesignRevision   int64              `json:"design_revision"`
	FieldACLEnabled  bool               `json:"field_acl_enabled"`
	Roles            []RolePermission   `json:"roles"`
	ACLs             []RolePermission   `json:"acls"`
	FieldPermissions []FieldPermission  `json:"field_permissions"`
	Fields           []FieldPermission  `json:"fields"`
	Impact           []PermissionImpact `json:"impact"`
}

// SavePermissionsInput 是权限页提交的配置。
type SavePermissionsInput struct {
	ExpectedRevision int64             `json:"expected_revision"`
	FieldACLEnabled  bool              `json:"field_acl_enabled"`
	ACLs             []RolePermission  `json:"acls"`
	FieldPermissions []FieldPermission `json:"field_permissions"`
	DryRun           bool              `json:"dry_run"`
}

// GetEntityPermissions 读取角色操作权限和字段权限。
func GetEntityPermissions(db *gorm.DB, entityID int64) (*EntityPermissions, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var roles []model.Role
	if err := db.Order("id asc").Find(&roles).Error; err != nil {
		return nil, err
	}
	roleNames := make(map[int64]string, len(roles))
	for _, role := range roles {
		roleNames[role.ID] = role.Name
	}
	result := &EntityPermissions{
		EntityID:        entityID,
		DesignRevision:  detail.Entity.DesignRevision,
		FieldACLEnabled: detail.Entity.FieldAclEnabled,
		Roles:           make([]RolePermission, 0, len(roles)),
		ACLs:            make([]RolePermission, 0, len(detail.Acls)),
		Fields:          make([]FieldPermission, 0, len(roles)*len(detail.Fields)),
		Impact:          []PermissionImpact{},
	}
	for _, acl := range detail.Acls {
		result.ACLs = append(result.ACLs, RolePermission{
			RoleID:    acl.RoleID,
			RoleName:  roleNames[acl.RoleID],
			CanView:   acl.CanView,
			CanCreate: acl.CanCreate,
			CanEdit:   acl.CanEdit,
			CanDelete: acl.CanDelete,
		})
	}
	for _, role := range roles {
		result.Roles = append(result.Roles, RolePermission{
			RoleID:   role.ID,
			RoleName: role.Name,
		})
	}
	var stored []model.EntityFieldAcl
	if err := db.Where("entity_id = ?", entityID).Find(&stored).Error; err != nil {
		return nil, err
	}
	fieldByID := make(map[int64]model.EntityField, len(detail.Fields))
	for _, field := range detail.Fields {
		fieldByID[field.ID] = field
		result.Fields = append(result.Fields, FieldPermission{
			FieldID: field.ID,
			Field:   field.Field,
			Access:  FieldAccessHidden,
		})
	}
	for _, item := range stored {
		field, ok := fieldByID[item.FieldID]
		if !ok {
			continue
		}
		result.FieldPermissions = append(result.FieldPermissions, FieldPermission{
			RoleID:   item.RoleID,
			RoleName: roleNames[item.RoleID],
			FieldID:  item.FieldID,
			Field:    field.Field,
			Access:   item.Access,
		})
	}
	sort.Slice(result.FieldPermissions, func(i, j int) bool {
		if result.FieldPermissions[i].RoleID == result.FieldPermissions[j].RoleID {
			return result.FieldPermissions[i].FieldID < result.FieldPermissions[j].FieldID
		}
		return result.FieldPermissions[i].RoleID < result.FieldPermissions[j].RoleID
	})
	return result, nil
}

// SaveEntityPermissions 预演或事务保存角色与字段权限，启用前返回可见性差异。
func SaveEntityPermissions(
	db *gorm.DB,
	uid, entityID int64,
	in SavePermissionsInput,
) (*EntityPermissions, error) {
	current, err := GetEntityPermissions(db, entityID)
	if err != nil {
		return nil, err
	}
	if in.ExpectedRevision != current.DesignRevision {
		return nil, ErrPermissionRevisionConflict
	}
	roles, err := permissionRoleNames(db)
	if err != nil {
		return nil, err
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	fieldIDs := make(map[int64]struct{}, len(detail.Fields))
	for _, field := range detail.Fields {
		fieldIDs[field.ID] = struct{}{}
	}
	roleSeen := make(map[int64]struct{})
	aclByRole := make(map[int64]RolePermission, len(in.ACLs))
	for i := range in.ACLs {
		item := &in.ACLs[i]
		if item.RoleID <= 0 {
			return nil, errors.New("角色 ID 不合法")
		}
		roleName, exists := roles[item.RoleID]
		if !exists {
			return nil, fmt.Errorf("角色 %d 不存在", item.RoleID)
		}
		if _, exists := roleSeen[item.RoleID]; exists {
			return nil, fmt.Errorf("角色 %d 重复", item.RoleID)
		}
		roleSeen[item.RoleID] = struct{}{}
		aclByRole[item.RoleID] = *item
		item.RoleName = roleName
	}
	permissionSeen := make(map[string]struct{})
	for i := range in.FieldPermissions {
		item := &in.FieldPermissions[i]
		if _, exists := roleSeen[item.RoleID]; !exists {
			return nil, fmt.Errorf("字段权限引用了未配置操作权限的角色 %d", item.RoleID)
		}
		acl := aclByRole[item.RoleID]
		if !acl.CanView && !acl.CanCreate && !acl.CanEdit {
			return nil, fmt.Errorf("角色 %d 没有查看、新增或编辑权限，不能配置字段权限", item.RoleID)
		}
		if _, exists := fieldIDs[item.FieldID]; !exists {
			return nil, fmt.Errorf("字段权限引用了不属于当前实体的字段 %d", item.FieldID)
		}
		if item.Access == "" {
			item.Access = FieldAccessHidden
		}
		if item.Access != FieldAccessHidden &&
			item.Access != FieldAccessRead &&
			item.Access != FieldAccessEdit {
			return nil, fmt.Errorf("字段权限不合法：%s", item.Access)
		}
		key := fmt.Sprintf("%d:%d", item.RoleID, item.FieldID)
		if _, exists := permissionSeen[key]; exists {
			return nil, errors.New("同一角色与字段存在重复权限")
		}
		permissionSeen[key] = struct{}{}
		item.RoleName = roles[item.RoleID]
	}
	if in.FieldACLEnabled && len(in.ACLs) == 0 {
		return nil, fmt.Errorf(
			"%w：启用字段权限策略时至少配置一条角色操作权限",
			ErrValidateFailed,
		)
	}
	proposed := BuildPermissionImpact(detail, in, roles)
	next := &EntityPermissions{
		EntityID:         entityID,
		DesignRevision:   current.DesignRevision,
		FieldACLEnabled:  in.FieldACLEnabled,
		Roles:            current.Roles,
		ACLs:             in.ACLs,
		FieldPermissions: in.FieldPermissions,
		Impact:           proposed,
	}
	if in.DryRun {
		return next, nil
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var locked model.Entity
		if err := tx.Select("id", "design_revision", "field_acl_enabled").
			First(&locked, entityID).Error; err != nil {
			return err
		}
		if locked.DesignRevision != in.ExpectedRevision {
			return ErrPermissionRevisionConflict
		}
		result := tx.Model(&model.Entity{}).
			Where("id = ? AND design_revision = ?", entityID, locked.DesignRevision).
			Updates(map[string]any{
				"field_acl_enabled": in.FieldACLEnabled,
				"design_revision":   locked.DesignRevision + 1,
				"update_uid":        uid,
				"update_time":       time.Now(),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrPermissionRevisionConflict
		}
		if err := tx.Where("entity_id = ?", entityID).Delete(&model.EntityAcl{}).Error; err != nil {
			return err
		}
		if err := tx.Where("entity_id = ?", entityID).Delete(&model.EntityFieldAcl{}).Error; err != nil {
			return err
		}
		for _, item := range in.ACLs {
			acl := model.EntityAcl{
				EntityID:  entityID,
				RoleID:    item.RoleID,
				CanView:   item.CanView,
				CanCreate: item.CanCreate,
				CanEdit:   item.CanEdit,
				CanDelete: item.CanDelete,
			}
			if err := tx.Create(&acl).Error; err != nil {
				return err
			}
		}
		for _, item := range in.FieldPermissions {
			fieldACL := model.EntityFieldAcl{
				EntityID: entityID,
				RoleID:   item.RoleID,
				FieldID:  item.FieldID,
				Access:   item.Access,
			}
			if err := tx.Create(&fieldACL).Error; err != nil {
				return err
			}
		}
		if err := validateEntityDesignWrite(tx, entityID); err != nil {
			return err
		}
		oldValue := permissionAuditJSON(current.ACLs, current.FieldPermissions)
		newValue := permissionAuditJSON(in.ACLs, in.FieldPermissions)
		if err := audit.Record(
			tx,
			model.Entity{}.TableName(),
			entityID,
			model.LogEventUpdate,
			"permissions",
			oldValue,
			newValue,
			uid,
		); err != nil {
			return err
		}
		if locked.FieldAclEnabled != in.FieldACLEnabled {
			if err := audit.Record(
				tx,
				model.Entity{}.TableName(),
				entityID,
				model.LogEventUpdate,
				"field_acl_enabled",
				fmt.Sprintf("%t", locked.FieldAclEnabled),
				fmt.Sprintf("%t", in.FieldACLEnabled),
				uid,
			); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetEntityPermissions(db, entityID)
}

// BuildPermissionImpact 计算当前角色字段策略与旧口径之间的差异。
func BuildPermissionImpact(
	detail *EntityDetail,
	in SavePermissionsInput,
	roleNames map[int64]string,
) []PermissionImpact {
	impact := make([]PermissionImpact, 0)
	if !in.FieldACLEnabled {
		return impact
	}
	access := make(map[string]string, len(in.FieldPermissions))
	for _, item := range in.FieldPermissions {
		access[fmt.Sprintf("%d:%d", item.RoleID, item.FieldID)] = item.Access
	}
	acls := in.ACLs
	if len(acls) == 0 {
		acls = make([]RolePermission, 0, len(roleNames))
		for roleID, roleName := range roleNames {
			acls = append(acls, RolePermission{
				RoleID:    roleID,
				RoleName:  roleName,
				CanView:   true,
				CanCreate: true,
				CanEdit:   true,
				CanDelete: true,
			})
		}
	}
	for _, acl := range acls {
		if !acl.CanView && !acl.CanCreate && !acl.CanEdit {
			continue
		}
		before := FieldAccessRead
		if acl.CanCreate || acl.CanEdit {
			before = FieldAccessEdit
		}
		for _, field := range detail.Fields {
			key := fmt.Sprintf("%d:%d", acl.RoleID, field.ID)
			after := access[key]
			if after == "" {
				after = FieldAccessHidden
			}
			if after != before {
				impact = append(impact, PermissionImpact{
					RoleID:     acl.RoleID,
					RoleName:   roleNames[acl.RoleID],
					FieldID:    field.ID,
					Field:      field.Field,
					Before:     before,
					After:      after,
					WillLocked: true,
				})
			}
		}
	}
	return impact
}

func permissionRoleNames(db *gorm.DB) (map[int64]string, error) {
	var roles []model.Role
	if err := db.Find(&roles).Error; err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(roles))
	for _, role := range roles {
		names[role.ID] = role.Name
	}
	return names, nil
}

func permissionAuditJSON(acls []RolePermission, fields []FieldPermission) string {
	var parts []string
	for _, acl := range acls {
		parts = append(parts, fmt.Sprintf(
			"role:%d=%t/%t/%t/%t",
			acl.RoleID,
			acl.CanView,
			acl.CanCreate,
			acl.CanEdit,
			acl.CanDelete,
		))
	}
	for _, field := range fields {
		parts = append(parts, fmt.Sprintf("field:%d:%d=%s", field.RoleID, field.FieldID, field.Access))
	}
	return strings.Join(parts, ";")
}
