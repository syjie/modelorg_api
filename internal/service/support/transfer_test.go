package support

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"github.com/xuri/excelize/v2"
)

func testFields() []model.EntityField {
	return []model.EntityField{
		{ID: 1, Field: "disabled_f", Label: "停用字段", Type: "input", Sort: 0, Status: model.FieldStatusDisabled},
		{ID: 2, Field: "amount", Label: "金额", Type: "number", Sort: 1, Status: model.FieldStatusEnabled},
		{ID: 3, Field: "name", Label: "名称", Type: "input", Sort: 2, Status: model.FieldStatusEnabled,
			ValidateJSON: map[string]any{"required": true}},
		{ID: 4, Field: "status", Label: "状态", Type: "select", Sort: 3, Status: model.FieldStatusEnabled},
		{ID: 5, Field: "active", Label: "启用", Type: "switch", Sort: 4, Status: model.FieldStatusEnabled},
		{ID: 6, Field: "tags", Label: "标签", Type: "checkbox", Sort: 5, Status: model.FieldStatusEnabled},
		{ID: 7, Field: "owners", Label: "负责人", Type: "member", Sort: 6, Status: model.FieldStatusEnabled,
			PropsJSON: map[string]any{"multiple": true}},
		{ID: 8, Field: "project_id", Label: "项目", Type: "lookup", Sort: 7, Status: model.FieldStatusEnabled},
		{ID: 9, Field: "geo", Label: "定位", Type: "location", Sort: 8, Status: model.FieldStatusEnabled},
		{ID: 10, Field: "start_date", Label: "开始日期", Type: "date", Sort: 9, Status: model.FieldStatusEnabled},
		{ID: 11, Field: "start_at", Label: "开始时间", Type: "datetime", Sort: 10, Status: model.FieldStatusEnabled},
		{ID: 12, Field: "files", Label: "附件", Type: "attachment", Sort: 11, Status: model.FieldStatusEnabled},
		{ID: 13, Field: "region", Label: "地区", Type: "region", Sort: 12, Status: model.FieldStatusEnabled,
			PropsJSON: map[string]any{"multiple": true}},
		{ID: 14, Field: "items", Label: "明细", Type: "masterDetail", Sort: 13, Status: model.FieldStatusEnabled},
		{ID: 15, Field: "code", Label: "编号", Type: "serial", Sort: 14, Status: model.FieldStatusEnabled},
	}
}

func TestBuildExportColumns(t *testing.T) {
	cols := buildExportColumns(testFields())
	if cols[0].Kind != "title" || cols[0].Header != "标题" {
		t.Fatalf("first column = %#v, want 标题", cols[0])
	}
	wantHeaders := []string{
		"标题", "金额", "名称", "状态", "启用", "标签", "负责人", "项目", "定位",
		"开始日期", "开始时间", "附件", "地区", "明细", "编号", "创建人", "创建时间", "更新时间",
	}
	if len(cols) != len(wantHeaders) {
		t.Fatalf("columns len = %d, want %d", len(cols), len(wantHeaders))
	}
	for i, want := range wantHeaders {
		if cols[i].Header != want {
			t.Fatalf("column %d header = %q, want %q", i, cols[i].Header, want)
		}
	}
	if cols[len(cols)-3].Kind != "creator" || cols[len(cols)-2].Kind != "create_time" || cols[len(cols)-1].Kind != "update_time" {
		t.Fatalf("system columns mismatch: %#v", cols[len(cols)-3:])
	}
}

func TestBuildExportWorkbookAndTemplate(t *testing.T) {
	fields := testFields()
	cols := buildExportColumns(fields)
	row := map[string]any{
		"title":       "示例记录",
		"amount":      float64(12.5),
		"name":        "张三",
		"status":      "进行中",
		"active":      true,
		"tags":        []string{"A", "B"},
		"owners":      []string{"1", "2"},
		"project_id":  int64(9),
		"geo":         map[string]any{"lng": 116.4, "lat": 39.9},
		"start_date":  time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC),
		"start_at":    time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC),
		"files":       []string{"3", "4"},
		"region":      []string{"110000", "110100"},
		"items":       "ignored",
		"code":        "SN001",
		"create_uid":  int64(7),
		"create_time": time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC),
		"update_time": time.Date(2026, 12, 16, 8, 30, 0, 0, time.UTC),
	}
	creatorNames := map[int64]string{7: "管理员"}
	data, err := buildExportWorkbook(cols, []map[string]any{row}, creatorNames, false)
	if err != nil {
		t.Fatalf("buildExportWorkbook error = %v", err)
	}
	rows := readXLSXRows(t, data)
	if len(rows) != 2 {
		t.Fatalf("export rows = %d, want 2", len(rows))
	}
	if rows[0][0] != "标题" || rows[0][1] != "金额" || rows[0][2] != "名称" {
		t.Fatalf("export header = %v", rows[0])
	}
	wantRow := []string{
		"示例记录", "12.5", "张三", "进行中", "是", "A,B", "1,2", "9",
		"116.4,39.9", "2026-12-16", "2026-12-16 09:30:00", "3,4", "110000,110100", "",
		"SN001", "管理员", "2026-12-16 08:00:00", "2026-12-16 08:30:00",
	}
	if len(rows[1]) != len(wantRow) {
		t.Fatalf("export row cols = %d, want %d: %v", len(rows[1]), len(wantRow), rows[1])
	}
	for i := range wantRow {
		if rows[1][i] != wantRow[i] {
			t.Fatalf("export cell %d = %q, want %q", i, rows[1][i], wantRow[i])
		}
	}

	tpl, err := buildExportWorkbook(cols, nil, nil, true)
	if err != nil {
		t.Fatalf("template workbook error = %v", err)
	}
	tplRows := readXLSXRows(t, tpl)
	if len(tplRows) != 1 {
		t.Fatalf("template rows = %d, want 1", len(tplRows))
	}
	if tplRows[0][2] != "名称*" {
		t.Fatalf("required field header = %q, want 名称*", tplRows[0][2])
	}
	if tplRows[0][1] != "金额" {
		t.Fatalf("optional field header = %q, want 金额", tplRows[0][1])
	}
}

func readXLSXRows(t *testing.T, data []byte) [][]string {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("open xlsx error = %v", err)
	}
	defer f.Close()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		t.Fatal("xlsx 缺少 sheet")
	}
	rows, err := f.GetRows(sheets[0])
	if err != nil {
		t.Fatalf("GetRows error = %v", err)
	}
	return rows
}

func TestFormatExportCell(t *testing.T) {
	fields := testFields()
	byField := make(map[string]model.EntityField, len(fields))
	for _, f := range fields {
		byField[f.Field] = f
	}
	tests := []struct {
		field string
		value any
		want  string
	}{
		{field: "active", value: true, want: "是"},
		{field: "active", value: false, want: "否"},
		{field: "amount", value: float64(100.25), want: "100.25"},
		{field: "tags", value: []string{"x", "y"}, want: "x,y"},
		{field: "owners", value: []string{"1", "2"}, want: "1,2"},
		{field: "project_id", value: int64(0), want: ""},
		{field: "project_id", value: int64(5), want: "5"},
		{field: "geo", value: map[string]any{"lng": 116.4, "lat": 39.9}, want: "116.4,39.9"},
		{field: "start_date", value: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), want: "2026-01-02"},
		{field: "start_at", value: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), want: "2026-01-02 03:04:05"},
		{field: "files", value: []string{"8", "9"}, want: "8,9"},
		{field: "items", value: "anything", want: ""},
	}
	for _, tt := range tests {
		got := formatExportCell(byField[tt.field], tt.value)
		if got != tt.want {
			t.Fatalf("formatExportCell(%s, %#v) = %q, want %q", tt.field, tt.value, got, tt.want)
		}
	}
}

func TestBuildImportPlan(t *testing.T) {
	fields := testFields()
	headers := []string{"\ufeff名称*", "amount", "标题", "创建人", "创建时间", "更新时间", "未知列", "停用字段"}
	plan, err := buildImportPlan(headers, fields)
	if err != nil {
		t.Fatalf("buildImportPlan error = %v", err)
	}
	if len(plan.Columns) != 3 {
		t.Fatalf("plan columns = %d, want 3: %#v", len(plan.Columns), plan.Columns)
	}
	if plan.Columns[0].Kind != "field" || plan.Columns[0].Field.Field != "name" || plan.Columns[0].Index != 0 {
		t.Fatalf("column 0 = %#v", plan.Columns[0])
	}
	if plan.Columns[1].Field.Field != "amount" || plan.Columns[1].Index != 1 {
		t.Fatalf("column 1 = %#v", plan.Columns[1])
	}
	if plan.Columns[2].Kind != "title" || plan.Columns[2].Index != 2 {
		t.Fatalf("column 2 = %#v", plan.Columns[2])
	}

	if _, err := buildImportPlan([]string{"名称", "name"}, fields); err == nil || !strings.Contains(err.Error(), "表头重复") {
		t.Fatalf("重复字段表头应报错，got %v", err)
	}
	if _, err := buildImportPlan([]string{"标题", "title"}, fields); err == nil || !strings.Contains(err.Error(), "表头重复") {
		t.Fatalf("重复标题表头应报错，got %v", err)
	}
	if _, err := buildImportPlan([]string{"不存在", "创建人"}, fields); !errors.Is(err, ErrNoMatchedHeader) {
		t.Fatalf("无匹配表头 error = %v, want ErrNoMatchedHeader", err)
	}

	fullWidthPlan, err := buildImportPlan([]string{"名称＊", "状态*"}, fields)
	if err != nil {
		t.Fatalf("全角星号表头应匹配，got %v", err)
	}
	if len(fullWidthPlan.Columns) != 2 || fullWidthPlan.Columns[0].Field.Field != "name" || fullWidthPlan.Columns[1].Field.Field != "status" {
		t.Fatalf("全角星号 plan = %#v", fullWidthPlan.Columns)
	}
}

func TestComputedFieldsAreIgnoredByImport(t *testing.T) {
	fields := append([]model.EntityField{}, testFields()...)
	fields = append(fields, model.EntityField{
		ID: 99, EntityID: 1, Field: "calculated", Label: "计算金额",
		Type: "number", Status: model.FieldStatusEnabled,
		ValidateJSON: map[string]any{"required": true},
		FormulaJSON: map[string]any{
			"expression": "amount * 2", "result_type": "number",
		},
	})
	plan, err := buildImportPlan([]string{"计算金额", "amount", "name"}, fields)
	if err != nil {
		t.Fatalf("buildImportPlan error = %v", err)
	}
	if len(plan.Columns) != 2 || plan.Columns[0].Field == nil ||
		plan.Columns[0].Field.Field != "amount" ||
		plan.Columns[1].Field.Field != "name" {
		t.Fatalf("plan columns = %+v, want only writable amount and name", plan.Columns)
	}
	data, hasValue, err := parseImportRow(plan, []string{"999", "10.5", "张三"}, 1, 2)
	if err != nil || !hasValue {
		t.Fatalf("parseImportRow error = %v, hasValue = %v", err, hasValue)
	}
	if _, exists := data["calculated"]; exists {
		t.Fatalf("computed field entered create patch: %+v", data)
	}
}

func TestConvertImportCell(t *testing.T) {
	fields := testFields()
	byField := make(map[string]model.EntityField, len(fields))
	for _, f := range fields {
		byField[f.Field] = f
	}

	assertValue := func(field, raw string, want any) {
		t.Helper()
		got, err := convertImportCell(byField[field], raw)
		if err != nil {
			t.Fatalf("convertImportCell(%s, %q) error = %v", field, raw, err)
		}
		switch w := want.(type) {
		case []string:
			g, ok := got.([]string)
			if !ok || strings.Join(g, "|") != strings.Join(w, "|") {
				t.Fatalf("convertImportCell(%s, %q) = %#v, want %#v", field, raw, got, want)
			}
		case []int64:
			g, ok := got.([]int64)
			if !ok || len(g) != len(w) {
				t.Fatalf("convertImportCell(%s, %q) = %#v, want %#v", field, raw, got, want)
			}
			for i := range w {
				if g[i] != w[i] {
					t.Fatalf("convertImportCell(%s, %q) = %#v, want %#v", field, raw, got, want)
				}
			}
		default:
			if got != want {
				t.Fatalf("convertImportCell(%s, %q) = %#v, want %#v", field, raw, got, want)
			}
		}
	}

	assertValue("amount", "12.5", "12.5")
	assertValue("amount", "99999999999999.99", "99999999999999.99")
	assertValue("active", "是", true)
	assertValue("active", "0", false)
	assertValue("tags", "a，b,c", []string{"a", "b", "c"})
	assertValue("tags", `["x","y"]`, []string{"x", "y"})
	assertValue("owners", "1, 2", []int64{1, 2})
	assertValue("project_id", "7", int64(7))
	assertValue("files", "5;6", []int64{5, 6})
	assertValue("region", "110000，110100", []string{"110000", "110100"})
	assertValue("name", "  张三  ", "张三")
	assertValue("start_date", "2026/12/16", "2026-12-16")
	assertValue("start_date", "2026-12-16 08:00:00", "2026-12-16")
	assertValue("start_at", "2026-12-16 09:30", "2026-12-16 09:30:00")
	assertValue("start_at", "2026-12-16T09:30:00+08:00", "2026-12-16T09:30:00+08:00")
	assertValue("items", "anything", nil)
	assertValue("code", "SN001", nil)
	assertValue("name", "", nil)

	got, err := convertImportCell(byField["geo"], "116.4,39.9")
	if err != nil {
		t.Fatalf("location convert error = %v", err)
	}
	m, ok := got.(map[string]any)
	if !ok || m["lng"] != float64(116.4) || m["lat"] != float64(39.9) {
		t.Fatalf("location = %#v", got)
	}
	got, err = convertImportCell(byField["geo"], `{"lng": 1, "lat": 2}`)
	if err != nil {
		t.Fatalf("location json convert error = %v", err)
	}
	m = got.(map[string]any)
	if m["lng"] != float64(1) || m["lat"] != float64(2) {
		t.Fatalf("location json = %#v", got)
	}

	badCases := []struct {
		field string
		raw   string
	}{
		{field: "amount", raw: "abc"},
		{field: "active", raw: "maybe"},
		{field: "owners", raw: "1,x"},
		{field: "project_id", raw: "abc"},
		{field: "geo", raw: "116.4"},
		{field: "start_date", raw: "2026-13-40"},
		{field: "start_at", raw: "not-a-date"},
	}
	for _, tt := range badCases {
		if _, err := convertImportCell(byField[tt.field], tt.raw); err == nil {
			t.Fatalf("convertImportCell(%s, %q) 应报错", tt.field, tt.raw)
		}
	}
}

func TestFormatNumberCellKeepsExactDecimalText(t *testing.T) {
	for input, expected := range map[any]string{
		"9007199254740993":              "9007199254740993",
		"99999999999999.99":             "99999999999999.99",
		json.Number("9007199254740993"): "9007199254740993",
	} {
		if actual := formatNumberCell(input); actual != expected {
			t.Fatalf("formatNumberCell(%#v) = %q, want %q", input, actual, expected)
		}
	}
}

func TestParseImportRow(t *testing.T) {
	fields := testFields()
	plan, err := buildImportPlan([]string{"标题", "名称*", "amount"}, fields)
	if err != nil {
		t.Fatalf("buildImportPlan error = %v", err)
	}
	data, hasValue, err := parseImportRow(plan, []string{"测试标题", "张三", "10.5"}, 1, 2)
	if err != nil || !hasValue {
		t.Fatalf("parseImportRow error = %v, hasValue = %v", err, hasValue)
	}
	if data["title"] != "测试标题" || data["name"] != "张三" || data["amount"] != "10.5" {
		t.Fatalf("data = %#v", data)
	}

	// 必填字段缺失（且无默认值）应报错
	if _, hasValue, err := parseImportRow(plan, []string{"", "", "10.5"}, 1, 2); !hasValue || err == nil || !strings.Contains(err.Error(), "必填字段不能为空") {
		t.Fatalf("必填缺失应报错，hasValue=%v err=%v", hasValue, err)
	}

	// 全空行跳过
	if _, hasValue, err := parseImportRow(plan, []string{"", "", ""}, 1, 2); hasValue || err != nil {
		t.Fatalf("全空行应跳过，hasValue=%v err=%v", hasValue, err)
	}

	// 必填字段有默认值时允许为空
	withDefault := make([]model.EntityField, 0, len(fields))
	for _, f := range fields {
		if f.Field == "name" {
			f.DefaultSource = "fixed"
			f.PropsJSON = map[string]any{"default_value": "默认名"}
		}
		withDefault = append(withDefault, f)
	}
	defaultPlan, err := buildImportPlan([]string{"名称*", "amount"}, withDefault)
	if err != nil {
		t.Fatalf("buildImportPlan(default) error = %v", err)
	}
	if _, _, err := parseImportRow(defaultPlan, []string{"", "1"}, 1, 2); err != nil {
		t.Fatalf("必填字段有默认值时不应报错，got %v", err)
	}
}

func TestParseImportCSV(t *testing.T) {
	csvData := "\ufeff名称*,amount,备注\r\n张三,10.5,\"含,逗号\"\r\n\r\n李四,20,\r\n"
	headers, rows, err := parseImportData("data.csv", []byte(csvData))
	if err != nil {
		t.Fatalf("parseImportData csv error = %v", err)
	}
	if len(headers) != 3 || headers[0] != "名称*" {
		t.Fatalf("headers = %#v", headers)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %#v", len(rows), rows)
	}
	if rows[0].Row != 2 || rows[0].Cells[2] != "含,逗号" {
		t.Fatalf("row0 = %#v", rows[0])
	}
	if rows[1].Row != 4 || rows[1].Cells[0] != "李四" {
		t.Fatalf("row1 = %#v", rows[1])
	}

	if _, _, err := parseImportData("empty.csv", nil); !errors.Is(err, ErrEmptyImportFile) {
		t.Fatalf("空文件 error = %v", err)
	}
	if _, _, err := parseImportData("data.txt", []byte("a,b")); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("不支持的扩展名 error = %v", err)
	}
}

func TestParseImportXLSX(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	sheet := "Sheet1"
	values := map[string]string{
		"A1": "名称*", "B1": "amount",
		"A2": "张三", "B2": "10",
		"A4": "李四", "B4": "20",
	}
	for axis, val := range values {
		if err := f.SetCellStr(sheet, axis, val); err != nil {
			t.Fatalf("SetCellStr error = %v", err)
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("WriteToBuffer error = %v", err)
	}
	headers, rows, err := parseImportData("data.xlsx", buf.Bytes())
	if err != nil {
		t.Fatalf("parseImportData xlsx error = %v", err)
	}
	if len(headers) != 2 || headers[0] != "名称*" {
		t.Fatalf("headers = %#v", headers)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %#v", len(rows), rows)
	}
	if rows[0].Row != 2 || rows[1].Row != 4 {
		t.Fatalf("行号 = %d/%d, want 2/4", rows[0].Row, rows[1].Row)
	}
	if rows[0].Cells[0] != "张三" || rows[1].Cells[1] != "20" {
		t.Fatalf("rows = %#v", rows)
	}

	if format, err := detectImportFormat("noext", []byte("PK\x03\x04xxx")); err != nil || format != "xlsx" {
		t.Fatalf("detectImportFormat magic = %q, %v", format, err)
	}
	if format, err := detectImportFormat("DATA.XLSX", nil); err != nil || format != "xlsx" {
		t.Fatalf("detectImportFormat ext = %q, %v", format, err)
	}
}

func TestSanitizeFileName(t *testing.T) {
	if got := sanitizeFileName(" a/b:c*?d "); got != "a_b_c__d" {
		t.Fatalf("sanitizeFileName = %q", got)
	}
	if got := sanitizeFileName("   "); got != "data" {
		t.Fatalf("sanitizeFileName empty = %q", got)
	}
}
