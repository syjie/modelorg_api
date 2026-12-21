package system

import (
	"errors"
	"testing"
	"time"

	"modelorg-api/internal/model"
)

func TestParseLogTime(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)

	start, err := parseLogTime("2026-12-16", loc, false)
	if err != nil {
		t.Fatalf("parse start date error = %v", err)
	}
	wantStart := time.Date(2026, 12, 16, 0, 0, 0, 0, loc)
	if !start.Equal(wantStart) {
		t.Fatalf("start = %s, want %s", start, wantStart)
	}

	end, err := parseLogTime("2026-12-16", loc, true)
	if err != nil {
		t.Fatalf("parse end date error = %v", err)
	}
	wantEnd := time.Date(2026, 12, 16, 23, 59, 59, 999999999, loc)
	if !end.Equal(wantEnd) {
		t.Fatalf("end = %s, want %s", end, wantEnd)
	}

	rfc, err := parseLogTime("2026-12-16T10:20:30Z", loc, true)
	if err != nil {
		t.Fatalf("parse RFC3339 error = %v", err)
	}
	wantRFC := time.Date(2026, 12, 16, 10, 20, 30, 0, time.UTC)
	if !rfc.Equal(wantRFC) {
		t.Fatalf("rfc = %s, want %s", rfc, wantRFC)
	}

	if _, err := parseLogTime("2026/12/16", loc, false); !errors.Is(err, ErrInvalidLogTime) {
		t.Fatalf("invalid date error = %v, want ErrInvalidLogTime", err)
	}
}

func TestParseLogTimeExportedUsesShanghai(t *testing.T) {
	got, err := ParseLogTime("2026-12-16", false)
	if err != nil {
		t.Fatalf("ParseLogTime error = %v", err)
	}
	_, offset := got.Zone()
	if offset != 8*60*60 {
		t.Fatalf("zone offset = %d, want 28800", offset)
	}
}

func TestResolveOperatorName(t *testing.T) {
	users := map[int64]model.User{
		2: {ID: 2, Username: "u2", Nickname: "张三"},
		3: {ID: 3, Username: "u3", Nickname: "  "},
		4: {ID: 4, Username: "", Nickname: ""},
	}
	cases := []struct {
		uid  int64
		want string
	}{
		{uid: 2, want: "张三"},
		{uid: 3, want: "u3"},
		{uid: 4, want: "用户#4"},
		{uid: 9, want: "用户#9"},
		{uid: 0, want: "系统"},
		{uid: -1, want: "系统"},
	}
	for _, tt := range cases {
		if got := resolveOperatorName(tt.uid, users); got != tt.want {
			t.Fatalf("resolveOperatorName(%d) = %q, want %q", tt.uid, got, tt.want)
		}
	}
}

func TestLogToDTO(t *testing.T) {
	created := time.Date(2026, 12, 16, 9, 30, 0, 0, time.FixedZone("CST", 8*60*60))
	log := model.SystemLog{
		ID:         12,
		Table:      "ya_user",
		PKID:       3,
		Event:      model.LogEventUpdate,
		Field:      "nickname",
		OldValue:   "旧",
		NewValue:   "新",
		CreateUID:  2,
		CreateTime: created,
	}
	dto := logToDTO(log, map[int64]model.User{
		2: {ID: 2, Username: "admin", Nickname: "管理员"},
	})
	if dto.ID != 12 || dto.Table != "ya_user" || dto.PKID != 3 || dto.Event != model.LogEventUpdate {
		t.Fatalf("dto = %#v", dto)
	}
	if dto.Field != "nickname" || dto.OldValue != "旧" || dto.NewValue != "新" {
		t.Fatalf("dto values = %#v", dto)
	}
	if dto.OperatorName != "管理员" || dto.CreateUID != 2 || !dto.CreateTime.Equal(created) {
		t.Fatalf("dto operator = %#v", dto)
	}
}

func TestNormalizeLogQuery(t *testing.T) {
	got, err := normalizeLogQuery(LogListQuery{
		Page:    0,
		Limit:   500,
		Table:   " ya_user ",
		Event:   " update ",
		Keyword: "  nick ",
	})
	if err != nil {
		t.Fatalf("normalizeLogQuery error = %v", err)
	}
	if got.Page != 1 || got.Limit != 100 {
		t.Fatalf("page/limit = %d/%d, want 1/100", got.Page, got.Limit)
	}
	if got.Table != "ya_user" || got.Event != model.LogEventUpdate || got.Keyword != "nick" {
		t.Fatalf("normalized = %#v", got)
	}

	defaults, err := normalizeLogQuery(LogListQuery{})
	if err != nil {
		t.Fatalf("defaults error = %v", err)
	}
	if defaults.Page != 1 || defaults.Limit != 20 {
		t.Fatalf("defaults = %d/%d, want 1/20", defaults.Page, defaults.Limit)
	}

	if _, err := normalizeLogQuery(LogListQuery{Event: "remove"}); !errors.Is(err, ErrInvalidLogEvent) {
		t.Fatalf("invalid event error = %v, want ErrInvalidLogEvent", err)
	}
}

func TestListLogsValidationWithoutDB(t *testing.T) {
	_, err := ListLogs(nil, Actor{UID: 7}, LogListQuery{})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-super error = %v, want ErrForbidden", err)
	}

	super := Actor{UID: 1, IsSuper: true}
	if _, err := ListLogs(nil, super, LogListQuery{Event: "bad"}); !errors.Is(err, ErrInvalidLogEvent) {
		t.Fatalf("bad event error = %v, want ErrInvalidLogEvent", err)
	}
	if _, err := ListLogs(nil, super, LogListQuery{Start: "not-date"}); !errors.Is(err, ErrInvalidLogTime) {
		t.Fatalf("bad start error = %v, want ErrInvalidLogTime", err)
	}
	if _, err := ListLogs(nil, super, LogListQuery{End: "not-date"}); !errors.Is(err, ErrInvalidLogTime) {
		t.Fatalf("bad end error = %v, want ErrInvalidLogTime", err)
	}
	if _, err := ListLogs(nil, super, LogListQuery{
		Start: "2026-12-17",
		End:   "2026-12-16",
	}); !errors.Is(err, ErrInvalidLogTimeRange) {
		t.Fatalf("reversed range error = %v, want ErrInvalidLogTimeRange", err)
	}
}
