package decimal

import (
	"encoding/json"
	"testing"
)

func TestParseAndCompareRejectFractionSyntax(t *testing.T) {
	if _, ok := Parse("1/2"); ok {
		t.Fatal(`Parse("1/2") must fail`)
	}
	if comparison, ok := Compare("9007199254740993", json.Number("9007199254740992")); !ok || comparison != 1 {
		t.Fatalf("Compare large integers = (%d, %v), want (1, true)", comparison, ok)
	}
	if !Equal("0.5000", json.Number("5e-1")) {
		t.Fatal("decimal spellings must compare equal")
	}
}

func TestNormalizePreservesDecimalText(t *testing.T) {
	for input, expected := range map[string]string{
		"9007199254740993":     "9007199254740993",
		"99999999999999.99":    "99999999999999.99",
		"001.2300":             "1.23",
		"2.5000000000000000e1": "25",
	} {
		if actual, ok := Normalize(input); !ok || actual != expected {
			t.Fatalf("Normalize(%q) = (%q, %v), want %q", input, actual, ok, expected)
		}
	}
}
