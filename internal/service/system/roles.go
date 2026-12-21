package system

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrRoleNotFound 角色不存在。
	ErrRoleNotFound = errors.New("角色不存在")
	// ErrRoleNameRequired 角色名称不能为空。
	ErrRoleNameRequired = errors.New("角色名称不能为空")
	// ErrRoleCodeRequired 角色编码不能为空。
	ErrRoleCodeRequired = errors.New("角色编码不能为空")
	// ErrRoleCodeExists 角色编码已存在。
	ErrRoleCodeExists = errors.New("角色编码已存在")
	// ErrRoleBoundUsers 角色已绑定用户，不能删除。
	ErrRoleBoundUsers = errors.New("角色已绑定用户，不能删除")
)

// RoleDTO 角色返回结构。
type RoleDTO struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Code       string    `json:"code"`
	Status     int       `json:"status"`
	MenuIDs    []int64   `json:"menu_ids"`
	UserCount  int64     `json:"user_count"`
	CreateTime time.Time `json:"create_time"`
	UpdateTime time.Time `json:"update_time"`
}

// CreateRoleInput 新建角色入参。
type CreateRoleInput struct {
	Name   string `json:"name"`
	Code   string `json:"code"`
	Status *int   `json:"status"`
}

// UpdateRoleInput 更新角色入参（指针字段为 nil 表示不修改）。
type UpdateRoleInput struct {
	Name   *string `json:"name"`
	Status *int    `json:"status"`
}

func roleToDTO(r model.Role, menuIDs []int64, userCount int64) RoleDTO {
	if menuIDs == nil {
		menuIDs = []int64{}
	}
	return RoleDTO{
		ID:         r.ID,
		Name:       r.Name,
		Code:       r.Code,
		Status:     r.Status,
		MenuIDs:    menuIDs,
		UserCount:  userCount,
		CreateTime: r.CreateTime,
		UpdateTime: r.UpdateTime,
	}
}

func ensureRolesExist(db *gorm.DB, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var count int64
	if err := db.Model(&model.Role{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(ids) {
		return ErrRoleNotFound
	}
	return nil
}

func loadRoleMenuIDs(db *gorm.DB, roleID int64) ([]int64, error) {
	ids := make([]int64, 0)
	if err := db.Model(&model.RoleMenu{}).
		Where("role_id = ?", roleID).
		Order("menu_id asc").
		Pluck("menu_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func loadRoleMeta(db *gorm.DB, roleID int64) ([]int64, int64, error) {
	menuIDs, err := loadRoleMenuIDs(db, roleID)
	if err != nil {
		return nil, 0, err
	}
	var userCount int64
	if err := db.Model(&model.UserRole{}).Where("role_id = ?", roleID).Count(&userCount).Error; err != nil {
		return nil, 0, err
	}
	return menuIDs, userCount, nil
}

// ListRoles 角色列表（含菜单授权与绑定用户数）。
func ListRoles(db *gorm.DB) ([]RoleDTO, error) {
	var roles []model.Role
	if err := db.Order("id asc").Find(&roles).Error; err != nil {
		return nil, err
	}
	var roleMenus []model.RoleMenu
	if err := db.Order("role_id asc, menu_id asc").Find(&roleMenus).Error; err != nil {
		return nil, err
	}
	var userRoles []model.UserRole
	if err := db.Find(&userRoles).Error; err != nil {
		return nil, err
	}
	menuMap := make(map[int64][]int64, len(roles))
	for _, rm := range roleMenus {
		menuMap[rm.RoleID] = append(menuMap[rm.RoleID], rm.MenuID)
	}
	countMap := make(map[int64]int64, len(roles))
	for _, ur := range userRoles {
		countMap[ur.RoleID]++
	}
	list := make([]RoleDTO, 0, len(roles))
	for _, role := range roles {
		list = append(list, roleToDTO(role, menuMap[role.ID], countMap[role.ID]))
	}
	return list, nil
}

// CreateRole 新建角色（仅超管；编码唯一）。
func CreateRole(db *gorm.DB, actor Actor, in CreateRoleInput) (RoleDTO, error) {
	if err := requireSuper(actor); err != nil {
		return RoleDTO{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return RoleDTO{}, ErrRoleNameRequired
	}
	in.Code = strings.TrimSpace(in.Code)
	if in.Code == "" {
		return RoleDTO{}, ErrRoleCodeRequired
	}
	status := statusEnabled
	if in.Status != nil {
		status = *in.Status
	}
	if err := ValidateStatus(status); err != nil {
		return RoleDTO{}, err
	}
	var dto RoleDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Role{}).Where("code = ?", in.Code).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrRoleCodeExists
		}
		role := model.Role{Name: in.Name, Code: in.Code, Status: status}
		if err := tx.Create(&role).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrRoleCodeExists
			}
			return err
		}
		if err := auditAddTx(tx, model.Role{}.TableName(), role.ID, actor.UID, "record", role.Name); err != nil {
			return err
		}
		dto = roleToDTO(role, []int64{}, 0)
		return nil
	})
	if err != nil {
		return RoleDTO{}, err
	}
	return dto, nil
}

// UpdateRole 更新角色名称/状态（仅超管；编码不可修改）。
func UpdateRole(db *gorm.DB, actor Actor, id int64, in UpdateRoleInput) (RoleDTO, error) {
	if err := requireSuper(actor); err != nil {
		return RoleDTO{}, err
	}
	if id <= 0 {
		return RoleDTO{}, ErrRoleNotFound
	}
	var name *string
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return RoleDTO{}, ErrRoleNameRequired
		}
		name = &trimmed
	}
	if in.Status != nil {
		if err := ValidateStatus(*in.Status); err != nil {
			return RoleDTO{}, err
		}
	}
	var dto RoleDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		var role model.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&role, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRoleNotFound
			}
			return err
		}
		updates := map[string]any{}
		changes := make([]fieldChange, 0, 2)
		if name != nil && *name != role.Name {
			updates["name"] = *name
			changes = append(changes, fieldChange{Field: "name", Old: role.Name, New: *name})
		}
		if in.Status != nil && *in.Status != role.Status {
			updates["status"] = *in.Status
			changes = append(changes, fieldChange{
				Field: "status",
				Old:   strconv.Itoa(role.Status),
				New:   strconv.Itoa(*in.Status),
			})
		}
		if len(updates) > 0 {
			updates["update_time"] = time.Now()
			if err := tx.Model(&role).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := auditChangesTx(tx, model.Role{}.TableName(), role.ID, actor.UID, changes); err != nil {
			return err
		}
		if err := tx.First(&role, id).Error; err != nil {
			return err
		}
		menuIDs, userCount, err := loadRoleMeta(tx, role.ID)
		if err != nil {
			return err
		}
		dto = roleToDTO(role, menuIDs, userCount)
		return nil
	})
	if err != nil {
		return RoleDTO{}, err
	}
	return dto, nil
}

// DeleteRole 删除角色（仅超管；已绑定用户时禁止删除）。
func DeleteRole(db *gorm.DB, actor Actor, id int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if id <= 0 {
		return ErrRoleNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var role model.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&role, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRoleNotFound
			}
			return err
		}
		var userCount int64
		if err := tx.Model(&model.UserRole{}).Where("role_id = ?", id).Count(&userCount).Error; err != nil {
			return err
		}
		if userCount > 0 {
			return ErrRoleBoundUsers
		}
		if err := tx.Where("role_id = ?", id).Delete(&model.RoleMenu{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&role).Error; err != nil {
			return err
		}
		return auditDeleteTx(tx, model.Role{}.TableName(), role.ID, actor.UID, "record", role.Name)
	})
}

// SetRoleMenus 全量替换角色菜单授权（仅超管，同事务写审计）。
func SetRoleMenus(db *gorm.DB, actor Actor, roleID int64, menuIDs []int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if roleID <= 0 {
		return ErrRoleNotFound
	}
	normalized := normalizeIDs(menuIDs)
	return db.Transaction(func(tx *gorm.DB) error {
		var role model.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&role, roleID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRoleNotFound
			}
			return err
		}
		if err := ensureMenusExist(tx, normalized); err != nil {
			return err
		}
		oldIDs, err := loadRoleMenuIDs(tx, roleID)
		if err != nil {
			return err
		}
		if sameIDs(oldIDs, normalized) {
			return nil
		}
		if err := tx.Where("role_id = ?", roleID).Delete(&model.RoleMenu{}).Error; err != nil {
			return err
		}
		if len(normalized) > 0 {
			rows := make([]model.RoleMenu, 0, len(normalized))
			for _, menuID := range normalized {
				rows = append(rows, model.RoleMenu{RoleID: roleID, MenuID: menuID})
			}
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		return audit.Record(
			tx,
			model.Role{}.TableName(),
			roleID,
			model.LogEventUpdate,
			"menu_ids",
			formatIDs(oldIDs),
			formatIDs(normalized),
			actor.UID,
		)
	})
}
