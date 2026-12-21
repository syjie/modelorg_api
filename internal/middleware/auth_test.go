package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jwt"

	"github.com/gin-gonic/gin"
)

func TestSuperOnlyRejectsNonSuperWithUnified403(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(CtxUID, int64(7))
		c.Set(CtxIsSuper, false)
		c.Next()
	})
	r.Use(SuperOnly())
	r.GET("/admin", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response = %q: %v", w.Body.String(), err)
	}
	if resp.Code != 403 || resp.Msg != "无权限操作" {
		t.Fatalf("response = %+v, want code=403 msg=无权限操作", resp)
	}
}

func TestSuperOnlyAllowsSuper(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(CtxUID, int64(1))
		c.Set(CtxIsSuper, true)
		c.Next()
	})
	r.Use(SuperOnly())
	r.GET("/admin", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("status=%d body=%q, want 200 ok", w.Code, w.Body.String())
	}
}

func TestSetUserContextOverridesJWTClaims(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	setClaimsContext(c, &jwt.Claims{
		UID: 9, Username: "stale", Nickname: "旧昵称", DeptID: 3, IsSuper: true,
	})
	setUserContext(c, model.User{
		ID: 10, Username: "current", Nickname: "当前昵称", DeptID: 5, IsSuper: false,
	})
	if got := c.GetInt64(CtxUID); got != 10 {
		t.Fatalf("uid = %d, want 10", got)
	}
	if got := c.GetString(CtxUsername); got != "current" {
		t.Fatalf("username = %q, want current", got)
	}
	if got := c.GetString(CtxNickname); got != "当前昵称" {
		t.Fatalf("nickname = %q, want 当前昵称", got)
	}
	if got := c.GetInt64(CtxDeptID); got != 5 {
		t.Fatalf("dept_id = %d, want 5", got)
	}
	if c.GetBool(CtxIsSuper) {
		t.Fatal("is_super = true, want database current value false")
	}
}
