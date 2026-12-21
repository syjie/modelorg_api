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
		"GET /api/v1/flow/definitions",
		"POST /api/v1/flow/definitions/:id/instances",
		"GET /api/v1/flow/instances",
		"GET /api/v1/admin/entities",
		"POST /api/v1/admin/entities",
		"GET /api/v1/admin/entities/:id",
		"PUT /api/v1/admin/entities/:id/layouts/:layoutType",
		"POST /api/v1/admin/entities/:id/publish",
		"GET /api/v1/admin/flows/definitions",
		"PUT /api/v1/admin/flows/definitions/:id/design",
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
