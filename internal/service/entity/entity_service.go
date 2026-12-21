package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

var (
	ErrEntityNotFound     = errors.New("实体不存在")
	ErrAPINameExists      = errors.New("API 名称已存在")
	ErrNameRequired       = errors.New("实体名称不能为空")
	ErrAPINameImmutable   = errors.New("API 名称发布后不可修改")
	ErrFieldNameImmutable = errors.New("已发布实体字段名不可修改，请走「新列 + 搬迁 + 停用旧列」")
	ErrTypeImmutable      = errors.New("已发布实体字段类型/多值属性不可修改，请走「新列 + 搬迁 + 停用旧列」")
	ErrFieldNotFound      = errors.New("字段不存在")
	ErrFieldNameExists    = errors.New("字段名已存在")
	ErrFieldCountExceeded = errors.New("字段数超过硬上限（500）")
	ErrRelationRequired   = errors.New("lookup/masterDetail 字段必须配置关联关系")
	ErrRelationTarget     = errors.New("关联的目标实体不存在")
	ErrSelfRelation       = errors.New("不能关联自身实体")
	ErrNameTooLong        = errors.New("实体名称不能超过 64 个字符")
)

const (
	maxFieldCount     = 500
	warnFieldCount    = 200
	defaultFieldCount = 11 // 系统标准列数
	maxEntityNameLen  = 64
)

// CreateInput 创建实体入参。
type CreateInput struct {
	Name       string
	APIName    string
	TitleField string
	AclMode    string
	AclUIDJSON []int64
	Remark     string
	IsSystem   bool
}

// CreateEntity 创建实体（草稿态）。
func CreateEntity(db *gorm.DB, uid int64, in CreateInput) (*model.Entity, error) {
	in.Name = strings.TrimSpace(in.Name)
	if err := validateEntityName(in.Name); err != nil {
		return nil, err
	}
	in.APIName = strings.TrimSpace(in.APIName)
	if err := IsValidAPIName(in.APIName); err != nil {
		return nil, err
	}
	if err := validateACLUIDs(in.AclUIDJSON); err != nil {
		return nil, err
	}
	if in.AclMode == "" {
		in.AclMode = model.AclModeAll
	}
	if in.AclMode != model.AclModePrivate && in.AclMode != model.AclModeDept && in.AclMode != model.AclModeAll {
		return nil, errors.New("acl_mode 不合法：private | dept | all")
	}
	if in.TitleField == "" {
		in.TitleField = "title"
	}
	var count int64
	if err := db.Model(&model.Entity{}).Where("api_name = ?", in.APIName).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, ErrAPINameExists
	}

	e := &model.Entity{
		Name:       in.Name,
		APIName:    in.APIName,
		TitleField: in.TitleField,
		AclMode:    in.AclMode,
		AclUIDJSON: in.AclUIDJSON,
		Remark:     in.Remark,
		IsSystem:   in.IsSystem,
		Status:     model.EntityStatusDraft,
		CreateUID:  uid,
		UpdateUID:  uid,
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(e).Error; err != nil {
			return err
		}
		// 默认布局（new/detail/list 各一），字段设计后前端可覆盖
		layouts := []model.EntityLayout{
			{EntityID: e.ID, LayoutType: "new", Name: "默认新建布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "detail", Name: "默认详情布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "list", Name: "默认列表布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
		}
		return tx.Create(&layouts).Error
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// UpdateInput 更新实体元数据。
type UpdateInput struct {
	Name       string
	TitleField string
	AclMode    string
	AclUIDJSON []int64
	Remark     string
}

// UpdateEntity 更新实体元数据（api_name 不可改）。
func UpdateEntity(db *gorm.DB, uid, entityID int64, in UpdateInput) (*model.Entity, error) {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		return nil, ErrEntityNotFound
	}
	if err := validateEntityName(strings.TrimSpace(in.Name)); err != nil {
		return nil, err
	}
	if in.AclMode != "" && in.AclMode != model.AclModePrivate && in.AclMode != model.AclModeDept && in.AclMode != model.AclModeAll {
		return nil, errors.New("acl_mode 不合法：private | dept | all")
	}
	if err := validateACLUIDs(in.AclUIDJSON); err != nil {
		return nil, err
	}
	updates := map[string]any{
		"name":        strings.TrimSpace(in.Name),
		"update_uid":  uid,
		"update_time": time.Now(),
	}
	if in.TitleField != "" {
		updates["title_field"] = in.TitleField
	}
	if in.AclMode != "" {
		updates["acl_mode"] = in.AclMode
	}
	if in.AclUIDJSON != nil {
		text, err := jsonbText(in.AclUIDJSON)
		if err != nil {
			return nil, err
		}
		updates["acl_uid_json"] = text
	}
	updates["remark"] = in.Remark
	if err := db.Model(&e).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := db.First(&e, entityID).Error; err != nil {
		return nil, err
	}
	return &e, nil
}

// EntityListItem 实体列表行（含字段数）。
type EntityListItem struct {
	model.Entity
	FieldCount int64 `json:"field_count"`
}

// EntityPage 实体分页结果。
type EntityPage struct {
	Total int64            `json:"total"`
	List  []EntityListItem `json:"list"`
}

// ListEntities 实体列表（排除流程私有实体；非超管按 ACL 过滤可见性）。
func ListEntities(db *gorm.DB, page, limit int, keyword string, status int, uid int64, roleIDs []int64, isSuper bool) (EntityPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	query := db.Table("ya_entity").Where("is_system = false")
	if keyword != "" {
		kw := "%" + keyword + "%"
		query = query.Where("(name LIKE ? OR api_name LIKE ? OR remark LIKE ?)", kw, kw, kw)
	}
	if status >= 0 {
		query = query.Where("status = ?", status)
	}
	if !isSuper {
		query = query.Where(`(
			NOT EXISTS (SELECT 1 FROM ya_entity_acl a1 WHERE a1.entity_id = ya_entity.id)
			OR EXISTS (SELECT 1 FROM ya_entity_acl a2 WHERE a2.entity_id = ya_entity.id AND a2.can_view = true AND a2.role_id IN ?)
		)`, roleIDs)
	}

	result := EntityPage{List: make([]EntityListItem, 0)}
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	rows := query.
		Select("ya_entity.*, (SELECT COUNT(*) FROM ya_entity_field f WHERE f.entity_id = ya_entity.id) AS field_count").
		Order("id asc").
		Offset((page - 1) * limit).
		Limit(limit).
		Scan(&result.List)
	if rows.Error != nil {
		return result, rows.Error
	}
	return result, nil
}

// EntityDetail 实体详情（元数据 + 字段 + 关系 + 布局 + 权限）。
type EntityDetail struct {
	Entity       *model.Entity          `json:"entity"`
	Fields       []model.EntityField    `json:"fields"`
	Relations    []model.EntityRelation `json:"relations"`
	Layouts      []model.EntityLayout   `json:"layouts"`
	Acls         []model.EntityAcl      `json:"acls"`
	EnabledCount int                    `json:"enabled_count"`
}

// GetEntity 实体详情。
func GetEntity(db *gorm.DB, entityID int64) (*EntityDetail, error) {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		return nil, ErrEntityNotFound
	}
	var fields []model.EntityField
	if err := db.Where("entity_id = ?", entityID).Order("sort asc, id asc").Find(&fields).Error; err != nil {
		return nil, err
	}
	var relations []model.EntityRelation
	if err := db.Where("entity_id = ?", entityID).Find(&relations).Error; err != nil {
		return nil, err
	}
	var layouts []model.EntityLayout
	if err := db.Where("entity_id = ?", entityID).Order("layout_type asc").Find(&layouts).Error; err != nil {
		return nil, err
	}
	var acls []model.EntityAcl
	if err := db.Where("entity_id = ?", entityID).Order("id asc").Find(&acls).Error; err != nil {
		return nil, err
	}
	enabled := 0
	for _, f := range fields {
		if f.Status == model.FieldStatusEnabled {
			enabled++
		}
	}
	return &EntityDetail{
		Entity:       &e,
		Fields:       fields,
		Relations:    relations,
		Layouts:      layouts,
		Acls:         acls,
		EnabledCount: enabled,
	}, nil
}

// OfflineEntity 下架实体（只改状态，表和列保留）。
func OfflineEntity(db *gorm.DB, uid, entityID int64) error {
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		return ErrEntityNotFound
	}
	if e.Status != model.EntityStatusPublished {
		return errors.New("仅已发布实体可下架")
	}
	return db.Model(&e).Updates(map[string]any{
		"status":      model.EntityStatusOffline,
		"update_uid":  uid,
		"update_time": time.Now(),
	}).Error
}

// PublishResult 发布结果。
type PublishResult struct {
	SQL     []string `json:"sql,omitempty"` // dry-run 时的预览 SQL
	Version int      `json:"version"`
	Warning string   `json:"warning"`
}

// PublishEntity 发布实体：单事务内 DDL + 元数据写入；dryRun 时只生成预览 SQL。
func PublishEntity(db, ddlDB *gorm.DB, uid, entityID int64, dryRun bool) (*PublishResult, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	e := detail.Entity
	fields := enabledFields(detail.Fields)
	if len(fields) > maxFieldCount-defaultFieldCount {
		return nil, ErrFieldCountExceeded
	}
	warn := ""
	if len(fields) > warnFieldCount-defaultFieldCount {
		warn = fmt.Sprintf("字段数 %d 超过 %d，建议拆分实体", len(fields), warnFieldCount-defaultFieldCount)
	}
	if err := validatePublishRelations(db, e, detail); err != nil {
		return nil, err
	}

	stmts, err := buildDDL(db, e, fields)
	if err != nil {
		return nil, err
	}
	if dryRun {
		return &PublishResult{SQL: stmts, Warning: warn}, nil
	}

	exec := ddlDB
	if exec == nil {
		exec = db
	}
	err = exec.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, fmt.Sprintf("entity_publish:%d", entityID)).Error; err != nil {
			return err
		}
		for _, s := range stmts {
			if err := tx.Exec(s).Error; err != nil {
				return fmt.Errorf("执行 DDL 失败: %s: %w", s, err)
			}
		}
		return tx.Model(&model.Entity{}).Where("id = ?", entityID).Updates(map[string]any{
			"status":      model.EntityStatusPublished,
			"version":     gorm.Expr("version + 1"),
			"update_uid":  uid,
			"update_time": time.Now(),
		}).Error
	})
	if err != nil {
		return nil, err
	}
	_ = audit.Record(db, model.Entity{}.TableName(), e.ID, model.LogEventUpdate, "status",
		fmt.Sprintf("%d", e.Status), fmt.Sprintf("%d", model.EntityStatusPublished), uid)
	return &PublishResult{Version: e.Version + 1, Warning: warn}, nil
}

func enabledFields(fields []model.EntityField) []model.EntityField {
	out := make([]model.EntityField, 0, len(fields))
	for _, f := range fields {
		if f.Status == model.FieldStatusEnabled {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// jsonbText 把任意值序列化为 JSON 文本，供 GORM map 更新写入 jsonb 列。
// GORM 的 Updates(map) 不应用字段 serializer，直接传 []int64/map 会被驱动
// 按错误类型编码（曾把 acl_uid_json 写坏成 jsonb 标量），因此写前显式序列化。
func jsonbText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// jsonbAssign 把可空 jsonb 字段值写入更新 map（nil 表示不更新该列）。
func jsonbAssign(updates map[string]any, col string, v any) error {
	if v == nil {
		return nil
	}
	text, err := jsonbText(v)
	if err != nil {
		return err
	}
	updates[col] = text
	return nil
}

// validateACLUIDs acl_uid_json 写入校验：只能是正整数用户 ID。
func validateACLUIDs(ids []int64) error {
	for _, id := range ids {
		if id <= 0 {
			return errors.New("acl_uid_json 只能包含正整数用户 ID")
		}
	}
	return nil
}

// validateEntityName 实体名称业务校验（非空 + 长度，避免裸 PG 22001 错误）。
func validateEntityName(name string) error {
	if name == "" {
		return ErrNameRequired
	}
	if utf8.RuneCountInString(name) > maxEntityNameLen {
		return ErrNameTooLong
	}
	return nil
}

func validatePublishRelations(db *gorm.DB, e *model.Entity, detail *EntityDetail) error {
	fieldByID := make(map[int64]model.EntityField, len(detail.Fields))
	for _, f := range detail.Fields {
		fieldByID[f.ID] = f
	}
	for _, rel := range detail.Relations {
		f, ok := fieldByID[rel.FieldID]
		if !ok || f.Status != model.FieldStatusEnabled {
			continue
		}
		if rel.TargetEntityID == e.ID {
			return fmt.Errorf("%w：%s", ErrSelfRelation, f.Label)
		}
		var t model.Entity
		if err := db.First(&t, rel.TargetEntityID).Error; err != nil {
			return fmt.Errorf("%w：%s", ErrRelationTarget, f.Label)
		}
	}
	return nil
}

func relationOf(relations []model.EntityRelation, fieldID int64) *model.EntityRelation {
	for i := range relations {
		if relations[i].FieldID == fieldID {
			return &relations[i]
		}
	}
	return nil
}

// buildDDL 生成建表/加列/索引语句。表不存在 → 完整 CREATE TABLE；已存在 → 仅补缺失列。
func buildDDL(db *gorm.DB, e *model.Entity, fields []model.EntityField) ([]string, error) {
	table := EntityTableName(e.APIName)
	existing, err := existingColumns(db, table)
	if err != nil {
		return nil, err
	}
	if len(existing) == 0 {
		sql, indexes, err := createTableSQL(e, fields)
		if err != nil {
			return nil, err
		}
		return append([]string{sql}, indexes...), nil
	}
	var stmts []string
	for _, f := range fields {
		cols, err := ColumnSpecs(&f)
		if err != nil {
			return nil, err
		}
		for _, c := range cols {
			if !existing[c.Name] {
				stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, c.DDL))
			}
			if c.Index {
				stmts = append(stmts, lookupIndexSQL(e, f))
			}
		}
	}
	return stmts, nil
}

func existingColumns(db *gorm.DB, table string) (map[string]bool, error) {
	var names []string
	if err := db.Raw("SELECT column_name FROM information_schema.columns WHERE table_name = ?", table).
		Pluck("column_name", &names).Error; err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set, nil
}

func createTableSQL(e *model.Entity, fields []model.EntityField) (string, []string, error) {
	parts := []string{
		"id bigserial PRIMARY KEY",
		"title varchar(255) NOT NULL DEFAULT ''",
		"owner bigint NOT NULL DEFAULT 0",
		"owner_dept bigint NOT NULL DEFAULT 0",
		"status int NOT NULL DEFAULT 1",
		"is_deleted smallint NOT NULL DEFAULT 0",
		"master_id bigint NOT NULL DEFAULT 0",
		"create_uid bigint NOT NULL DEFAULT 0",
		"update_uid bigint NOT NULL DEFAULT 0",
		"create_time timestamptz NOT NULL DEFAULT now()",
		"update_time timestamptz NOT NULL DEFAULT now()",
	}
	var indexes []string
	for _, f := range fields {
		cols, err := ColumnSpecs(&f)
		if err != nil {
			return "", nil, err
		}
		for _, c := range cols {
			parts = append(parts, c.DDL)
			if c.Index {
				indexes = append(indexes, lookupIndexSQL(e, f))
			}
		}
	}
	sql := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n  %s\n)", EntityTableName(e.APIName), strings.Join(parts, ",\n  "))
	return sql, indexes, nil
}

func lookupIndexSQL(e *model.Entity, f model.EntityField) string {
	name := fmt.Sprintf("idx_e%d_%s", e.ID, f.Field)
	if len(name) > 63 {
		name = name[:63]
	}
	return fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)",
		name, EntityTableName(e.APIName), f.Field+"_id")
}
