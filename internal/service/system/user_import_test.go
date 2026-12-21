package system

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestNormalizeUserImportHeader(t *testing.T) {
	cases := map[string]string{
		"用户名*":      "用户名",
		" 昵称＊ ":     "昵称",
		"\ufeff部门":  "部门",
		"角色编码":      "角色编码",
		" 角色编码 *  ": "角色编码",
		"":          "",
		"   ":       "",
	}
	for raw, want := range cases {
		if got := normalizeUserImportHeader(raw); got != want {
			t.Fatalf("normalizeUserImportHeader(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseUserImportHeader(t *testing.T) {
	cols, err := parseUserImportHeader([]string{"\ufeff用户名*", "昵称*", "部门", "角色编码", "备注"})
	if err != nil {
		t.Fatalf("parse header error = %v", err)
	}
	if cols.Username != 0 || cols.Nickname != 1 || cols.Dept != 2 || cols.RoleCode != 3 {
		t.Fatalf("cols = %#v", cols)
	}

	english, err := parseUserImportHeader([]string{"username", "nickname", "department", "role_code"})
	if err != nil {
		t.Fatalf("parse english header error = %v", err)
	}
	if english.Username != 0 || english.Nickname != 1 || english.Dept != 2 || english.RoleCode != 3 {
		t.Fatalf("english cols = %#v", english)
	}

	withoutOptional, err := parseUserImportHeader([]string{"用户名", "昵称"})
	if err != nil {
		t.Fatalf("parse minimal header error = %v", err)
	}
	if withoutOptional.Username != 0 || withoutOptional.Nickname != 1 ||
		withoutOptional.Dept != -1 || withoutOptional.RoleCode != -1 {
		t.Fatalf("minimal cols = %#v", withoutOptional)
	}

	if _, err := parseUserImportHeader([]string{"用户名*", "部门"}); !errors.Is(err, ErrImportHeaderInvalid) {
		t.Fatalf("missing nickname error = %v, want ErrImportHeaderInvalid", err)
	}
	if _, err := parseUserImportHeader([]string{"昵称*", "部门"}); !errors.Is(err, ErrImportHeaderInvalid) {
		t.Fatalf("missing username error = %v, want ErrImportHeaderInvalid", err)
	}
	if _, err := parseUserImportHeader([]string{"用户名", "用户名*", "昵称"}); !errors.Is(err, ErrImportHeaderInvalid) {
		t.Fatalf("duplicate username header error = %v, want ErrImportHeaderInvalid", err)
	}
}

func TestSplitUserImportRoleCodes(t *testing.T) {
	got := splitUserImportRoleCodes(" role_a , ,role_b,role_a")
	if len(got) != 2 || got[0] != "role_a" || got[1] != "role_b" {
		t.Fatalf("split role codes = %#v, want [role_a role_b]", got)
	}
	if empty := splitUserImportRoleCodes(" , "); len(empty) != 0 {
		t.Fatalf("empty role codes = %#v, want empty", empty)
	}
}

func TestBuildUserImportRecord(t *testing.T) {
	cols, err := parseUserImportHeader([]string{"用户名*", "昵称*", "部门", "角色编码"})
	if err != nil {
		t.Fatalf("parse header error = %v", err)
	}
	record, err := buildUserImportRecord(cols, []string{" u1 ", " 张三 ", " 研发部 ", "r1, r2,r1"})
	if err != nil {
		t.Fatalf("build record error = %v", err)
	}
	if record.Username != "u1" || record.Nickname != "张三" || record.DeptName != "研发部" {
		t.Fatalf("record = %#v", record)
	}
	if len(record.RoleCodes) != 2 || record.RoleCodes[0] != "r1" || record.RoleCodes[1] != "r2" {
		t.Fatalf("role codes = %#v", record.RoleCodes)
	}

	if _, err := buildUserImportRecord(cols, []string{" ", "张三"}); err == nil || err.Error() != "用户名不能为空" {
		t.Fatalf("blank username error = %v", err)
	}
	if _, err := buildUserImportRecord(cols, []string{"u1", " "}); err == nil || err.Error() != "昵称不能为空" {
		t.Fatalf("blank nickname error = %v", err)
	}
	if _, err := buildUserImportRecord(cols, []string{strings.Repeat("a", 65), "张三"}); err == nil {
		t.Fatal("expected username length error")
	}
	if _, err := buildUserImportRecord(cols, []string{"u1", strings.Repeat("名", 65)}); err == nil {
		t.Fatal("expected nickname length error")
	}
}

func TestParseUserImportCSV(t *testing.T) {
	raw := "\ufeff用户名*,昵称*,部门,角色编码\nadmin,管理员,,role1\n\nbob,鲍勃,研发部,\"role1, role2\"\n"
	cols, rows, err := parseUserImportWorkbook("users.csv", []byte(raw))
	if err != nil {
		t.Fatalf("parse csv error = %v", err)
	}
	if cols.Username != 0 || cols.Nickname != 1 || cols.Dept != 2 || cols.RoleCode != 3 {
		t.Fatalf("cols = %#v", cols)
	}
	if len(rows) != 2 {
		t.Fatalf("rows len = %d, want 2", len(rows))
	}
	if rows[0].Row != 2 || rows[1].Row != 4 {
		t.Fatalf("row numbers = [%d %d], want [2 4]", rows[0].Row, rows[1].Row)
	}
	if rows[1].Cells[2] != "研发部" {
		t.Fatalf("bob dept = %q", rows[1].Cells[2])
	}
}

func TestParseUserImportCSVEmptyAndInvalid(t *testing.T) {
	if _, _, err := parseUserImportWorkbook("empty.csv", nil); !errors.Is(err, ErrEmptyImportFile) {
		t.Fatalf("empty error = %v, want ErrEmptyImportFile", err)
	}
	if _, _, err := parseUserImportWorkbook("blank.csv", []byte("\n\n")); !errors.Is(err, ErrEmptyImportFile) {
		t.Fatalf("blank error = %v, want ErrEmptyImportFile", err)
	}
	if _, _, err := parseUserImportWorkbook("users.txt", []byte("用户名,昵称\n")); !errors.Is(err, ErrUnsupportedImportFile) {
		t.Fatalf("txt error = %v, want ErrUnsupportedImportFile", err)
	}
	if _, _, err := parseUserImportWorkbook("broken.xlsx", []byte("not-a-zip")); !errors.Is(err, ErrInvalidImportFile) {
		t.Fatalf("broken xlsx error = %v, want ErrInvalidImportFile", err)
	}
	if _, _, err := parseUserImportWorkbook("no-nickname.csv", []byte("用户名,部门\nu1,d\n")); !errors.Is(err, ErrImportHeaderInvalid) {
		t.Fatalf("missing header error = %v, want ErrImportHeaderInvalid", err)
	}
}

func TestBuildUserImportTemplate(t *testing.T) {
	if _, err := BuildUserImportTemplate(Actor{UID: 7}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-super template error = %v, want ErrForbidden", err)
	}
	file, err := BuildUserImportTemplate(Actor{UID: 1, IsSuper: true})
	if err != nil {
		t.Fatalf("build template error = %v", err)
	}
	if file.Filename != "用户导入模板.xlsx" {
		t.Fatalf("filename = %q", file.Filename)
	}
	if file.ContentType != userImportContentType {
		t.Fatalf("content type = %q", file.ContentType)
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(file.Data))
	if err != nil {
		t.Fatalf("open template error = %v", err)
	}
	defer workbook.Close()
	rows, err := workbook.GetRows(userImportDataSheetName)
	if err != nil {
		t.Fatalf("read template rows error = %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("template has no rows")
	}
	wantHeaders := []string{"用户名*", "昵称*", "部门", "角色编码"}
	if len(rows[0]) != len(wantHeaders) {
		t.Fatalf("headers = %#v, want %#v", rows[0], wantHeaders)
	}
	for i, want := range wantHeaders {
		if rows[0][i] != want {
			t.Fatalf("header[%d] = %q, want %q", i, rows[0][i], want)
		}
	}
	guide, err := workbook.GetRows(userImportGuideSheetName)
	if err != nil {
		t.Fatalf("read guide rows error = %v", err)
	}
	if len(guide) == 0 {
		t.Fatal("guide sheet is empty")
	}
	content := ""
	for _, row := range guide {
		content += strings.Join(row, " ")
	}
	for _, keyword := range []string{"部门名称", "英文逗号", "默认密码"} {
		if !strings.Contains(content, keyword) {
			t.Fatalf("guide missing keyword %q: %s", keyword, content)
		}
	}
}

func TestParseUserImportXLSX(t *testing.T) {
	workbook := excelize.NewFile()
	defer workbook.Close()
	if err := workbook.SetSheetName("Sheet1", userImportDataSheetName); err != nil {
		t.Fatalf("set sheet name error = %v", err)
	}
	for col, value := range []string{"用户名", "昵称*", "部门", "角色编码"} {
		axis, err := excelize.CoordinatesToCellName(col+1, 1)
		if err != nil {
			t.Fatalf("cell name error = %v", err)
		}
		if err := workbook.SetCellStr(userImportDataSheetName, axis, value); err != nil {
			t.Fatalf("set header error = %v", err)
		}
	}
	values := []string{"u1", "用户一", "研发部", "r1,r2"}
	for col, value := range values {
		axis, err := excelize.CoordinatesToCellName(col+1, 2)
		if err != nil {
			t.Fatalf("cell name error = %v", err)
		}
		if err := workbook.SetCellStr(userImportDataSheetName, axis, value); err != nil {
			t.Fatalf("set row error = %v", err)
		}
	}
	buf, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook error = %v", err)
	}
	cols, rows, err := parseUserImportWorkbook("users.xlsx", buf.Bytes())
	if err != nil {
		t.Fatalf("parse xlsx error = %v", err)
	}
	if cols.Username != 0 || cols.Nickname != 1 || cols.Dept != 2 || cols.RoleCode != 3 {
		t.Fatalf("cols = %#v", cols)
	}
	if len(rows) != 1 || rows[0].Row != 2 {
		t.Fatalf("rows = %#v", rows)
	}
	record, err := buildUserImportRecord(cols, rows[0].Cells)
	if err != nil {
		t.Fatalf("build record error = %v", err)
	}
	if record.Username != "u1" || record.Nickname != "用户一" || record.DeptName != "研发部" {
		t.Fatalf("record = %#v", record)
	}
	if len(record.RoleCodes) != 2 || record.RoleCodes[0] != "r1" || record.RoleCodes[1] != "r2" {
		t.Fatalf("role codes = %#v", record.RoleCodes)
	}
}

func TestImportUsersValidationWithoutDB(t *testing.T) {
	super := Actor{UID: 1, IsSuper: true}
	if _, err := ImportUsers(nil, Actor{UID: 7}, ImportUsersInput{
		DefaultPassword: "123456",
		Reader:          strings.NewReader("x"),
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-super error = %v, want ErrForbidden", err)
	}
	if _, err := ImportUsers(nil, super, ImportUsersInput{}); !errors.Is(err, ErrImportPasswordRequired) {
		t.Fatalf("missing password error = %v, want ErrImportPasswordRequired", err)
	}
	if _, err := ImportUsers(nil, super, ImportUsersInput{DefaultPassword: "123"}); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("short password error = %v, want ErrPasswordTooShort", err)
	}
	if _, err := ImportUsers(nil, super, ImportUsersInput{DefaultPassword: strings.Repeat("a", 73)}); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("long password error = %v, want ErrPasswordTooLong", err)
	}
	if _, err := ImportUsers(nil, super, ImportUsersInput{DefaultPassword: "123456"}); !errors.Is(err, ErrEmptyImportFile) {
		t.Fatalf("nil reader error = %v, want ErrEmptyImportFile", err)
	}
	if _, err := ImportUsers(nil, super, ImportUsersInput{
		DefaultPassword: "123456",
		Reader:          strings.NewReader(""),
	}); !errors.Is(err, ErrEmptyImportFile) {
		t.Fatalf("empty reader error = %v, want ErrEmptyImportFile", err)
	}

	result, err := ImportUsers(nil, super, ImportUsersInput{
		Filename:        "users.csv",
		DefaultPassword: "123456",
		Reader:          strings.NewReader("用户名*,昵称*\n"),
	})
	if err != nil {
		t.Fatalf("header-only import error = %v", err)
	}
	if result.Total != 0 || result.Success != 0 {
		t.Fatalf("header-only result = %#v", result)
	}
	if result.Failed == nil || len(result.Failed) != 0 {
		t.Fatalf("failed = %#v, want non-nil empty", result.Failed)
	}
	if result.UserIDs == nil || len(result.UserIDs) != 0 {
		t.Fatalf("user ids = %#v, want non-nil empty", result.UserIDs)
	}
}
