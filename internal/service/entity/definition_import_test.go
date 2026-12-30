package entity

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	xlslib "github.com/extrame/xls"
	"github.com/xuri/excelize/v2"
)

func TestBuildDefinitionImportTemplateCanBeImported(t *testing.T) {
	file, err := BuildDefinitionImportTemplate()
	if err != nil {
		t.Fatalf("BuildDefinitionImportTemplate: %v", err)
	}
	plan, err := parseDefinitionImportPlan(file.Filename, file.Data)
	if err != nil {
		t.Fatalf("parseDefinitionImportPlan: %v", err)
	}
	if plan.EntityName != "客户实体" {
		t.Fatalf("entity name = %q, want 客户实体", plan.EntityName)
	}
	if plan.EntityAPIName != "account_c" {
		t.Fatalf("entity api name = %q, want account_c", plan.EntityAPIName)
	}
	if len(plan.Fields) != 25 {
		t.Fatalf("field count = %d, want 25", len(plan.Fields))
	}

	assertImportedFieldType(t, plan.Fields[0], "field1_c", "input")
	assertImportedFieldType(t, plan.Fields[4], "field5_c", "checkbox")
	assertImportedFieldType(t, plan.Fields[6], "field7_c", "number")
	assertImportedFieldType(t, plan.Fields[10], "field11_c", "input")
	assertImportedFieldType(t, plan.Fields[11], "field12_c", "attachment")
	assertImportedFieldType(t, plan.Fields[15], "field16_c", "lookup")
	assertImportedFieldType(t, plan.Fields[20], "field21_c", "department")
	assertImportedFieldType(t, plan.Fields[22], "field23_c", "member")
	assertImportedFieldType(t, plan.Fields[24], "field25_c", "masterDetail")

	if required, _ := plan.Fields[0].Input.ValidateJSON["required"].(bool); !required {
		t.Fatal("first field should be required")
	}
	if got := plan.Fields[3].Input.OptionsJSON; len(got) != 3 || got[0]["value"] != "选项1" {
		t.Fatalf("single select options = %#v", got)
	}
	if plan.Fields[15].TargetAPIName != "accountobj" {
		t.Fatalf("lookup target = %q, want accountobj", plan.Fields[15].TargetAPIName)
	}
	if plan.Fields[24].TargetAPIName != "marketingeventobj" {
		t.Fatalf("master-detail target = %q, want marketingeventobj", plan.Fields[24].TargetAPIName)
	}
	if got := plan.Fields[10].Input.ValidateJSON["format"]; got != "phone" {
		t.Fatalf("phone format = %#v, want phone", got)
	}
	if got := plan.Fields[6].Input.PropsJSON["format"]; got != "currency" {
		t.Fatalf("money format = %#v, want currency", got)
	}
	if got := plan.Fields[11].Input.PropsJSON["accept"]; got != "image/*" {
		t.Fatalf("image accept = %#v, want image/*", got)
	}
	if got := plan.Fields[17].Input.PropsJSON["formFieldType"]; got != "url" {
		t.Fatalf("url formFieldType = %#v, want url", got)
	}
	if got := plan.Fields[17].Input.ValidateJSON["format"]; got != "url" {
		t.Fatalf("url format = %#v, want url", got)
	}
}

func TestApplyDefinitionImportEdits(t *testing.T) {
	file, err := BuildDefinitionImportTemplate()
	if err != nil {
		t.Fatalf("BuildDefinitionImportTemplate: %v", err)
	}
	plan, err := parseDefinitionImportPlan(file.Filename, file.Data)
	if err != nil {
		t.Fatalf("parseDefinitionImportPlan: %v", err)
	}
	edits := &DefinitionImportEdits{
		Fields: []DefinitionImportFieldEdits{
			{
				Row:       5,
				Label:     "客户简称",
				Field:     "CustomerName__c",
				TypeLabel: "下拉选择",
				Required:  true,
				Options:   []string{"重点客户", "普通客户"},
				Hint:      "请选择客户简称",
			},
		},
	}
	if err := applyDefinitionImportEdits(plan, edits); err != nil {
		t.Fatalf("applyDefinitionImportEdits: %v", err)
	}
	if err := validateDefinitionPlanBasics(plan); err != nil {
		t.Fatalf("validateDefinitionPlanBasics: %v", err)
	}
	field := plan.Fields[0]
	if field.Input.Label != "客户简称" || field.Input.Field != "customername_c" {
		t.Fatalf("edited field = %#v", field.Input)
	}
	if field.Input.Type != "select" || len(field.Input.OptionsJSON) != 2 {
		t.Fatalf("edited type/options = %s %#v", field.Input.Type, field.Input.OptionsJSON)
	}
	if required, _ := field.Input.ValidateJSON["required"].(bool); !required {
		t.Fatal("edited field should be required")
	}
	if hint, _ := field.Input.PropsJSON["placeholder"].(string); hint != "请选择客户简称" {
		t.Fatalf("edited hint = %q", hint)
	}
}

func TestDefinitionImportAcceptsRenamedFirstSheet(t *testing.T) {
	file, err := BuildDefinitionImportTemplate()
	if err != nil {
		t.Fatalf("BuildDefinitionImportTemplate: %v", err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(file.Data))
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer book.Close()
	if err := book.SetSheetName(definitionImportSheet, "客户实体"); err != nil {
		t.Fatalf("SetSheetName: %v", err)
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatalf("WriteToBuffer: %v", err)
	}

	plan, err := parseDefinitionImportPlan("objects.xlsx", buffer.Bytes())
	if err != nil {
		t.Fatalf("parse renamed workbook: %v", err)
	}
	if plan.EntityName != "客户实体" || len(plan.Fields) != 25 {
		t.Fatalf("parsed renamed workbook = %q with %d fields", plan.EntityName, len(plan.Fields))
	}
	if plan.Fields[24].Input.Sort != 24 {
		t.Fatalf("last field sort = %d, want 24", plan.Fields[24].Input.Sort)
	}
}

func TestDefinitionImportSupportsCSVAndXLS(t *testing.T) {
	csvData := []byte(strings.Join([]string{
		"\ufeff,对象,客户对象",
		",API 名称,Account__c",
		",,,",
		"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
		"1,名称,Name__c,单行文本,是,,,请填写名称",
	}, "\n"))
	csvPlan, err := parseDefinitionImportPlan("objects.csv", csvData)
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if csvPlan.EntityAPIName != "account_c" || len(csvPlan.Fields) != 1 {
		t.Fatalf("csv plan = api %q, %d fields", csvPlan.EntityAPIName, len(csvPlan.Fields))
	}
	if csvPlan.Fields[0].Input.Field != "name_c" || csvPlan.Fields[0].Input.PropsJSON["placeholder"] != "请填写名称" {
		t.Fatalf("csv field = %#v", csvPlan.Fields[0])
	}

	book := xlslib.NewWorkBook()
	sheet, err := book.AddSheet("客户对象")
	if err != nil {
		t.Fatalf("AddSheet: %v", err)
	}
	values := [][]string{
		{"", "对象", "客户对象"},
		{"", "API 名称", "Account__c"},
		{},
		{"No", "字段名称", "字段ApiName", "字段类型", "是否必填", "选项值", "关联对象ApiName", "字段提示信息"},
		{"1", "名称", "Name__c", "单行文本", "是", "", "", ""},
	}
	for rowIndex, row := range values {
		for columnIndex, value := range row {
			if err := sheet.SetString(rowIndex, columnIndex, value); err != nil {
				t.Fatalf("SetString(%d,%d): %v", rowIndex, columnIndex, err)
			}
		}
	}
	var xlsBuffer bytes.Buffer
	if _, err := book.WriteTo(&xlsBuffer); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	xlsPlan, err := parseDefinitionImportPlan("objects.xls", xlsBuffer.Bytes())
	if err != nil {
		t.Fatalf("parse xls: %v", err)
	}
	if xlsPlan.EntityName != "客户对象" || len(xlsPlan.Fields) != 1 {
		t.Fatalf("xls plan = %q, %d fields", xlsPlan.EntityName, len(xlsPlan.Fields))
	}
}

func TestDefinitionImportRejectsMergedCells(t *testing.T) {
	file, err := BuildDefinitionImportTemplate()
	if err != nil {
		t.Fatalf("BuildDefinitionImportTemplate: %v", err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(file.Data))
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	defer book.Close()
	if err := book.MergeCell(definitionImportSheet, "B1", "C1"); err != nil {
		t.Fatalf("MergeCell: %v", err)
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatalf("WriteToBuffer: %v", err)
	}

	_, err = parseDefinitionImportPlan("objects.xlsx", buffer.Bytes())
	if err == nil || !strings.Contains(err.Error(), "合并的单元格") {
		t.Fatalf("merged cells error = %v", err)
	}
}

func TestDefinitionImportRejectsFileOverFiveMB(t *testing.T) {
	data := make([]byte, MaxDefinitionImportFileSize+1)
	_, err := readDefinitionImportFile("objects.csv", bytes.NewReader(data))
	if err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("oversized file error = %v", err)
	}
}

func assertImportedFieldType(t *testing.T, field definitionImportField, apiName, fieldType string) {
	t.Helper()
	if field.Input.Field != apiName || field.Input.Type != fieldType {
		t.Fatalf("field = %s/%s, want %s/%s", field.Input.Field, field.Input.Type, apiName, fieldType)
	}
}

func TestNormalizeDefinitionAPIName(t *testing.T) {
	cases := map[string]string{
		"Account__c":       "account_c",
		" Field1__c ":      "field1_c",
		"MarketingEvent-1": "marketingevent_1",
		"1CRM":             "f_1crm",
		"":                 "",
	}
	for input, want := range cases {
		if got := normalizeDefinitionAPIName(input); got != want {
			t.Errorf("normalizeDefinitionAPIName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestValidateDefinitionPlanBasicsRejectsDuplicateFields(t *testing.T) {
	plan := &definitionImportPlan{
		EntityName:    "客户",
		EntityAPIName: "customer",
		Fields: []definitionImportField{
			{Row: 5, Input: FieldInput{Field: "name", Type: "input", Label: "姓名"}},
			{Row: 6, Input: FieldInput{Field: "name", Type: "input", Label: "姓名2"}},
		},
	}
	if err := validateDefinitionPlanBasics(plan); err == nil {
		t.Fatal("duplicate field names should fail")
	}
}

func TestParseDefinitionRequired(t *testing.T) {
	for _, raw := range []string{"是", "true", "1", "必填"} {
		value, err := parseDefinitionRequired(raw)
		if err != nil || !value {
			t.Fatalf("parseDefinitionRequired(%q) = %v, %v", raw, value, err)
		}
	}
	if _, err := parseDefinitionRequired("可选"); err == nil {
		t.Fatal("invalid required value should fail")
	}
}

func TestValidateDefinitionPlanBasicsEntityName(t *testing.T) {
	plan := &definitionImportPlan{
		EntityName:    "",
		EntityAPIName: "customer",
		Fields:        []definitionImportField{{Input: FieldInput{Field: "name", Type: "input", Label: "名称"}}},
	}
	if err := validateDefinitionPlanBasics(plan); !errors.Is(err, ErrNameRequired) {
		t.Fatalf("empty entity name should return ErrNameRequired, got %v", err)
	}
}
