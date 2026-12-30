package response

import (
	"time"

	"modelorg-api/internal/pkg/apptime"

	"github.com/gin-gonic/gin"
)

// 统一响应契约：{code, msg, data}
// code = 0 成功；非 0 为业务错误码（http 恒为 200，错误语义在 body 中）。

func OK(c *gin.Context, data any) {
	now := apptime.Now()
	c.Header("X-Business-Time", now.UTC().Format(time.RFC3339Nano))
	c.Header("X-Business-Timezone", apptime.Location.String())
	c.JSON(200, gin.H{"code": 0, "msg": "ok", "data": data})
}

func Error(c *gin.Context, code int, msg string) {
	c.JSON(200, gin.H{"code": code, "msg": msg, "data": nil})
}

// ErrorWithData 输出携带结构化错误数据的业务错误（仍保持 HTTP 200）。
func ErrorWithData(c *gin.Context, code int, msg string, data any) {
	c.JSON(200, gin.H{"code": code, "msg": msg, "data": data})
}
