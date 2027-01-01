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
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrEntityNotFound      = errors.New("实体不存在")
	ErrAPINameExists       = errors.New("API 名称已存在")
	ErrNameRequired        = errors.New("实体名称不能为空")
	ErrAPINameImmutable    = errors.New("API 名称发布后不可修改")
	ErrFieldNameImmutable  = errors.New("已发布实体字段名不可修改，请走「新列 + 搬迁 + 停用旧列」")
	ErrTypeImmutable       = errors.New("已发布实体字段类型/多值属性不可修改，请走「新列 + 搬迁 + 停用旧列」")
	ErrFieldNotFound       = errors.New("字段不存在")
	ErrFieldNameExists     = errors.New("字段名已存在")
	ErrFieldCountExceeded  = errors.New("字段数超过硬上限（500）")
	ErrRelationRequired    = errors.New("lookup/masterDetail 字段必须配置关联关系")
	ErrRelationTarget      = errors.New("关联的目标实体不存在")
	ErrSelfRelation        = errors.New("不能关联自身实体")
	ErrNameTooLong         = errors.New("实体名称不能超过 64 个字符")
	ErrEntityDesignInvalid = errors.New("实体设计检查未通过")
)

const (
	maxFieldCount     = 500
	warnFieldCount    = 200
	defaultFieldCount = 11 // 系统标准列数
	maxEntityNameLen  = 64
)

// CreateInput 创建实体入参。
type CreateInput struct {
	ModuleID    int64
	DirectoryID int64
	MenuVisible *bool
	Name        string
	APIName     string
	TitleField  string
	AclMode     string
	AclUIDJSON  []int64
	Remark      string
	IsSystem    bool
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
	if len(EntityTableName(in.APIName)) > 63 {
		return nil, errors.New("API Name 最多 53 个字符")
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
		ModuleID:   in.ModuleID,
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
		if err := lockEntityAPIName(tx, e.APIName); err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("api_name = ?", e.APIName).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 || tx.Migrator().HasTable(EntityTableName(e.APIName)) {
			return ErrAPINameExists
		}
		if err := tx.Create(e).Error; err != nil {
			return err
		}
		if in.ModuleID != 0 {
			visible := in.MenuVisible == nil || *in.MenuVisible
			if err := createModuleMenu(tx, uid, e, in.DirectoryID, visible); err != nil {
				return err
			}
			if err := audit.Record(tx, e.TableName(), e.ID, model.LogEventAdd, "module_id", "", fmt.Sprint(e.ModuleID), uid); err != nil {
				return err
			}
		} else if in.DirectoryID != 0 || (in.MenuVisible != nil && *in.MenuVisible) {
			return system.ErrEntityMenuModuleRequired
		}
		// 默认布局（new/detail/list 各一），字段设计后前端可覆盖
		layouts := []model.EntityLayout{
			{EntityID: e.ID, LayoutType: "new", Name: "默认新建布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "detail", Name: "默认详情布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
			{EntityID: e.ID, LayoutType: "list", Name: "默认列表布局", IsDefault: true, CreateUID: uid, UpdateUID: uid},
		}
		if err := tx.Create(&layouts).Error; err != nil {
			return err
		}
		if err := audit.Record(tx, e.TableName(), e.ID, model.LogEventAdd, "name", "", e.Name, uid); err != nil {
			return err
		}
		return audit.Record(tx, e.TableName(), e.ID, model.LogEventAdd, "api_name", "", e.APIName, uid)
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
	LabelsJSON map[string]any
}

// UpdateEntity 更新实体元数据（api_name 不可改）。
func UpdateEntity(db *gorm.DB, uid, entityID int64, in UpdateInput) (*model.Entity, error) {
	if err := validateEntityName(strings.TrimSpace(in.Name)); err != nil {
		return nil, err
	}
	if in.AclMode != "" && in.AclMode != model.AclModePrivate && in.AclMode != model.AclModeDept && in.AclMode != model.AclModeAll {
		return nil, errors.New("acl_mode 不合法：private | dept | all")
	}
	if err := validateACLUIDs(in.AclUIDJSON); err != nil {
		return nil, err
	}
	in.TitleField = strings.TrimSpace(in.TitleField)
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
	if in.LabelsJSON != nil {
		text, err := jsonbText(in.LabelsJSON)
		if err != nil {
			return nil, err
		}
		updates["labels_json"] = text
	}
	updates["remark"] = in.Remark
	var saved model.Entity
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var current model.Entity
		if err := tx.First(&current, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if in.TitleField != "" && in.TitleField != "title" {
			var count int64
			if err := tx.Model(&model.EntityField{}).
				Where(
					"entity_id = ? AND field = ? AND status = ?",
					entityID,
					in.TitleField,
					model.FieldStatusEnabled,
				).
				Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return fmt.Errorf(
					"%w：标题字段不存在或已停用",
					ErrValidateFailed,
				)
			}
		}
		update := tx.Model(&model.Entity{}).
			Where("id = ?", entityID).
			Updates(updates)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected == 0 {
			return ErrEntityNotFound
		}
		if err := tx.First(&saved, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// EntityListItem 实体列表行（含字段数）。
type EntityListItem struct {
	model.Entity
	MenuID                int64  `json:"menu_id"`
	DirectoryID           int64  `json:"directory_id"`
	MenuVisible           bool   `json:"menu_visible"`
	FieldCount            int64  `json:"field_count"`
	HasUnpublishedChanges bool   `json:"has_unpublished_changes"`
	CreatorName           string `json:"creator_name"`
	UpdaterName           string `json:"updater_name"`
}

// EntityPage 实体分页结果。
type EntityPage struct {
	Total int64            `json:"total"`
	List  []EntityListItem `json:"list"`
}

// ListEntities 实体列表（排除流程私有实体；非超管按 ACL 过滤可见性）。
func ListEntities(db *gorm.DB, page, limit int, keyword string, status int, uid int64, roleIDs []int64, isSuper bool) (EntityPage, error) {
	return ListEntitiesByModule(db, page, limit, keyword, status, uid, roleIDs, isSuper, nil)
}

// ListEntitiesByModule 按业务模块筛选实体；0 表示未归属模块，nil 表示全部。
func ListEntitiesByModule(db *gorm.DB, page, limit int, keyword string, status int, uid int64, roleIDs []int64, isSuper bool, moduleID *int64) (EntityPage, error) {
	return ListEntitiesByDirectory(db, page, limit, keyword, status, uid, roleIDs, isSuper, moduleID, nil)
}

// ListEntitiesByDirectory 按所属模块和目录筛选实体；nil 目录表示不过滤目录。
func ListEntitiesByDirectory(db *gorm.DB, page, limit int, keyword string, status int, uid int64, roleIDs []int64, isSuper bool, moduleID, directoryID *int64) (EntityPage, error) {
	return ListEntitiesByNavigation(db, page, limit, keyword, status, roleIDs, isSuper, moduleID, directoryID, nil)
}

// ListEntitiesByNavigation 支持在模块、目录及具体实体节点上分页查询。
func ListEntitiesByNavigation(db *gorm.DB, page, limit int, keyword string, status int, roleIDs []int64, isSuper bool, moduleID, directoryID, entityID *int64) (EntityPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	query := managedEntityQuery(db)
	if moduleID != nil {
		query = query.Where("ya_entity.module_id = ?", *moduleID)
	}
	if entityID != nil {
		query = query.Where("ya_entity.id = ?", *entityID)
	}
	if keyword != "" {
		kw := "%" + keyword + "%"
		query = query.Where("(ya_entity.name LIKE ? OR ya_entity.api_name LIKE ? OR ya_entity.remark LIKE ?)", kw, kw, kw)
	}
	if status >= 0 {
		query = query.Where("ya_entity.status = ?", status)
	}
	if !isSuper {
		query = query.Where(`(
			NOT EXISTS (SELECT 1 FROM ya_entity_acl a1 WHERE a1.entity_id = ya_entity.id)
			OR EXISTS (SELECT 1 FROM ya_entity_acl a2 WHERE a2.entity_id = ya_entity.id AND a2.can_view = true AND a2.role_id IN ?)
		)`, roleIDs)
	}

	rowsQuery := withEntityNavigation(db, query.Session(&gorm.Session{}))
	if directoryID != nil {
		rowsQuery = rowsQuery.Where("COALESCE(nav_directory.id, 0) = ?", *directoryID)
		query = rowsQuery
	}
	result := EntityPage{List: make([]EntityListItem, 0)}
	if err := query.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
		return result, err
	}
	rows := rowsQuery.
		Joins("LEFT JOIN ya_menu AS nav_module ON nav_module.id = ya_entity.module_id").
		Select("ya_entity.*, COALESCE(nav.id, 0) AS menu_id, COALESCE(nav_directory.id, 0) AS directory_id, (SELECT COUNT(*) FROM ya_entity_field f WHERE f.entity_id = ya_entity.id) AS field_count").
		Order(entityNavigationOrder).
		Offset((page - 1) * limit).
		Limit(limit).
		Scan(&result.List)
	if rows.Error != nil {
		return result, rows.Error
	}
	if len(result.List) > 0 {
		ids := make([]int64, 0, len(result.List))
		for _, item := range result.List {
			ids = append(ids, item.ID)
		}
		var menus []model.Menu
		if err := db.Select("target_id").Where("target_type = ? AND target_id IN ? AND status = ?", model.MenuTargetTypeEntity, ids, 1).Find(&menus).Error; err != nil {
			return result, err
		}
		visible := make(map[int64]bool, len(menus))
		for _, menu := range menus {
			visible[menu.TargetID] = true
		}
		for i := range result.List {
			result.List[i].MenuVisible = visible[result.List[i].ID]
		}
		var drafts []model.EntityDesignDraft
		if err := db.Select("entity_id", "source", "update_uid", "update_time", "design_json").Where("entity_id IN ? AND source <> ?", ids, "online").Find(&drafts).Error; err != nil {
			return result, err
		}
		pending := make(map[int64]model.EntityDesignDraft, len(drafts))
		for _, draft := range drafts {
			pending[draft.EntityID] = draft
		}
		for i := range result.List {
			item := &result.List[i]
			if draft, ok := pending[item.ID]; ok {
				item.HasUnpublishedChanges = item.Status != model.EntityStatusDraft
				item.UpdateUID, item.UpdateTime = draft.UpdateUID, draft.UpdateTime
				if item.Status == model.EntityStatusDraft {
					snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
					if err != nil {
						return result, err
					}
					if strings.TrimSpace(snapshot.Entity.Name) != "" {
						item.Name = snapshot.Entity.Name
					}
				}
			}
		}
	}
	if err := fillEntityUserNames(db, result.List); err != nil {
		return result, err
	}
	return result, nil
}

func managedEntityQuery(db *gorm.DB) *gorm.DB {
	return db.Model(&model.Entity{}).Where("ya_entity.is_system = false AND ya_entity.owner_entity_id IS NULL")
}

const entityNavigationOrder = "nav_module.sort asc NULLS LAST, ya_entity.module_id asc, COALESCE(nav_directory.sort, nav.sort) asc NULLS LAST, COALESCE(nav_directory.id, nav.id) asc NULLS LAST, nav.sort asc NULLS LAST, nav.id asc NULLS LAST, ya_entity.id asc"

// withEntityNavigation 选择实体所属模块内的实际导航记录，包括隐藏菜单。
func withEntityNavigation(db, query *gorm.DB) *gorm.DB {
	directories := db.Model(&model.Menu{}).Select("id").Where("target_type = ? AND parent_id = ya_entity.module_id", model.MenuTargetTypeGroup)
	navigation := db.Model(&model.Menu{}).Select("id, parent_id, sort").
		Where("target_type = ? AND target_id = ya_entity.id AND ya_entity.module_id > 0", model.MenuTargetTypeEntity).
		Where("(parent_id = ya_entity.module_id OR parent_id IN (?))", directories).
		Order("status desc, id asc").Limit(1)
	return query.Joins("LEFT JOIN LATERAL (?) AS nav ON true", navigation).
		Joins("LEFT JOIN ya_menu AS nav_directory ON nav_directory.id = nav.parent_id AND nav_directory.parent_id = ya_entity.module_id AND nav_directory.target_type = ?", model.MenuTargetTypeGroup)
}

func fillEntityUserNames(db *gorm.DB, items []EntityListItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items)*2)
	seen := make(map[int64]struct{}, len(items)*2)
	addID := func(uid int64) {
		if uid <= 0 {
			return
		}
		if _, exists := seen[uid]; exists {
			return
		}
		seen[uid] = struct{}{}
		ids = append(ids, uid)
	}
	for _, item := range items {
		addID(item.CreateUID)
		addID(item.UpdateUID)
	}
	if len(ids) == 0 {
		return nil
	}
	var users []model.User
	if err := db.Select("id", "username", "nickname").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return err
	}
	names := make(map[int64]string, len(users))
	for _, user := range users {
		names[user.ID] = entityUserDisplayName(user)
	}
	for i := range items {
		items[i].CreatorName = names[items[i].CreateUID]
		items[i].UpdaterName = names[items[i].UpdateUID]
	}
	return nil
}

func entityUserDisplayName(user model.User) string {
	if name := strings.TrimSpace(user.Nickname); name != "" {
		return name
	}
	return strings.TrimSpace(user.Username)
}

// EntityDetail 实体详情（元数据 + 字段 + 关系 + 布局 + 权限）。
type EntityDetail struct {
	sampleAggregates      map[string]any
	sampleContext         *detailSampleContext
	writebackTargetFields map[int64][]model.EntityField
	Entity                *model.Entity          `json:"entity"`
	Fields                []model.EntityField    `json:"fields"`
	Relations             []model.EntityRelation `json:"relations"`
	Layouts               []model.EntityLayout   `json:"layouts"`
	Acls                  []model.EntityAcl      `json:"acls"`
	Rules                 []rules.Rule           `json:"rules,omitempty"`
	EnabledCount          int                    `json:"enabled_count"`
	RecordPermissions     map[string]bool        `json:"record_permissions,omitempty"`
}

// GetEntity 实体详情。
func GetEntity(db *gorm.DB, entityID int64) (*EntityDetail, error) {
	if candidate := designOverride(db, entityID); candidate != nil {
		return &candidate.EntityDetail, nil
	}
	var e model.Entity
	if err := db.First(&e, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntityNotFound
		}
		return nil, err
	}
	var fields []model.EntityField
	if err := db.Where("entity_id = ?", entityID).Order("sort asc, id asc").Find(&fields).Error; err != nil {
		return nil, err
	}
	var relations []model.EntityRelation
	if err := db.Where("entity_id = ?", entityID).Find(&relations).Error; err != nil {
		return nil, err
	}
	writebackTargetFields, err := loadWritebackTargetFields(db, relations)
	if err != nil {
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
		Entity:                &e,
		Fields:                fields,
		Relations:             relations,
		Layouts:               layouts,
		Acls:                  acls,
		EnabledCount:          enabled,
		writebackTargetFields: writebackTargetFields,
	}, nil
}

// OfflineEntity 下架实体（只改状态，表和列保留）。
func OfflineEntity(db *gorm.DB, uid, entityID int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		var e model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if e.Status != model.EntityStatusPublished || e.OwnerEntityID != nil {
			return errors.New("仅已发布的独立实体可下架")
		}
		if err := ensureEntityOfflineAllowed(tx, entityID); err != nil {
			return err
		}
		if err := tx.Model(&e).Updates(map[string]any{
			"status": model.EntityStatusOffline, "update_uid": uid, "update_time": time.Now(),
		}).Error; err != nil {
			return err
		}
		return audit.Record(tx, e.TableName(), entityID, model.LogEventUpdate, "status", "1", "2", uid)
	})
}

// PublishResult 发布结果。
type PublishResult struct {
	SQL        []string      `json:"sql,omitempty"` // dry-run 时的预览 SQL
	Summary    []string      `json:"summary"`
	Validation design.Result `json:"validation"`
	Version    int           `json:"version"`
	Warning    string        `json:"warning"`
}

// PublishEntity 发布实体：单事务内 DDL + 元数据写入；dryRun 时只生成预览 SQL。
func PublishEntity(db, ddlDB *gorm.DB, uid, entityID int64, dryRun bool) (*PublishResult, error) {
	detail, fields, stmts, validation, warn, err := prepareEntityPublish(db, entityID)
	if err != nil {
		return nil, err
	}
	summary := buildPublishSummary(detail, fields, stmts)
	if dryRun {
		return &PublishResult{
			SQL:        stmts,
			Summary:    summary,
			Validation: validation,
			Warning:    warn,
		}, nil
	}

	exec := ddlDB
	if exec == nil {
		exec = db
	}
	resultVersion := 0
	err = exec.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		current, currentFields, currentStmts, currentValidation, currentWarning, err := prepareEntityPublish(tx, entityID)
		if err != nil {
			return err
		}
		summary = buildPublishSummary(current, currentFields, currentStmts)
		validation = currentValidation
		warn = currentWarning
		stmts = currentStmts
		for _, s := range stmts {
			if err := tx.Transaction(func(write *gorm.DB) error { return write.Exec(s).Error }); err != nil {
				if uniqueErr := mapUniqueRuleViolation(tx, current.Entity, err); errors.Is(
					uniqueErr, ErrUniqueConflict,
				) {
					return uniqueErr
				}
				return fmt.Errorf("执行 DDL 失败: %s: %w", s, err)
			}
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", entityID).Updates(map[string]any{
			"status":      model.EntityStatusPublished,
			"version":     gorm.Expr("version + 1"),
			"update_uid":  uid,
			"update_time": time.Now(),
		}).Error; err != nil {
			return err
		}
		resultVersion = current.Entity.Version + 1
		if err := audit.Record(
			tx,
			model.Entity{}.TableName(),
			entityID,
			model.LogEventUpdate,
			"status",
			fmt.Sprintf("%d", current.Entity.Status),
			fmt.Sprintf("%d", model.EntityStatusPublished),
			uid,
		); err != nil {
			return err
		}
		if err := audit.Record(
			tx,
			model.Entity{}.TableName(),
			entityID,
			model.LogEventUpdate,
			"version",
			fmt.Sprintf("%d", current.Entity.Version),
			fmt.Sprintf("%d", resultVersion),
			uid,
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &PublishResult{
		Summary:    summary,
		Validation: validation,
		Version:    resultVersion,
		Warning:    warn,
	}, nil
}

func prepareEntityPublish(
	db *gorm.DB,
	entityID int64,
) (*EntityDetail, []model.EntityField, []string, design.Result, string, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, nil, nil, design.Result{}, "", err
	}
	validation, err := ValidateEntityDesign(db, entityID, nil)
	if err != nil {
		return nil, nil, nil, design.Result{}, "", err
	}
	if !validation.Valid {
		return detail, nil, nil, validation, "", designValidationError(ErrEntityDesignInvalid, validation)
	}
	fields := enabledFields(detail.Fields)
	if len(fields) > maxFieldCount-defaultFieldCount {
		return nil, nil, nil, validation, "", ErrFieldCountExceeded
	}
	warn := ""
	if len(fields) > warnFieldCount-defaultFieldCount {
		warn = fmt.Sprintf("字段数 %d 超过 %d，建议拆分实体", len(fields), warnFieldCount-defaultFieldCount)
	}
	if err := validatePublishRelations(db, detail.Entity, detail); err != nil {
		return nil, nil, nil, validation, "", err
	}
	stmts, err := buildDDL(db, detail.Entity, fields)
	if err != nil {
		return nil, nil, nil, validation, "", err
	}
	uniqueStmts, err := buildEnabledUniqueIndexSQL(db, detail.Entity, fields)
	if err != nil {
		return nil, nil, nil, validation, "", err
	}
	stmts = append(stmts, uniqueStmts...)
	return detail, fields, stmts, validation, warn, nil
}

func buildPublishSummary(
	detail *EntityDetail,
	fields []model.EntityField,
	stmts []string,
) []string {
	summary := make([]string, 0, 4)
	table := EntityTableName(detail.Entity.APIName)
	if len(stmts) > 0 && strings.HasPrefix(stmts[0], "CREATE TABLE") {
		summary = append(summary, fmt.Sprintf("创建数据表 %s，包含 %d 个启用字段", table, len(fields)))
	} else if len(stmts) > 0 {
		addedFields := make([]string, 0, len(fields))
		for _, field := range fields {
			columns, err := ColumnSpecs(&field)
			if err != nil {
				continue
			}
			added := false
			for _, column := range columns {
				needle := fmt.Sprintf(`ADD COLUMN "%s"`, column.Name)
				for _, stmt := range stmts {
					if strings.Contains(stmt, needle) {
						added = true
						break
					}
				}
				if added {
					break
				}
			}
			if added {
				addedFields = append(addedFields, field.Label)
			}
		}
		if len(addedFields) > 0 {
			summary = append(summary, "新增物理列："+strings.Join(addedFields, "、"))
		}
		indexCount := 0
		for _, stmt := range stmts {
			if strings.HasPrefix(stmt, "CREATE INDEX") {
				indexCount++
			}
		}
		if indexCount > 0 {
			summary = append(summary, fmt.Sprintf("补齐 %d 个关联索引（已存在时跳过）", indexCount))
		}
	}
	disabled := make([]string, 0)
	for _, field := range detail.Fields {
		if field.Status == model.FieldStatusDisabled {
			disabled = append(disabled, field.Label)
		}
	}
	if len(disabled) > 0 {
		summary = append(summary, "停用字段保留原物理列："+strings.Join(disabled, "、"))
	}
	if len(summary) == 0 {
		summary = append(summary, "数据结构无变化，仅更新实体发布状态")
	}
	return summary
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
	if !existing["sort_no"] {
		stmts = append(stmts, fmt.Sprintf(
			"ALTER TABLE %s ADD COLUMN sort_no bigint NOT NULL DEFAULT 0",
			table,
		))
	}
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
		"sort_no bigint NOT NULL DEFAULT 0",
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
