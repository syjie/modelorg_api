package jwt

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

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

func TestParseRejectsExpiredToken(t *testing.T) {
	token, err := Issue("test-secret", -10, 1, "admin", "admin", 1, false)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := Parse("test-secret", token); err == nil {
		t.Fatal("expected error for expired token")
	}
}

func TestParseRejectsTokenWithoutExp(t *testing.T) {
	claims := &Claims{
		UID:      1,
		Username: "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt: jwt.NewNumericDate(time.Now()),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("test-secret"))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := Parse("test-secret", token); err == nil {
		t.Fatal("expected error for token without exp")
	}
}

func TestParseAcceptValidToken(t *testing.T) {
	token, err := Issue("test-secret", 3600, 7, "user7", "用户七", 3, true)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	claims, err := Parse("test-secret", token)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.UID != 7 || claims.Username != "user7" || claims.DeptID != 3 || !claims.IsSuper {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}
