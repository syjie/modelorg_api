package middleware

import (
	"strings"

	"modelorg-api/internal/config"
	"modelorg-api/internal/pkg/jwt"
	"modelorg-api/internal/pkg/response"

	"github.com/gin-gonic/gin"
)

const (
	CtxUID      = "ctx_uid"
	CtxUsername = "ctx_username"
	CtxNickname = "ctx_nickname"
	CtxDeptID   = "ctx_dept_id"
	CtxIsSuper  = "ctx_is_super"
)

// Auth 校验 Authorization: Bearer <token>。
func Auth(cfg *config.Config) gin.HandlerFunc {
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
		c.Set(CtxUID, claims.UID)
		c.Set(CtxUsername, claims.Username)
		c.Set(CtxNickname, claims.Nickname)
		c.Set(CtxDeptID, claims.DeptID)
		c.Set(CtxIsSuper, claims.IsSuper)
		c.Next()
	}
}
