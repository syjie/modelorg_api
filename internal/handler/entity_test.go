package handler

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
)

func TestDecodeMasterDetailChangesDistinguishesOmittedAndEmpty(t *testing.T) {
	changes, present, err := decodeMasterDetailChanges(nil)
	if err != nil || present || len(changes) != 0 {
		t.Fatalf("omitted details = %+v, present=%v err=%v", changes, present, err)
	}
	changes, present, err = decodeMasterDetailChanges(
		json.RawMessage(`[]`),
	)
	if err != nil || !present || changes == nil || len(changes) != 0 {
		t.Fatalf("empty details = %+v, present=%v err=%v", changes, present, err)
	}
	changes, present, err = decodeMasterDetailChanges(
		json.RawMessage(`null`),
	)
	if err != nil || !present || changes == nil || len(changes) != 0 {
		t.Fatalf("null details = %+v, present=%v err=%v", changes, present, err)
	}
	changes, present, err = decodeMasterDetailChanges(
		json.RawMessage(`[{"relation_id":3,"rows":[]}]`),
	)
	if err != nil || !present || len(changes) != 1 ||
		changes[0].RelationID != 3 {
		t.Fatalf("explicit details = %+v, present=%v err=%v", changes, present, err)
	}
}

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

func TestEntityErrReturnsMasterDetailConflictData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest("PUT", "/entity/1/data/2", nil)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	entityErr(context, &entity.MasterDetailVersionConflict{
		Scope:             "detail",
		RelationID:        3,
		RowID:             4,
		ClientRowID:       "tmp-1",
		CurrentUpdateTime: now,
	})
	var body struct {
		Code int `json:"code"`
		Data struct {
			Scope             string `json:"scope"`
			RelationID        int64  `json:"relation_id"`
			RowID             int64  `json:"row_id"`
			ClientRowID       string `json:"client_row_id"`
			CurrentUpdateTime string `json:"current_update_time"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != 409 ||
		body.Data.Scope != "detail" ||
		body.Data.RelationID != 3 ||
		body.Data.RowID != 4 ||
		body.Data.ClientRowID != "tmp-1" ||
		body.Data.CurrentUpdateTime == "" {
		t.Fatalf("conflict response = %+v", body)
	}
}

func TestMasterDetailListQueryParameters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(
		"GET",
		"/entity/1/data/2/details?relation_id=3&page=2&limit=50",
		nil,
	)
	relationID, err := queryOptionalPositiveInt64(context, "relation_id")
	if err != nil || relationID != 3 {
		t.Fatalf("relation_id = %d, %v", relationID, err)
	}
	page, err := queryPositiveInt(context, "page", 1)
	if err != nil || page != 2 {
		t.Fatalf("page = %d, %v", page, err)
	}
	limit, err := queryPositiveInt(context, "limit", 100)
	if err != nil || limit != 50 {
		t.Fatalf("limit = %d, %v", limit, err)
	}
	invalidContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	invalidContext.Request = httptest.NewRequest(
		"GET",
		"/entity/1/data/2/details?relation_id=0&page=x",
		nil,
	)
	if _, err := queryOptionalPositiveInt64(
		invalidContext, "relation_id",
	); err == nil {
		t.Fatal("relation_id=0 should fail")
	}
	if _, err := queryPositiveInt(
		invalidContext, "page", 1,
	); err == nil {
		t.Fatal("page=x should fail")
	}
}
