package system

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	statusDisabled = 0
	statusEnabled  = 1
)

var (
	// ErrForbidden 非超级管理员执行写操作。
	ErrForbidden = errors.New("无权限操作")
	// ErrUsernameRequired 用户名不能为空。
	ErrUsernameRequired = errors.New("用户名不能为空")
	// ErrNicknameRequired 昵称不能为空。
	ErrNicknameRequired = errors.New("昵称不能为空")
	// ErrPasswordTooShort 密码长度不足 6 位。
	ErrPasswordTooShort = errors.New("密码长度不能少于 6 位")
	// ErrPasswordTooLong 密码长度超过 bcrypt 上限 72 字节。
	ErrPasswordTooLong = errors.New("密码长度不能超过 72 字节")
	// ErrUsernameExists 用户名已存在。
	ErrUsernameExists = errors.New("用户名已存在")
	// ErrInvalidStatus 状态值只能是 0 或 1。
	ErrInvalidStatus = errors.New("状态值不合法")
	// ErrInvalidDeptID 部门 ID 不合法。
	ErrInvalidDeptID = errors.New("部门 ID 不合法")
	// ErrInvalidLeaderID 负责人 ID 不合法。
	ErrInvalidLeaderID = errors.New("负责人 ID 不合法")
	// ErrInvalidParentID 上级 ID 不合法。
	ErrInvalidParentID = errors.New("上级 ID 不合法")
	// ErrCannotDisableSelf 不能停用当前登录用户。
	ErrCannotDisableSelf = errors.New("不能停用当前登录用户")
	// ErrLastSuperAdmin 不能停用最后一个启用的超级管理员。
	ErrLastSuperAdmin = errors.New("不能停用最后一个启用的超级管理员")
)

// Actor 当前操作者（来自登录态）。
type Actor struct {
	UID     int64
	IsSuper bool
}

// UserDTO 用户返回结构（永不包含密码字段）。
type UserDTO struct {
	ID         int64     `json:"id"`
	Username   string    `json:"username"`
	Nickname   string    `json:"nickname"`
	DeptID     int64     `json:"dept_id"`
	Status     int       `json:"status"`
	IsSuper    bool      `json:"is_super"`
	RoleIDs    []int64   `json:"role_ids"`
	CreateTime time.Time `json:"create_time"`
	UpdateTime time.Time `json:"update_time"`
}

// UserListQuery 用户分页筛选条件。
type UserListQuery struct {
	Page    int
	Limit   int
	Keyword string
	DeptID  int64
	Status  *int
}

// CreateUserInput 新建用户入参。
type CreateUserInput struct {
	Username string  `json:"username"`
	Nickname string  `json:"nickname"`
	Password string  `json:"password"`
	DeptID   int64   `json:"dept_id"`
	Status   *int    `json:"status"`
	RoleIDs  []int64 `json:"role_ids"`
}

// UpdateUserInput 更新用户入参（指针字段为 nil 表示不修改）。
type UpdateUserInput struct {
	Nickname *string  `json:"nickname"`
	DeptID   *int64   `json:"dept_id"`
	Status   *int     `json:"status"`
	RoleIDs  *[]int64 `json:"role_ids"`
}

type fieldChange struct {
	Field string
	Old   string
	New   string
}

// ValidateStatus 校验启用/停用状态值。
func ValidateStatus(status int) error {
	if status != statusDisabled && status != statusEnabled {
		return ErrInvalidStatus
	}
	return nil
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < 6 {
		return ErrPasswordTooShort
	}
	if len(password) > 72 {
		return ErrPasswordTooLong
	}
	return nil
}

func requireSuper(actor Actor) error {
	if !actor.IsSuper {
		return ErrForbidden
	}
	return nil
}

func normalizeIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func formatIDs(ids []int64) string {
	normalized := normalizeIDs(ids)
	raw, err := json.Marshal(normalized)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func sameIDs(a, b []int64) bool {
	return slices.Equal(normalizeIDs(a), normalizeIDs(b))
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "23505") ||
		strings.Contains(msg, "unique constraint")
}

func auditChangesTx(tx *gorm.DB, table string, pk, uid int64, changes []fieldChange) error {
	for _, ch := range changes {
		if ch.Old == ch.New {
			continue
		}
		if err := audit.Record(tx, table, pk, model.LogEventUpdate, ch.Field, ch.Old, ch.New, uid); err != nil {
			return err
		}
	}
	return nil
}

func auditAddTx(tx *gorm.DB, table string, pk, uid int64, field, value string) error {
	return audit.Record(tx, table, pk, model.LogEventAdd, field, "", value, uid)
}

func auditDeleteTx(tx *gorm.DB, table string, pk, uid int64, field, value string) error {
	return audit.Record(tx, table, pk, model.LogEventDelete, field, value, "", uid)
}

func userToDTO(u model.User, roleIDs []int64) UserDTO {
	if roleIDs == nil {
		roleIDs = []int64{}
	}
	return UserDTO{
		ID:         u.ID,
		Username:   u.Username,
		Nickname:   u.Nickname,
		DeptID:     u.DeptID,
		Status:     u.Status,
		IsSuper:    u.IsSuper,
		RoleIDs:    roleIDs,
		CreateTime: u.CreateTime,
		UpdateTime: u.UpdateTime,
	}
}

func loadUserRoleIDs(db *gorm.DB, userIDs []int64) (map[int64][]int64, error) {
	result := make(map[int64][]int64, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	var rows []model.UserRole
	if err := db.Where("user_id IN ?", userIDs).Order("role_id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.UserID] = append(result[row.UserID], row.RoleID)
	}
	return result, nil
}

func loadSingleUserRoleIDs(db *gorm.DB, userID int64) ([]int64, error) {
	ids := make([]int64, 0)
	if err := db.Model(&model.UserRole{}).
		Where("user_id = ?", userID).
		Order("role_id asc").
		Pluck("role_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func normalizeCreateUserInput(in CreateUserInput) (CreateUserInput, error) {
	in.Username = strings.TrimSpace(in.Username)
	if in.Username == "" {
		return in, ErrUsernameRequired
	}
	in.Nickname = strings.TrimSpace(in.Nickname)
	if in.Nickname == "" {
		return in, ErrNicknameRequired
	}
	if err := validatePassword(in.Password); err != nil {
		return in, err
	}
	if in.DeptID < 0 {
		return in, ErrInvalidDeptID
	}
	if in.Status == nil {
		status := statusEnabled
		in.Status = &status
	}
	if err := ValidateStatus(*in.Status); err != nil {
		return in, err
	}
	in.RoleIDs = normalizeIDs(in.RoleIDs)
	return in, nil
}

func validateDisableUser(actorUID int64, target model.User, enabledSuperIDs []int64) error {
	if actorUID == target.ID {
		return ErrCannotDisableSelf
	}
	if target.IsSuper && target.Status == statusEnabled {
		hasOther := false
		for _, id := range enabledSuperIDs {
			if id != target.ID {
				hasOther = true
				break
			}
		}
		if !hasOther {
			return ErrLastSuperAdmin
		}
	}
	return nil
}

// ListUsers 用户分页筛选查询。
func ListUsers(db *gorm.DB, q UserListQuery) (UserPage, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 {
		q.Limit = 20
	}
	if q.Limit > 1000 {
		q.Limit = 1000
	}
	if q.Status != nil {
		if err := ValidateStatus(*q.Status); err != nil {
			return UserPage{List: []UserDTO{}}, err
		}
	}
	build := func() *gorm.DB {
		query := db.Model(&model.User{})
		if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
			like := "%" + strings.ToLower(keyword) + "%"
			query = query.Where("(LOWER(username) LIKE ? OR LOWER(nickname) LIKE ?)", like, like)
		}
		if q.DeptID > 0 {
			query = query.Where("dept_id = ?", q.DeptID)
		}
		if q.Status != nil {
			query = query.Where("status = ?", *q.Status)
		}
		return query
	}

	result := UserPage{List: []UserDTO{}}
	if err := build().Count(&result.Total).Error; err != nil {
		return result, err
	}
	var users []model.User
	if err := build().Order("id asc").Offset((q.Page - 1) * q.Limit).Limit(q.Limit).Find(&users).Error; err != nil {
		return result, err
	}
	userIDs := make([]int64, 0, len(users))
	for _, u := range users {
		userIDs = append(userIDs, u.ID)
	}
	roleMap, err := loadUserRoleIDs(db, userIDs)
	if err != nil {
		return result, err
	}
	result.List = make([]UserDTO, 0, len(users))
	for _, u := range users {
		result.List = append(result.List, userToDTO(u, roleMap[u.ID]))
	}
	return result, nil
}

// CreateUser 新建用户（仅超管；用户名唯一、bcrypt 存储密码、角色映射同事务）。
func CreateUser(db *gorm.DB, actor Actor, in CreateUserInput) (UserDTO, error) {
	if err := requireSuper(actor); err != nil {
		return UserDTO{}, err
	}
	normalized, err := normalizeCreateUserInput(in)
	if err != nil {
		return UserDTO{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(normalized.Password), bcrypt.DefaultCost)
	if err != nil {
		return UserDTO{}, err
	}

	roleIDs := normalized.RoleIDs
	var dto UserDTO
	err = db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.User{}).Where("username = ?", normalized.Username).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrUsernameExists
		}
		if normalized.DeptID > 0 {
			if err := ensureDeptExists(tx, normalized.DeptID); err != nil {
				return err
			}
		}
		if err := ensureRolesExist(tx, roleIDs); err != nil {
			return err
		}

		user := model.User{
			Username:     normalized.Username,
			Nickname:     normalized.Nickname,
			PasswordHash: string(hash),
			DeptID:       normalized.DeptID,
			Status:       *normalized.Status,
		}
		if err := tx.Create(&user).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrUsernameExists
			}
			return err
		}
		if len(roleIDs) > 0 {
			rows := make([]model.UserRole, 0, len(roleIDs))
			for _, roleID := range roleIDs {
				rows = append(rows, model.UserRole{UserID: user.ID, RoleID: roleID})
			}
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "record", user.Username); err != nil {
			return err
		}
		if len(roleIDs) > 0 {
			if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "role_ids", formatIDs(roleIDs)); err != nil {
				return err
			}
		}
		dto = userToDTO(user, roleIDs)
		return nil
	})
	if err != nil {
		return UserDTO{}, err
	}
	return dto, nil
}

// UpdateUser 更新用户基础信息与角色（仅超管；全量替换角色映射）。
func UpdateUser(db *gorm.DB, actor Actor, id int64, in UpdateUserInput) (UserDTO, error) {
	if err := requireSuper(actor); err != nil {
		return UserDTO{}, err
	}
	if id <= 0 {
		return UserDTO{}, ErrUserNotFound
	}

	var nickname *string
	if in.Nickname != nil {
		trimmed := strings.TrimSpace(*in.Nickname)
		if trimmed == "" {
			return UserDTO{}, ErrNicknameRequired
		}
		nickname = &trimmed
	}
	if in.Status != nil {
		if err := ValidateStatus(*in.Status); err != nil {
			return UserDTO{}, err
		}
	}
	if in.DeptID != nil && *in.DeptID < 0 {
		return UserDTO{}, ErrInvalidDeptID
	}
	roleChanged := in.RoleIDs != nil
	var roleIDs []int64
	if roleChanged {
		roleIDs = normalizeIDs(*in.RoleIDs)
	}

	var dto UserDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if in.Status != nil && *in.Status == statusDisabled {
			var enabledSuperIDs []int64
			if user.IsSuper && user.Status == statusEnabled {
				if err := tx.Model(&model.User{}).
					Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("is_super = ? AND status = ?", true, statusEnabled).
					Pluck("id", &enabledSuperIDs).Error; err != nil {
					return err
				}
			}
			if err := validateDisableUser(actor.UID, user, enabledSuperIDs); err != nil {
				return err
			}
		}
		if in.DeptID != nil && *in.DeptID > 0 {
			if err := ensureDeptExists(tx, *in.DeptID); err != nil {
				return err
			}
		}
		if roleChanged {
			if err := ensureRolesExist(tx, roleIDs); err != nil {
				return err
			}
		}

		updates := map[string]any{}
		changes := make([]fieldChange, 0, 3)
		if nickname != nil && *nickname != user.Nickname {
			updates["nickname"] = *nickname
			changes = append(changes, fieldChange{Field: "nickname", Old: user.Nickname, New: *nickname})
		}
		if in.DeptID != nil && *in.DeptID != user.DeptID {
			updates["dept_id"] = *in.DeptID
			changes = append(changes, fieldChange{
				Field: "dept_id",
				Old:   strconv.FormatInt(user.DeptID, 10),
				New:   strconv.FormatInt(*in.DeptID, 10),
			})
		}
		if in.Status != nil && *in.Status != user.Status {
			updates["status"] = *in.Status
			changes = append(changes, fieldChange{
				Field: "status",
				Old:   strconv.Itoa(user.Status),
				New:   strconv.Itoa(*in.Status),
			})
		}

		oldRoleIDs, err := loadSingleUserRoleIDs(tx, user.ID)
		if err != nil {
			return err
		}
		newRoleIDs := oldRoleIDs
		if roleChanged {
			newRoleIDs = roleIDs
		}

		if len(updates) > 0 {
			updates["update_time"] = time.Now()
			if err := tx.Model(&user).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := auditChangesTx(tx, model.User{}.TableName(), user.ID, actor.UID, changes); err != nil {
			return err
		}
		if roleChanged && !sameIDs(oldRoleIDs, newRoleIDs) {
			if err := tx.Where("user_id = ?", user.ID).Delete(&model.UserRole{}).Error; err != nil {
				return err
			}
			if len(newRoleIDs) > 0 {
				rows := make([]model.UserRole, 0, len(newRoleIDs))
				for _, roleID := range newRoleIDs {
					rows = append(rows, model.UserRole{UserID: user.ID, RoleID: roleID})
				}
				if err := tx.Create(&rows).Error; err != nil {
					return err
				}
			}
			if err := audit.Record(
				tx,
				model.User{}.TableName(),
				user.ID,
				model.LogEventUpdate,
				"role_ids",
				formatIDs(oldRoleIDs),
				formatIDs(newRoleIDs),
				actor.UID,
			); err != nil {
				return err
			}
		}
		if err := tx.First(&user, id).Error; err != nil {
			return err
		}
		dto = userToDTO(user, newRoleIDs)
		return nil
	})
	if err != nil {
		return UserDTO{}, err
	}
	return dto, nil
}

// ResetUserPassword 重置用户密码（bcrypt 存储，审计不记录明文/密文）。
func ResetUserPassword(db *gorm.DB, actor Actor, id int64, password string) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if err := validatePassword(password); err != nil {
		return err
	}
	if id <= 0 {
		return ErrUserNotFound
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.First(&user, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if err := tx.Model(&user).
			Updates(map[string]any{
				"password_hash":        string(hash),
				"must_change_password": true,
				"update_time":          time.Now(),
			}).Error; err != nil {
			return err
		}
		if err := audit.Record(tx, model.User{}.TableName(), user.ID, model.LogEventUpdate, "password", "", "已重置", actor.UID); err != nil {
			return err
		}
		if !user.MustChangePassword {
			return audit.Record(
				tx,
				model.User{}.TableName(),
				user.ID,
				model.LogEventUpdate,
				"must_change_password",
				"false",
				"true",
				actor.UID,
			)
		}
		return nil
	})
}

// DisableUser 停用用户（禁止停用自己或最后一个启用超管）。
func DisableUser(db *gorm.DB, actor Actor, id int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if id <= 0 {
		return ErrUserNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if actor.UID == user.ID {
			return ErrCannotDisableSelf
		}
		if user.Status == statusDisabled {
			return nil
		}
		if user.IsSuper {
			var enabledSuperIDs []int64
			if err := tx.Model(&model.User{}).
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("is_super = ? AND status = ?", true, statusEnabled).
				Pluck("id", &enabledSuperIDs).Error; err != nil {
				return err
			}
			if err := validateDisableUser(actor.UID, user, enabledSuperIDs); err != nil {
				return err
			}
		}
		if err := tx.Model(&user).
			Updates(map[string]any{"status": statusDisabled, "update_time": time.Now()}).Error; err != nil {
			return err
		}
		return audit.Record(
			tx,
			model.User{}.TableName(),
			user.ID,
			model.LogEventUpdate,
			"status",
			strconv.Itoa(statusEnabled),
			strconv.Itoa(statusDisabled),
			actor.UID,
		)
	})
}
