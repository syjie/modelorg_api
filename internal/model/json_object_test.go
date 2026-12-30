package model

import (
	"encoding/json"
	"testing"
)

func TestJSONObjectScanPreservesUnsafeNumbers(t *testing.T) {
	var value JSONObject
	if err := value.Scan([]byte(`{"safe":100,"large":9007199254740993,"decimal":99999999999999.99}`)); err != nil {
		t.Fatalf("Scan error = %v", err)
	}
	safe, ok := value["safe"].(json.Number)
	if !ok || safe.String() != "100" {
		t.Fatalf("safe number = %#v, want exact json.Number(100)", value["safe"])
	}
	large, ok := value["large"].(json.Number)
	if !ok || large.String() != "9007199254740993" {
		t.Fatalf("large number = %#v, want exact json.Number", value["large"])
	}
	decimal, ok := value["decimal"].(json.Number)
	if !ok || decimal.String() != "99999999999999.99" {
		t.Fatalf("decimal = %#v, want exact json.Number", value["decimal"])
	}
}

func TestJSONArrayScanPreservesNestedExactNumbers(t *testing.T) {
	var value JSONArray
	if err := value.Scan([]byte(`[{"precision":20,"value":9007199254740993}]`)); err != nil {
		t.Fatalf("Scan error = %v", err)
	}
	if len(value) != 1 {
		t.Fatalf("length = %d, want 1", len(value))
	}
	for key, want := range map[string]string{"precision": "20", "value": "9007199254740993"} {
		number, ok := value[0][key].(json.Number)
		if !ok || number.String() != want {
			t.Fatalf("%s = %#v, want exact json.Number(%s)", key, value[0][key], want)
		}
	}
}
