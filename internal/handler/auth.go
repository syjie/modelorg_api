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

func Me(c *gin.Context) {
	response.OK(c, gin.H{
		"uid":      c.GetInt64(middleware.CtxUID),
		"username": c.GetString(middleware.CtxUsername),
		"nickname": c.GetString(middleware.CtxNickname),
		"dept_id":  c.GetInt64(middleware.CtxDeptID),
		"is_super": c.GetBool(middleware.CtxIsSuper),
	})
}
