package entity

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/decimal"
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

func TestValidateFieldValueUsesExactDecimalBounds(t *testing.T) {
	field := &model.EntityField{
		Field: "amount", Label: "金额", Type: "number",
		ValidateJSON: map[string]any{
			"max_value": json.Number("9007199254740992"),
		},
	}
	err := ValidateFieldValue(field, "9007199254740993")
	if !errors.Is(err, ErrValidateFailed) || !strings.Contains(err.Error(), "9007199254740992") {
		t.Fatalf("value above exact max = %v", err)
	}
	if err := ValidateFieldValue(field, "9007199254740992"); err != nil {
		t.Fatalf("value at exact max = %v", err)
	}
	field.ValidateJSON["min_value"] = json.Number("9007199254740993")
	field.ValidateJSON["max_value"] = json.Number("9007199254740994")
	if err := ValidateFieldValue(field, "1/2"); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("fraction expression must be rejected, got %v", err)
	}
}

func TestPrepareCreateValuesBeforeFormulaEvaluation(t *testing.T) {
	fields := []model.EntityField{
		{
			Field: "price", Label: "单价", Type: "number",
			Status:        model.FieldStatusEnabled,
			DefaultSource: DefaultSourceFixed,
			PropsJSON:     model.JSONObject{"default_value": json.Number("2")},
		},
		{
			Field: "total", Label: "合计", Type: "number",
			Status:      model.FieldStatusEnabled,
			PropsJSON:   model.JSONObject{"precision": json.Number("20"), "scale": json.Number("4")},
			FormulaJSON: model.JSONObject{"expression": "price * 3"},
		},
	}
	now := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	prepared := prepareCreateValues(fields, map[string]any{}, 7, 9, now)
	if !decimal.Equal(prepared["price"], "2") {
		t.Fatalf("prepared default = %#v, want exact 2", prepared["price"])
	}
	evaluated, err := applyEntityFormulas(
		&EntityDetail{Entity: &model.Entity{ID: 1}, Fields: fields},
		prepared, 7, 9, now,
	)
	if err != nil {
		t.Fatalf("applyEntityFormulas error = %v", err)
	}
	if !decimal.Equal(evaluated["total"], "6") {
		t.Fatalf("formula result = %#v, want 6 from the default value", evaluated["total"])
	}
}

func TestJSONNumericIDsAndSlicesAreAccepted(t *testing.T) {
	id, err := toInt64Safe(json.Number("9007199254740993"))
	if err != nil || id != 9007199254740993 {
		t.Fatalf("toInt64Safe(json.Number) = (%d, %v)", id, err)
	}
	ids, err := toInt64Slice([]any{json.Number("1"), json.Number("2")})
	if err != nil || len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("toInt64Slice([]json.Number) = (%v, %v)", ids, err)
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

func TestValidateFieldValueReferenceCopy(t *testing.T) {
	tests := []struct {
		name  string
		field model.EntityField
		value any
		want  string
	}{
		{
			name:  "required",
			field: model.EntityField{Field: "name", Type: "input", Label: "姓名", ValidateJSON: map[string]any{"required": true}},
			value: " ",
			want:  "表单内容<姓名>必填！",
		},
		{
			name:  "min length",
			field: model.EntityField{Field: "name", Type: "input", Label: "姓名", ValidateJSON: map[string]any{"min_length": float64(2)}},
			value: "张",
			want:  "表单内容<姓名>至少填写2个字符",
		},
		{
			name:  "max length alias",
			field: model.EntityField{Field: "name", Type: "input", Label: "姓名", ValidateJSON: map[string]any{"max": float64(2)}},
			value: "张三丰",
			want:  "表单内容<姓名>最多填写2个字符",
		},
		{
			name:  "number invalid",
			field: model.EntityField{Field: "amount", Type: "number", Label: "金额"},
			value: "abc",
			want:  "表单内容<金额>必须是数字",
		},
		{
			name:  "number range aliases",
			field: model.EntityField{Field: "amount", Type: "number", Label: "金额", ValidateJSON: map[string]any{"min_value": float64(10), "max_value": float64(20)}},
			value: 21,
			want:  "表单内容<金额>不能大于20",
		},
		{
			name:  "date",
			field: model.EntityField{Field: "day", Type: "date", Label: "日期"},
			value: "2026/12/17",
			want:  "表单内容<日期>日期格式不正确",
		},
		{
			name:  "email format",
			field: model.EntityField{Field: "email", Type: "input", Label: "邮箱", ValidateJSON: map[string]any{"format": "email"}},
			value: "not-an-email",
			want:  "表单内容<邮箱>邮箱格式不正确",
		},
		{
			name:  "phone format alias",
			field: model.EntityField{Field: "phone", Type: "input", Label: "手机号", ValidateJSON: map[string]any{"format": "telephone"}},
			value: "12345",
			want:  "表单内容<手机号>手机号格式不正确",
		},
		{
			name:  "mobile format rule",
			field: model.EntityField{Field: "phone", Type: "input", Label: "手机号", ValidateJSON: map[string]any{"mobile_format": true}},
			value: "12345",
			want:  "表单内容<手机号>手机号格式不正确",
		},
		{
			name: "custom tip",
			field: model.EntityField{
				Field: "name", Type: "input", Label: "姓名",
				ValidateJSON: map[string]any{"required": true, "custom_tip": true, "custom_tip_text": "请填写姓名"},
			},
			value: "",
			want:  "请填写姓名",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateFieldValue(&tt.field, tt.value)
			if !errors.Is(err, ErrValidateFailed) {
				t.Fatalf("error = %v, want ErrValidateFailed", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %q, want contains %q", err.Error(), tt.want)
			}
		})
	}
}

func TestValidateEmailFormatBoundaries(t *testing.T) {
	validLongLocal := strings.Repeat("a", 64) + "@example.com"
	validLongDomain := "a@" + strings.Repeat("a", 63) + ".com"
	invalidLongLocal := strings.Repeat("a", 65) + "@example.com"
	invalidLongDomainLabel := "a@" + strings.Repeat("a", 64) + ".com"
	cases := []struct {
		name  string
		email string
		valid bool
	}{
		{name: "normal", email: "a@b.com", valid: true},
		{name: "uppercase", email: "A@B.COM", valid: true},
		{name: "dot plus tag", email: "first.last+tag@sub.example.co.uk", valid: true},
		{name: "underscore local", email: "user_name@example.travel", valid: true},
		{name: "hyphenated domain", email: "user@sub-domain.example.com", valid: true},
		{name: "single char tld", email: "a@b.c", valid: true},
		{name: "numeric tld prefix", email: "user@example.com1", valid: true},
		{name: "numeric subdomain", email: "user@123.example.com", valid: true},
		{name: "all atom chars", email: "!#$%&'*+-/=?^_`{|}~@example.com", valid: true},
		{name: "quoted local", email: `"test"@example.com`, valid: true},
		{name: "quoted escaped", email: `"test\"test"@example.com`, valid: true},
		{name: "ipv4 literal", email: "user@[127.0.0.1]", valid: true},
		{name: "ipv6 literal", email: "user@[IPv6:2001:db8::1]", valid: true},
		{name: "max local length", email: validLongLocal, valid: true},
		{name: "max label length", email: validLongDomain, valid: true},
		{name: "single label domain", email: "a@b", valid: false},
		{name: "localhost domain", email: "user@localhost", valid: false},
		{name: "domain leading hyphen", email: "a@-b.com", valid: false},
		{name: "domain trailing hyphen", email: "a@b-.com", valid: false},
		{name: "domain empty label", email: "a@.b.com", valid: false},
		{name: "domain trailing dot", email: "a@b.com.", valid: false},
		{name: "domain consecutive dots", email: "a@b..com", valid: false},
		{name: "local consecutive dots", email: "a..b@example.com", valid: false},
		{name: "local leading dot", email: ".a@example.com", valid: false},
		{name: "local trailing dot", email: "a.@example.com", valid: false},
		{name: "local space", email: "a b@example.com", valid: false},
		{name: "quoted space", email: `"a b"@example.com`, valid: false},
		{name: "domain underscore", email: "a@exa_mple.com", valid: false},
		{name: "numeric tld", email: "a@example.123", valid: false},
		{name: "tld leading digit", email: "a@example.1com", valid: false},
		{name: "non ascii local", email: "ü@example.com", valid: false},
		{name: "non ascii domain", email: "a@exämple.com", valid: false},
		{name: "trailing newline", email: "a@b.com\n", valid: false},
		{name: "multiple addresses", email: "a@b.com, c@d.com", valid: false},
		{name: "parentheses local", email: "a(b)@example.com", valid: false},
		{name: "unescaped quote local", email: `a"b@example.com`, valid: false},
		{name: "missing local", email: "@b.com", valid: false},
		{name: "missing domain", email: "a@", valid: false},
		{name: "double at", email: "a@@b.com", valid: false},
		{name: "unbracketed ipv4", email: "user@127.0.0.1", valid: false},
		{name: "invalid ipv4 literal", email: "user@[256.1.1.1]", valid: false},
		{name: "invalid ipv6 literal", email: "user@[IPv6:bad]", valid: false},
		{name: "local too long", email: invalidLongLocal, valid: false},
		{name: "domain label too long", email: invalidLongDomainLabel, valid: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := invalidTextFormatMessage(map[string]any{"format": "email"}, tt.email)
			if tt.valid && got != "" {
				t.Fatalf("email %q should be valid, got %q", tt.email, got)
			}
			if !tt.valid && got != "邮箱格式不正确" {
				t.Fatalf("email %q should be invalid, got %q", tt.email, got)
			}
		})
	}
}

func TestValidateFieldValueDateTimeAndPattern(t *testing.T) {
	datetime := model.EntityField{Field: "at", Type: "datetime", Label: "时间"}
	for _, value := range []any{
		"2026-12-17T10:00:00+08:00",
		"2026-12-17 10:00:00+08:00",
		"2026-12-17 10:00:00.123+08:00",
		time.Now(),
	} {
		if err := validateFieldValue(&datetime, value); err != nil {
			t.Fatalf("datetime %v should be valid, got %v", value, err)
		}
	}

	pattern := model.EntityField{
		Field: "code", Type: "input", Label: "编码",
		ValidateJSON: map[string]any{"pattern": `^[A-Z]+\d+$`},
	}
	if err := validateFieldValue(&pattern, "A12"); err != nil {
		t.Fatalf("valid pattern should pass, got %v", err)
	}
	if err := validateFieldValue(&pattern, "a12"); !errors.Is(err, ErrValidateFailed) ||
		!strings.Contains(err.Error(), "格式不正确") {
		t.Fatalf("invalid pattern value error = %v", err)
	}

	broken := model.EntityField{
		Field: "code", Type: "input", Label: "编码",
		ValidateJSON: map[string]any{"pattern": `[`},
	}
	if err := validateFieldValue(&broken, "A12"); !errors.Is(err, ErrValidateFailed) ||
		!strings.Contains(err.Error(), "格式校验规则配置错误") {
		t.Fatalf("broken pattern error = %v", err)
	}
}

func TestValidateFieldValueExtendedControls(t *testing.T) {
	timeRange := model.EntityField{Field: "period", Type: "datetimerange", Label: "日期范围"}
	for _, value := range []any{
		[]any{"2026-12-17 09:00", "2026-12-17 18:00"},
		[]string{"2026-12-17T09:00:00+08:00", "2026-12-17T18:00:00+08:00"},
		[]any{time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local), time.Date(2026, 12, 17, 18, 0, 0, 0, time.Local)},
	} {
		if err := validateFieldValue(&timeRange, value); err != nil {
			t.Fatalf("datetime range %v should be valid, got %v", value, err)
		}
	}
	for _, value := range []any{
		[]any{"2026-12-17 18:00", "2026-12-17 09:00"},
		[]any{"2026-12-17 09:00"},
		"2026-12-17 09:00",
	} {
		if err := validateFieldValue(&timeRange, value); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("datetime range %v error = %v, want ErrValidateFailed", value, err)
		}
	}

	cascader := model.EntityField{Field: "area", Type: "cascader", Label: "两级下拉"}
	if err := validateFieldValue(&cascader, []any{"zj", "hz"}); err != nil {
		t.Fatalf("two-level path should be valid, got %v", err)
	}
	for _, value := range []any{[]any{"zj"}, []any{"", "hz"}, "hz"} {
		if err := validateFieldValue(&cascader, value); !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("cascader %v error = %v, want ErrValidateFailed", value, err)
		}
	}
}

func TestConvertExtendedControls(t *testing.T) {
	rangeField := model.EntityField{Field: "period", Type: "datetimerange", Label: "日期范围"}
	columns, err := convertForInsert(&rangeField, []any{"2026-12-17 09:00", "2026-12-17 18:00"})
	if err != nil {
		t.Fatalf("convert datetimerange: %v", err)
	}
	if columns["period_start"] != "2026-12-17 09:00" || columns["period_end"] != "2026-12-17 18:00" {
		t.Fatalf("datetimerange columns = %#v", columns)
	}

	cascaderField := model.EntityField{Field: "area", Type: "cascader", Label: "两级下拉"}
	columns, err = convertForInsert(&cascaderField, []any{"zj", "hz"})
	if err != nil {
		t.Fatalf("convert cascader: %v", err)
	}
	if got, ok := columns["area"].([]string); !ok || len(got) != 2 || got[1] != "hz" {
		t.Fatalf("cascader column = %#v", columns["area"])
	}

	dataSource := model.EntityField{
		Field: "source", Type: "dataSource", Label: "数据源",
		PropsJSON: map[string]any{"multiple": true},
	}
	columns, err = convertForInsert(&dataSource, []any{"10", "20"})
	if err != nil {
		t.Fatalf("convert dataSource: %v", err)
	}
	if got, ok := columns["source"].([]string); !ok || len(got) != 2 {
		t.Fatalf("dataSource column = %#v", columns["source"])
	}
}

func TestConvertForInsertAllowsNullNumericFormulaResult(t *testing.T) {
	field := model.EntityField{Field: "amount", Label: "金额", Type: "number"}
	columns, err := convertForInsert(&field, nil)
	if err != nil {
		t.Fatalf("convertForInsert(nil) error = %v", err)
	}
	if value, exists := columns["amount"]; !exists || value != nil {
		t.Fatalf("columns = %+v, want amount NULL", columns)
	}
	columns, err = convertForInsert(&field, json.Number("99999999999999.99"))
	if err != nil {
		t.Fatalf("convertForInsert(decimal) error = %v", err)
	}
	if columns["amount"] != "99999999999999.99" {
		t.Fatalf("decimal column = %#v, want exact decimal string", columns["amount"])
	}
}

func TestNormalizeRowPreservesExactNumericText(t *testing.T) {
	fields := []model.EntityField{
		{Field: "amount", Label: "金额", Type: "number", Status: model.FieldStatusEnabled},
	}
	row := map[string]any{"amount": []byte("99999999999999.99")}
	normalizeRowForFields(row, fields)
	if row["amount"] != "99999999999999.99" {
		t.Fatalf("normalized amount = %#v, want exact decimal string", row["amount"])
	}
}

func TestBuildRecordUpdatesRequiredCannotBeCleared(t *testing.T) {
	fields := []model.EntityField{
		{
			Field: "name", Type: "input", Label: "姓名", Status: model.FieldStatusEnabled,
			ValidateJSON: map[string]any{"required": true},
		},
	}
	for _, value := range []any{"", "   ", nil, []any{}} {
		_, err := buildRecordUpdates(fields, map[string]any{"name": value})
		if !errors.Is(err, ErrValidateFailed) {
			t.Fatalf("required field clear (%#v) error = %v, want ErrValidateFailed", value, err)
		}
		if !strings.Contains(err.Error(), "表单内容<姓名>必填！") {
			t.Fatalf("required field clear (%#v) message = %q", value, err.Error())
		}
	}
}

func TestBuildRecordUpdatesClearsOptionalColumns(t *testing.T) {
	fields := []model.EntityField{
		{Field: "name", Type: "input", Label: "姓名", Status: model.FieldStatusEnabled},
		{Field: "amount", Type: "number", Label: "金额", Status: model.FieldStatusEnabled},
		{Field: "owner", Type: "lookup", Label: "负责人", Status: model.FieldStatusEnabled},
		{Field: "tags", Type: "checkbox", Label: "标签", Status: model.FieldStatusEnabled},
		{Field: "members", Type: "member", Label: "成员", Status: model.FieldStatusEnabled, PropsJSON: map[string]any{"multiple": true}},
	}
	updates, err := buildRecordUpdates(fields, map[string]any{
		"name":    "",
		"amount":  nil,
		"owner":   nil,
		"tags":    []any{},
		"members": []any{},
	})
	if err != nil {
		t.Fatalf("clear optional columns error = %v", err)
	}
	if updates["name"] != "" || updates["amount"] != nil || updates["owner_id"] != int64(0) {
		t.Fatalf("cleared scalar updates = %#v", updates)
	}
	tags, ok := updates["tags"].([]string)
	if !ok || len(tags) != 0 {
		t.Fatalf("cleared tags = %#v, want empty []string", updates["tags"])
	}
	members, ok := updates["members"].([]int64)
	if !ok || len(members) != 0 {
		t.Fatalf("cleared members = %#v, want empty []int64", updates["members"])
	}
}
