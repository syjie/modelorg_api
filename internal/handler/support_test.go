package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseIDList(t *testing.T) {
	ids, err := parseIDList("1, 2,3")
	if err != nil || len(ids) != 3 || ids[0] != 1 || ids[2] != 3 {
		t.Fatalf("parseIDList valid = %v, %v", ids, err)
	}
	for _, raw := range []string{"", "1,,2", "0", "a", "1,-2"} {
		if _, err := parseIDList(raw); err == nil {
			t.Fatalf("parseIDList(%q) 应报错", raw)
		}
	}
}

func TestParseOptionalNonNegativeInt(t *testing.T) {
	if v, err := parseOptionalNonNegativeInt("", "x"); err != nil || v != 0 {
		t.Fatalf("empty = %d, %v", v, err)
	}
	if v, err := parseOptionalNonNegativeInt(" 12 ", "x"); err != nil || v != 12 {
		t.Fatalf("12 = %d, %v", v, err)
	}
	for _, raw := range []string{"-1", "1.5", "abc"} {
		if _, err := parseOptionalNonNegativeInt(raw, "x"); err == nil {
			t.Fatalf("parseOptionalNonNegativeInt(%q) 应报错", raw)
		}
	}
}

func TestAttachmentDisposition(t *testing.T) {
	ascii := attachmentDisposition("report.pdf", "")
	if !strings.HasPrefix(ascii, "attachment") || !strings.Contains(ascii, "report.pdf") {
		t.Fatalf("ascii disposition = %q", ascii)
	}
	utf8 := attachmentDisposition("测试 文件.pdf", "")
	if !strings.HasPrefix(utf8, "attachment") || !strings.Contains(utf8, "filename*=utf-8''") {
		t.Fatalf("utf8 disposition = %q", utf8)
	}
	fallback := attachmentDisposition("", "stored.bin")
	if !strings.Contains(fallback, "stored.bin") {
		t.Fatalf("fallback disposition = %q", fallback)
	}
	if got := attachmentDisposition("", ""); got == "" {
		t.Fatal("disposition 不应为空")
	}
}

func TestFormOrQueryInt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/attachments?entity_id=7", io.NopCloser(strings.NewReader("record_id=9")))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.Request = req
	if v, err := formOrQueryInt(c, "entity_id"); err != nil || v != 7 {
		t.Fatalf("query entity_id = %d, %v", v, err)
	}
	if v, err := formOrQueryInt(c, "record_id"); err != nil || v != 9 {
		t.Fatalf("form record_id = %d, %v", v, err)
	}
	if v, err := formOrQueryInt(c, "missing"); err != nil || v != 0 {
		t.Fatalf("missing = %d, %v", v, err)
	}
}

func TestRegisterSupportRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	RegisterAttachmentRoutes(group, nil)
	RegisterMessageRoutes(group, nil)
	RegisterEntityTransferRoutes(group, nil)

	got := make(map[string]bool)
	for _, route := range r.Routes() {
		got[route.Method+" "+route.Path] = true
	}
	want := []string{
		"POST /api/v1/attachments",
		"GET /api/v1/attachments",
		"GET /api/v1/attachments/:id/meta",
		"GET /api/v1/attachments/:id",
		"DELETE /api/v1/attachments/:id",
		"GET /api/v1/messages",
		"GET /api/v1/messages/unread-count",
		"POST /api/v1/messages",
		"POST /api/v1/messages/read-all",
		"POST /api/v1/messages/:id/read",
		"DELETE /api/v1/messages/:id",
		"GET /api/v1/entity/:id/export",
		"GET /api/v1/entity/:id/import-template",
		"POST /api/v1/entity/:id/import",
	}
	for _, route := range want {
		if !got[route] {
			t.Fatalf("缺少路由：%s（已注册：%v）", route, got)
		}
	}
}
