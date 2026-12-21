package entity

import (
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

var (
	ErrNoPermission       = errors.New("无权限操作该实体")
	ErrRecordNotFound     = errors.New("记录不存在")
	ErrRecordDeleted      = errors.New("记录已删除")
	ErrVersionConflict    = errors.New("记录已被他人修改，请刷新后重试")
	ErrUnknownField       = errors.New("字段不存在或已停用")
	ErrEntityNotPublished = errors.New("实体未发布，无法操作数据")
	ErrTitleTooLong       = errors.New("标题不能超过 255 个字符")
	ErrValidateFailed     = errors.New("校验不通过")
	ErrMasterDetailChild  = errors.New("masterDetail 不产生父表列")
)

// RecordPage 记录分页结果。
type RecordPage struct {
	Total int64            `json:"total"`
	List  []map[string]any `json:"list"`
}

// CanAccessEntity 校验实体角色权限（perm: can_view/can_create/can_edit/can_delete）。
func CanAccessEntity(db *gorm.DB, e *model.Entity, uid int64, isSuper bool, perm string) error {
	if isSuper {
		return nil
	}
	switch perm {
	case "can_view", "can_create", "can_edit", "can_delete":
	default:
		return fmt.Errorf("权限类型不合法：%s", perm)
	}
	var count int64
	if err := db.Model(&model.EntityAcl{}).Where("entity_id = ?", e.ID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return nil // 无 ACL 行 = 不限角色
	}
	roleIDs, err := UserRoleIDs(db, uid)
	if err != nil {
		return err
	}
	var granted int64
	if err := db.Model(&model.EntityAcl{}).
		Where("entity_id = ? AND role_id IN ? AND "+perm+" = true", e.ID, roleIDs).
		Count(&granted).Error; err != nil {
		return err
	}
	if granted == 0 {
		return ErrNoPermission
	}
	return nil
}

// UserRoleIDs 用户角色 ID 列表。
func UserRoleIDs(db *gorm.DB, uid int64) ([]int64, error) {
	var ids []int64
	if err := db.Table("ya_user_role").Where("user_id = ?", uid).Pluck("role_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// CreateRecord 新建实体记录（字段白名单 + 校验 + 默认值 + 流水号）。
func CreateRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, data map[string]any) (int64, error) {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_create"); err != nil {
		return 0, err
	}
	if err := rejectDraftData(e); err != nil {
		return 0, err
	}
	var recordID int64
	if err := db.Transaction(func(tx *gorm.DB) error {
		insert := make(map[string]any, len(fields)+6)
		for _, f := range fields {
			if f.Status != model.FieldStatusEnabled {
				continue
			}
			if f.Type == "masterDetail" {
				continue // 子表数据走从实体，父表不落列
			}
			v, has := data[f.Field]
			if !has || isEmpty(v) {
				if defaultValue := ComputeDefault(&f, uid, deptID); defaultValue != nil {
					v = defaultValue
				}
			}
			if f.Type == "serial" {
				seq, err := NextSerial(tx, e.ID, f.Field, f.PropsJSON)
				if err != nil {
					return err
				}
				v = seq
			}
			if err := validateFieldValue(&f, v); err != nil {
				return err
			}
			if isEmpty(v) {
				continue
			}
			cols, cErr := convertForInsert(&f, v)
			if cErr != nil {
				return cErr
			}
			for k, vv := range cols {
				insert[k] = vv
			}
		}
		insert["title"] = titleOf(data, fields, insert, e)
		insert["owner"] = uid
		insert["owner_dept"] = deptID
		insert["create_uid"] = uid
		insert["update_uid"] = uid
		id, err := rawInsertReturningID(tx, EntityTableName(e.APIName), insert)
		if err != nil {
			return err
		}
		recordID = id
		return audit.Record(tx, EntityTableName(e.APIName), recordID, model.LogEventAdd, "record", "", titleOf(data, fields, insert, e), uid)
	}); err != nil {
		return 0, err
	}
	return recordID, nil
}

// UpdateRecord 更新记录（单格 patch 或整行 patch；字段白名单 + 乐观锁 + 审计）。
func UpdateRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, recordID int64, patch map[string]any, expectTime any) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	return db.Transaction(func(tx *gorm.DB) error {
		var old map[string]any
		if err := recordScope(tx, e, uid, deptID, isSuper).Table(table).
			Where("id = ? AND is_deleted = 0", recordID).Scan(&old).Error; err != nil {
			return err
		}
		if old == nil {
			return ErrRecordNotFound
		}
		if expectTime != nil {
			expected, ok := parseTime(expectTime)
			if !ok {
				return errors.New("update_time 格式不正确")
			}
			cur, _ := parseTime(old["update_time"])
			if !expected.Equal(cur) {
				return ErrVersionConflict
			}
		}

		updates, err := buildRecordUpdates(fields, patch)
		if err != nil {
			return err
		}
		dbUpdates := make(map[string]any, len(updates)+2)
		for k, v := range updates {
			dbUpdates[k] = columnUpdateValue(v)
		}
		dbUpdates["update_uid"] = uid
		dbUpdates["update_time"] = time.Now()
		res := tx.Table(table).Where("id = ? AND is_deleted = 0", recordID).Updates(dbUpdates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 乐观锁场景：行已不存在或并发已改
			var count int64
			if err := tx.Table(table).Where("id = ?", recordID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrRecordNotFound
			}
			return ErrVersionConflict
		}
		// 字段级审计
		for k, vv := range updates {
			if err := audit.Record(tx, table, recordID, model.LogEventUpdate, k,
				fmt.Sprintf("%v", old[k]), fmt.Sprintf("%v", vv), uid); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetRecord 记录详情。
func GetRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, relations []model.EntityRelation, recordID, uid, deptID int64, isSuper bool) (map[string]any, error) {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_view"); err != nil {
		return nil, err
	}
	if err := rejectDraftData(e); err != nil {
		return nil, err
	}
	var row map[string]any
	if err := recordScope(db, e, uid, deptID, isSuper).Table(EntityTableName(e.APIName)).
		Where("id = ? AND is_deleted = 0", recordID).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrRecordNotFound
	}
	normalizeRowForFields(row, fields)
	if err := resolveLookupTitles(db, fields, relations, []map[string]any{row}); err != nil {
		return nil, err
	}
	return row, nil
}

// ListRecords 记录分页查询（记录级权限 + 关键字 + 简单筛选 + 排序）。
func ListRecords(db *gorm.DB, e *model.Entity, fields []model.EntityField, relations []model.EntityRelation,
	uid, deptID int64, isSuper bool, page, limit int, keyword string, filters map[string]any, sort string) (RecordPage, error) {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_view"); err != nil {
		return RecordPage{}, err
	}
	if err := rejectDraftData(e); err != nil {
		return RecordPage{}, err
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 20
	}
	table := EntityTableName(e.APIName)
	q := recordScope(db, e, uid, deptID, isSuper).Table(table).Where("is_deleted = 0")
	if keyword != "" {
		q = q.Where("title ILIKE ?", "%"+keyword+"%")
	}
	if err := applyFilters(q, fields, filters); err != nil {
		return RecordPage{}, err
	}
	if sort == "" {
		sort = "-update_time"
	}
	order := buildOrder(sort)

	result := RecordPage{List: make([]map[string]any, 0)}
	if err := q.Count(&result.Total).Error; err != nil {
		return result, err
	}
	if err := q.Order(order).Offset((page - 1) * limit).Limit(limit).Find(&result.List).Error; err != nil {
		return result, err
	}
	for _, row := range result.List {
		normalizeRowForFields(row, fields)
	}
	if err := resolveLookupTitles(db, fields, relations, result.List); err != nil {
		return result, err
	}
	return result, nil
}

// DeleteRecord 软删除记录。
func DeleteRecord(db *gorm.DB, e *model.Entity, uid, deptID int64, isSuper bool, recordID int64) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_delete"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	res := recordScope(db, e, uid, deptID, isSuper).Table(table).
		Where("id = ? AND is_deleted = 0", recordID).
		Updates(map[string]any{"is_deleted": 1, "update_uid": uid, "update_time": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrRecordNotFound
	}
	return audit.Record(db, table, recordID, model.LogEventDelete, "record", "", "1", uid)
}

// recordScope 记录级权限：private 仅 owner；dept 本人或本部门；all 不限。
func recordScope(db *gorm.DB, e *model.Entity, uid, deptID int64, isSuper bool) *gorm.DB {
	if isSuper {
		return db
	}
	switch e.AclMode {
	case model.AclModePrivate:
		return db.Where("owner = ?", uid)
	case model.AclModeDept:
		return db.Where("owner_dept = ?", deptID)
	default:
		return db
	}
}

func fieldIndex(fields []model.EntityField) map[string]model.EntityField {
	m := make(map[string]model.EntityField, len(fields))
	for _, f := range fields {
		m[f.Field] = f
	}
	return m
}

// buildRecordUpdates 字段白名单构建更新列；title 为系统列，允许显式更新（空值跳过，超长拒绝）。
func buildRecordUpdates(fields []model.EntityField, patch map[string]any) (map[string]any, error) {
	fieldByKey := fieldIndex(fields)
	updates := make(map[string]any, len(patch)+2)
	for key, v := range patch {
		if key == "title" {
			if isEmpty(v) {
				continue
			}
			s := toStr(v)
			if len([]rune(s)) > 255 {
				return nil, ErrTitleTooLong
			}
			updates["title"] = s
			continue
		}
		f, ok := fieldByKey[key]
		if !ok || f.Status != model.FieldStatusEnabled {
			return nil, fmt.Errorf("%w：%s", ErrUnknownField, key)
		}
		if f.IsSystem {
			continue
		}
		if err := validateFieldValue(&f, v); err != nil {
			return nil, err
		}
		if isEmpty(v) {
			cols, err := emptyColumnValues(&f)
			if err != nil {
				return nil, err
			}
			for k, vv := range cols {
				updates[k] = vv
			}
			continue
		}
		cols, err := convertForInsert(&f, v)
		if err != nil {
			return nil, err
		}
		for k, vv := range cols {
			updates[k] = vv
		}
	}
	return updates, nil
}

// columnUpdateValue 将 GORM Updates(map) 无法直接编码的 PG 数组转成显式数组字面量表达式。
func columnUpdateValue(v any) any {
	switch x := v.(type) {
	case []string:
		return gorm.Expr("?::text[]", pgArrayLiteral(x))
	case []int64:
		return gorm.Expr("?::bigint[]", pgArrayLiteralInt(x))
	default:
		return v
	}
}

// rejectDraftData 草稿实体无物理表，任何数据读写都会落到裸 SQL，统一先做业务校验。
// 下架实体的物理表保留，数据仍可读写，不在拦截范围。
func rejectDraftData(e *model.Entity) error {
	if e.Status == model.EntityStatusDraft {
		return ErrEntityNotPublished
	}
	return nil
}

func titleOf(data map[string]any, fields []model.EntityField, insert map[string]any, e *model.Entity) string {
	if e.TitleField != "" && e.TitleField != "title" {
		if v, ok := data[e.TitleField]; ok && !isEmpty(v) {
			return toStr(v)
		}
	}
	if v, ok := data["title"]; ok && !isEmpty(v) {
		return toStr(v)
	}
	// 自动标题：未配置标题字段时取第一个非空 input 字段值
	for _, f := range fields {
		if f.Status != model.FieldStatusEnabled || f.Type != "input" {
			continue
		}
		if v, ok := data[f.Field]; ok && !isEmpty(v) {
			return toStr(v)
		}
	}
	if v, ok := insert["title"]; ok && !isEmpty(v) {
		return toStr(v)
	}
	return ""
}

func rawInsertReturningID(tx *gorm.DB, table string, data map[string]any) (int64, error) {
	if len(data) == 0 {
		return 0, errors.New("无有效字段可写入")
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sortStrings(keys)
	cols := make([]string, 0, len(keys))
	vals := make([]any, 0, len(keys))
	placeholders := make([]string, 0, len(keys))
	for _, k := range keys {
		cols = append(cols, k)
		switch v := data[k].(type) {
		case []string:
			// GORM Raw 会把切片展开成 IN 语法，这里转 PG 数组字面量 + 显式类型
			vals = append(vals, pgArrayLiteral(v))
			placeholders = append(placeholders, "?::text[]")
		case []int64:
			vals = append(vals, pgArrayLiteralInt(v))
			placeholders = append(placeholders, "?::bigint[]")
		default:
			vals = append(vals, v)
			placeholders = append(placeholders, "?")
		}
	}
	sql := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING id",
		table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	var id int64
	if err := tx.Raw(sql, vals...).Scan(&id).Error; err != nil {
		return 0, err
	}
	return id, nil
}

// pgArrayLiteral 生成 PG 数组字面量（元素按需加引号转义）。
func pgArrayLiteral(items []string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, quoteArrayElem(it))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func pgArrayLiteralInt(items []int64) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, strconv.FormatInt(it, 10))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func quoteArrayElem(s string) string {
	if s == "" || strings.ContainsAny(s, `{},",\`) || strings.ContainsAny(s, " \t\n") {
		var b strings.Builder
		b.WriteByte('"')
		for _, r := range s {
			if r == '"' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
		return b.String()
	}
	return s
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func applyFilters(q *gorm.DB, fields []model.EntityField, filters map[string]any) error {
	if filters == nil {
		return nil
	}
	m := fieldIndex(fields)
	for key, v := range filters {
		if v == nil || v == "" {
			continue
		}
		var col string
		var f *model.EntityField
		if ff, ok := m[key]; ok {
			f = &ff
			if f.Status != model.FieldStatusEnabled {
				continue
			}
			if f.Type == "lookup" {
				col = f.Field + "_id"
			} else {
				col = f.Field
			}
		} else {
			// 系统列筛选（owner/status 等）
			col = strings.TrimSpace(key)
			if !isSafeColumn(col) {
				continue
			}
		}
		if rng, ok := v.(map[string]any); ok {
			if from, ok := rng["from"]; ok && !isEmpty(from) {
				q = q.Where(col+" >= ?", from)
			}
			if to, ok := rng["to"]; ok && !isEmpty(to) {
				q = q.Where(col+" <= ?", to)
			}
			continue
		}
		q = q.Where(col+" = ?", v)
	}
	return nil
}

// isSafeColumn 系统列白名单，防筛选注入。
func isSafeColumn(col string) bool {
	for _, c := range systemColumns {
		if col == c {
			return true
		}
	}
	return false
}

func buildOrder(sort string) string {
	if strings.HasPrefix(sort, "-") {
		name := strings.TrimPrefix(sort, "-")
		if isSafeOrder(name) {
			return name + " desc"
		}
	}
	if isSafeOrder(sort) {
		return sort
	}
	return "update_time desc"
}

func isSafeOrder(name string) bool {
	for _, c := range append(systemColumns, "id") {
		if name == c {
			return true
		}
	}
	return false
}

// normalizeRowForFields 把驱动返回值规整为前端友好结构（按字段类型：数组解析、number 化、location 合并）。
func normalizeRowForFields(row map[string]any, fields []model.EntityField) {
	if row == nil {
		return
	}
	for k, v := range row {
		switch x := v.(type) {
		case []byte:
			row[k] = string(x)
		}
	}
	for _, f := range fields {
		raw := row[f.Field]
		multi := propsBool(f.PropsJSON, "multiple")
		switch f.Type {
		case "checkbox", "cascader", "attachment":
			row[f.Field] = ParsePgArray(raw)
		case "datetimerange":
			row[f.Field] = []any{row[f.Field+"_start"], row[f.Field+"_end"]}
			delete(row, f.Field+"_start")
			delete(row, f.Field+"_end")
		case "member", "department":
			if multi {
				row[f.Field] = ParsePgArray(raw)
			} else if id, err := toInt64Safe(raw); err == nil {
				row[f.Field] = id
			}
		case "region":
			if multi {
				row[f.Field] = ParsePgArray(raw)
			} else {
				row[f.Field] = toStr(raw)
			}
		case "dataSource":
			if multi {
				row[f.Field] = ParsePgArray(raw)
			} else {
				row[f.Field] = toStr(raw)
			}
		case "number":
			if n, err := toFloat(raw); err == nil {
				row[f.Field] = n
			}
		case "switch":
			row[f.Field] = toBool(raw)
		case "location":
			lng, _ := toFloat(row[f.Field+"_lng"])
			lat, _ := toFloat(row[f.Field+"_lat"])
			row[f.Field] = map[string]any{"lng": lng, "lat": lat}
			delete(row, f.Field+"_lng")
			delete(row, f.Field+"_lat")
		}
	}
}

// resolveLookupTitles 批量解析 lookup 字段的展示标题（batch join 目标实体表）。
func resolveLookupTitles(db *gorm.DB, fields []model.EntityField, relations []model.EntityRelation, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	type targetInfo struct {
		table      string
		titleField string
	}
	targetOfField := make(map[int64]targetInfo) // fieldID → target
	for _, rel := range relations {
		if rel.Type != "lookup" {
			continue
		}
		var t model.Entity
		if err := db.First(&t, rel.TargetEntityID).Error; err != nil {
			continue
		}
		tf := "title"
		if t.TitleField != "" && t.TitleField != "title" {
			if colExists(db, EntityTableName(t.APIName), t.TitleField) {
				tf = t.TitleField
			}
		}
		targetOfField[rel.FieldID] = targetInfo{table: EntityTableName(t.APIName), titleField: tf}
	}
	for _, f := range fields {
		if f.Type != "lookup" {
			continue
		}
		info, ok := targetOfField[f.ID]
		if !ok {
			continue
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			id, _ := toInt64Safe(row[f.Field+"_id"])
			row[f.Field] = id
			row[f.Field+"_title"] = ""
			if id > 0 {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		var found []map[string]any
		if err := db.Table(info.table).
			Select("id, "+info.titleField+" AS title").
			Where("id IN ? AND is_deleted = 0", ids).
			Find(&found).Error; err != nil {
			continue
		}
		titleMap := make(map[int64]string, len(found))
		for _, m := range found {
			id, _ := toInt64Safe(m["id"])
			titleMap[id] = toStr(m["title"])
		}
		for _, row := range rows {
			id, _ := toInt64Safe(row[f.Field])
			row[f.Field+"_title"] = titleMap[id]
		}
	}
	return nil
}

func colExists(db *gorm.DB, table, col string) bool {
	var count int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_name = ? AND column_name = ?", table, col).
		Scan(&count).Error; err != nil {
		return false
	}
	return count > 0
}

func parseTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case string:
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05.999999-07",
		} {
			if t, err := time.Parse(layout, x); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	case []int64:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	case float64:
		return false
	case bool:
		return false
	case int64:
		return false
	case time.Time:
		return x.IsZero()
	default:
		return false
	}
}

// validateFieldValue 基础校验（必填 / 类型 / 长度 / 数值范围 / 格式），提示文案与参考项目保持一致。
func validateFieldValue(f *model.EntityField, v any) error {
	vr := f.ValidateJSON
	label := strings.TrimSpace(f.Label)
	if label == "" {
		label = f.Field
	}
	if isEmpty(v) {
		if ruleBool(vr, "required") || ruleBool(vr, "require") {
			return fieldValidationErrorWithRules(vr, label, "必填！")
		}
		return nil
	}

	switch f.Type {
	case "input", "textarea", "richtext":
		text := toStr(v)
		if minLen, ok := ruleInt(vr, "min_length", "min"); ok && len([]rune(text)) < minLen {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("至少填写%d个字符", minLen))
		}
		if maxLen, ok := ruleInt(vr, "max_length", "max"); ok && len([]rune(text)) > maxLen {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("最多填写%d个字符", maxLen))
		}
		if message := invalidTextFormatMessage(vr, text); message != "" {
			return fieldValidationErrorWithRules(vr, label, message)
		}
	case "number":
		number, err := toFloat(v)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return fieldValidationErrorWithRules(vr, label, "必须是数字")
		}
		if min, ok := ruleFloat(vr, "min_value", "min"); ok && number < min {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("不能小于%s", formatValidationNumber(min)))
		}
		if max, ok := ruleFloat(vr, "max_value", "max"); ok && number > max {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("不能大于%s", formatValidationNumber(max)))
		}
	case "date":
		if !isValidDateVariant(v) {
			return fieldValidationErrorWithRules(vr, label, "日期格式不正确")
		}
	case "datetime":
		if !isValidDateTimeVariant(v) {
			return fieldValidationErrorWithRules(vr, label, "日期格式不正确")
		}
	case "datetimerange":
		if !isValidDateTimeRangeVariant(v) {
			return fieldValidationErrorWithRules(vr, label, "日期时间范围格式不正确")
		}
	case "time":
		if !isValidTimeVariant(v) {
			return fieldValidationErrorWithRules(vr, label, "时间格式不正确")
		}
	case "cascader":
		values, err := toStrSlice(v)
		if err != nil || len(values) != 2 || strings.TrimSpace(values[0]) == "" || strings.TrimSpace(values[1]) == "" {
			return fieldValidationErrorWithRules(vr, label, "必须是两级选项")
		}
	}

	if text, ok := scalarText(v); ok {
		if pattern, _ := ruleString(vr, "pattern"); pattern != "" {
			compiled, err := regexp.Compile(pattern)
			if err != nil {
				return fieldValidationErrorWithRules(vr, label, "格式校验规则配置错误")
			}
			if !compiled.MatchString(text) {
				return fieldValidationErrorWithRules(vr, label, "格式不正确")
			}
		}
	}
	return nil
}

func fieldValidationError(label, message string) error {
	return fmt.Errorf("%w：表单内容<%s>%s", ErrValidateFailed, label, message)
}

func fieldValidationErrorWithRules(rules map[string]any, label, message string) error {
	if tip := customValidationTip(rules); tip != "" {
		return fmt.Errorf("%w：%s", ErrValidateFailed, tip)
	}
	return fieldValidationError(label, message)
}

func customValidationTip(rules map[string]any) string {
	if !ruleBool(rules, "custom_tip", "customTip") {
		return ""
	}
	tip, _ := ruleString(rules, "custom_tip_text", "customTipText")
	return tip
}

func scalarText(v any) (string, bool) {
	switch v.(type) {
	case string, []byte, bool, int, int64, float32, float64:
		return toStr(v), true
	default:
		return "", false
	}
}

func ruleBool(rules map[string]any, keys ...string) bool {
	for _, key := range keys {
		if value, ok := rules[key]; ok {
			if boolean, ok := value.(bool); ok {
				return boolean
			}
		}
	}
	return false
}

func ruleString(rules map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if value, ok := rules[key]; ok {
			if text, ok := value.(string); ok {
				return strings.TrimSpace(text), true
			}
		}
	}
	return "", false
}

func ruleInt(rules map[string]any, keys ...string) (int, bool) {
	for _, key := range keys {
		if value, ok := rules[key]; ok {
			if number, err := toInt(value); err == nil {
				return number, true
			}
		}
	}
	return 0, false
}

func ruleFloat(rules map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if value, ok := rules[key]; ok {
			if number, err := toFloat(value); err == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
				return number, true
			}
		}
	}
	return 0, false
}

func formatValidationNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func invalidTextFormatMessage(rules map[string]any, text string) string {
	format, _ := ruleString(rules, "format", "type")
	if format == "" && ruleBool(rules, "mobile_format") {
		format = "phone"
	}
	switch strings.ToLower(format) {
	case "email":
		if !isValidEmailAddress(text) {
			return "邮箱格式不正确"
		}
	case "mobile", "phone", "telephone":
		if !regexp.MustCompile(`^1[3-9]\d{9}$`).MatchString(text) {
			return "手机号格式不正确"
		}
	}
	return ""
}

func isValidEmailAddress(raw string) bool {
	if len(raw) == 0 || len(raw) > 254 {
		return false
	}
	at := strings.LastIndexByte(raw, '@')
	if at <= 0 || at == len(raw)-1 {
		return false
	}
	local, domain := raw[:at], raw[at+1:]
	if len(local) > 64 || !isValidEmailLocalPart(local) {
		return false
	}
	return isValidEmailDomain(domain)
}

func isValidEmailLocalPart(local string) bool {
	if len(local) == 0 || len(local) > 64 {
		return false
	}
	if local[0] == '"' {
		return isValidQuotedEmailLocalPart(local)
	}
	for index := 0; index < len(local); index++ {
		char := local[index]
		if char == '.' {
			if index == 0 || index == len(local)-1 || local[index-1] == '.' {
				return false
			}
			continue
		}
		if !isEmailAtomChar(char) {
			return false
		}
	}
	return true
}

func isValidQuotedEmailLocalPart(local string) bool {
	if len(local) < 2 || local[len(local)-1] != '"' {
		return false
	}
	for index := 1; index < len(local)-1; index++ {
		char := local[index]
		if char == '\\' {
			index++
			if index >= len(local)-1 {
				return false
			}
			escaped := local[index]
			if escaped < 0x21 || escaped > 0x7e {
				return false
			}
			continue
		}
		if char == '"' || char < 0x21 || char > 0x7e {
			return false
		}
	}
	return true
}

func isValidEmailDomain(domain string) bool {
	if len(domain) == 0 || len(domain) > 252 {
		return false
	}
	if domain[0] == '[' && domain[len(domain)-1] == ']' {
		return isValidEmailAddressLiteral(domain[1 : len(domain)-1])
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for index, label := range labels {
		if !isValidEmailDomainLabel(label, index == len(labels)-1) {
			return false
		}
	}
	return true
}

func isValidEmailDomainLabel(label string, final bool) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	for index := 0; index < len(label); index++ {
		char := label[index]
		if index == 0 {
			if final {
				if !isASCIILetter(char) {
					return false
				}
			} else if !isASCIIAlphanumeric(char) {
				return false
			}
			continue
		}
		if !isASCIIAlphanumeric(char) && char != '-' {
			return false
		}
	}
	return isASCIIAlphanumeric(label[len(label)-1])
}

func isValidEmailAddressLiteral(inner string) bool {
	if inner == "" {
		return false
	}
	if len(inner) > 5 && strings.EqualFold(inner[:5], "IPv6:") {
		ip := net.ParseIP(inner[5:])
		return ip != nil && ip.To4() == nil
	}
	ip := net.ParseIP(inner)
	return ip != nil && ip.To4() != nil
}

func isEmailAtomChar(char byte) bool {
	if isASCIIAlphanumeric(char) {
		return true
	}
	switch char {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '/', '=', '?', '^', '_', '`', '{', '|', '}', '~':
		return true
	default:
		return false
	}
}

func isASCIILetter(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

func isASCIIAlphanumeric(char byte) bool {
	return isASCIILetter(char) || (char >= '0' && char <= '9')
}

func isValidDateVariant(v any) bool {
	if t, ok := v.(time.Time); ok {
		return !t.IsZero()
	}
	return isValidDateValue(toStr(v))
}

func isValidDateTimeVariant(v any) bool {
	if t, ok := v.(time.Time); ok {
		return !t.IsZero()
	}
	return isValidDateTimeValue(toStr(v))
}

func isValidDateTimeRangeVariant(v any) bool {
	start, end, ok := normalizeTimeRange(v)
	if !ok {
		return false
	}
	startTime, startOK := parseComparableDateTime(start)
	endTime, endOK := parseComparableDateTime(end)
	return startOK && endOK && !endTime.Before(startTime)
}

func normalizeTimeRange(v any) (any, any, bool) {
	values, ok := toAnySlice(v)
	if !ok || len(values) != 2 {
		return nil, nil, false
	}
	start, startOK := normalizeDateTimeValue(values[0])
	end, endOK := normalizeDateTimeValue(values[1])
	if !startOK || !endOK {
		return nil, nil, false
	}
	return start, end, true
}

func normalizeDateTimeValue(v any) (any, bool) {
	if t, ok := v.(time.Time); ok {
		return t, !t.IsZero()
	}
	text := strings.TrimSpace(toStr(v))
	return text, isValidDateTimeValue(text)
}

func toAnySlice(v any) ([]any, bool) {
	switch values := v.(type) {
	case []any:
		return values, true
	case []string:
		out := make([]any, len(values))
		for index := range values {
			out[index] = values[index]
		}
		return out, true
	case []time.Time:
		out := make([]any, len(values))
		for index := range values {
			out[index] = values[index]
		}
		return out, true
	default:
		return nil, false
	}
}

func parseComparableDateTime(v any) (time.Time, bool) {
	if t, ok := v.(time.Time); ok {
		return t, !t.IsZero()
	}
	value := strings.TrimSpace(toStr(v))
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
	} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func isValidTimeVariant(v any) bool {
	if t, ok := v.(time.Time); ok {
		return !t.IsZero()
	}
	return isValidTimeValue(toStr(v))
}

func isValidDateValue(raw string) bool {
	_, err := time.Parse("2006-01-02", strings.TrimSpace(raw))
	return err == nil
}

func isValidDateTimeValue(raw string) bool {
	value := strings.TrimSpace(raw)
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
	} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}

func isValidTimeValue(raw string) bool {
	value := strings.TrimSpace(raw)
	for _, layout := range []string{"15:04:05", "15:04"} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}

// convertForInsert 按字段类型把入参转为物理列值（location/lookup 多列）。
func convertForInsert(f *model.EntityField, v any) (map[string]any, error) {
	out := make(map[string]any, 2)
	multi := propsBool(f.PropsJSON, "multiple")
	switch f.Type {
	case "switch":
		out[f.Field] = toBool(v)
	case "number":
		n, err := toFloat(v)
		if err != nil {
			return nil, fmt.Errorf("%s：%s 必须是数字", f.Label, toStr(v))
		}
		out[f.Field] = n
	case "date":
		if t, ok := v.(time.Time); ok {
			out[f.Field] = t.Format("2006-01-02")
		} else {
			out[f.Field] = strings.TrimSpace(toStr(v))
		}
	case "datetime":
		if t, ok := v.(time.Time); ok {
			out[f.Field] = t
		} else {
			out[f.Field] = strings.TrimSpace(toStr(v))
		}
	case "time":
		if t, ok := v.(time.Time); ok {
			out[f.Field] = t.Format("15:04:05")
		} else {
			out[f.Field] = strings.TrimSpace(toStr(v))
		}
	case "datetimerange":
		start, end, ok := normalizeTimeRange(v)
		if !ok {
			return nil, fmt.Errorf("%s：日期时间范围必须是两个合法的开始/结束时间", f.Label)
		}
		if !isValidDateTimeRangeVariant(v) {
			return nil, fmt.Errorf("%s：结束时间不能早于开始时间", f.Label)
		}
		out[f.Field+"_start"] = start
		out[f.Field+"_end"] = end
	case "checkbox":
		arr, err := toStrSlice(v)
		if err != nil {
			return nil, fmt.Errorf("%s：值必须是数组", f.Label)
		}
		out[f.Field] = arr
	case "cascader":
		arr, err := toStrSlice(v)
		if err != nil || len(arr) != 2 {
			return nil, fmt.Errorf("%s：值必须是两级选项数组", f.Label)
		}
		out[f.Field] = arr
	case "member", "department":
		if multi {
			arr, err := toInt64Slice(v)
			if err != nil {
				return nil, fmt.Errorf("%s：值必须是用户/部门 ID 数组", f.Label)
			}
			out[f.Field] = arr
		} else {
			id, err := toInt64Safe(v)
			if err != nil {
				return nil, fmt.Errorf("%s：值必须是用户/部门 ID", f.Label)
			}
			out[f.Field] = id
		}
	case "region":
		if multi {
			arr, err := toStrSlice(v)
			if err != nil {
				return nil, fmt.Errorf("%s：值必须是数组", f.Label)
			}
			out[f.Field] = arr
		} else {
			out[f.Field] = toStr(v)
		}
	case "dataSource":
		if multi {
			arr, err := toStrSlice(v)
			if err != nil {
				return nil, fmt.Errorf("%s：值必须是数据源 ID 数组", f.Label)
			}
			out[f.Field] = arr
		} else {
			out[f.Field] = toStr(v)
		}
	case "attachment":
		arr, err := toInt64Slice(v)
		if err != nil {
			return nil, fmt.Errorf("%s：附件值必须是文件 ID 数组", f.Label)
		}
		out[f.Field] = arr
	case "location":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s：定位值必须是 {lng,lat}", f.Label)
		}
		lng, err1 := toFloat(m["lng"])
		lat, err2 := toFloat(m["lat"])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("%s：经纬度不合法", f.Label)
		}
		out[f.Field+"_lng"] = lng
		out[f.Field+"_lat"] = lat
	case "lookup":
		id, err := toInt64Safe(v)
		if err != nil {
			return nil, fmt.Errorf("%s：关联值必须是目标记录 ID", f.Label)
		}
		out[f.Field+"_id"] = id
	case "masterDetail":
		return nil, ErrMasterDetailChild
	case "select", "radio":
		out[f.Field] = toStr(v)
	case "serial":
		out[f.Field] = toStr(v)
	default:
		out[f.Field] = toStr(v)
	}
	return out, nil
}

func emptyColumnValues(f *model.EntityField) (map[string]any, error) {
	out := make(map[string]any, 2)
	multi := propsBool(f.PropsJSON, "multiple")
	switch f.Type {
	case "number", "date", "datetime", "time":
		out[f.Field] = nil
	case "datetimerange":
		out[f.Field+"_start"] = nil
		out[f.Field+"_end"] = nil
	case "switch":
		out[f.Field] = false
	case "location":
		out[f.Field+"_lng"] = nil
		out[f.Field+"_lat"] = nil
	case "checkbox":
		out[f.Field] = []string{}
	case "cascader":
		out[f.Field] = []string{}
	case "member", "department":
		if multi {
			out[f.Field] = []int64{}
		} else {
			out[f.Field] = int64(0)
		}
	case "region":
		if multi {
			out[f.Field] = []string{}
		} else {
			out[f.Field] = ""
		}
	case "dataSource":
		if multi {
			out[f.Field] = []string{}
		} else {
			out[f.Field] = ""
		}
	case "attachment":
		out[f.Field] = []int64{}
	case "lookup":
		out[f.Field+"_id"] = int64(0)
	case "masterDetail":
		return nil, ErrMasterDetailChild
	default:
		out[f.Field] = ""
	}
	return out, nil
}

func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, _ := strconv.ParseBool(x)
		return b
	case int64:
		return x != 0
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return false
	}
}

// toFloat 数值化（字符串数值也接受）。
func toFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(x), 64)
	default:
		return 0, fmt.Errorf("not a number: %v", v)
	}
}

func toInt64Safe(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case float64:
		return int64(x), nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(x), 10, 64)
	default:
		return 0, fmt.Errorf("not an int: %v", v)
	}
}

func toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", x)
	}
}

func toStrSlice(v any) ([]string, error) {
	switch x := v.(type) {
	case []string:
		return x, nil
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			out = append(out, toStr(item))
		}
		return out, nil
	case string:
		return ParsePgArray(x), nil
	default:
		return nil, fmt.Errorf("not a slice: %v", v)
	}
}

func toInt64Slice(v any) ([]int64, error) {
	switch x := v.(type) {
	case []int64:
		return x, nil
	case []any:
		out := make([]int64, 0, len(x))
		for _, item := range x {
			id, err := toInt64Safe(item)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, nil
	case []string:
		out := make([]int64, 0, len(x))
		for _, item := range x {
			id, err := toInt64Safe(item)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, nil
	case string:
		parts := ParsePgArray(x)
		out := make([]int64, 0, len(parts))
		for _, p := range parts {
			id, err := toInt64Safe(p)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("not a slice: %v", v)
	}
}
