package jwt

import "testing"

func TestIssueAndParse(t *testing.T) {
	token, err := Issue("test-secret", 3600, 1, "admin", "超级管理员", 1, true)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	claims, err := Parse("test-secret", token)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.UID != 1 || claims.Username != "admin" || claims.DeptID != 1 || !claims.IsSuper {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestParseWrongSecret(t *testing.T) {
	token, err := Issue("secret-a", 3600, 1, "admin", "admin", 2, false)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := Parse("secret-b", token); err == nil {
		t.Fatal("expected error for wrong secret")
	}
}
