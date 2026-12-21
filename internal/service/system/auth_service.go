package system

import (
	"errors"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/config"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jwt"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	ErrUserNotFound = errors.New("用户不存在")
	ErrUserDisabled = errors.New("用户已停用")
	ErrBadPassword  = errors.New("用户名或密码错误")
	// ErrOldPasswordWrong 原密码不正确。
	ErrOldPasswordWrong = errors.New("原密码不正确")
)

// Login 校验本地账号密码并签发 JWT。
func Login(db *gorm.DB, cfg *config.Config, username, password string) (string, model.User, error) {
	var user model.User
	if err := db.Where("username = ?", username).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", user, ErrUserNotFound
		}
		return "", user, err
	}
	if user.Status != model.UserStatusEnabled {
		return "", user, ErrUserDisabled
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", user, ErrBadPassword
	}
	token, err := jwt.Issue(cfg.JWTSecret, cfg.TokenTTL, user.ID, user.Username, user.Nickname, user.DeptID, user.IsSuper)
	if err != nil {
		return "", user, err
	}
	return token, user, nil
}

// EnsureSuperAdmin 无任何用户时按环境变量创建超级管理员（幂等）。
func EnsureSuperAdmin(db *gorm.DB, cfg *config.Config) error {
	if cfg.AdminUser == "" || cfg.AdminPass == "" {
		return nil
	}
	var count int64
	if err := db.Model(&model.User{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.AdminPass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return db.Create(&model.User{
		Username:     cfg.AdminUser,
		Nickname:     "超级管理员",
		PasswordHash: string(hash),
		Status:       model.UserStatusEnabled,
		IsSuper:      true,
	}).Error
}

// ChangePassword 修改当前登录用户密码：校验原密码、bcrypt 存储并写审计（不含明文）。
func ChangePassword(db *gorm.DB, uid int64, oldPassword, newPassword string) error {
	if uid <= 0 {
		return ErrUserNotFound
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.First(&user, uid).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(oldPassword)) != nil {
			return ErrOldPasswordWrong
		}
		if err := tx.Model(&user).
			Updates(map[string]any{
				"password_hash":        string(hash),
				"must_change_password": false,
				"update_time":          time.Now(),
			}).Error; err != nil {
			return err
		}
		return audit.Record(tx, model.User{}.TableName(), user.ID, model.LogEventUpdate, "password", "", "已修改", uid)
	})
}

// GetMustChangePassword 查询用户是否需要在下次登录时强制修改密码。
func GetMustChangePassword(db *gorm.DB, uid int64) (bool, error) {
	if uid <= 0 {
		return false, ErrUserNotFound
	}
	var user model.User
	if err := db.Select("id", "must_change_password").First(&user, uid).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrUserNotFound
		}
		return false, err
	}
	return user.MustChangePassword, nil
}
