package entity

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"github.com/extrame/xls"
	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
	"gorm.io/gorm"
)

const (
	// MaxDefinitionImportFileSize 实体定义导入文件大小上限（5MB）。
	MaxDefinitionImportFileSize int64 = 5 << 20
	definitionImportSheet             = "实体定义"
	definitionImportStartRow          = 5
)

var (
	// ErrDefinitionImportHeaderInvalid 表示实体导入模板缺少必需表头。
	ErrDefinitionImportHeaderInvalid = errors.New("实体导入模板表头不完整")
	// ErrDefinitionImportFileInvalid 表示上传的实体导入文件无法解析。
	ErrDefinitionImportFileInvalid = errors.New("实体导入文件无效")
)

// DefinitionImportFile 实体定义模板文件。
type DefinitionImportFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

// DefinitionImportResult 实体导入结果。
type DefinitionImportResult struct {
	EntityID      int64  `json:"entity_id"`
	EntityName    string `json:"entity_name"`
	EntityAPIName string `json:"entity_api_name"`
	FieldCount    int    `json:"field_count"`
}

// DefinitionPreview 实体定义导入预览。
type DefinitionPreview struct {
	EntityName    string                   `json:"entity_name"`
	EntityAPIName string                   `json:"entity_api_name"`
	Fields        []DefinitionPreviewField `json:"fields"`
	Issues        []DefinitionPreviewIssue `json:"issues"`
}

// DefinitionPreviewIssue 是预览阶段发现的、可在确认导入前修正的问题。
type DefinitionPreviewIssue struct {
	Row     int    `json:"row,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// DefinitionRelationMatch 是关联实体 API 名称的匹配结果。
type DefinitionRelationMatch struct {
	TargetAPIName string `json:"target_api_name"`
	EntityID      int64  `json:"entity_id,omitempty"`
	EntityName    string `json:"entity_name,omitempty"`
	Status        string `json:"status"`
	Message       string `json:"message"`
}

// DefinitionPreviewField 预览中的字段定义。
type DefinitionPreviewField struct {
	Row           int                      `json:"row"`
	Field         string                   `json:"field"`
	Label         string                   `json:"label"`
	Type          string                   `json:"type"`
	TypeLabel     string                   `json:"type_label"`
	Required      bool                     `json:"required"`
	Options       []string                 `json:"options"`
	TargetAPIName string                   `json:"target_api_name"`
	Hint          string                   `json:"hint"`
	Errors        []string                 `json:"errors"`
	RelationMatch *DefinitionRelationMatch `json:"relation_match,omitempty"`
}

// DefinitionImportEdits 导入确认时提交的预览修改。
type DefinitionImportEdits struct {
	EntityName    string                       `json:"entity_name"`
	EntityAPIName string                       `json:"entity_api_name"`
	Fields        []DefinitionImportFieldEdits `json:"fields"`
}

// DefinitionImportFieldEdits 预览中单个字段的修改。
type DefinitionImportFieldEdits struct {
	Row           int      `json:"row"`
	Field         string   `json:"field"`
	Label         string   `json:"label"`
	TypeLabel     string   `json:"type_label"`
	Required      bool     `json:"required"`
	Options       []string `json:"options"`
	TargetAPIName string   `json:"target_api_name"`
	Hint          string   `json:"hint"`
}

type definitionImportPlan struct {
	EntityName    string
	EntityAPIName string
	Fields        []definitionImportField
	PreviewIssues []DefinitionPreviewIssue
}

type definitionImportField struct {
	Row               int
	Input             FieldInput
	TargetAPIName     string
	PreviewTypeLabel  string
	PreviewOptions    []string
	PreviewHint       string
	PreviewRequired   string
	PreviewOptionsRaw string
	PreviewIssues     []string
}

type definitionTemplateRow struct {
	Label               string
	APIName             string
	Type                string
	Required            string
	Options             string
	TargetObjectAPIName string
	Hint                string
}

var definitionTemplateRows = []definitionTemplateRow{
	{Label: "单行文本", APIName: "Field1__c", Type: "单行文本", Required: "是"},
	{Label: "多行文本", APIName: "Field2__c", Type: "多行文本", Required: "否"},
	{Label: "富文本", APIName: "Field3__c", Type: "富文本"},
	{Label: "单选", APIName: "Field4__c", Type: "单选", Options: "选项1,选项2,选项3"},
	{Label: "多选", APIName: "Field5__c", Type: "多选", Options: "选项1,选项2,选项3"},
	{Label: "数字", APIName: "Field6__c", Type: "数字", Required: "否"},
	{Label: "金额", APIName: "Field7__c", Type: "金额", Required: "否"},
	{Label: "日期", APIName: "Field8__c", Type: "日期", Required: "否"},
	{Label: "时间字段", APIName: "Field9__c", Type: "时间字段", Required: "否"},
	{Label: "日期时间字段", APIName: "Field10__c", Type: "日期时间字段", Required: "否"},
	{Label: "手机字段", APIName: "Field11__c", Type: "手机字段"},
	{Label: "图片字段", APIName: "Field12__c", Type: "图片字段"},
	{Label: "附件字段", APIName: "Field13__c", Type: "附件字段"},
	{Label: "邮箱字段", APIName: "Field14__c", Type: "邮箱字段"},
	{Label: "布尔值字段", APIName: "Field15__c", Type: "布尔值字段"},
	{Label: "查找关联字段", APIName: "Field16__c", Type: "查找关联", TargetObjectAPIName: "AccountObj"},
	{Label: "百分比字段", APIName: "Field17__c", Type: "百分比"},
	{Label: "网址字段", APIName: "Field18__c", Type: "网址"},
	{Label: "自动编号字段", APIName: "Field19__c", Type: "自动编号"},
	{Label: "部门字段", APIName: "Field20__c", Type: "部门"},
	{Label: "部门多选字段", APIName: "Field21__c", Type: "部门多选"},
	{Label: "人员字段", APIName: "Field22__c", Type: "人员"},
	{Label: "人员多选字段", APIName: "Field23__c", Type: "人员多选"},
	{Label: "定位字段", APIName: "Field24__c", Type: "定位"},
	{Label: "主从字段", APIName: "Field25__c", Type: "主从关系", TargetObjectAPIName: "MarketingEventObj"},
}

// BuildDefinitionImportTemplate 生成符合系统实体术语的 Excel 导入模板。
func BuildDefinitionImportTemplate() (*DefinitionImportFile, error) {
	f := excelize.NewFile()
	defer f.Close()

	defaultSheet := f.GetSheetName(0)
	if err := f.SetSheetName(defaultSheet, definitionImportSheet); err != nil {
		return nil, err
	}
	if err := setDefinitionTemplateValues(f); err != nil {
		return nil, err
	}
	if err := styleDefinitionTemplate(f); err != nil {
		return nil, err
	}
	if err := addDefinitionTemplateGuide(f); err != nil {
		return nil, err
	}

	data, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return &DefinitionImportFile{
		Filename:    "实体导入模板.xlsx",
		ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		Data:        data.Bytes(),
	}, nil
}

func setDefinitionTemplateValues(f *excelize.File) error {
	values := map[string]any{
		"B1": "实体",
		"C1": "客户实体",
		"B2": "API 名称",
		"C2": "Account__c",
		"A4": "No",
		"B4": "字段名称",
		"C4": "字段 API 名称",
		"D4": "字段类型",
		"E4": "是否必填",
		"F4": "选项值",
		"G4": "关联实体 API 名称",
		"H4": "字段提示信息",
	}
	for cell, value := range values {
		if err := f.SetCellValue(definitionImportSheet, cell, value); err != nil {
			return err
		}
	}
	for index, row := range definitionTemplateRows {
		excelRow := definitionImportStartRow + index
		rowValues := []any{
			index + 1,
			row.Label,
			row.APIName,
			row.Type,
			row.Required,
			row.Options,
			row.TargetObjectAPIName,
			row.Hint,
		}
		for column, value := range rowValues {
			cell, err := excelize.CoordinatesToCellName(column+1, excelRow)
			if err != nil {
				return err
			}
			if err := f.SetCellValue(definitionImportSheet, cell, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func styleDefinitionTemplate(f *excelize.File) error {
	orangeHeader, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"F5A623"}},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
		Border: []excelize.Border{
			{Type: "left", Color: "D9D9D9", Style: 1},
			{Type: "top", Color: "D9D9D9", Style: 1},
			{Type: "right", Color: "D9D9D9", Style: 1},
			{Type: "bottom", Color: "D9D9D9", Style: 1},
		},
	})
	if err != nil {
		return err
	}
	if err := f.SetCellStyle(definitionImportSheet, "B1", "B2", orangeHeader); err != nil {
		return err
	}
	entityValueStyle, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
		Border: []excelize.Border{
			{Type: "left", Color: "D9D9D9", Style: 1},
			{Type: "top", Color: "D9D9D9", Style: 1},
			{Type: "right", Color: "D9D9D9", Style: 1},
			{Type: "bottom", Color: "D9D9D9", Style: 1},
		},
	})
	if err != nil {
		return err
	}
	if err := f.SetCellStyle(definitionImportSheet, "C1", "C2", entityValueStyle); err != nil {
		return err
	}
	if err := f.SetCellStyle(definitionImportSheet, "A4", "H4", orangeHeader); err != nil {
		return err
	}
	widths := map[string]float64{
		"A": 7, "B": 22, "C": 24, "D": 18, "E": 12,
		"F": 34, "G": 24, "H": 30,
	}
	for column, width := range widths {
		if err := f.SetColWidth(definitionImportSheet, column, column, width); err != nil {
			return err
		}
	}
	if err := f.SetRowHeight(definitionImportSheet, 1, 24); err != nil {
		return err
	}
	if err := f.SetRowHeight(definitionImportSheet, 2, 24); err != nil {
		return err
	}
	if err := f.SetRowHeight(definitionImportSheet, 4, 26); err != nil {
		return err
	}
	return nil
}

func addDefinitionTemplateGuide(f *excelize.File) error {
	const guideSheet = "填写说明"
	if _, err := f.NewSheet(guideSheet); err != nil {
		return err
	}
	rows := [][]any{
		{"项目", "说明"},
		{"导入范围", "本模板会新建一个草稿实体，并同时创建下方全部字段，不会导入业务数据。"},
		{"实体", "实体名称和 API 名称用于新建实体；API 名称允许 CRM 风格，如 Account__c，导入时规范化为 account_c。"},
		{"字段", "从第 5 行填写字段；任一行校验失败时整个实体不会导入。"},
		{"字段类型", "支持：单行文本、多行文本、富文本、单选、多选、数字、金额、日期、时间、日期时间、手机、图片、附件、邮箱、布尔值、查找关联、百分比、网址、自动编号、部门、部门多选、人员、人员多选、定位、主从关系。"},
		{"选项值", "单选和多选必填，多项用中英文逗号分隔。"},
		{"关联实体", "查找关联和主从关系必填，填写系统中已存在实体的 API 名称，不能关联当前正在导入的实体。"},
		{"字段提示", "写入字段占位提示；不影响字段名称。"},
	}
	for rowIndex, row := range rows {
		for columnIndex, value := range row {
			cell, err := excelize.CoordinatesToCellName(columnIndex+1, rowIndex+1)
			if err != nil {
				return err
			}
			if err := f.SetCellValue(guideSheet, cell, value); err != nil {
				return err
			}
		}
	}
	headerStyle, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"1677FF"}},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center"},
	})
	if err != nil {
		return err
	}
	wrapStyle, err := f.NewStyle(&excelize.Style{
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	if err != nil {
		return err
	}
	if err := f.SetCellStyle(guideSheet, "A1", "B1", headerStyle); err != nil {
		return err
	}
	if err := f.SetCellStyle(guideSheet, "A2", "B8", wrapStyle); err != nil {
		return err
	}
	if err := f.SetColWidth(guideSheet, "A", "A", 16); err != nil {
		return err
	}
	if err := f.SetColWidth(guideSheet, "B", "B", 90); err != nil {
		return err
	}
	importIndex, err := f.GetSheetIndex(definitionImportSheet)
	if err != nil {
		return err
	}
	f.SetActiveSheet(importIndex)
	return nil
}

// ImportDefinition 解析实体模板，并在一个事务内创建实体、默认布局、字段与关系。
func ImportDefinition(db *gorm.DB, uid int64, filename string, r io.Reader, edits *DefinitionImportEdits) (*DefinitionImportResult, error) {
	return ImportDefinitionInModule(db, uid, filename, r, edits, 0)
}

// ImportDefinitionInModule 在导入事务中同时设置实体所属模块并建立菜单。
func ImportDefinitionInModule(db *gorm.DB, uid int64, filename string, r io.Reader, edits *DefinitionImportEdits, moduleID int64) (*DefinitionImportResult, error) {
	return ImportDefinitionInDirectory(db, uid, filename, r, edits, moduleID, 0)
}

// ImportDefinitionInDirectory 在导入事务中设置所属模块及目录。
func ImportDefinitionInDirectory(db *gorm.DB, uid int64, filename string, r io.Reader, edits *DefinitionImportEdits, moduleID, directoryID int64) (*DefinitionImportResult, error) {
	if moduleID == 0 && directoryID != 0 {
		return nil, system.ErrEntityMenuModuleRequired
	}
	var plan *definitionImportPlan
	var err error
	if edits != nil {
		plan, err = loadDefinitionImportPreviewPlan(filename, r)
	} else {
		plan, err = loadDefinitionImportPlan(filename, r)
	}
	if err != nil {
		return nil, err
	}
	if edits != nil {
		if err := applyDefinitionImportEdits(plan, edits); err != nil {
			return nil, err
		}
		if err := validateDefinitionPlanBasics(plan); err != nil {
			return nil, err
		}
	}

	result := &DefinitionImportResult{
		EntityName:    plan.EntityName,
		EntityAPIName: plan.EntityAPIName,
		FieldCount:    len(plan.Fields),
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Entity{}).Where("api_name = ?", plan.EntityAPIName).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAPINameExists
		}

		targetIDs, err := resolveDefinitionTargets(tx, plan)
		if err != nil {
			return err
		}
		e := &model.Entity{
			Name:       plan.EntityName,
			ModuleID:   moduleID,
			APIName:    plan.EntityAPIName,
			TitleField: "title",
			AclMode:    model.AclModeAll,
			Status:     model.EntityStatusDraft,
			CreateUID:  uid,
			UpdateUID:  uid,
		}
		if err := tx.Create(e).Error; err != nil {
			return err
		}
		if moduleID != 0 {
			if err := createModuleMenu(tx, uid, e, directoryID, true); err != nil {
				return err
			}
			if err := audit.Record(tx, e.TableName(), e.ID, model.LogEventAdd, "module_id", "", fmt.Sprint(moduleID), uid); err != nil {
				return err
			}
		}
		result.EntityID = e.ID
		layouts := []model.EntityLayout{
			{EntityID: e.ID, LayoutType: "new", Name: "默认新建布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "detail", Name: "默认详情布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "list", Name: "默认列表布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
		}
		if err := tx.Create(&layouts).Error; err != nil {
			return err
		}
		if err := audit.Record(tx, model.Entity{}.TableName(), e.ID, model.LogEventAdd, "name", "", e.Name, uid); err != nil {
			return err
		}
		for _, item := range plan.Fields {
			input := item.Input
			if input.Type == "lookup" || input.Type == "masterDetail" {
				targetID, ok := targetIDs[item.TargetAPIName]
				if !ok {
					return fmt.Errorf("第 %d 行关联实体不存在：%s", item.Row, item.TargetAPIName)
				}
				input.Relation = &RelationInput{
					TargetEntityID: targetID,
					RelationName:   input.Label,
				}
			}
			f := &model.EntityField{
				EntityID:      e.ID,
				Field:         input.Field,
				Type:          input.Type,
				Label:         input.Label,
				ValidateJSON:  input.ValidateJSON,
				OptionsJSON:   input.OptionsJSON,
				PropsJSON:     input.PropsJSON,
				DefaultSource: input.DefaultSource,
				Sort:          input.Sort,
				Status:        model.FieldStatusEnabled,
				CreateUID:     uid,
				UpdateUID:     uid,
			}
			if err := tx.Create(f).Error; err != nil {
				return err
			}
			if input.Relation != nil {
				if input.Type == "masterDetail" {
					if err := validateMasterDetailRelation(
						tx, e.ID, input.Relation.TargetEntityID, 0,
					); err != nil {
						return err
					}
				}
				rel := relationModel(e.ID, f.ID, input.Type, input.Relation)
				if err := tx.Create(rel).Error; err != nil {
					return err
				}
			}
			if err := recordFieldAudit(tx, model.LogEventAdd, nil, f, uid); err != nil {
				return err
			}
		}
		if err := validateEntityDesignWrite(tx, e.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func applyDefinitionImportEdits(plan *definitionImportPlan, edits *DefinitionImportEdits) error {
	if value := strings.TrimSpace(edits.EntityName); value != "" {
		plan.EntityName = value
	}
	if value := strings.TrimSpace(edits.EntityAPIName); value != "" {
		plan.EntityAPIName = normalizeDefinitionAPIName(value)
	}
	byRow := make(map[int]DefinitionImportFieldEdits, len(edits.Fields))
	for _, edit := range edits.Fields {
		byRow[edit.Row] = edit
	}
	for index := range plan.Fields {
		item := &plan.Fields[index]
		edit, exists := byRow[item.Row]
		if !exists {
			continue
		}
		item.PreviewIssues = nil
		item.Input.Label = strings.TrimSpace(edit.Label)
		item.Input.Field = normalizeDefinitionAPIName(edit.Field)
		currentTypeLabel := item.PreviewTypeLabel
		if strings.TrimSpace(currentTypeLabel) == "" {
			currentTypeLabel = definitionFieldTypeLabel(item.Input)
		}
		typeLabel := strings.TrimSpace(edit.TypeLabel)
		if typeLabel == "" {
			return fmt.Errorf("第 %d 行字段类型不能为空", item.Row)
		}
		fieldType, props, validation, err := mapDefinitionFieldType(typeLabel)
		if err != nil {
			return fmt.Errorf("第 %d 行字段类型错误：%w", item.Row, err)
		}
		if item.Input.Type == "" ||
			normalizeDefinitionHeader(typeLabel) !=
				normalizeDefinitionHeader(currentTypeLabel) {
			item.Input.Type = fieldType
			item.Input.PropsJSON = props
			item.Input.ValidateJSON = validation
		}
		item.PreviewTypeLabel = typeLabel
		if item.Input.ValidateJSON == nil {
			item.Input.ValidateJSON = map[string]any{}
		}
		if edit.Required {
			item.Input.ValidateJSON["required"] = true
			item.PreviewRequired = "是"
		} else {
			delete(item.Input.ValidateJSON, "required")
			item.PreviewRequired = "否"
		}
		options, err := parseDefinitionOptions(strings.Join(edit.Options, ","), item.Input.Type)
		if err != nil {
			return fmt.Errorf("第 %d 行：%w", item.Row, err)
		}
		item.PreviewOptions = append([]string{}, edit.Options...)
		item.PreviewOptionsRaw = strings.Join(edit.Options, ",")
		item.Input.OptionsJSON = options
		item.TargetAPIName = normalizeDefinitionAPIName(edit.TargetAPIName)
		if item.Input.Type == "lookup" || item.Input.Type == "masterDetail" {
			if item.TargetAPIName == "" {
				return fmt.Errorf("第 %d 行关联实体 API 名称不能为空", item.Row)
			}
			if err := IsValidAPIName(item.TargetAPIName); err != nil {
				return fmt.Errorf("第 %d 行关联实体 API 名称（%s）不合法：%w", item.Row, item.TargetAPIName, err)
			}
		} else if item.TargetAPIName != "" {
			return fmt.Errorf("第 %d 行只有查找关联和主从关系可以填写关联实体 API 名称", item.Row)
		}
		if item.Input.PropsJSON == nil {
			item.Input.PropsJSON = map[string]any{}
		}
		if hint := strings.TrimSpace(edit.Hint); hint != "" {
			item.Input.PropsJSON["placeholder"] = hint
		} else {
			delete(item.Input.PropsJSON, "placeholder")
		}
		item.PreviewHint = strings.TrimSpace(edit.Hint)
	}
	return nil
}

// PreviewDefinition 解析并校验实体定义，返回由用户确认的预览数据，不写入数据库。
func PreviewDefinition(db *gorm.DB, filename string, r io.Reader) (*DefinitionPreview, error) {
	return PreviewDefinitionWithEdits(db, filename, r, nil)
}

// PreviewDefinitionWithEdits 在原始模板上应用当前预览修改，并由服务端重新校验。
func PreviewDefinitionWithEdits(
	db *gorm.DB,
	filename string,
	r io.Reader,
	edits *DefinitionImportEdits,
) (*DefinitionPreview, error) {
	plan, err := loadDefinitionImportPreviewPlan(filename, r)
	if err != nil {
		return nil, err
	}
	if edits != nil {
		applyDefinitionImportPreviewEdits(plan, edits)
	}
	previewIssues := append(
		[]DefinitionPreviewIssue{}, plan.PreviewIssues...,
	)
	if err := validateEntityName(plan.EntityName); err != nil {
		previewIssues = append(previewIssues, DefinitionPreviewIssue{
			Row: 1, Message: err.Error(),
		})
	}
	if err := IsValidAPIName(plan.EntityAPIName); err != nil {
		previewIssues = append(previewIssues, DefinitionPreviewIssue{
			Row: 2, Message: fmt.Sprintf(
				"实体 API 名称（%s）不合法：%v",
				plan.EntityAPIName, err,
			),
		})
	}
	if len(plan.Fields) == 0 {
		previewIssues = append(previewIssues, DefinitionPreviewIssue{
			Message: "模板中没有字段",
		})
	}
	if len(plan.Fields) > maxFieldCount-defaultFieldCount {
		previewIssues = append(previewIssues, DefinitionPreviewIssue{
			Message: ErrFieldCountExceeded.Error(),
		})
	}
	var count int64
	if err := db.Model(&model.Entity{}).Where("api_name = ?", plan.EntityAPIName).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		previewIssues = append(previewIssues, DefinitionPreviewIssue{
			Row: 2, Message: "实体 API 名称已存在，导入不会覆盖已有实体",
		})
	}
	matches, err := previewDefinitionTargets(db, plan)
	if err != nil {
		return nil, err
	}
	preview := &DefinitionPreview{
		EntityName:    plan.EntityName,
		EntityAPIName: plan.EntityAPIName,
		Fields:        make([]DefinitionPreviewField, 0, len(plan.Fields)),
		Issues:        make([]DefinitionPreviewIssue, 0),
	}
	seenFields := make(map[string]int, len(plan.Fields))
	for _, item := range plan.Fields {
		required, _ := item.Input.ValidateJSON["required"].(bool)
		options := append([]string{}, item.PreviewOptions...)
		if len(options) == 0 {
			for _, option := range item.Input.OptionsJSON {
				if label, ok := option["label"].(string); ok && label != "" {
					options = append(options, label)
				}
			}
		}
		hint, _ := item.Input.PropsJSON["placeholder"].(string)
		if hint == "" {
			hint = item.PreviewHint
		}
		errors := append([]string{}, item.PreviewIssues...)
		errors = append(errors, previewDefinitionFieldErrors(item)...)
		if previous, exists := seenFields[item.Input.Field]; exists &&
			item.Input.Field != "" {
			errors = append(errors, fmt.Sprintf(
				"字段 API 名称重复，第 %d 行已使用", previous,
			))
		}
		if item.Input.Field != "" && !seenFieldsContains(seenFields, item.Input.Field) {
			seenFields[item.Input.Field] = item.Row
		}
		var match *DefinitionRelationMatch
		fieldType, _, _, typeErr := mapDefinitionFieldType(item.PreviewTypeLabel)
		isRelation := typeErr == nil &&
			(fieldType == "lookup" || fieldType == "masterDetail")
		if isRelation && item.TargetAPIName != "" {
			copied := matches[item.TargetAPIName]
			match = &copied
			if copied.Status != "matched" {
				errors = append(errors, copied.Message)
			}
		}
		errors = uniqueDefinitionPreviewErrors(errors)
		for _, message := range errors {
			previewIssues = append(previewIssues, DefinitionPreviewIssue{
				Row: item.Row, Field: item.Input.Field, Message: message,
			})
		}
		typeLabel := item.PreviewTypeLabel
		if typeLabel == "" {
			typeLabel = definitionFieldTypeLabel(item.Input)
		}
		preview.Fields = append(preview.Fields, DefinitionPreviewField{
			Row:           item.Row,
			Field:         item.Input.Field,
			Label:         item.Input.Label,
			Type:          item.Input.Type,
			TypeLabel:     typeLabel,
			Required:      required,
			Options:       options,
			TargetAPIName: item.TargetAPIName,
			Hint:          hint,
			Errors:        errors,
			RelationMatch: match,
		})
	}
	preview.Issues = previewIssues
	return preview, nil
}

// applyDefinitionImportPreviewEdits 保留无效编辑，让预览接口继续返回逐行问题。
func applyDefinitionImportPreviewEdits(
	plan *definitionImportPlan,
	edits *DefinitionImportEdits,
) {
	if value := strings.TrimSpace(edits.EntityName); value != "" {
		plan.EntityName = value
	}
	if value := strings.TrimSpace(edits.EntityAPIName); value != "" {
		plan.EntityAPIName = normalizeDefinitionAPIName(value)
	}
	byRow := make(map[int]DefinitionImportFieldEdits, len(edits.Fields))
	for _, edit := range edits.Fields {
		byRow[edit.Row] = edit
	}
	for index := range plan.Fields {
		item := &plan.Fields[index]
		edit, exists := byRow[item.Row]
		if !exists {
			continue
		}
		item.PreviewIssues = nil
		item.Input.Label = strings.TrimSpace(edit.Label)
		item.Input.Field = normalizeDefinitionAPIName(edit.Field)
		item.PreviewTypeLabel = strings.TrimSpace(edit.TypeLabel)
		item.PreviewRequired = "否"
		if edit.Required {
			item.PreviewRequired = "是"
		}
		item.PreviewOptions = append([]string{}, edit.Options...)
		item.PreviewOptionsRaw = strings.Join(edit.Options, ",")
		item.PreviewHint = strings.TrimSpace(edit.Hint)
		item.TargetAPIName = normalizeDefinitionAPIName(edit.TargetAPIName)
		item.Input.ValidateJSON = map[string]any{}
		item.Input.PropsJSON = map[string]any{}
		item.Input.OptionsJSON = []map[string]any{}
		if item.PreviewHint != "" {
			item.Input.PropsJSON["placeholder"] = item.PreviewHint
		}
		fieldType, props, validation, err := mapDefinitionFieldType(item.PreviewTypeLabel)
		if err != nil {
			item.Input.Type = ""
			continue
		}
		item.Input.Type = fieldType
		for key, value := range props {
			item.Input.PropsJSON[key] = value
		}
		for key, value := range validation {
			item.Input.ValidateJSON[key] = value
		}
		if edit.Required {
			item.Input.ValidateJSON["required"] = true
		}
		if options, parseErr := parseDefinitionOptions(
			item.PreviewOptionsRaw, fieldType,
		); parseErr == nil {
			item.Input.OptionsJSON = options
		}
	}
}

func previewDefinitionFieldErrors(item definitionImportField) []string {
	errors := make([]string, 0)
	label := strings.TrimSpace(item.Input.Label)
	if label == "" {
		errors = append(errors, "字段名称不能为空")
	}
	if utf8.RuneCountInString(label) > 128 {
		errors = append(errors, "字段名称不能超过 128 个字符")
	}
	field := strings.TrimSpace(item.Input.Field)
	if field == "" {
		errors = append(errors, "字段 API 名称不能为空")
	} else if err := IsValidFieldName(field); err != nil {
		errors = append(errors, fmt.Sprintf("字段 API 名称不合法：%v", err))
	}
	fieldType, _, _, typeErr := mapDefinitionFieldType(item.PreviewTypeLabel)
	if typeErr != nil {
		errors = append(errors, fmt.Sprintf("字段类型错误：%v", typeErr))
	} else {
		if !IsValidFieldType(fieldType) {
			errors = append(errors, fmt.Sprintf("字段类型不在白名单内：%s", fieldType))
		}
		if _, err := parseDefinitionRequired(item.PreviewRequired); err != nil {
			errors = append(errors, fmt.Sprintf("是否必填错误：%v", err))
		}
		if _, err := parseDefinitionOptions(item.PreviewOptionsRaw, fieldType); err != nil {
			errors = append(errors, err.Error())
		}
		targetAPIName := strings.TrimSpace(item.TargetAPIName)
		if fieldType == "lookup" || fieldType == "masterDetail" {
			if targetAPIName == "" {
				errors = append(errors, "关联实体 API 名称不能为空")
			} else if err := IsValidAPIName(targetAPIName); err != nil {
				errors = append(
					errors,
					fmt.Sprintf("关联实体 API 名称（%s）不合法：%v", targetAPIName, err),
				)
			}
		} else if targetAPIName != "" {
			errors = append(errors, "只有查找关联和主从关系可以填写关联实体 API 名称")
		}
	}
	if field != "" && typeErr == nil {
		candidate := previewFieldCandidate(item.Input, item.Row)
		candidate.Type = fieldType
		candidates := []model.EntityField{candidate}
		for _, issue := range collectPhysicalFieldIssues(0, candidates) {
			errors = append(errors, issue.Message)
		}
	}
	return errors
}

func uniqueDefinitionPreviewErrors(errors []string) []string {
	result := make([]string, 0, len(errors))
	seen := make(map[string]struct{}, len(errors))
	for _, message := range errors {
		message = strings.TrimSpace(message)
		if message == "" {
			continue
		}
		if _, exists := seen[message]; exists {
			continue
		}
		seen[message] = struct{}{}
		result = append(result, message)
	}
	return result
}

func seenFieldsContains(seen map[string]int, field string) bool {
	_, exists := seen[field]
	return exists
}

func previewDefinitionTargets(
	db *gorm.DB,
	plan *definitionImportPlan,
) (map[string]DefinitionRelationMatch, error) {
	names := make([]string, 0)
	seen := make(map[string]struct{})
	for _, item := range plan.Fields {
		if item.TargetAPIName == "" {
			continue
		}
		if _, exists := seen[item.TargetAPIName]; exists {
			continue
		}
		seen[item.TargetAPIName] = struct{}{}
		names = append(names, item.TargetAPIName)
	}
	result := make(map[string]DefinitionRelationMatch, len(names))
	if len(names) == 0 {
		return result, nil
	}
	var entities []model.Entity
	if err := db.Select("id", "api_name", "name").
		Where("api_name IN ?", names).Find(&entities).Error; err != nil {
		return nil, err
	}
	byAPI := make(map[string]model.Entity, len(entities))
	for _, target := range entities {
		byAPI[target.APIName] = target
	}
	for _, targetAPIName := range names {
		if targetAPIName == plan.EntityAPIName {
			result[targetAPIName] = DefinitionRelationMatch{
				TargetAPIName: targetAPIName,
				Status:        "self",
				Message:       "不能关联当前正在导入的实体",
			}
			continue
		}
		target, exists := byAPI[targetAPIName]
		if !exists {
			result[targetAPIName] = DefinitionRelationMatch{
				TargetAPIName: targetAPIName,
				Status:        "missing",
				Message:       "关联实体不存在：" + targetAPIName,
			}
			continue
		}
		result[targetAPIName] = DefinitionRelationMatch{
			TargetAPIName: targetAPIName,
			EntityID:      target.ID,
			EntityName:    target.Name,
			Status:        "matched",
			Message:       fmt.Sprintf("已匹配实体“%s”", target.Name),
		}
	}
	return result, nil
}

func definitionFieldTypeLabel(input FieldInput) string {
	switch input.Type {
	case "input":
		if format, _ := input.ValidateJSON["format"].(string); format != "" {
			switch format {
			case "phone":
				return "手机"
			case "email":
				return "邮箱"
			case "url":
				return "网址"
			}
		}
		return "单行文本"
	case "textarea":
		return "多行文本"
	case "richtext":
		return "富文本"
	case "number":
		switch propsString(input.PropsJSON, "format", "") {
		case "currency":
			return "金额"
		case "percent":
			return "百分比"
		default:
			return "数字"
		}
	case "radio":
		return "单选"
	case "checkbox":
		return "多选"
	case "select":
		return "下拉选择"
	case "date":
		return "日期"
	case "time":
		return "时间"
	case "datetime":
		return "日期时间"
	case "datetimerange":
		return "日期时间范围"
	case "switch":
		return "布尔值"
	case "attachment":
		if propsString(input.PropsJSON, "accept", "") == "image/*" {
			return "图片"
		}
		return "附件"
	case "lookup":
		return "查找关联"
	case "masterDetail":
		return "主从关系"
	case "serial":
		return "自动编号"
	case "department":
		if propsBool(input.PropsJSON, "multiple") {
			return "部门多选"
		}
		return "部门"
	case "member":
		if propsBool(input.PropsJSON, "multiple") {
			return "人员多选"
		}
		return "人员"
	case "location":
		return "定位"
	case "region":
		return "区域"
	case "dataSource":
		return "数据源"
	default:
		return input.Type
	}
}

func loadDefinitionImportPlan(filename string, r io.Reader) (*definitionImportPlan, error) {
	raw, err := readDefinitionImportFile(filename, r)
	if err != nil {
		return nil, err
	}
	plan, err := parseDefinitionImportPlan(filename, raw)
	if err != nil {
		return nil, err
	}
	if err := validateDefinitionPlanBasics(plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func loadDefinitionImportPreviewPlan(
	filename string,
	r io.Reader,
) (*definitionImportPlan, error) {
	raw, err := readDefinitionImportFile(filename, r)
	if err != nil {
		return nil, err
	}
	return parseDefinitionPreviewPlan(filename, raw)
}

func readDefinitionImportFile(filename string, r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, ErrDefinitionImportFileInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxDefinitionImportFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > MaxDefinitionImportFileSize {
		return nil, fmt.Errorf("%w：文件不能超过 5MB", ErrDefinitionImportFileInvalid)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w：文件为空", ErrDefinitionImportFileInvalid)
	}
	if _, err := definitionImportFormat(filename, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func parseDefinitionImportPlan(filename string, data []byte) (*definitionImportPlan, error) {
	format, err := definitionImportFormat(filename, data)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	switch format {
	case "xlsx":
		rows, err = readDefinitionXLSX(data)
	case "xls":
		rows, err = readDefinitionXLS(data)
	case "csv":
		rows, err = readDefinitionCSV(data)
	default:
		err = fmt.Errorf("%w：不支持的文件类型", ErrDefinitionImportFileInvalid)
	}
	if err != nil {
		return nil, err
	}
	return parseDefinitionRows(rows)
}

func parseDefinitionPreviewPlan(
	filename string,
	data []byte,
) (*definitionImportPlan, error) {
	format, err := definitionImportFormat(filename, data)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	switch format {
	case "xlsx":
		rows, err = readDefinitionXLSX(data)
	case "xls":
		rows, err = readDefinitionXLS(data)
	case "csv":
		rows, err = readDefinitionCSV(data)
	default:
		err = fmt.Errorf("%w：不支持的文件类型", ErrDefinitionImportFileInvalid)
	}
	if err != nil {
		return nil, err
	}
	return parseDefinitionPreviewRows(rows)
}

func parseDefinitionRows(rows [][]string) (*definitionImportPlan, error) {
	headerRow, columns, err := findDefinitionHeader(rows)
	if err != nil {
		return nil, err
	}
	plan := &definitionImportPlan{}
	for rowIndex := 0; rowIndex < headerRow; rowIndex++ {
		for _, label := range []string{"实体", "对象"} {
			if value := findDefinitionMetaValue(rows[rowIndex], label); value != "" {
				plan.EntityName = value
				break
			}
		}
		if value := findDefinitionMetaValue(rows[rowIndex], "apiname"); value != "" {
			plan.EntityAPIName = value
		}
	}
	plan.EntityName = strings.TrimSpace(plan.EntityName)
	plan.EntityAPIName = normalizeDefinitionAPIName(plan.EntityAPIName)
	for rowIndex := headerRow + 1; rowIndex < len(rows); rowIndex++ {
		row := rows[rowIndex]
		if definitionRowEmpty(row, columns) {
			continue
		}
		item, err := parseDefinitionFieldRow(rowIndex+1, row, columns)
		if err != nil {
			return nil, err
		}
		item.Input.Sort = len(plan.Fields)
		plan.Fields = append(plan.Fields, item)
	}
	return plan, nil
}

func parseDefinitionPreviewRows(
	rows [][]string,
) (*definitionImportPlan, error) {
	headerRow, columns, err := findDefinitionHeader(rows)
	if err != nil {
		return nil, err
	}
	plan := &definitionImportPlan{}
	for rowIndex := 0; rowIndex < headerRow; rowIndex++ {
		for _, label := range []string{"实体", "对象"} {
			if value := findDefinitionMetaValue(rows[rowIndex], label); value != "" {
				plan.EntityName = value
				break
			}
		}
		if value := findDefinitionMetaValue(rows[rowIndex], "apiname"); value != "" {
			plan.EntityAPIName = value
		}
	}
	plan.EntityName = strings.TrimSpace(plan.EntityName)
	plan.EntityAPIName = normalizeDefinitionAPIName(plan.EntityAPIName)
	for rowIndex := headerRow + 1; rowIndex < len(rows); rowIndex++ {
		row := rows[rowIndex]
		if definitionRowEmpty(row, columns) {
			continue
		}
		item, parseErr := parseDefinitionFieldRow(
			rowIndex+1, row, columns,
		)
		typeLabel := definitionCell(row, columns.Type)
		required, _ := parseDefinitionRequired(
			definitionCell(row, columns.Required),
		)
		options, _ := parseDefinitionOptions(
			definitionCell(row, columns.Options),
			item.Input.Type,
		)
		item.PreviewTypeLabel = typeLabel
		item.PreviewOptions = definitionRawOptions(
			definitionCell(row, columns.Options),
		)
		item.PreviewHint = definitionCell(row, columns.Hint)
		item.PreviewRequired = definitionCell(row, columns.Required)
		item.PreviewOptionsRaw = definitionCell(row, columns.Options)
		if parseErr != nil {
			item.Row = rowIndex + 1
			item.Input.Field = normalizeDefinitionAPIName(
				definitionCell(row, columns.APIName),
			)
			item.Input.Label = definitionCell(row, columns.Label)
			item.Input.ValidateJSON = map[string]any{}
			if required {
				item.Input.ValidateJSON["required"] = true
			}
			item.Input.OptionsJSON = options
			item.Input.PropsJSON = map[string]any{}
			if item.PreviewHint != "" {
				item.Input.PropsJSON["placeholder"] = item.PreviewHint
			}
			item.Input.Type = ""
			item.TargetAPIName = normalizeDefinitionAPIName(
				definitionCell(row, columns.Target),
			)
		}
		item.Input.Sort = len(plan.Fields)
		plan.Fields = append(plan.Fields, item)
	}
	return plan, nil
}

func definitionRawOptions(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', '\r', '\n':
			return true
		default:
			return false
		}
	})
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			result = append(result, value)
		}
	}
	return result
}

func readDefinitionXLSX(data []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrDefinitionImportFileInvalid, err)
	}
	defer f.Close()

	sheet := definitionImportSheet
	if index, _ := f.GetSheetIndex(sheet); index < 0 {
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			return nil, fmt.Errorf("%w：工作簿没有工作表", ErrDefinitionImportFileInvalid)
		}
		sheet = sheets[0]
	}
	merged, err := f.GetMergeCells(sheet)
	if err != nil {
		return nil, fmt.Errorf("%w：读取合并单元格失败：%v", ErrDefinitionImportFileInvalid, err)
	}
	if len(merged) > 0 {
		return nil, fmt.Errorf("%w：工作表不能包含合并的单元格", ErrDefinitionImportFileInvalid)
	}
	rows, err := f.GetRows(sheet)
	if err != nil {
		return nil, fmt.Errorf("%w：读取工作表失败：%v", ErrDefinitionImportFileInvalid, err)
	}
	return rows, nil
}

func readDefinitionXLS(data []byte) ([][]string, error) {
	book, err := xls.OpenReader(bytes.NewReader(data), "utf-8")
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrDefinitionImportFileInvalid, err)
	}
	defer func() { _ = book.Close() }()
	if book.NumSheets() == 0 {
		return nil, fmt.Errorf("%w：工作簿没有工作表", ErrDefinitionImportFileInvalid)
	}
	sheetIndex := 0
	for index, name := range book.SheetNames() {
		if name == definitionImportSheet {
			sheetIndex = index
			break
		}
	}
	sheet := book.GetSheet(sheetIndex)
	if sheet == nil {
		return nil, fmt.Errorf("%w：读取工作表失败", ErrDefinitionImportFileInvalid)
	}
	if len(sheet.MergedCells()) > 0 {
		return nil, fmt.Errorf("%w：工作表不能包含合并的单元格", ErrDefinitionImportFileInvalid)
	}
	rows := make([][]string, int(sheet.MaxRow)+1)
	for rowIndex := 0; rowIndex <= int(sheet.MaxRow); rowIndex++ {
		row := sheet.Row(rowIndex)
		if row.IsEmpty() {
			continue
		}
		cells := make([]string, 8)
		for columnIndex := range cells {
			cells[columnIndex] = strings.TrimSpace(row.Col(columnIndex))
		}
		rows[rowIndex] = cells
	}
	return rows, nil
}

func readDefinitionCSV(data []byte) ([][]string, error) {
	if !utf8.Valid(data) {
		decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(data)
		if err != nil {
			return nil, fmt.Errorf("%w：CSV 编码无法识别：%v", ErrDefinitionImportFileInvalid, err)
		}
		data = decoded
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	rows := make([][]string, 0)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w：解析 CSV 失败：%v", ErrDefinitionImportFileInvalid, err)
		}
		line := len(rows) + 1
		if len(record) > 0 {
			if actualLine, _ := reader.FieldPos(0); actualLine > 0 {
				line = actualLine
			}
		}
		for len(rows) < line-1 {
			rows = append(rows, nil)
		}
		rows = append(rows, record)
	}
	return rows, nil
}

func definitionImportFormat(filename string, data []byte) (string, error) {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename)))
	switch ext {
	case ".xlsx":
		return "xlsx", nil
	case ".xls":
		return "xls", nil
	case ".csv":
		return "csv", nil
	case "":
		if len(data) >= 4 && bytes.Equal(data[:4], []byte{'P', 'K', 0x03, 0x04}) {
			return "xlsx", nil
		}
		if len(data) >= 4 && bytes.Equal(data[:4], []byte{0xD0, 0xCF, 0x11, 0xE0}) {
			return "xls", nil
		}
		if len(data) > 0 {
			return "csv", nil
		}
		return "", fmt.Errorf("%w：文件类型仅支持 xls、xlsx、csv", ErrDefinitionImportFileInvalid)
	default:
		return "", fmt.Errorf("%w：文件类型仅支持 xls、xlsx、csv", ErrDefinitionImportFileInvalid)
	}
}

type definitionColumns struct {
	Label    int
	APIName  int
	Type     int
	Required int
	Options  int
	Target   int
	Hint     int
}

func findDefinitionHeader(rows [][]string) (int, definitionColumns, error) {
	columns := definitionColumns{
		Label: -1, APIName: -1, Type: -1, Required: -1, Options: -1, Target: -1, Hint: -1,
	}
	for rowIndex, row := range rows {
		for columnIndex, raw := range row {
			key := normalizeDefinitionHeader(raw)
			switch key {
			case "字段名称":
				columns.Label = columnIndex
			case "字段apiname", "字段api名称":
				columns.APIName = columnIndex
			case "字段类型":
				columns.Type = columnIndex
			case "是否必填", "必填":
				columns.Required = columnIndex
			case "选项值", "选项":
				columns.Options = columnIndex
			case "关联实体apiname", "关联实体api名称", "关联对象apiname", "关联对象api名称":
				columns.Target = columnIndex
			case "字段提示信息", "字段提示":
				columns.Hint = columnIndex
			}
		}
		if columns.Label >= 0 && columns.APIName >= 0 && columns.Type >= 0 {
			return rowIndex, columns, nil
		}
	}
	return 0, columns, fmt.Errorf("%w：需要同时包含“字段名称”“字段 API 名称”“字段类型”列", ErrDefinitionImportHeaderInvalid)
}

func findDefinitionMetaValue(row []string, label string) string {
	for index, raw := range row {
		key := normalizeDefinitionHeader(raw)
		if key == "api名称" {
			key = "apiname"
		}
		if key != label {
			continue
		}
		for next := index + 1; next < len(row); next++ {
			if value := strings.TrimSpace(row[next]); value != "" {
				return value
			}
		}
	}
	return ""
}

func normalizeDefinitionHeader(raw string) string {
	raw = strings.TrimPrefix(raw, "\ufeff")
	var builder strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if r == ' ' || r == '_' || r == '-' || r == '（' || r == '）' || r == '(' || r == ')' {
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func definitionRowEmpty(row []string, columns definitionColumns) bool {
	for _, index := range []int{columns.Label, columns.APIName, columns.Type, columns.Required, columns.Options, columns.Target, columns.Hint} {
		if index >= 0 && index < len(row) && strings.TrimSpace(row[index]) != "" {
			return false
		}
	}
	return true
}

func parseDefinitionFieldRow(rowNumber int, row []string, columns definitionColumns) (definitionImportField, error) {
	label := definitionCell(row, columns.Label)
	if label == "" {
		return definitionImportField{}, fmt.Errorf("第 %d 行字段名称不能为空", rowNumber)
	}
	if utf8.RuneCountInString(label) > 128 {
		return definitionImportField{}, fmt.Errorf("第 %d 行字段名称不能超过 128 个字符", rowNumber)
	}
	apiName := normalizeDefinitionAPIName(definitionCell(row, columns.APIName))
	if apiName == "" {
		return definitionImportField{}, fmt.Errorf("第 %d 行字段 API 名称不能为空", rowNumber)
	}
	if err := IsValidFieldName(apiName); err != nil {
		return definitionImportField{}, fmt.Errorf("第 %d 行字段 API 名称（%s）不合法：%w", rowNumber, apiName, err)
	}
	fieldType, props, validation, err := mapDefinitionFieldType(definitionCell(row, columns.Type))
	if err != nil {
		return definitionImportField{}, fmt.Errorf("第 %d 行字段类型错误：%w", rowNumber, err)
	}
	required, err := parseDefinitionRequired(definitionCell(row, columns.Required))
	if err != nil {
		return definitionImportField{}, fmt.Errorf("第 %d 行是否必填错误：%w", rowNumber, err)
	}
	if required {
		validation["required"] = true
	}
	options, err := parseDefinitionOptions(definitionCell(row, columns.Options), fieldType)
	if err != nil {
		return definitionImportField{}, fmt.Errorf("第 %d 行：%w", rowNumber, err)
	}
	targetAPIName := normalizeDefinitionAPIName(definitionCell(row, columns.Target))
	if fieldType == "lookup" || fieldType == "masterDetail" {
		if targetAPIName == "" {
			return definitionImportField{}, fmt.Errorf("第 %d 行关联实体 API 名称不能为空", rowNumber)
		}
		if err := IsValidAPIName(targetAPIName); err != nil {
			return definitionImportField{}, fmt.Errorf("第 %d 行关联实体 API 名称（%s）不合法：%w", rowNumber, targetAPIName, err)
		}
	} else if targetAPIName != "" {
		return definitionImportField{}, fmt.Errorf("第 %d 行只有查找关联和主从关系可以填写关联实体 API 名称", rowNumber)
	}
	if hint := definitionCell(row, columns.Hint); hint != "" {
		props["placeholder"] = hint
	}
	input := FieldInput{
		Field:        apiName,
		Type:         fieldType,
		Label:        label,
		ValidateJSON: validation,
		OptionsJSON:  options,
		PropsJSON:    props,
	}
	return definitionImportField{Row: rowNumber, Input: input, TargetAPIName: targetAPIName}, nil
}

func definitionCell(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[index])
}

func mapDefinitionFieldType(raw string) (string, map[string]any, map[string]any, error) {
	key := normalizeDefinitionHeader(raw)
	props := map[string]any{}
	validation := map[string]any{}
	switch key {
	case "单行文本", "单行文本字段", "input":
		props["formFieldType"] = "input"
		return "input", props, validation, nil
	case "多行文本", "多行文本字段", "textarea":
		props["formFieldType"] = "textarea"
		return "textarea", props, validation, nil
	case "富文本", "富文本字段", "richtext":
		props["formFieldType"] = "richtext"
		return "richtext", props, validation, nil
	case "单选", "单选框", "radio":
		props["formFieldType"] = "radio"
		return "radio", props, validation, nil
	case "多选", "多选框", "checkbox":
		props["formFieldType"] = "checkbox"
		return "checkbox", props, validation, nil
	case "数字", "数字字段", "number":
		props["formFieldType"] = "number"
		props["precision"] = 16
		props["scale"] = 2
		return "number", props, validation, nil
	case "金额", "金额字段", "money", "currency":
		props["formFieldType"] = "number"
		props["format"] = "currency"
		props["precision"] = 18
		props["scale"] = 2
		return "number", props, validation, nil
	case "百分比", "百分比字段", "percent", "percentage":
		props["formFieldType"] = "number"
		props["format"] = "percent"
		props["precision"] = 10
		props["scale"] = 2
		return "number", props, validation, nil
	case "日期", "日期字段", "date":
		props["formFieldType"] = "date"
		return "date", props, validation, nil
	case "时间", "时间字段", "time":
		props["formFieldType"] = "time"
		return "time", props, validation, nil
	case "日期时间", "日期时间字段", "datetime":
		props["formFieldType"] = "datetime"
		return "datetime", props, validation, nil
	case "手机", "手机字段", "手机号", "phone", "mobile":
		props["formFieldType"] = "phone"
		validation["format"] = "phone"
		return "input", props, validation, nil
	case "图片", "图片字段", "image":
		props["formFieldType"] = "attachment"
		props["accept"] = "image/*"
		return "attachment", props, validation, nil
	case "附件", "附件字段", "attachment":
		props["formFieldType"] = "attachment"
		return "attachment", props, validation, nil
	case "邮箱", "邮箱字段", "email":
		props["formFieldType"] = "email"
		validation["format"] = "email"
		return "input", props, validation, nil
	case "网址", "网址字段", "url", "website":
		props["formFieldType"] = "url"
		props["format"] = "url"
		validation["format"] = "url"
		return "input", props, validation, nil
	case "布尔值", "布尔值字段", "布尔", "switch", "boolean":
		props["formFieldType"] = "switch"
		return "switch", props, validation, nil
	case "查找关联", "查找关联字段", "lookup", "关联记录":
		props["formFieldType"] = "lookup"
		return "lookup", props, validation, nil
	case "主从关系", "主从字段", "masterdetail", "master_detail", "subform":
		props["formFieldType"] = "masterDetail"
		return "masterDetail", props, validation, nil
	case "自动编号", "自动编号字段", "serial", "流水号":
		props["formFieldType"] = "serial"
		return "serial", props, validation, nil
	case "部门", "部门字段", "department":
		props["formFieldType"] = "department"
		return "department", props, validation, nil
	case "部门多选", "部门多选字段", "departmentmultiple":
		props["formFieldType"] = "department"
		props["multiple"] = true
		return "department", props, validation, nil
	case "人员", "人员字段", "member":
		props["formFieldType"] = "member"
		return "member", props, validation, nil
	case "人员多选", "人员多选字段", "membermultiple":
		props["formFieldType"] = "member"
		props["multiple"] = true
		return "member", props, validation, nil
	case "定位", "定位字段", "location":
		props["formFieldType"] = "location"
		return "location", props, validation, nil
	case "下拉选择", "select":
		props["formFieldType"] = "select"
		return "select", props, validation, nil
	case "日期时间范围", "datetimerange":
		props["formFieldType"] = "datetimerange"
		return "datetimerange", props, validation, nil
	case "区域", "region":
		props["formFieldType"] = "region"
		return "region", props, validation, nil
	case "数据源", "datasource":
		props["formFieldType"] = "dataSource"
		return "dataSource", props, validation, nil
	default:
		return "", nil, nil, fmt.Errorf("不支持的字段类型：%s", strings.TrimSpace(raw))
	}
}

func parseDefinitionRequired(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "否", "no", "false", "0", "n", "非必填":
		return false, nil
	case "是", "yes", "true", "1", "y", "必填", "√":
		return true, nil
	default:
		return false, fmt.Errorf("请填写“是”或“否”（当前值：%s）", strings.TrimSpace(raw))
	}
}

func parseDefinitionOptions(raw, fieldType string) ([]map[string]any, error) {
	if fieldType != "radio" && fieldType != "checkbox" && fieldType != "select" {
		if raw != "" {
			return nil, fmt.Errorf("只有单选、多选和下拉选择可以填写选项值")
		}
		return nil, nil
	}
	if raw == "" {
		return nil, fmt.Errorf("单选、多选和下拉选择必须填写选项值")
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r'
	})
	options := make([]map[string]any, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			return nil, fmt.Errorf("选项值重复：%s", value)
		}
		seen[value] = struct{}{}
		options = append(options, map[string]any{"label": value, "value": value})
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("选项值不能为空")
	}
	return options, nil
}

func validateDefinitionPlanBasics(plan *definitionImportPlan) error {
	if err := validateEntityName(plan.EntityName); err != nil {
		return err
	}
	if err := IsValidAPIName(plan.EntityAPIName); err != nil {
		return fmt.Errorf("实体 API 名称（%s）不合法：%w", plan.EntityAPIName, err)
	}
	if len(plan.Fields) == 0 {
		return fmt.Errorf("%w：模板中没有字段", ErrDefinitionImportFileInvalid)
	}
	if len(plan.Fields) > maxFieldCount-defaultFieldCount {
		return ErrFieldCountExceeded
	}
	seen := make(map[string]int, len(plan.Fields))
	candidates := make([]model.EntityField, 0, len(plan.Fields))
	for _, item := range plan.Fields {
		if item.Input.Field == "" {
			return fmt.Errorf("第 %d 行字段 API 名称不能为空", item.Row)
		}
		if err := IsValidFieldName(item.Input.Field); err != nil {
			return fmt.Errorf("第 %d 行字段 API 名称（%s）不合法：%w", item.Row, item.Input.Field, err)
		}
		if previous, exists := seen[item.Input.Field]; exists {
			return fmt.Errorf("第 %d 行字段 API 名称重复：%s（第 %d 行已使用）", item.Row, item.Input.Field, previous)
		}
		seen[item.Input.Field] = item.Row
		if !IsValidFieldType(item.Input.Type) {
			return fmt.Errorf("第 %d 行字段类型不在白名单内：%s", item.Row, item.Input.Type)
		}
		if item.Input.Label == "" {
			return fmt.Errorf("第 %d 行字段名称不能为空", item.Row)
		}
		if err := validateValidationRules(item.Input.ValidateJSON); err != nil {
			return fmt.Errorf("第 %d 行字段校验失败：%w", item.Row, err)
		}
		candidates = append(candidates, previewFieldCandidate(item.Input, item.Row))
	}
	for _, issue := range collectPhysicalFieldIssues(0, candidates) {
		return fmt.Errorf("第 %d 行：%s", -issue.FieldID, issue.Message)
	}
	return nil
}

func resolveDefinitionTargets(tx *gorm.DB, plan *definitionImportPlan) (map[string]int64, error) {
	names := make([]string, 0)
	seen := make(map[string]struct{})
	for _, item := range plan.Fields {
		if item.TargetAPIName == "" {
			continue
		}
		if item.TargetAPIName == plan.EntityAPIName {
			return nil, fmt.Errorf("第 %d 行不能关联当前正在导入的实体", item.Row)
		}
		if _, exists := seen[item.TargetAPIName]; exists {
			continue
		}
		seen[item.TargetAPIName] = struct{}{}
		names = append(names, item.TargetAPIName)
	}
	result := make(map[string]int64, len(names))
	if len(names) == 0 {
		return result, nil
	}
	var entities []model.Entity
	if err := tx.Select("id", "api_name").Where("api_name IN ?", names).Find(&entities).Error; err != nil {
		return nil, err
	}
	for _, target := range entities {
		result[target.APIName] = target.ID
	}
	for _, item := range plan.Fields {
		if item.TargetAPIName == "" {
			continue
		}
		if _, ok := result[item.TargetAPIName]; !ok {
			return nil, fmt.Errorf("第 %d 行关联实体不存在：%s", item.Row, item.TargetAPIName)
		}
	}
	return result, nil
}

func normalizeDefinitionAPIName(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var builder strings.Builder
	lastUnderscore := false
	for _, r := range raw {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if valid {
			builder.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore && builder.Len() > 0 {
			builder.WriteByte('_')
			lastUnderscore = true
		}
	}
	value := strings.Trim(builder.String(), "_")
	if value == "" {
		return ""
	}
	if value[0] < 'a' || value[0] > 'z' {
		value = "f_" + value
	}
	if len(value) > 64 {
		value = strings.TrimRight(value[:64], "_")
	}
	return value
}
