package system

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"modelorg-api/internal/model"

	"github.com/xuri/excelize/v2"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	// MaxUserImportFileSize 用户导入文件大小上限（20MB）。
	MaxUserImportFileSize int64 = 20 << 20

	userImportTemplateFilename  = "用户导入模板.xlsx"
	userImportContentType       = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	userImportDataSheetName     = "用户导入"
	userImportGuideSheetName    = "说明"
	userImportHeaderUsername    = "用户名*"
	userImportHeaderNickname    = "昵称*"
	userImportHeaderDept        = "部门"
	userImportHeaderRoleCodes   = "角色编码"
	userImportMaxNameRuneLength = 64
)

var (
	// ErrImportPasswordRequired 导入用户时未填写默认密码。
	ErrImportPasswordRequired = errors.New("默认密码不能为空")
	// ErrUnsupportedImportFile 导入文件格式不支持。
	ErrUnsupportedImportFile = errors.New("不支持的导入文件格式，仅支持 xlsx/xls/csv")
	// ErrEmptyImportFile 导入文件为空或缺少表头。
	ErrEmptyImportFile = errors.New("导入文件为空")
	// ErrImportFileTooLarge 导入文件超过大小上限。
	ErrImportFileTooLarge = errors.New("导入文件不能超过 20MB")
	// ErrImportHeaderInvalid 导入文件表头不合法。
	ErrImportHeaderInvalid = errors.New("导入文件表头不合法")
	// ErrInvalidImportFile 导入文件解析失败。
	ErrInvalidImportFile = errors.New("导入文件解析失败")
)

// UserImportFile 用户导入模板文件流。
type UserImportFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

// UserImportFailed 用户导入失败行。
type UserImportFailed struct {
	Row   int    `json:"row"`
	Error string `json:"error"`
}

// UserImportResult 用户导入结果汇总。
type UserImportResult struct {
	Total   int                `json:"total"`
	Success int                `json:"success"`
	Failed  []UserImportFailed `json:"failed"`
	UserIDs []int64            `json:"user_ids"`
}

// ImportUsersInput 用户批量导入入参。
type ImportUsersInput struct {
	Filename        string
	DefaultPassword string
	Reader          io.Reader
}

type userImportColumns struct {
	Username int
	Nickname int
	Dept     int
	RoleCode int
}

type userImportRow struct {
	Row   int
	Cells []string
}

type userImportRecord struct {
	Username  string
	Nickname  string
	DeptName  string
	RoleCodes []string
}

// BuildUserImportTemplate 生成用户导入模板（仅超管；xlsx 文件流）。
func BuildUserImportTemplate(actor Actor) (*UserImportFile, error) {
	if err := requireSuper(actor); err != nil {
		return nil, err
	}
	data, err := buildUserImportTemplateWorkbook()
	if err != nil {
		return nil, err
	}
	return &UserImportFile{
		Filename:    userImportTemplateFilename,
		ContentType: userImportContentType,
		Data:        data,
	}, nil
}

func buildUserImportTemplateWorkbook() ([]byte, error) {
	file := excelize.NewFile()
	defer file.Close()
	if err := file.SetSheetName("Sheet1", userImportDataSheetName); err != nil {
		return nil, err
	}
	headers := []string{
		userImportHeaderUsername,
		userImportHeaderNickname,
		userImportHeaderDept,
		userImportHeaderRoleCodes,
	}
	for idx, header := range headers {
		axis, err := excelize.CoordinatesToCellName(idx+1, 1)
		if err != nil {
			return nil, err
		}
		if err := file.SetCellStr(userImportDataSheetName, axis, header); err != nil {
			return nil, err
		}
	}
	widths := []float64{24, 20, 24, 36}
	for idx, width := range widths {
		col, err := excelize.ColumnNumberToName(idx + 1)
		if err != nil {
			return nil, err
		}
		if err := file.SetColWidth(userImportDataSheetName, col, col, width); err != nil {
			return nil, err
		}
	}

	if _, err := file.NewSheet(userImportGuideSheetName); err != nil {
		return nil, err
	}
	guideLines := []string{
		"填表说明",
		"1. 用户名（必填）：系统内唯一，长度不超过 64 个字符。",
		"2. 昵称（必填）：长度不超过 64 个字符。",
		"3. 部门（可选）：填写系统中已有的部门名称，需精确匹配。",
		"4. 角色编码（可选）：填写系统中已有的角色编码，多个用英文逗号分隔。",
		"5. 默认密码由导入时填写（至少 6 位且不超过 72 字节），导入用户首次登录须修改密码。",
		"6. 请勿修改“用户导入”工作表第一行表头，数据从第 2 行开始填写。",
	}
	for idx, line := range guideLines {
		axis, err := excelize.CoordinatesToCellName(1, idx+1)
		if err != nil {
			return nil, err
		}
		if err := file.SetCellStr(userImportGuideSheetName, axis, line); err != nil {
			return nil, err
		}
	}
	if err := file.SetColWidth(userImportGuideSheetName, "A", "A", 100); err != nil {
		return nil, err
	}
	file.SetActiveSheet(0)
	buf, err := file.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func normalizeUserImportHeader(raw string) string {
	value := strings.TrimPrefix(raw, "\ufeff")
	value = strings.TrimSpace(value)
	value = strings.TrimRight(value, "*＊ \t")
	return strings.TrimSpace(value)
}

func parseUserImportHeader(headers []string) (userImportColumns, error) {
	cols := userImportColumns{Username: -1, Nickname: -1, Dept: -1, RoleCode: -1}
	seen := make(map[string]struct{}, 4)
	for idx, raw := range headers {
		header := normalizeUserImportHeader(raw)
		if header == "" {
			continue
		}
		key := strings.ToLower(header)
		field := ""
		switch key {
		case "用户名", "username", "账号":
			field = "username"
		case "昵称", "nickname", "姓名":
			field = "nickname"
		case "部门", "部门名称", "dept", "department":
			field = "dept"
		case "角色编码", "角色", "role", "role_code", "rolecode":
			field = "roleCode"
		default:
			continue
		}
		if _, dup := seen[field]; dup {
			return cols, fmt.Errorf("%w：表头“%s”重复", ErrImportHeaderInvalid, header)
		}
		seen[field] = struct{}{}
		switch field {
		case "username":
			cols.Username = idx
		case "nickname":
			cols.Nickname = idx
		case "dept":
			cols.Dept = idx
		case "roleCode":
			cols.RoleCode = idx
		}
	}
	missing := make([]string, 0, 2)
	if cols.Username < 0 {
		missing = append(missing, "用户名")
	}
	if cols.Nickname < 0 {
		missing = append(missing, "昵称")
	}
	if len(missing) > 0 {
		return cols, fmt.Errorf("%w：缺少必填列 %s", ErrImportHeaderInvalid, strings.Join(missing, "、"))
	}
	return cols, nil
}

func userImportCell(cells []string, idx int) string {
	if idx < 0 || idx >= len(cells) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(cells[idx], "\ufeff"))
}

func splitUserImportRoleCodes(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		code := strings.TrimSpace(part)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out
}

func buildUserImportRecord(cols userImportColumns, cells []string) (userImportRecord, error) {
	record := userImportRecord{
		Username:  userImportCell(cells, cols.Username),
		Nickname:  userImportCell(cells, cols.Nickname),
		DeptName:  userImportCell(cells, cols.Dept),
		RoleCodes: splitUserImportRoleCodes(userImportCell(cells, cols.RoleCode)),
	}
	if record.Username == "" {
		return record, errors.New("用户名不能为空")
	}
	if utf8.RuneCountInString(record.Username) > userImportMaxNameRuneLength {
		return record, fmt.Errorf("用户名长度不能超过 %d 个字符", userImportMaxNameRuneLength)
	}
	if record.Nickname == "" {
		return record, errors.New("昵称不能为空")
	}
	if utf8.RuneCountInString(record.Nickname) > userImportMaxNameRuneLength {
		return record, fmt.Errorf("昵称长度不能超过 %d 个字符", userImportMaxNameRuneLength)
	}
	if utf8.RuneCountInString(record.DeptName) > userImportMaxNameRuneLength {
		return record, fmt.Errorf("部门名称长度不能超过 %d 个字符", userImportMaxNameRuneLength)
	}
	return record, nil
}

func isBlankUserImportRow(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(strings.TrimPrefix(cell, "\ufeff")) != "" {
			return false
		}
	}
	return true
}

func detectUserImportFormat(filename string, data []byte) (string, error) {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename)))
	switch ext {
	case ".xlsx":
		return "xlsx", nil
	case ".xls":
		if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return "xlsx", nil
		}
		if !bytes.ContainsRune(data, 0) && utf8.Valid(data) {
			return "csv", nil
		}
		return "", fmt.Errorf("%w：旧版 .xls 二进制格式请另存为 .xlsx 或 .csv", ErrUnsupportedImportFile)
	case ".csv":
		return "csv", nil
	case "":
		if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return "xlsx", nil
		}
		return "csv", nil
	default:
		return "", fmt.Errorf("%w：%s", ErrUnsupportedImportFile, ext)
	}
}

func parseUserImportCSV(data []byte) ([]string, []userImportRow, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	headers, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, ErrEmptyImportFile
		}
		return nil, nil, fmt.Errorf("%w：解析 CSV 失败：%v", ErrInvalidImportFile, err)
	}
	rows := make([]userImportRow, 0)
	for {
		record, readErr := reader.Read()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, nil, fmt.Errorf("%w：解析 CSV 失败：%v", ErrInvalidImportFile, readErr)
		}
		if isBlankUserImportRow(record) {
			continue
		}
		rowNumber := len(rows) + 2
		if len(record) > 0 {
			if line, _ := reader.FieldPos(0); line > 0 {
				rowNumber = line
			}
		}
		rows = append(rows, userImportRow{Row: rowNumber, Cells: record})
	}
	return headers, rows, nil
}

func parseUserImportXLSX(data []byte) ([]string, []userImportRow, error) {
	file, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("%w：解析 xlsx 失败：%v", ErrInvalidImportFile, err)
	}
	defer file.Close()
	sheets := file.GetSheetList()
	if len(sheets) == 0 {
		return nil, nil, ErrEmptyImportFile
	}
	iter, err := file.Rows(sheets[0])
	if err != nil {
		return nil, nil, fmt.Errorf("%w：解析 xlsx 失败：%v", ErrInvalidImportFile, err)
	}
	defer iter.Close()
	var headers []string
	rows := make([]userImportRow, 0)
	rowNumber := 0
	for iter.Next() {
		rowNumber++
		cols, colsErr := iter.Columns()
		if colsErr != nil {
			return nil, nil, fmt.Errorf("%w：解析 xlsx 失败：%v", ErrInvalidImportFile, colsErr)
		}
		if headers == nil {
			headers = cols
			continue
		}
		if isBlankUserImportRow(cols) {
			continue
		}
		rows = append(rows, userImportRow{Row: rowNumber, Cells: cols})
	}
	return headers, rows, nil
}

func parseUserImportWorkbook(filename string, raw []byte) (userImportColumns, []userImportRow, error) {
	format, err := detectUserImportFormat(filename, raw)
	if err != nil {
		return userImportColumns{}, nil, err
	}
	var headers []string
	var rows []userImportRow
	switch format {
	case "xlsx":
		headers, rows, err = parseUserImportXLSX(raw)
	case "csv":
		headers, rows, err = parseUserImportCSV(raw)
	default:
		return userImportColumns{}, nil, ErrUnsupportedImportFile
	}
	if err != nil {
		return userImportColumns{}, nil, err
	}
	if len(headers) == 0 || isBlankUserImportRow(headers) {
		return userImportColumns{}, nil, ErrEmptyImportFile
	}
	cols, err := parseUserImportHeader(headers)
	if err != nil {
		return userImportColumns{}, nil, err
	}
	return cols, rows, nil
}

func loadUserImportLookups(db *gorm.DB) (map[string]int64, map[string]int64, error) {
	deptIDs := make(map[string]int64)
	var depts []model.Dept
	if err := db.Order("id asc").Find(&depts).Error; err != nil {
		return nil, nil, err
	}
	for _, dept := range depts {
		name := strings.TrimSpace(dept.Name)
		if name == "" {
			continue
		}
		if _, exists := deptIDs[name]; !exists {
			deptIDs[name] = dept.ID
		}
	}

	roleIDs := make(map[string]int64)
	var roles []model.Role
	if err := db.Order("id asc").Find(&roles).Error; err != nil {
		return nil, nil, err
	}
	for _, role := range roles {
		code := strings.TrimSpace(role.Code)
		if code == "" {
			continue
		}
		if _, exists := roleIDs[code]; !exists {
			roleIDs[code] = role.ID
		}
	}
	return deptIDs, roleIDs, nil
}

func createImportedUser(db *gorm.DB, actor Actor, record userImportRecord, deptID int64, roleIDs []int64, password string) (int64, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, err
	}
	var userID int64
	err = db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.User{}).Where("username = ?", record.Username).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrUsernameExists
		}
		if deptID > 0 {
			if err := ensureDeptExists(tx, deptID); err != nil {
				return err
			}
		}
		if len(roleIDs) > 0 {
			if err := ensureRolesExist(tx, roleIDs); err != nil {
				return err
			}
		}
		user := model.User{
			Username:           record.Username,
			Nickname:           record.Nickname,
			PasswordHash:       string(hash),
			DeptID:             deptID,
			Status:             statusEnabled,
			IsSuper:            false,
			MustChangePassword: true,
		}
		if err := tx.Create(&user).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrUsernameExists
			}
			return err
		}
		if len(roleIDs) > 0 {
			rows := make([]model.UserRole, 0, len(roleIDs))
			for _, roleID := range roleIDs {
				rows = append(rows, model.UserRole{UserID: user.ID, RoleID: roleID})
			}
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "username", user.Username); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "nickname", user.Nickname); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "status", strconv.Itoa(user.Status)); err != nil {
			return err
		}
		if deptID > 0 {
			if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "dept_id", strconv.FormatInt(deptID, 10)); err != nil {
				return err
			}
		}
		if len(roleIDs) > 0 {
			if err := auditAddTx(tx, model.User{}.TableName(), user.ID, actor.UID, "role_ids", formatIDs(roleIDs)); err != nil {
				return err
			}
		}
		userID = user.ID
		return nil
	})
	if err != nil {
		return 0, err
	}
	return userID, nil
}

// ImportUsers 解析并批量导入用户（仅超管；逐行独立事务，失败行汇总不中断）。
func ImportUsers(db *gorm.DB, actor Actor, in ImportUsersInput) (*UserImportResult, error) {
	if err := requireSuper(actor); err != nil {
		return nil, err
	}
	if in.DefaultPassword == "" {
		return nil, ErrImportPasswordRequired
	}
	if err := validatePassword(in.DefaultPassword); err != nil {
		return nil, err
	}
	if in.Reader == nil {
		return nil, ErrEmptyImportFile
	}
	raw, err := io.ReadAll(io.LimitReader(in.Reader, MaxUserImportFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > MaxUserImportFileSize {
		return nil, ErrImportFileTooLarge
	}
	if len(raw) == 0 {
		return nil, ErrEmptyImportFile
	}
	cols, rows, err := parseUserImportWorkbook(in.Filename, raw)
	if err != nil {
		return nil, err
	}
	result := &UserImportResult{
		Total:   len(rows),
		Success: 0,
		Failed:  make([]UserImportFailed, 0),
		UserIDs: make([]int64, 0),
	}
	if len(rows) == 0 {
		return result, nil
	}
	if db == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	deptIDs, roleIDsByCode, err := loadUserImportLookups(db)
	if err != nil {
		return nil, err
	}
	seenUsernames := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		record, recordErr := buildUserImportRecord(cols, row.Cells)
		if recordErr != nil {
			result.Failed = append(result.Failed, UserImportFailed{Row: row.Row, Error: recordErr.Error()})
			continue
		}
		if _, dup := seenUsernames[record.Username]; dup {
			result.Failed = append(result.Failed, UserImportFailed{Row: row.Row, Error: "文件内用户名重复"})
			continue
		}
		seenUsernames[record.Username] = struct{}{}

		deptID := int64(0)
		if record.DeptName != "" {
			id, ok := deptIDs[record.DeptName]
			if !ok {
				result.Failed = append(result.Failed, UserImportFailed{
					Row:   row.Row,
					Error: "部门不存在：" + record.DeptName,
				})
				continue
			}
			deptID = id
		}

		userRoleIDs := make([]int64, 0, len(record.RoleCodes))
		missingCode := ""
		for _, code := range record.RoleCodes {
			id, ok := roleIDsByCode[code]
			if !ok {
				missingCode = code
				break
			}
			userRoleIDs = append(userRoleIDs, id)
		}
		if missingCode != "" {
			result.Failed = append(result.Failed, UserImportFailed{
				Row:   row.Row,
				Error: "角色编码不存在：" + missingCode,
			})
			continue
		}
		userRoleIDs = normalizeIDs(userRoleIDs)

		userID, createErr := createImportedUser(db, actor, record, deptID, userRoleIDs, in.DefaultPassword)
		if createErr != nil {
			result.Failed = append(result.Failed, UserImportFailed{Row: row.Row, Error: createErr.Error()})
			continue
		}
		result.Success++
		result.UserIDs = append(result.UserIDs, userID)
	}
	return result, nil
}
