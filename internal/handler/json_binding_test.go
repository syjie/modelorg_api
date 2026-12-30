package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestBindJSONUseNumberPreservesDecimalPrecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(
		"POST",
		"/",
		strings.NewReader(`{"data":{"amount":99999999999999.99}}`),
	)
	var request struct {
		Data map[string]any `json:"data"`
	}
	if err := bindJSONUseNumber(context, &request); err != nil {
		t.Fatalf("bindJSONUseNumber error = %v", err)
	}
	number, ok := request.Data["amount"].(json.Number)
	if !ok || number.String() != "99999999999999.99" {
		t.Fatalf("amount = %#v, want exact json.Number", request.Data["amount"])
	}
}

func TestDecodeFilterQueryUseNumberPreservesDecimalPrecision(t *testing.T) {
	var filters map[string]any
	if err := decodeJSONStringUseNumber(
		`{"amount":9007199254740993,"range":{"from":99999999999999.99}}`,
		&filters,
	); err != nil {
		t.Fatalf("decodeJSONStringUseNumber error = %v", err)
	}
	amount, ok := filters["amount"].(json.Number)
	if !ok || amount.String() != "9007199254740993" {
		t.Fatalf("amount = %#v, want exact json.Number", filters["amount"])
	}
	rangeValues, _ := filters["range"].(map[string]any)
	from, ok := rangeValues["from"].(json.Number)
	if !ok || from.String() != "99999999999999.99" {
		t.Fatalf("from = %#v, want exact json.Number", rangeValues["from"])
	}
}

func TestEntityPublishRejectsInvalidJSONBeforeServiceCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/entities/1/publish", strings.NewReader(`{"dry_run":`))
	EntityPublish(nil, nil)(context)
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode publish response: %v", err)
	}
	if payload.Code != 400 || payload.Msg == "" {
		t.Fatalf("publish invalid JSON response = %+v, want code 400", payload)
	}
}
