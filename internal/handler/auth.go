package handler

import (
	"errors"
	"log"

	"modelorg-api/internal/config"
	"modelorg-api/internal/middleware"
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type LoginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// ChangePasswordRequest 修改本人密码入参。
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

func Login(db *gorm.DB, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req LoginRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		token, _, err := system.Login(db, cfg, req.Username, req.Password)
		if err != nil {
			switch {
			case errors.Is(err, system.ErrUserNotFound),
				errors.Is(err, system.ErrBadPassword):
				response.Error(c, 400, "用户名或密码错误")
			case errors.Is(err, system.ErrUserDisabled):
				response.Error(c, 400, "用户已停用")
			default:
				log.Printf("login error: %v", err)
				response.Error(c, 500, "登录失败")
			}
			return
		}
		response.OK(c, gin.H{"token": token})
	}
}

// Me 返回当前登录用户信息（含首次登录强制改密标记）。
func Me(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetInt64(middleware.CtxUID)
		deptID := c.GetInt64(middleware.CtxDeptID)
		mustChangePassword := false
		deptName := ""
		if db != nil && uid > 0 {
			value, err := system.GetMustChangePassword(db, uid)
			if err != nil {
				switch {
				case errors.Is(err, system.ErrUserNotFound):
					response.Error(c, 400, "用户不存在")
				default:
					log.Printf("auth me error: %v", err)
					response.Error(c, 500, "获取用户信息失败")
				}
				return
			}
			mustChangePassword = value
			deptName, err = system.GetDeptName(db, deptID)
			if err != nil {
				log.Printf("auth me dept error: %v", err)
				response.Error(c, 500, "获取用户信息失败")
				return
			}
		}
		response.OK(c, gin.H{
			"uid":                  uid,
			"username":             c.GetString(middleware.CtxUsername),
			"nickname":             c.GetString(middleware.CtxNickname),
			"dept_id":              deptID,
			"dept_name":            deptName,
			"is_super":             c.GetBool(middleware.CtxIsSuper),
			"must_change_password": mustChangePassword,
		})
	}
}

// ChangePassword 修改当前登录用户密码。
func ChangePassword(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req ChangePasswordRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		err := system.ChangePassword(db, c.GetInt64(middleware.CtxUID), req.OldPassword, req.NewPassword)
		if err != nil {
			switch {
			case errors.Is(err, system.ErrOldPasswordWrong):
				response.Error(c, 400, "原密码不正确")
			case errors.Is(err, system.ErrPasswordTooShort),
				errors.Is(err, system.ErrPasswordTooLong):
				response.Error(c, 400, err.Error())
			case errors.Is(err, system.ErrUserNotFound):
				response.Error(c, 400, "用户不存在")
			default:
				log.Printf("change password error: %v", err)
				response.Error(c, 500, "修改密码失败")
			}
			return
		}
		response.OK(c, gin.H{"ok": true})
	}
}
