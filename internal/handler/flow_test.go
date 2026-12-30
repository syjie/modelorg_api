package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"modelorg-api/internal/middleware"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
)

func TestFlowErrCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "definition not found", err: workflow.ErrDefinitionNotFound, want: 404},
		{name: "definition version not found", err: workflow.ErrDefinitionVersionNotFound, want: 404},
		{name: "wrapped instance not found", err: fmt.Errorf("x: %w", workflow.ErrInstanceNotFound), want: 404},
		{name: "task not found", err: workflow.ErrTaskNotFound, want: 404},
		{name: "cc not found", err: workflow.ErrCcNotFound, want: 404},
		{name: "entity record not found", err: entity.ErrRecordNotFound, want: 404},
		{name: "no permission", err: workflow.ErrNoPermission, want: 403},
		{name: "not applicant", err: workflow.ErrNotApplicant, want: 403},
		{name: "task forbidden", err: workflow.ErrTaskForbidden, want: 403},
		{name: "reject not allowed", err: workflow.ErrRejectNotAllowed, want: 403},
		{name: "field permission denied", err: workflow.ErrFieldPermissionDenied, want: 403},
		{name: "fill scope denied", err: workflow.ErrFillScopeDenied, want: 403},
		{name: "fill draft disabled", err: workflow.ErrFillDraftDisabled, want: 403},
		{name: "entity no permission", err: entity.ErrNoPermission, want: 403},
		{name: "already published", err: workflow.ErrDefinitionAlreadyPublished, want: 409},
		{name: "not published", err: workflow.ErrDefinitionNotPublished, want: 409},
		{name: "nodes immutable", err: workflow.ErrDefinitionNodesImmutable, want: 409},
		{name: "design immutable", err: workflow.ErrDefinitionDesignImmutable, want: 409},
		{name: "state conflict", err: workflow.ErrStateConflict, want: 409},
		{name: "paused", err: workflow.ErrInstancePaused, want: 409},
		{name: "task not current", err: workflow.ErrTaskNotCurrent, want: 409},
		{name: "no approver", err: workflow.ErrNoApproverResolved, want: 409},
		{name: "dept leader", err: workflow.ErrDeptLeaderNotFound, want: 409},
		{name: "flow loop", err: workflow.ErrFlowLoop, want: 409},
		{name: "version conflict", err: entity.ErrVersionConflict, want: 409},
		{name: "detail ownership", err: entity.ErrMasterDetailOwnership, want: 409},
		{name: "idempotency conflict", err: entity.ErrMasterDetailIdempotency, want: 409},
		{name: "flow request conflict", err: workflow.ErrInstanceRequestConflict, want: 409},
		{name: "flow action request conflict", err: workflow.ErrActionRequestConflict, want: 409},
		{name: "entity unique conflict", err: entity.ErrUniqueConflict, want: 409},
		{name: "entity type immutable", err: entity.ErrTypeImmutable, want: 409},
		{name: "entity field name immutable", err: entity.ErrFieldNameImmutable, want: 409},
		{name: "entity not published", err: entity.ErrEntityNotPublished, want: 409},
		{name: "node key duplicate", err: workflow.ErrNodeKeyDuplicate, want: 400},
		{name: "condition invalid", err: workflow.ErrNodeConditionInvalid, want: 400},
		{name: "unknown", err: errors.New("boom"), want: 400},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := flowErrCode(tt.err); got != tt.want {
				t.Fatalf("flowErrCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

func TestRegisterFlowRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	RegisterFlowAppRoutes(group, nil)
	admin := group.Group("/admin/flows")
	admin.Use(middleware.SuperOnly())
	RegisterFlowAdminRoutes(admin, nil)
	legacy := group.Group("")
	legacy.Use(middleware.SuperOnly())
	RegisterFlowLegacyAdminRoutes(legacy, nil)

	want := []string{
		"POST /api/v1/admin/flows/reconcile",
		"GET /api/v1/admin/flows/templates",
		"GET /api/v1/admin/flows/templates/:id",
		"POST /api/v1/admin/flows/templates",
		"POST /api/v1/admin/flows/templates/:id/copy",
		"PUT /api/v1/admin/flows/templates/:id",
		"POST /api/v1/admin/flows/definitions",
		"GET /api/v1/admin/flows/definitions",
		"GET /api/v1/admin/flows/definitions/:id",
		"GET /api/v1/admin/flows/definitions/:id/versions",
		"GET /api/v1/admin/flows/definitions/:id/draft",
		"POST /api/v1/admin/flows/definitions/:id/draft/open",
		"PUT /api/v1/admin/flows/definitions/:id/draft",
		"POST /api/v1/admin/flows/definitions/:id/compare",
		"POST /api/v1/admin/flows/definitions/:id/publish-preview",
		"POST /api/v1/admin/flows/definitions/:id/versions/:versionId/restore-draft",
		"GET /api/v1/admin/flows/definitions/:id/versions/:versionId",
		"POST /api/v1/admin/flows/definitions/:id/versions/:versionId/rollback",
		"PUT /api/v1/admin/flows/definitions/:id",
		"PUT /api/v1/admin/flows/definitions/:id/design",
		"PUT /api/v1/admin/flows/definitions/:id/nodes",
		"POST /api/v1/admin/flows/definitions/:id/validate",
		"POST /api/v1/admin/flows/definitions/:id/preview",
		"POST /api/v1/admin/flows/definitions/:id/preview/lookup",
		"POST /api/v1/admin/flows/definitions/:id/simulate",
		"POST /api/v1/admin/flows/definitions/:id/formulas/evaluate",
		"POST /api/v1/admin/flows/definitions/:id/publish",
		"POST /api/v1/admin/flows/definitions/:id/offline",
		"POST /api/v1/flow/reconcile",
		"POST /api/v1/flow/definitions",
		"GET /api/v1/flow/definitions",
		"GET /api/v1/flow/definitions/:id",
		"GET /api/v1/flow/definitions/:id/versions",
		"GET /api/v1/flow/definitions/:id/versions/:versionId",
		"POST /api/v1/flow/definitions/:id/versions/:versionId/rollback",
		"PUT /api/v1/flow/definitions/:id",
		"PUT /api/v1/flow/definitions/:id/design",
		"PUT /api/v1/flow/definitions/:id/nodes",
		"POST /api/v1/flow/definitions/:id/validate",
		"POST /api/v1/flow/definitions/:id/preview",
		"POST /api/v1/flow/definitions/:id/publish",
		"POST /api/v1/flow/definitions/:id/offline",
		"POST /api/v1/flow/definitions/:id/instances",
		"GET /api/v1/flow/instances",
		"GET /api/v1/flow/instances/:id",
		"POST /api/v1/flow/instances/:id/submit",
		"POST /api/v1/flow/instances/:id/tasks/:taskId/approve",
		"POST /api/v1/flow/instances/:id/tasks/:taskId/reject",
		"POST /api/v1/flow/instances/:id/resubmit",
		"POST /api/v1/flow/instances/:id/withdraw",
		"POST /api/v1/flow/instances/:id/pause",
		"POST /api/v1/flow/instances/:id/resume",
		"POST /api/v1/flow/instances/:id/executions/:executionId/retry",
		"POST /api/v1/flow/instances/:id/urge",
		"POST /api/v1/flow/instances/:id/close",
		"POST /api/v1/flow/instances/:id/comments",
		"POST /api/v1/flow/instances/:id/transfer",
		"POST /api/v1/flow/instances/:id/ccs/:ccId/read",
	}
	got := make(map[string]bool, len(r.Routes()))
	for _, route := range r.Routes() {
		got[route.Method+" "+route.Path] = true
	}
	if len(got) != len(want) {
		t.Fatalf("route count = %d, want %d", len(got), len(want))
	}
	for _, key := range want {
		if !got[key] {
			t.Fatalf("missing route %s", key)
		}
	}
}

func TestFlowDefinitionSimulateRejectsInvalidPathAndBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1")
	group.Use(func(c *gin.Context) {
		c.Set(middleware.CtxUID, int64(1))
		c.Set(middleware.CtxIsSuper, true)
		c.Next()
	})
	RegisterFlowAdminRoutes(group.Group("/admin/flows"), nil)

	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "invalid path id",
			path: "/api/v1/admin/flows/definitions/bad/simulate",
			body: "{}",
		},
		{
			name: "invalid json",
			path: "/api/v1/admin/flows/definitions/1/simulate",
			body: "{",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(
				http.MethodPost, test.path, strings.NewReader(test.body),
			)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK {
				t.Fatalf("http status = %d, want 200", recorder.Code)
			}
			var response flowTestResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("response = %q: %v", recorder.Body.String(), err)
			}
			if response.Code != 400 || response.Msg == "" {
				t.Fatalf("response = %+v", response)
			}
			if string(response.Data) != "null" {
				t.Fatalf("data = %s, want null", string(response.Data))
			}
		})
	}
}

type flowTestResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func flowTestRouterWithUser(super bool, uid int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	group.Use(func(c *gin.Context) {
		c.Set(middleware.CtxUID, uid)
		c.Set(middleware.CtxIsSuper, super)
		c.Next()
	})
	RegisterFlowAppRoutes(group, nil)
	admin := group.Group("/admin/flows")
	admin.Use(middleware.SuperOnly())
	RegisterFlowAdminRoutes(admin, nil)
	legacy := group.Group("")
	legacy.Use(middleware.SuperOnly())
	RegisterFlowLegacyAdminRoutes(legacy, nil)
	return r
}

func TestFlowReconcileRequiresSuperAdmin(t *testing.T) {
	r := flowTestRouterWithUser(false, 7)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/flow/reconcile", strings.NewReader(""))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp flowTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response = %q: %v", w.Body.String(), err)
	}
	if resp.Code != 403 || resp.Msg != "无权限操作" || string(resp.Data) != "null" {
		t.Fatalf("response = %+v data=%s, want code=403 msg=无权限操作 data=null", resp, string(resp.Data))
	}
}

func TestFlowReconcileHidesInternalError(t *testing.T) {
	r := flowTestRouterWithUser(true, 1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/flow/reconcile", strings.NewReader(""))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp flowTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response = %q: %v", w.Body.String(), err)
	}
	if resp.Code != 500 || resp.Msg == "" || strings.Contains(resp.Msg, "数据库") {
		t.Fatalf("response = %+v, want generic 500 message without internal details", resp)
	}
	if string(resp.Data) != "null" {
		t.Fatalf("data = %s, want null", string(resp.Data))
	}
}

func TestFlowErrReturnsValidationData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	err := &workflow.FlowValidationError{
		ErrorType: "condition_config",
		Nodes: []workflow.FlowValidationNode{
			{NodeID: "cond_1", NodeName: "条件", NodeType: 3},
		},
		Message: "条件节点配置不合法",
		Cause:   workflow.ErrNodeConditionInvalid,
	}
	flowErr(c, err)
	if w.Code != http.StatusOK {
		t.Fatalf("http status = %d, want 200", w.Code)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			ErrorType  string `json:"error_type"`
			ErrorNodes []struct {
				NodeID   string `json:"node_id"`
				NodeName string `json:"node_name"`
				NodeType int    `json:"node_type"`
			} `json:"error_nodes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response = %q: %v", w.Body.String(), err)
	}
	if resp.Code != 400 || resp.Msg != "条件节点配置不合法" || resp.Data.ErrorType != "condition_config" {
		t.Fatalf("response = %+v", resp)
	}
	if len(resp.Data.ErrorNodes) != 1 || resp.Data.ErrorNodes[0].NodeID != "cond_1" ||
		resp.Data.ErrorNodes[0].NodeName != "条件" || resp.Data.ErrorNodes[0].NodeType != 3 {
		t.Fatalf("error_nodes = %+v", resp.Data.ErrorNodes)
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	flowErr(c, &workflow.FlowValidationError{
		ErrorType: "invalid_edge",
		Message:   "节点流转目标不存在",
		Cause:     workflow.ErrNodeReferenceInvalid,
	})
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response without nodes = %q: %v", w.Body.String(), err)
	}
	if resp.Code != 400 || resp.Data.ErrorType != "invalid_edge" || len(resp.Data.ErrorNodes) != 0 {
		t.Fatalf("response without nodes = %+v", resp)
	}
	if !strings.Contains(w.Body.String(), `"error_nodes":[]`) {
		t.Fatalf("empty error_nodes should be [] in response: %s", w.Body.String())
	}
}
