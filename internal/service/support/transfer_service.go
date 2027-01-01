package support

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/decimal"
	"modelorg-api/internal/service/entity"

	"github.com/xuri/excelize/v2"
	"gorm.io/gorm"
)

// MaxImportFileSize 导入文件大小上限（50MB）。
const MaxImportFileSize int64 = 50 << 20

const (
	transferSheetName = "数据"
	xlsxContentType   = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

// TransferFile 导出/模板文件流。
type TransferFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

// ImportFailed 导入失败行。
type ImportFailed struct {
	Row   int    `json:"row"`
	Error string `json:"error"`
}

// ImportResult 导入结果汇总。
type ImportResult struct {
	Total     int            `json:"total"`
	Success   int            `json:"success"`
	Failed    []ImportFailed `json:"failed"`
	RecordIDs []int64        `json:"record_ids"`
	RetryCSV  string         `json:"retry_csv,omitempty"`
}

type exportColumn struct {
	Header string
	Kind   string // title | field | creator | create_time | update_time
	Field  *model.EntityField
}

type importColumn struct {
	Index int
	Kind  string // title | field
	Field *model.EntityField
}

type importPlan struct {
	Columns []importColumn
	Fields  []model.EntityField
}

type importRow struct {
	Row   int
	Cells []string
}

var ignoredSystemHeaders = map[string]struct{}{
	"创建人":         {},
	"创建时间":        {},
	"更新时间":        {},
	"id":          {},
	"owner":       {},
	"owner_dept":  {},
	"status":      {},
	"is_deleted":  {},
	"master_id":   {},
	"create_uid":  {},
	"update_uid":  {},
	"create_time": {},
	"update_time": {},
}

// ExportEntity 导出实体记录为 xlsx 文件流（走 can_view）。
func ExportEntity(db *gorm.DB, entityID, uid, deptID int64, isSuper bool, keyword string, filters map[string]any, sortBy string) (*TransferFile, error) {
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if err := entity.CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(db, detail.Entity, detail.Fields, uid, isSuper, "can_view")
	if err != nil {
		return nil, err
	}
	rows, err := collectExportRows(db, detail, uid, deptID, isSuper, keyword, filters, sortBy)
	if err != nil {
		return nil, err
	}
	creatorNames, err := resolveCreatorNames(db, rows)
	if err != nil {
		return nil, err
	}
	columns := buildExportColumns(policy.ReadableFields(detail.Fields))
	if titleField, ok := fieldByName(detail.Fields, detail.Entity.TitleField); ok && !policy.CanRead(titleField.Field) {
		visible := columns[:0]
		for _, column := range columns {
			if column.Kind != "title" {
				visible = append(visible, column)
			}
		}
		columns = visible
	}
	data, err := buildExportWorkbook(columns, rows, creatorNames, false)
	if err != nil {
		return nil, err
	}
	filename := fmt.Sprintf("%s_%s.xlsx", sanitizeFileName(detail.Entity.Name), time.Now().Format("20060102150405"))
	return &TransferFile{Filename: filename, ContentType: xlsxContentType, Data: data}, nil
}

// ExportImportTemplate 生成实体导入模板（xlsx，必填字段表头加 *）。
func ExportImportTemplate(db *gorm.DB, entityID, uid int64, isSuper bool) (*TransferFile, error) {
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if err := entity.CanAccessEntity(db, detail.Entity, uid, isSuper, "can_create"); err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(db, detail.Entity, detail.Fields, uid, isSuper, "can_create")
	if err != nil {
		return nil, err
	}
	writable := make([]model.EntityField, 0, len(detail.Fields))
	for _, field := range detail.Fields {
		if policy.CanWrite(field.Field) && !entity.IsComputedField(field) && field.Type != "signature" {
			writable = append(writable, field)
		}
	}
	columns := buildExportColumns(writable)
	if titleField, ok := fieldByName(detail.Fields, detail.Entity.TitleField); ok && !policy.CanWrite(titleField.Field) {
		visible := columns[:0]
		for _, column := range columns {
			if column.Kind != "title" {
				visible = append(visible, column)
			}
		}
		columns = visible
	}
	data, err := buildExportWorkbook(columns, nil, nil, true)
	if err != nil {
		return nil, err
	}
	filename := sanitizeFileName(detail.Entity.Name) + "_导入模板.xlsx"
	return &TransferFile{Filename: filename, ContentType: xlsxContentType, Data: data}, nil
}

// ImportEntity 解析 xlsx/csv 并逐行调用 entity.CreateRecord 导入（失败行汇总不中断）。
func ImportEntity(db *gorm.DB, entityID, uid, deptID int64, isSuper bool, filename string, r io.Reader) (*ImportResult, error) {
	if r == nil {
		return nil, ErrEmptyImportFile
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxImportFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > MaxImportFileSize {
		return nil, ErrImportFileTooLarge
	}
	if len(raw) == 0 {
		return nil, ErrEmptyImportFile
	}
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if err := entity.CanAccessEntity(db, detail.Entity, uid, isSuper, "can_create"); err != nil {
		return nil, err
	}
	if detail.Entity.Status == model.EntityStatusDraft {
		return nil, entity.ErrEntityNotPublished
	}
	headers, rows, err := parseImportData(filename, raw)
	if err != nil {
		return nil, err
	}
	plan, err := buildImportPlan(headers, detail.Fields)
	if err != nil {
		return nil, err
	}
	result := &ImportResult{Failed: make([]ImportFailed, 0), RecordIDs: make([]int64, 0)}
	failedRows := [][]string{headers}
	for _, row := range rows {
		dataMap, hasValue, parseErr := parseImportRow(plan, row.Cells, uid, deptID)
		if !hasValue && parseErr == nil {
			continue
		}
		result.Total++
		if parseErr != nil {
			result.Failed = append(result.Failed, ImportFailed{Row: row.Row, Error: parseErr.Error()})
			failedRows = append(failedRows, row.Cells)
			continue
		}
		id, createErr := entity.CreateRecord(db, detail.Entity, detail.Fields, uid, deptID, isSuper, dataMap)
		if createErr != nil {
			result.Failed = append(result.Failed, ImportFailed{Row: row.Row, Error: createErr.Error()})
			failedRows = append(failedRows, row.Cells)
			continue
		}
		result.Success++
		result.RecordIDs = append(result.RecordIDs, id)
	}
	if len(result.Failed) > 0 {
		var buffer bytes.Buffer
		writer := csv.NewWriter(&buffer)
		if err := writer.WriteAll(failedRows); err != nil {
			return nil, err
		}
		result.RetryCSV = buffer.String()
	}
	return result, nil
}

func collectExportRows(db *gorm.DB, detail *entity.EntityDetail, uid, deptID int64, isSuper bool,
	keyword string, filters map[string]any, sortBy string) ([]map[string]any, error) {
	const pageSize = 200
	all := make([]map[string]any, 0)
	for page := 1; ; page++ {
		res, err := entity.ListRecords(db, detail.Entity, detail.Fields, detail.Relations,
			uid, deptID, isSuper, page, pageSize, keyword, filters, sortBy)
		if err != nil {
			return nil, err
		}
		all = append(all, res.List...)
		if len(res.List) == 0 || len(all) >= int(res.Total) {
			break
		}
	}
	return all, nil
}

func resolveCreatorNames(db *gorm.DB, rows []map[string]any) (map[int64]string, error) {
	names := make(map[int64]string)
	ids := make([]int64, 0)
	for _, row := range rows {
		if uid, ok := toInt64Loose(row["create_uid"]); ok && uid > 0 {
			ids = append(ids, uid)
		}
	}
	ids = uniquePositiveIDs(ids)
	if len(ids) == 0 {
		return names, nil
	}
	var users []model.User
	if err := db.Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		name := strings.TrimSpace(u.Nickname)
		if name == "" {
			name = strings.TrimSpace(u.Username)
		}
		names[u.ID] = name
	}
	return names, nil
}

func buildExportColumns(fields []model.EntityField) []exportColumn {
	cols := make([]exportColumn, 0, len(fields)+4)
	cols = append(cols, exportColumn{Header: "标题", Kind: "title"})
	enabled := enabledFieldsSorted(fields)
	for i := range enabled {
		f := enabled[i]
		header := strings.TrimSpace(f.Label)
		if header == "" {
			header = f.Field
		}
		fieldCopy := f
		cols = append(cols, exportColumn{Header: header, Kind: "field", Field: &fieldCopy})
	}
	cols = append(cols,
		exportColumn{Header: "创建人", Kind: "creator"},
		exportColumn{Header: "创建时间", Kind: "create_time"},
		exportColumn{Header: "更新时间", Kind: "update_time"},
	)
	return cols
}

func enabledFieldsSorted(fields []model.EntityField) []model.EntityField {
	out := make([]model.EntityField, 0, len(fields))
	for _, f := range fields {
		if f.Status == model.FieldStatusEnabled {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func fieldByName(fields []model.EntityField, name string) (model.EntityField, bool) {
	for _, field := range fields {
		if field.Field == name {
			return field, true
		}
	}
	return model.EntityField{}, false
}

func buildExportWorkbook(columns []exportColumn, rows []map[string]any, creatorNames map[int64]string, requiredStars bool) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetName("Sheet1", transferSheetName); err != nil {
		return nil, err
	}
	for ci := range columns {
		header := columns[ci].Header
		if requiredStars && columns[ci].Kind == "field" && isRequiredField(columns[ci].Field) {
			header += "*"
		}
		axis, err := excelize.CoordinatesToCellName(ci+1, 1)
		if err != nil {
			return nil, err
		}
		if err := f.SetCellStr(transferSheetName, axis, header); err != nil {
			return nil, err
		}
	}
	for ri, row := range rows {
		for ci := range columns {
			axis, err := excelize.CoordinatesToCellName(ci+1, ri+2)
			if err != nil {
				return nil, err
			}
			if err := f.SetCellStr(transferSheetName, axis, exportCellText(columns[ci], row, creatorNames)); err != nil {
				return nil, err
			}
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func exportCellText(col exportColumn, row map[string]any, creatorNames map[int64]string) string {
	switch col.Kind {
	case "title":
		return cellString(row["title"])
	case "field":
		if col.Field == nil {
			return ""
		}
		value := row[col.Field.Field]
		if value == nil && col.Field.Type == "lookup" {
			value = row[col.Field.Field+"_id"]
		}
		return formatExportCell(*col.Field, value)
	case "creator":
		uid, ok := toInt64Loose(row["create_uid"])
		if !ok || uid <= 0 {
			return ""
		}
		if name := creatorNames[uid]; name != "" {
			return name
		}
		return strconv.FormatInt(uid, 10)
	case "create_time":
		return formatExportTime(row["create_time"])
	case "update_time":
		return formatExportTime(row["update_time"])
	default:
		return ""
	}
}

func formatExportCell(f model.EntityField, v any) string {
	if v == nil {
		return ""
	}
	if formatted, ok := entity.FormatTemporalValue(f, v); ok {
		return formatted
	}
	switch f.Type {
	case "masterDetail":
		return ""
	case "signature":
		return "已签署"
	case "switch":
		if toBoolLoose(v) {
			return "是"
		}
		return "否"
	case "number":
		return formatNumberCell(v)
	case "checkbox", "attachment":
		return joinCellList(v)
	case "member", "department":
		if isMultipleField(f) {
			return joinCellList(v)
		}
		return formatIDCell(v)
	case "region":
		if isMultipleField(f) {
			return joinCellList(v)
		}
		return cellString(v)
	case "lookup":
		return formatIDCell(v)
	case "location":
		return formatLocationExport(v)
	case "date":
		return formatDateExport(v)
	case "datetime":
		return formatDatetimeExport(v)
	case "time":
		return formatTimeExport(v)
	default:
		return cellString(v)
	}
}

func formatNumberCell(v any) string {
	if text, ok := decimal.Normalize(v); ok {
		return text
	}
	return cellString(v)
}

func joinCellList(v any) string {
	switch x := v.(type) {
	case []string:
		return strings.Join(x, ",")
	case []int64:
		parts := make([]string, 0, len(x))
		for _, id := range x {
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		return strings.Join(parts, ",")
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			parts = append(parts, cellString(item))
		}
		return strings.Join(parts, ",")
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return cellString(v)
	}
}

func formatIDCell(v any) string {
	id, ok := toInt64Loose(v)
	if !ok || id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func formatLocationExport(v any) string {
	if raw, ok := v.(string); ok {
		return raw
	}
	if raw, ok := v.([]byte); ok {
		return string(raw)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return cellString(v)
	}
	lng, okLng := decimal.Normalize(m["lng"])
	lat, okLat := decimal.Normalize(m["lat"])
	if !okLng || !okLat {
		return ""
	}
	return lng + "," + lat
}

func formatDateExport(v any) string {
	if t, ok := v.(time.Time); ok {
		return t.Format("2006-01-02")
	}
	s := cellString(v)
	if t, ok := parseFlexibleDateTime(strings.TrimSpace(s)); ok {
		return t.Format("2006-01-02")
	}
	return s
}

func formatDatetimeExport(v any) string {
	if t, ok := v.(time.Time); ok {
		return t.Format("2006-01-02 15:04:05")
	}
	s := strings.TrimSpace(cellString(v))
	if t, ok := parseFlexibleDateTime(s); ok {
		return t.Format("2006-01-02 15:04:05")
	}
	return s
}

func formatTimeExport(v any) string {
	if t, ok := v.(time.Time); ok {
		return t.Format("15:04:05")
	}
	return strings.TrimSpace(cellString(v))
}

func formatExportTime(v any) string {
	return formatDatetimeExport(v)
}

func cellString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}

func toBoolLoose(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, ok := parseSwitchCell(x)
		return ok && b
	case []byte:
		b, ok := parseSwitchCell(string(x))
		return ok && b
	default:
		if number, ok := decimal.Parse(v); ok {
			return number.Sign() != 0
		}
		return false
	}
}

func toInt64Loose(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	case []byte:
		n, err := strconv.ParseInt(strings.TrimSpace(string(x)), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func isRequiredField(f *model.EntityField) bool {
	if f == nil || f.ValidateJSON == nil {
		return false
	}
	b, _ := f.ValidateJSON["required"].(bool)
	return b
}

func isMultipleField(f model.EntityField) bool {
	if f.PropsJSON == nil {
		return false
	}
	b, _ := f.PropsJSON["multiple"].(bool)
	return b
}

func fieldLabel(f model.EntityField) string {
	if label := strings.TrimSpace(f.Label); label != "" {
		return label
	}
	return f.Field
}

func sanitizeFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "data"
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('_')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "data"
	}
	return out
}

// buildImportPlan 按表头 label 或 field 匹配启用字段（忽略结尾 *）。
func buildImportPlan(headers []string, fields []model.EntityField) (*importPlan, error) {
	allEnabled := enabledFieldsSorted(fields)
	enabled := make([]model.EntityField, 0, len(allEnabled))
	for _, field := range allEnabled {
		if !entity.IsComputedField(field) && field.Type != "signature" {
			enabled = append(enabled, field)
		}
	}
	byField := make(map[string]int, len(enabled))
	byFieldLower := make(map[string]int, len(enabled))
	byLabel := make(map[string]int, len(enabled))
	for i := range enabled {
		byField[enabled[i].Field] = i
		byFieldLower[strings.ToLower(enabled[i].Field)] = i
		label := strings.TrimSpace(enabled[i].Label)
		if label != "" {
			if _, exists := byLabel[label]; !exists {
				byLabel[label] = i
			}
		}
	}

	plan := &importPlan{Fields: enabled, Columns: make([]importColumn, 0, len(headers))}
	seenFields := make(map[int]bool)
	seenTitle := false
	for idx, raw := range headers {
		clean := cleanHeader(raw)
		if clean == "" {
			continue
		}
		fieldIdx := -1
		switch {
		case hasKey(byField, clean):
			fieldIdx = byField[clean]
		case hasKey(byLabel, clean):
			fieldIdx = byLabel[clean]
		case hasKey(byFieldLower, strings.ToLower(clean)):
			fieldIdx = byFieldLower[strings.ToLower(clean)]
		}
		if fieldIdx >= 0 {
			if seenFields[fieldIdx] {
				if (strings.EqualFold(clean, "title") || clean == "标题") && !seenTitle {
					seenTitle = true
					plan.Columns = append(plan.Columns, importColumn{Index: idx, Kind: "title"})
					continue
				}
				return nil, fmt.Errorf("表头重复：%s", clean)
			}
			seenFields[fieldIdx] = true
			fieldCopy := enabled[fieldIdx]
			plan.Columns = append(plan.Columns, importColumn{Index: idx, Kind: "field", Field: &fieldCopy})
			continue
		}
		if strings.EqualFold(clean, "title") || clean == "标题" {
			if seenTitle {
				return nil, fmt.Errorf("表头重复：%s", clean)
			}
			seenTitle = true
			plan.Columns = append(plan.Columns, importColumn{Index: idx, Kind: "title"})
			continue
		}
		if _, ignored := ignoredSystemHeaders[strings.ToLower(clean)]; ignored {
			continue
		}
	}
	if len(plan.Columns) == 0 {
		return nil, ErrNoMatchedHeader
	}
	return plan, nil
}

func hasKey(m map[string]int, key string) bool {
	_, ok := m[key]
	return ok
}

func cleanHeader(raw string) string {
	s := strings.TrimPrefix(raw, "\ufeff")
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "*＊")
	return strings.TrimSpace(s)
}

func parseImportData(filename string, data []byte) ([]string, []importRow, error) {
	format, err := detectImportFormat(filename, data)
	if err != nil {
		return nil, nil, err
	}
	var headers []string
	var rows []importRow
	switch format {
	case "xlsx":
		headers, rows, err = parseXLSXData(data)
	case "csv":
		headers, rows, err = parseCSVData(data)
	default:
		return nil, nil, ErrUnsupportedFormat
	}
	if err != nil {
		return nil, nil, err
	}
	if len(headers) == 0 || allEmptyCells(headers) {
		return nil, nil, ErrEmptyImportFile
	}
	return headers, rows, nil
}

func detectImportFormat(filename string, data []byte) (string, error) {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename)))
	switch ext {
	case ".xlsx":
		return "xlsx", nil
	case ".csv":
		return "csv", nil
	case "":
		if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return "xlsx", nil
		}
		return "csv", nil
	default:
		return "", fmt.Errorf("%w：%s", ErrUnsupportedFormat, ext)
	}
}

func parseCSVData(data []byte) ([]string, []importRow, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	headers, err := r.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, ErrEmptyImportFile
		}
		return nil, nil, fmt.Errorf("解析 CSV 失败：%w", err)
	}
	rows := make([]importRow, 0)
	for {
		rec, readErr := r.Read()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, nil, fmt.Errorf("解析 CSV 失败：%w", readErr)
		}
		if allEmptyCells(rec) {
			continue
		}
		line := len(rows) + 2
		if len(rec) > 0 {
			if l, _ := r.FieldPos(0); l > 0 {
				line = l
			}
		}
		rows = append(rows, importRow{Row: line, Cells: rec})
	}
	return headers, rows, nil
}

func parseXLSXData(data []byte) ([]string, []importRow, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("解析 xlsx 失败：%w", err)
	}
	defer f.Close()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, nil, ErrEmptyImportFile
	}
	iter, err := f.Rows(sheets[0])
	if err != nil {
		return nil, nil, fmt.Errorf("解析 xlsx 失败：%w", err)
	}
	defer iter.Close()
	var headers []string
	rows := make([]importRow, 0)
	rowNum := 0
	for iter.Next() {
		rowNum++
		cols, colsErr := iter.Columns()
		if colsErr != nil {
			return nil, nil, fmt.Errorf("解析 xlsx 失败：%w", colsErr)
		}
		if headers == nil {
			headers = cols
			continue
		}
		if allEmptyCells(cols) {
			continue
		}
		rows = append(rows, importRow{Row: rowNum, Cells: cols})
	}
	return headers, rows, nil
}

func allEmptyCells(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func parseImportRow(plan *importPlan, cells []string, uid, deptID int64) (map[string]any, bool, error) {
	data := make(map[string]any)
	for _, col := range plan.Columns {
		var cell string
		if col.Index >= 0 && col.Index < len(cells) {
			cell = strings.TrimSpace(cells[col.Index])
		}
		if cell == "" {
			continue
		}
		switch col.Kind {
		case "title":
			data["title"] = cell
		case "field":
			if col.Field == nil {
				continue
			}
			f := *col.Field
			if f.Type == "masterDetail" || f.Type == "serial" || entity.IsComputedField(f) {
				continue
			}
			val, err := convertImportCell(f, cell)
			if err != nil {
				return nil, true, fmt.Errorf("%s：%w", fieldLabel(f), err)
			}
			if val != nil {
				data[f.Field] = val
			}
		}
	}
	if len(data) == 0 {
		return data, false, nil
	}
	for i := range plan.Fields {
		f := &plan.Fields[i]
		if !isRequiredField(f) || f.Type == "masterDetail" || f.Type == "serial" ||
			entity.IsComputedField(*f) {
			continue
		}
		if v, ok := data[f.Field]; ok && !isEmptyImportValue(v) {
			continue
		}
		if def := entity.ComputeDefault(f, uid, deptID); def != nil && !isEmptyImportValue(def) {
			continue
		}
		return data, true, fmt.Errorf("必填字段不能为空：%s", fieldLabel(*f))
	}
	return data, true, nil
}

func convertImportCell(f model.EntityField, raw string) (any, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	switch f.Type {
	case "number":
		number, err := formula.NormalizeNumber(s)
		if err != nil {
			return nil, fmt.Errorf("数字格式不正确：%s", s)
		}
		return number, nil
	case "switch":
		b, ok := parseSwitchCell(s)
		if !ok {
			return nil, fmt.Errorf("开关值不正确（支持 是/否、true/false、1/0）：%s", s)
		}
		return b, nil
	case "checkbox":
		return splitStringList(s), nil
	case "member", "department":
		if isMultipleField(f) {
			ids, err := parseInt64List(s)
			if err != nil {
				return nil, fmt.Errorf("用户/部门 ID 列表格式不正确：%s", s)
			}
			return ids, nil
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id < 0 {
			return nil, fmt.Errorf("用户/部门 ID 格式不正确：%s", s)
		}
		return id, nil
	case "region":
		if isMultipleField(f) {
			return splitStringList(s), nil
		}
		return s, nil
	case "attachment":
		ids, err := parseInt64List(s)
		if err != nil {
			return nil, fmt.Errorf("附件 ID 列表格式不正确：%s", s)
		}
		return ids, nil
	case "lookup":
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id < 0 {
			return nil, fmt.Errorf("关联记录 ID 格式不正确：%s", s)
		}
		return id, nil
	case "location":
		return parseLocationCell(s)
	case "datetimerange":
		if f.PropsJSON["designer_component"] == "datetimerange" {
			parts := strings.Split(s, " ~ ")
			if len(parts) != 2 {
				return nil, fmt.Errorf("日期时间范围格式应为开始 ~ 结束")
			}
			return entity.NormalizeTemporalValue(f, parts)
		}
		return s, nil
	case "date":
		if f.PropsJSON["designer_component"] == "date" {
			return entity.NormalizeTemporalValue(f, s)
		}
		t, ok := parseFlexibleDateTime(s)
		if !ok {
			return nil, fmt.Errorf("日期格式不正确：%s", s)
		}
		return t.Format("2006-01-02"), nil
	case "datetime":
		if f.PropsJSON["designer_component"] == "datetime" {
			return entity.NormalizeTemporalValue(f, s)
		}
		return parseDatetimeCell(s)
	case "time":
		t, ok := parseTimeOfDay(s)
		if !ok {
			return nil, fmt.Errorf("时间格式不正确：%s", s)
		}
		return t.Format("15:04:05"), nil
	case "masterDetail", "serial":
		return nil, nil
	default:
		return s, nil
	}
}

func parseSwitchCell(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "y", "on", "是", "开启":
		return true, true
	case "false", "0", "no", "n", "off", "否", "关闭":
		return false, true
	default:
		return false, false
	}
}

func splitStringList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return trimNonEmpty(arr)
		}
		var anyArr []any
		if err := json.Unmarshal([]byte(s), &anyArr); err == nil {
			out := make([]string, 0, len(anyArr))
			for _, item := range anyArr {
				if v := strings.TrimSpace(cellString(item)); v != "" {
					out = append(out, v)
				}
			}
			return out
		}
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
	})
	return trimNonEmpty(parts)
}

func trimNonEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseInt64List(s string) ([]int64, error) {
	parts := splitStringList(s)
	ids := make([]int64, 0, len(parts))
	for _, p := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || id < 0 {
			return nil, fmt.Errorf("不是合法 ID：%s", p)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func parseLocationCell(s string) (any, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			lng, okLng := obj["lng"].(float64)
			lat, okLat := obj["lat"].(float64)
			if okLng && okLat {
				return map[string]any{"lng": lng, "lat": lat}, nil
			}
		}
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' })
	if len(parts) != 2 {
		return nil, fmt.Errorf("定位格式应为 lng,lat：%s", s)
	}
	lng, errLng := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lat, errLat := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if errLng != nil || errLat != nil {
		return nil, fmt.Errorf("定位经纬度不合法：%s", s)
	}
	return map[string]any{"lng": lng, "lat": lat}, nil
}

func parseDatetimeCell(s string) (any, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Format(time.RFC3339), nil
	}
	if t, ok := parseFlexibleDateTime(s); ok {
		return t.Format("2006-01-02 15:04:05"), nil
	}
	return nil, fmt.Errorf("日期时间格式不正确：%s", s)
}

func parseFlexibleDateTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range dateTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

var dateTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02T15:04:05",
	"2006/01/02 15:04:05",
	"2006/01/02 15:04",
	"2006-1-2 15:04:05",
	"2006/1/2 15:04:05",
	"2006-01-02",
	"2006/01/02",
	"2006.01.02",
	"2006-1-2",
	"2006/1/2",
	"2006.1.2",
	"2006年1月2日",
}

func parseTimeOfDay(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"15:04:05", "15:04", "15:04:05.000", "3:04:05 PM", "3:04 PM"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func isEmptyImportValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []string:
		return len(x) == 0
	case []int64:
		return len(x) == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}
