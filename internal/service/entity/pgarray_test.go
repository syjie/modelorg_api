package entity

import (
	"reflect"
	"testing"
)

func TestParsePgArray(t *testing.T) {
	cases := []struct {
		in   any
		want []string
	}{
		{"{a,b,c}", []string{"a", "b", "c"}},
		{"{}", []string{}},
		{`{"a,b","c"}`, []string{"a,b", "c"}},
		{`{NULL,1}`, []string{"", "1"}},
		{[]byte("{x,y}"), []string{"x", "y"}},
		{"", nil},
		{123, nil},
	}
	for _, tc := range cases {
		got := ParsePgArray(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParsePgArray(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
