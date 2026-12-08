package handler

import (
	"strconv"

	"modelorg-api/internal/middleware"

	"github.com/gin-gonic/gin"
)

// currentUser 当前登录态（由 Auth 中间件写入）。
type currentUser struct {
	UID     int64
	DeptID  int64
	IsSuper bool
}

func cur(c *gin.Context) currentUser {
	return currentUser{
		UID:     c.GetInt64(middleware.CtxUID),
		DeptID:  c.GetInt64(middleware.CtxDeptID),
		IsSuper: c.GetBool(middleware.CtxIsSuper),
	}
}

// pathID 解析路径参数 id。
func pathID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	return id
}

func pathFieldID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("fieldId"), 10, 64)
	return id
}

func pathDataID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("dataId"), 10, 64)
	return id
}
