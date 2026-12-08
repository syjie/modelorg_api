package response

import "github.com/gin-gonic/gin"

// 统一响应契约：{code, msg, data}
// code = 0 成功；非 0 为业务错误码（http 恒为 200，错误语义在 body 中）。

func OK(c *gin.Context, data any) {
	c.JSON(200, gin.H{"code": 0, "msg": "ok", "data": data})
}

func Error(c *gin.Context, code int, msg string) {
	c.JSON(200, gin.H{"code": code, "msg": msg, "data": nil})
}
