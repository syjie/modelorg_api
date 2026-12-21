package middleware

import (
	"errors"
	"log"
	"strings"

	"modelorg-api/internal/config"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jwt"
	"modelorg-api/internal/pkg/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	CtxUID      = "ctx_uid"
	CtxUsername = "ctx_username"
	CtxNickname = "ctx_nickname"
	CtxDeptID   = "ctx_dept_id"
	CtxIsSuper  = "ctx_is_super"
)

// Auth 校验 Authorization: Bearer <token>，并以数据库当前用户状态覆盖 JWT 中的身份与权限。
// db 为空时仅用于无数据库的独立中间件测试；正式路由必须传入数据库连接。
func Auth(cfg *config.Config, dbs ...*gorm.DB) gin.HandlerFunc {
	var db *gorm.DB
	if len(dbs) > 0 {
		db = dbs[0]
	}
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		token, ok := strings.CutPrefix(header, "Bearer ")
		if !ok || token == "" {
			response.Error(c, 401, "未登录或登录已过期")
			c.Abort()
			return
		}
		claims, err := jwt.Parse(cfg.JWTSecret, token)
		if err != nil {
			response.Error(c, 401, "未登录或登录已过期")
			c.Abort()
			return
		}
		if db != nil {
			var user model.User
			if err := db.Select("id", "username", "nickname", "dept_id", "status", "is_super").
				First(&user, claims.UID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					response.Error(c, 401, "未登录或登录已过期")
				} else {
					log.Printf("auth load user failed: %v", err)
					response.Error(c, 500, "登录状态校验失败")
				}
				c.Abort()
				return
			}
			if user.Status != model.UserStatusEnabled {
				response.Error(c, 401, "账号已停用")
				c.Abort()
				return
			}
			setUserContext(c, user)
		} else {
			setClaimsContext(c, claims)
		}
		c.Next()
	}
}

func setUserContext(c *gin.Context, user model.User) {
	c.Set(CtxUID, user.ID)
	c.Set(CtxUsername, user.Username)
	c.Set(CtxNickname, user.Nickname)
	c.Set(CtxDeptID, user.DeptID)
	c.Set(CtxIsSuper, user.IsSuper)
}

func setClaimsContext(c *gin.Context, claims *jwt.Claims) {
	c.Set(CtxUID, claims.UID)
	c.Set(CtxUsername, claims.Username)
	c.Set(CtxNickname, claims.Nickname)
	c.Set(CtxDeptID, claims.DeptID)
	c.Set(CtxIsSuper, claims.IsSuper)
}

// SuperOnly 仅允许数据库当前状态为超级管理员的用户访问，业务错误统一 HTTP 200 + code=403。
func SuperOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !c.GetBool(CtxIsSuper) {
			response.Error(c, 403, "无权限操作")
			c.Abort()
			return
		}
		c.Next()
	}
}
