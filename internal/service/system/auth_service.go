package system

import (
	"errors"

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
