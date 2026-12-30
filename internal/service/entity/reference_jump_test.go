package entity

import (
	"net/url"
	"testing"
)

func TestReferenceJumpURLsMatchFrontendRoutes(t *testing.T) {
	flowURL, err := url.Parse(flowJumpURL(7, "approval 1", "note&x", "nodeProperty.fieldPrems"))
	if err != nil {
		t.Fatalf("parse flow jump URL: %v", err)
	}
	if flowURL.Path != "/admin/flows/7" {
		t.Fatalf("flow jump path = %q, want /admin/flows/7", flowURL.Path)
	}
	flowQuery := flowURL.Query()
	if flowQuery.Get("step") != "2" ||
		flowQuery.Get("node") != "approval 1" ||
		flowQuery.Get("field") != "note&x" ||
		flowQuery.Get("property") != "nodeProperty.fieldPrems" {
		t.Fatalf("flow jump query = %v", flowQuery)
	}

	instanceURL, err := url.Parse(instanceJumpURL(19, "note&x"))
	if err != nil {
		t.Fatalf("parse instance jump URL: %v", err)
	}
	if instanceURL.Path != "/app/instances/19" || instanceURL.Query().Get("field") != "note&x" {
		t.Fatalf("instance jump URL = %q", instanceURL.String())
	}
}
