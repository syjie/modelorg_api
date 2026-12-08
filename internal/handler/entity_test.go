package handler

import "testing"

func TestParseStatusQuery(t *testing.T) {
	if v, err := parseStatusQuery(""); err != nil || v != -1 {
		t.Fatalf("空串应返回 -1，got %d err %v", v, err)
	}
	if v, err := parseStatusQuery("1"); err != nil || v != 1 {
		t.Fatalf("1 应返回 1，got %d err %v", v, err)
	}
	if _, err := parseStatusQuery("abc"); err == nil {
		t.Fatal("abc 应报错")
	}
	if _, err := parseStatusQuery("1.5"); err == nil {
		t.Fatal("1.5 应报错")
	}
}
