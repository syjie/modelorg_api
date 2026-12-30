package entity

import (
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestValidateEntityName(t *testing.T) {
	if err := validateEntityName(""); !errors.Is(err, ErrNameRequired) {
		t.Fatalf("空名称应报 ErrNameRequired，got %v", err)
	}
	if err := validateEntityName(strings.Repeat("长", 64)); err != nil {
		t.Fatalf("64 字符应合法，got %v", err)
	}
	if err := validateEntityName(strings.Repeat("长", 65)); !errors.Is(err, ErrNameTooLong) {
		t.Fatalf("65 字符应报 ErrNameTooLong，got %v", err)
	}
}

func TestValidateACLUIDs(t *testing.T) {
	if err := validateACLUIDs([]int64{1, 2}); err != nil {
		t.Fatalf("正整数用户 ID 应合法，got %v", err)
	}
	for _, bad := range [][]int64{{0}, {-1}, {1, 0}} {
		if err := validateACLUIDs(bad); err == nil {
			t.Fatalf("%v 应校验失败", bad)
		}
	}
}

func TestJSONBText(t *testing.T) {
	text, err := jsonbText([]int64{1, 2})
	if err != nil {
		t.Fatalf("jsonbText: %v", err)
	}
	if text != "[1,2]" {
		t.Fatalf("got %q, want %q", text, "[1,2]")
	}
	text, err = jsonbText([]int64{})
	if err != nil || text != "[]" {
		t.Fatalf("空数组 got %q err %v", text, err)
	}
}

func TestEntityUserDisplayName(t *testing.T) {
	if got := entityUserDisplayName(model.User{Nickname: " 张三 ", Username: "zhangsan"}); got != "张三" {
		t.Fatalf("nickname display = %q, want 张三", got)
	}
	if got := entityUserDisplayName(model.User{Nickname: "  ", Username: " zhangsan "}); got != "zhangsan" {
		t.Fatalf("username fallback = %q, want zhangsan", got)
	}
	if got := entityUserDisplayName(model.User{}); got != "" {
		t.Fatalf("empty display = %q, want empty", got)
	}
}
