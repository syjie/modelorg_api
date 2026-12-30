package entity

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestNormalizePermissionScope(t *testing.T) {
	tests := []struct {
		name  string
		scope string
		mode  string
		want  string
	}{
		{name: "private defaults to own", mode: model.AclModePrivate, want: "own"},
		{name: "private alias", scope: model.AclModePrivate, mode: model.AclModePrivate, want: "own"},
		{name: "dept rejects all", scope: "all", mode: model.AclModeDept, want: "dept"},
		{name: "all accepts dept", scope: "dept", mode: model.AclModeAll, want: "dept"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeScope(test.scope, test.mode); got != test.want {
				t.Fatalf("normalizeScope(%q, %q) = %q, want %q", test.scope, test.mode, got, test.want)
			}
		})
	}
}

func TestPermissionScopeAllowed(t *testing.T) {
	if scopeAllowed(model.AclModePrivate, "all", false) {
		t.Fatal("private entity must not allow all-record scope")
	}
	if !scopeAllowed(model.AclModePrivate, model.AclModePrivate, false) {
		t.Fatal("private scope alias should map to own")
	}
	if !scopeAllowed(model.AclModeDept, "dept", false) {
		t.Fatal("dept entity should allow dept scope")
	}
	if scopeAllowed(model.AclModeDept, "all", false) {
		t.Fatal("dept entity must not allow all scope")
	}
	if !scopeAllowed(model.AclModePrivate, "all", true) {
		t.Fatal("super administrator may inspect all records")
	}
}
