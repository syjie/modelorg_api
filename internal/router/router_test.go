package router

import (
	"testing"

	"modelorg-api/internal/config"
)

func TestNewRegistersAppAdminAndLegacyRoutes(t *testing.T) {
	r := New(&config.Config{JWTSecret: "test-secret"}, nil, nil)
	got := make(map[string]bool, len(r.Routes()))
	for _, route := range r.Routes() {
		got[route.Method+" "+route.Path] = true
	}
	want := []string{
		"GET /api/v1/menus",
		"GET /api/v1/users",
		"GET /api/v1/depts",
		"GET /api/v1/entity/:id",
		"GET /api/v1/entity/:id/data",
		"POST /api/v1/entity/:id/data",
		"GET /api/v1/entity/:id/data/:dataId/details",
		"GET /api/v1/entity/:id/simulate/flows",
		"POST /api/v1/entity/:id/simulate/flows/:flowId/mapping",
		"GET /api/v1/flow/definitions",
		"POST /api/v1/flow/definitions/:id/instances",
		"GET /api/v1/flow/instances",
		"GET /api/v1/admin/entities",
		"GET /api/v1/admin/entities/navigation",
		"POST /api/v1/admin/entities",
		"GET /api/v1/admin/entities/import-template",
		"POST /api/v1/admin/entities/import/preview",
		"POST /api/v1/admin/entities/import",
		"GET /api/v1/admin/entities/:id",
		"GET /api/v1/admin/entities/:id/draft",
		"POST /api/v1/admin/entities/:id/draft",
		"POST /api/v1/admin/entities/:id/draft/import",
		"PUT /api/v1/admin/entities/:id/draft",
		"GET /api/v1/admin/entities/:id/versions",
		"GET /api/v1/admin/entities/:id/automations",
		"POST /api/v1/admin/entities/:id/automations",
		"PUT /api/v1/admin/entities/:id/automations/:automationId",
		"GET /api/v1/admin/entities/:id/automations/:automationId/actions",
		"PUT /api/v1/admin/entities/:id/automations/:automationId/actions",
		"POST /api/v1/admin/entities/:id/automations/:automationId/simulate",
		"GET /api/v1/admin/entities/:id/automations/:automationId/runs",
		"POST /api/v1/admin/entities/:id/automations/:automationId/runs/:runId/retry",
		"GET /api/v1/admin/external-connections",
		"POST /api/v1/admin/external-connections",
		"PUT /api/v1/admin/external-connections/:id",
		"POST /api/v1/admin/external-connections/:id/operations",
		"PUT /api/v1/admin/external-connections/:id/operations/:operationId",
		"POST /api/v1/admin/entities/:id/versions/:versionID/restore",
		"POST /api/v1/admin/entities/:id/compare",
		"PUT /api/v1/admin/entities/:id/layouts/:layoutType",
		"POST /api/v1/admin/entities/:id/simulate",
		"GET /api/v1/admin/entities/:id/simulate/flows",
		"POST /api/v1/admin/entities/:id/simulate/flows/:flowId/mapping",
		"POST /api/v1/admin/entities/:id/publish",
		"GET /api/v1/admin/entity-templates",
		"POST /api/v1/admin/entities/:id/templates",
		"POST /api/v1/admin/entities/:id/copy/preview",
		"POST /api/v1/admin/entities/:id/copy",
		"POST /api/v1/admin/entity-templates/:templateId/instantiate/preview",
		"POST /api/v1/admin/entity-templates/:templateId/instantiate",
		"GET /api/v1/admin/flows/definitions",
		"PUT /api/v1/admin/flows/definitions/:id/design",
		"POST /api/v1/admin/flows/definitions/:id/simulate",
		"GET /api/v1/admin/system/menus",
		"POST /api/v1/admin/system/users",
		"POST /api/v1/entity",
		"PUT /api/v1/flow/definitions/:id/nodes",
	}
	for _, key := range want {
		if !got[key] {
			t.Fatalf("route %s not registered", key)
		}
	}
}
