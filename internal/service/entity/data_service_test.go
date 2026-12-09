package entity

import (
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestBuildRecordUpdatesTitle(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
	}
	updates, err := buildRecordUpdates(fields, map[string]any{"title": "新标题"})
	if err != nil {
		t.Fatalf("更新 title 应合法，got %v", err)
	}
	if updates["title"] != "新标题" {
		t.Fatalf("title 应写入 updates，got %#v", updates["title"])
	}
}

func TestBuildRecordUpdatesTitleEmpty(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
	}
	for _, v := range []any{"", "   ", nil} {
		updates, err := buildRecordUpdates(fields, map[string]any{"title": v})
		if err != nil {
			t.Fatalf("空 title(%#v) 应跳过不报错，got %v", v, err)
		}
		if _, ok := updates["title"]; ok {
			t.Fatalf("空 title(%#v) 不应写入 updates", v)
		}
	}
}

func TestBuildRecordUpdatesTitleTooLong(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
	}
	if _, err := buildRecordUpdates(fields, map[string]any{"title": strings.Repeat("长", 256)}); !errors.Is(err, ErrTitleTooLong) {
		t.Fatalf("256 字符标题应报 ErrTitleTooLong，got %v", err)
	}
	ok := strings.Repeat("长", 255)
	updates, err := buildRecordUpdates(fields, map[string]any{"title": ok})
	if err != nil || updates["title"] != ok {
		t.Fatalf("255 字符标题应合法，got err=%v updates=%#v", err, updates)
	}
}

func TestBuildRecordUpdatesUnknownAndDisabled(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
		{Field: "secret", Type: "input", Label: "停用字段", Status: model.FieldStatusDisabled},
	}
	if _, err := buildRecordUpdates(fields, map[string]any{"not_exists": "x"}); !errors.Is(err, ErrUnknownField) {
		t.Fatalf("未知字段应报 ErrUnknownField，got %v", err)
	}
	if _, err := buildRecordUpdates(fields, map[string]any{"secret": "x"}); !errors.Is(err, ErrUnknownField) {
		t.Fatalf("停用字段应报 ErrUnknownField，got %v", err)
	}
}

func TestBuildRecordUpdatesNormalField(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
	}
	updates, err := buildRecordUpdates(fields, map[string]any{"name": "张三"})
	if err != nil {
		t.Fatalf("更新业务字段应合法，got %v", err)
	}
	if updates["name"] != "张三" {
		t.Fatalf("name 应写入 updates，got %#v", updates["name"])
	}
}

func TestRejectDraftData(t *testing.T) {
	if err := rejectDraftData(&model.Entity{Status: model.EntityStatusDraft}); !errors.Is(err, ErrEntityNotPublished) {
		t.Fatalf("草稿实体应报 ErrEntityNotPublished，got %v", err)
	}
	if err := rejectDraftData(&model.Entity{Status: model.EntityStatusPublished}); err != nil {
		t.Fatalf("已发布实体应放行，got %v", err)
	}
	if err := rejectDraftData(&model.Entity{Status: model.EntityStatusOffline}); err != nil {
		t.Fatalf("下架实体应放行（表保留），got %v", err)
	}
}
