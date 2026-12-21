package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"modelorg-api/internal/middleware"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
)

type systemTestResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

func systemTestRouter(super bool, uid int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	group.Use(func(c *gin.Context) {
		c.Set(middleware.CtxUID, uid)
		c.Set(middleware.CtxIsSuper, super)
		c.Next()
	})
	RegisterSystemAppRoutes(group, nil)
	admin := group.Group("/admin/system")
	admin.Use(middleware.SuperOnly())
	RegisterSystemAdminRoutes(admin, nil)
	legacy := group.Group("")
	legacy.Use(middleware.SuperOnly())
	RegisterSystemLegacyAdminRoutes(legacy, nil)
	return r
}

func performSystemRequest(t *testing.T, r *gin.Engine, method, path, body string) systemTestResponse {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s http status = %d, want 200", method, path, w.Code)
	}
	var resp systemTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%s %s response = %q: %v", method, path, w.Body.String(), err)
	}
	return resp
}

func TestRegisterSystemRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	RegisterSystemAppRoutes(group, nil)
	admin := group.Group("/admin/system")
	admin.Use(middleware.SuperOnly())
	RegisterSystemAdminRoutes(admin, nil)
	legacy := group.Group("")
	legacy.Use(middleware.SuperOnly())
	RegisterSystemLegacyAdminRoutes(legacy, nil)
	got := make(map[string]bool)
	for _, route := range r.Routes() {
		got[route.Method+" "+route.Path] = true
	}
	want := []string{
		"GET /api/v1/menus",
		"GET /api/v1/users",
		"GET /api/v1/depts",
		"GET /api/v1/admin/system/users",
		"POST /api/v1/admin/system/users",
		"GET /api/v1/admin/system/menus",
		"POST /api/v1/admin/system/menus",
		"PUT /api/v1/admin/system/menus/:id",
		"GET /api/v1/admin/system/roles",
		"PUT /api/v1/admin/system/roles/:id/menus",
		"GET /api/v1/admin/system/logs",
		"GET /api/v1/users/import-template",
		"POST /api/v1/users/import",
		"POST /api/v1/users",
		"PUT /api/v1/users/:id",
		"POST /api/v1/users/:id/reset-password",
		"DELETE /api/v1/users/:id",
		"POST /api/v1/depts",
		"PUT /api/v1/depts/:id",
		"DELETE /api/v1/depts/:id",
		"GET /api/v1/roles",
		"POST /api/v1/roles",
		"PUT /api/v1/roles/:id",
		"DELETE /api/v1/roles/:id",
		"PUT /api/v1/roles/:id/menus",
		"POST /api/v1/menus",
		"PUT /api/v1/menus/:id",
		"DELETE /api/v1/menus/:id",
		"GET /api/v1/logs",
	}
	for _, route := range want {
		if !got[route] {
			t.Fatalf("route %s not registered", route)
		}
	}
}

func TestSystemAdminRoutesRequireSuper(t *testing.T) {
	r := systemTestRouter(false, 7)
	for _, path := range []string{
		"/api/v1/admin/system/users",
		"/api/v1/admin/system/depts",
		"/api/v1/admin/system/roles",
		"/api/v1/admin/system/menus",
		"/api/v1/admin/system/logs",
	} {
		resp := performSystemRequest(t, r, http.MethodGet, path, "")
		if resp.Code != 403 || resp.Msg != "无权限操作" {
			t.Fatalf("GET %s code=%d msg=%q, want 403 无权限操作", path, resp.Code, resp.Msg)
		}
	}
}

func TestSystemErrCode(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{err: system.ErrForbidden, want: 403},
		{err: system.ErrUserNotFound, want: 404},
		{err: system.ErrDeptNotFound, want: 404},
		{err: system.ErrRoleNotFound, want: 404},
		{err: system.ErrMenuNotFound, want: 404},
		{err: system.ErrUsernameExists, want: 409},
		{err: system.ErrRoleCodeExists, want: 409},
		{err: system.ErrCannotDisableSelf, want: 409},
		{err: system.ErrLastSuperAdmin, want: 409},
		{err: system.ErrDeptHasChildren, want: 409},
		{err: system.ErrDeptHasUsers, want: 409},
		{err: system.ErrRoleBoundUsers, want: 409},
		{err: system.ErrMenuHasChildren, want: 409},
		{err: system.ErrDeptParentCycle, want: 409},
		{err: system.ErrMenuParentCycle, want: 409},
		{err: system.ErrUsernameRequired, want: 400},
		{err: system.ErrNicknameRequired, want: 400},
		{err: system.ErrPasswordTooShort, want: 400},
		{err: system.ErrPasswordTooLong, want: 400},
		{err: system.ErrInvalidStatus, want: 400},
		{err: system.ErrInvalidDeptID, want: 400},
		{err: system.ErrInvalidLeaderID, want: 400},
		{err: system.ErrInvalidParentID, want: 400},
		{err: system.ErrDeptNameRequired, want: 400},
		{err: system.ErrDeptParentNotFound, want: 400},
		{err: system.ErrLeaderNotFound, want: 400},
		{err: system.ErrRoleNameRequired, want: 400},
		{err: system.ErrRoleCodeRequired, want: 400},
		{err: system.ErrMenuTitleRequired, want: 400},
		{err: system.ErrMenuParentNotFound, want: 400},
		{err: system.ErrInvalidLogEvent, want: 400},
		{err: system.ErrInvalidLogTime, want: 400},
		{err: system.ErrInvalidLogTimeRange, want: 400},
		{err: system.ErrImportPasswordRequired, want: 400},
		{err: system.ErrUnsupportedImportFile, want: 400},
		{err: system.ErrEmptyImportFile, want: 400},
		{err: system.ErrImportFileTooLarge, want: 400},
		{err: system.ErrImportHeaderInvalid, want: 400},
		{err: system.ErrInvalidImportFile, want: 400},
		{err: errors.New("db down"), want: 500},
	}
	for _, tt := range cases {
		if got := systemErrCode(tt.err); got != tt.want {
			t.Fatalf("systemErrCode(%v) = %d, want %d", tt.err, got, tt.want)
		}
	}
}

func TestSystemWriteRequiresSuper(t *testing.T) {
	r := systemTestRouter(false, 7)
	cases := []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodGet, path: "/api/v1/users/import-template"},
		{method: http.MethodPost, path: "/api/v1/users/import"},
		{method: http.MethodPost, path: "/api/v1/users", body: `{"username":"u","nickname":"n","password":"123456"}`},
		{method: http.MethodPut, path: "/api/v1/users/1", body: `{}`},
		{method: http.MethodPost, path: "/api/v1/users/1/reset-password", body: `{"password":"123456"}`},
		{method: http.MethodDelete, path: "/api/v1/users/1"},
		{method: http.MethodPost, path: "/api/v1/depts", body: `{"name":"d"}`},
		{method: http.MethodPut, path: "/api/v1/depts/1", body: `{}`},
		{method: http.MethodDelete, path: "/api/v1/depts/1"},
		{method: http.MethodPost, path: "/api/v1/roles", body: `{"name":"r","code":"c"}`},
		{method: http.MethodPut, path: "/api/v1/roles/1", body: `{}`},
		{method: http.MethodDelete, path: "/api/v1/roles/1"},
		{method: http.MethodPut, path: "/api/v1/roles/1/menus", body: `{"menu_ids":[]}`},
		{method: http.MethodPost, path: "/api/v1/menus", body: `{"title":"t"}`},
		{method: http.MethodPut, path: "/api/v1/menus/1", body: `{}`},
		{method: http.MethodDelete, path: "/api/v1/menus/1"},
		{method: http.MethodGet, path: "/api/v1/logs"},
	}
	for _, tt := range cases {
		resp := performSystemRequest(t, r, tt.method, tt.path, tt.body)
		if resp.Code != 403 {
			t.Fatalf("%s %s code = %d, want 403 (msg=%s)", tt.method, tt.path, resp.Code, resp.Msg)
		}
	}
}

func TestSystemWriteValidationWithoutDB(t *testing.T) {
	r := systemTestRouter(true, 1)
	cases := []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodPut, path: "/api/v1/users/abc", body: `{}`},
		{method: http.MethodPost, path: "/api/v1/users", body: `{"username":"  ","nickname":"n","password":"123456"}`},
		{method: http.MethodPost, path: "/api/v1/users", body: `{"username":"u","nickname":"n","password":"123"}`},
		{method: http.MethodPost, path: "/api/v1/users", body: `{"username":"u","nickname":"","password":"123456"}`},
		{method: http.MethodPost, path: "/api/v1/users/1/reset-password", body: `{"password":"123"}`},
		{method: http.MethodPost, path: "/api/v1/depts", body: `{"name":" "}`},
		{method: http.MethodPost, path: "/api/v1/roles", body: `{"name":"","code":"c"}`},
		{method: http.MethodPost, path: "/api/v1/roles", body: `{"name":"r","code":" "}`},
		{method: http.MethodPost, path: "/api/v1/menus", body: `{"title":" "}`},
		{method: http.MethodPut, path: "/api/v1/menus/0", body: `{}`},
		{method: http.MethodPut, path: "/api/v1/roles/1/menus", body: `{}`},
		{method: http.MethodGet, path: "/api/v1/users?status=9"},
		{method: http.MethodGet, path: "/api/v1/users?dept_id=-1"},
		{method: http.MethodGet, path: "/api/v1/users?page=abc"},
		{method: http.MethodGet, path: "/api/v1/logs?event=bad"},
		{method: http.MethodGet, path: "/api/v1/logs?start=bad"},
		{method: http.MethodGet, path: "/api/v1/logs?page=abc"},
		{method: http.MethodGet, path: "/api/v1/logs?uid=-1"},
		{method: http.MethodGet, path: "/api/v1/logs?pk_id=-1"},
		{method: http.MethodPost, path: "/api/v1/users/import", body: `{}`},
	}
	for _, tt := range cases {
		resp := performSystemRequest(t, r, tt.method, tt.path, tt.body)
		if resp.Code != 400 {
			t.Fatalf("%s %s code = %d, want 400 (msg=%s)", tt.method, tt.path, resp.Code, resp.Msg)
		}
	}
}

func TestSystemUserImportTemplateDownload(t *testing.T) {
	r := systemTestRouter(true, 1)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/import-template", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	contentType := w.Header().Get("Content-Type")
	if !strings.Contains(contentType, "spreadsheetml") {
		t.Fatalf("content type = %q", contentType)
	}
	_, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil {
		t.Fatalf("parse content disposition error = %v", err)
	}
	if params["filename"] != "用户导入模板.xlsx" {
		t.Fatalf("filename = %q, want 用户导入模板.xlsx", params["filename"])
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("open template error = %v", err)
	}
	defer workbook.Close()
	rows, err := workbook.GetRows("用户导入")
	if err != nil {
		t.Fatalf("read data sheet error = %v", err)
	}
	wantHeaders := []string{"用户名*", "昵称*", "部门", "角色编码"}
	if len(rows) == 0 || len(rows[0]) != len(wantHeaders) {
		t.Fatalf("template headers = %#v", rows)
	}
	for i, want := range wantHeaders {
		if rows[0][i] != want {
			t.Fatalf("header[%d] = %q, want %q", i, rows[0][i], want)
		}
	}
	if sheets := workbook.GetSheetList(); len(sheets) < 2 || sheets[1] != "说明" {
		t.Fatalf("sheets = %#v, want 说明 sheet", sheets)
	}
}

func TestSystemUserImportMultipartPasswordValidation(t *testing.T) {
	r := systemTestRouter(true, 1)
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "users.csv")
	if err != nil {
		t.Fatalf("create form file error = %v", err)
	}
	if _, err := part.Write([]byte("用户名*,昵称*\nu1,用户一\n")); err != nil {
		t.Fatalf("write file error = %v", err)
	}
	if err := writer.WriteField("default_password", "123"); err != nil {
		t.Fatalf("write default password error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer error = %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users/import", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp systemTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Code != 400 {
		t.Fatalf("code = %d, want 400 (msg=%s)", resp.Code, resp.Msg)
	}
	if strings.Contains(w.Body.String(), "123") {
		t.Fatalf("response leaked password: %s", w.Body.String())
	}
}

func TestMeIncludesMustChangePassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/v1/auth/me", func(c *gin.Context) {
		c.Set(middleware.CtxUID, int64(7))
		c.Set(middleware.CtxUsername, "u7")
		c.Set(middleware.CtxNickname, "用户七")
		c.Set(middleware.CtxDeptID, int64(2))
		c.Set(middleware.CtxIsSuper, false)
		Me(nil)(c)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			UID                int64 `json:"uid"`
			MustChangePassword *bool `json:"must_change_password"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Code != 0 || resp.Data.UID != 7 {
		t.Fatalf("response = %#v", resp)
	}
	if resp.Data.MustChangePassword == nil || *resp.Data.MustChangePassword {
		t.Fatalf("must_change_password = %v, want false", resp.Data.MustChangePassword)
	}
}
