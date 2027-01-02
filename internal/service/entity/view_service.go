package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 实体视图作用域与展示类型。
const (
	ViewScopePersonal = "personal"
	ViewScopeShared   = "shared"
	ViewTypeList      = "list"
	ViewTypeKanban    = "kanban"
	ViewTypeCalendar  = "calendar"
)

var (
	// ErrViewNotFound 指定实体下不存在该视图，或当前账号不可见。
	ErrViewNotFound = errors.New("视图不存在或不可访问")
	// ErrViewNameConflict 同一作用域内视图名称重复。
	ErrViewNameConflict = errors.New("视图名称已存在")
	// ErrViewVersionConflict 视图元数据已被他人修改。
	ErrViewVersionConflict = errors.New("视图已被他人修改，请刷新后重试")
	// ErrViewUnavailable 视图引用了当前不可见或失效的字段。
	ErrViewUnavailable = errors.New("视图当前不可用")
	// ErrViewInvalid 视图配置不合法。
	ErrViewInvalid = errors.New("视图配置不合法")
)

// EntityViewFilter 是视图中的单条筛选条件。
type EntityViewFilter struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value,omitempty"`
	Values   []any  `json:"values,omitempty"`
	From     *any   `json:"from,omitempty"`
	To       *any   `json:"to,omitempty"`
}

// EntityViewFilterGroup 是共同逻辑连接的筛选组。
type EntityViewFilterGroup struct {
	Logic   string             `json:"logic"`
	Filters []EntityViewFilter `json:"filters"`
}

// EntityViewSort 是视图的排序字段和方向。
type EntityViewSort struct {
	Field     string `json:"field"`
	Direction string `json:"direction"`
}

// EntityViewKanban 指定看板分组字段。
type EntityViewKanban struct {
	Field string `json:"field"`
}

// EntityViewCalendar 指定日历日期字段。
type EntityViewCalendar struct {
	DateField string `json:"date_field"`
}

// EntityViewConfig 是视图保存的查询和展示配置，不包含任何业务记录。
type EntityViewConfig struct {
	Fields       []string                `json:"fields"`
	FilterLogic  string                  `json:"filter_logic,omitempty"`
	FilterGroups []EntityViewFilterGroup `json:"filter_groups,omitempty"`
	Sorts        []EntityViewSort        `json:"sorts,omitempty"`
	GroupBy      []string                `json:"group_by,omitempty"`
	Kanban       *EntityViewKanban       `json:"kanban,omitempty"`
	Calendar     *EntityViewCalendar     `json:"calendar,omitempty"`
}

// EntityViewInput 是新建、修订或复制视图的入参。
type EntityViewInput struct {
	Name               string
	Scope              string
	ViewType           string
	Config             EntityViewConfig
	RoleIDs            []int64
	IsDefault          bool
	ExpectedUpdateTime string
}

// EntityViewDTO 是返回给前端的视图元数据。
type EntityViewDTO struct {
	ID          int64             `json:"id"`
	EntityID    int64             `json:"entity_id"`
	Name        string            `json:"name"`
	Scope       string            `json:"scope"`
	OwnerUID    int64             `json:"owner_uid"`
	ViewType    string            `json:"view_type"`
	Config      EntityViewConfig  `json:"config_json"`
	RoleIDs     []int64           `json:"role_ids"`
	IsDefault   bool              `json:"is_default"`
	Available   bool              `json:"available"`
	Issues      []string          `json:"issues"`
	FieldAccess map[string]string `json:"field_access"`
	CanEdit     bool              `json:"can_edit"`
	CanDelete   bool              `json:"can_delete"`
	CanClone    bool              `json:"can_clone"`
	CreateUID   int64             `json:"create_uid"`
	UpdateUID   int64             `json:"update_uid"`
	CreateTime  time.Time         `json:"create_time"`
	UpdateTime  time.Time         `json:"update_time"`
}

// EntityViewCatalog 返回来自列表布局的默认视图、可用保存视图和应默认打开的视图。
type EntityViewCatalog struct {
	EntityID        int64           `json:"entity_id"`
	DefaultView     EntityViewDTO   `json:"default_view"`
	Views           []EntityViewDTO `json:"views"`
	PreferredViewID int64           `json:"preferred_view_id"`
}

var viewFilterOperators = map[string]struct{}{
	"eq": {}, "ne": {}, "contains": {}, "not_contains": {},
	"in": {}, "not_in": {}, "gt": {}, "gte": {}, "lt": {}, "lte": {},
	"between": {}, "is_empty": {}, "is_not_empty": {},
}

func decodeViewConfig(raw model.JSONObject) (EntityViewConfig, error) {
	var config EntityViewConfig
	if len(raw) == 0 {
		config.Fields = []string{}
		return config, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return config, fmt.Errorf("%w：%v", ErrViewInvalid, err)
	}
	if err := jsoncodec.Unmarshal(encoded, &config); err != nil {
		return config, fmt.Errorf("%w：config_json 格式错误", ErrViewInvalid)
	}
	normalizeViewConfigSlices(&config)
	return config, nil
}

func encodeViewConfig(config EntityViewConfig) (model.JSONObject, error) {
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("%w：无法序列化视图配置", ErrViewInvalid)
	}
	var object model.JSONObject
	if err := jsoncodec.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("%w：无法解析视图配置", ErrViewInvalid)
	}
	return object, nil
}

func normalizeViewConfigSlices(config *EntityViewConfig) {
	if config.Fields == nil {
		config.Fields = []string{}
	}
	if config.FilterGroups == nil {
		config.FilterGroups = []EntityViewFilterGroup{}
	}
	if config.Sorts == nil {
		config.Sorts = []EntityViewSort{}
	}
	if config.GroupBy == nil {
		config.GroupBy = []string{}
	}
}

func normalizeEntityViewConfig(
	e *model.Entity,
	fields []model.EntityField,
	config EntityViewConfig,
	viewType string,
) (EntityViewConfig, error) {
	normalizeViewConfigSlices(&config)
	fieldMap := fieldIndex(fields)
	allFields := make([]string, 0, len(fields)+1)
	allFields = append(allFields, "title")
	allFields = append(allFields, displaySystemColumns...)
	for _, field := range fields {
		if field.Status == model.FieldStatusEnabled && field.Type != "masterDetail" {
			allFields = append(allFields, field.Field)
		}
	}
	allowed := make(map[string]struct{}, len(allFields))
	for _, field := range allFields {
		allowed[field] = struct{}{}
	}
	titleReadableField := e != nil && (e.TitleField == "" || e.TitleField == "title")

	if len(config.Fields) == 0 {
		if titleReadableField {
			config.Fields = append(config.Fields, "title")
		}
		for _, field := range fields {
			if field.Status == model.FieldStatusEnabled && field.Type != "masterDetail" {
				config.Fields = append(config.Fields, field.Field)
			}
		}
	}
	config.Fields = uniqueStrings(config.Fields)
	for _, field := range config.Fields {
		if _, ok := allowed[field]; !ok {
			return config, fmt.Errorf("%w：展示字段 %s 不存在或已停用", ErrViewInvalid, field)
		}
	}

	if config.FilterLogic == "" {
		config.FilterLogic = "and"
	}
	config.FilterLogic = strings.ToLower(strings.TrimSpace(config.FilterLogic))
	if config.FilterLogic != "and" && config.FilterLogic != "or" {
		return config, fmt.Errorf("%w：筛选组逻辑只能是 and 或 or", ErrViewInvalid)
	}
	if len(config.FilterGroups) > 10 {
		return config, fmt.Errorf("%w：筛选组不能超过 10 个", ErrViewInvalid)
	}
	for groupIndex := range config.FilterGroups {
		group := &config.FilterGroups[groupIndex]
		group.Logic = strings.ToLower(strings.TrimSpace(group.Logic))
		if group.Logic == "" {
			group.Logic = "and"
		}
		if group.Logic != "and" && group.Logic != "or" {
			return config, fmt.Errorf("%w：第 %d 个筛选组逻辑不合法", ErrViewInvalid, groupIndex+1)
		}
		if len(group.Filters) == 0 {
			return config, fmt.Errorf("%w：第 %d 个筛选组缺少条件", ErrViewInvalid, groupIndex+1)
		}
		if len(group.Filters) > 20 {
			return config, fmt.Errorf("%w：单个筛选组不能超过 20 条条件", ErrViewInvalid)
		}
		for filterIndex := range group.Filters {
			filter := &group.Filters[filterIndex]
			filter.Field = strings.TrimSpace(filter.Field)
			filter.Operator = strings.ToLower(strings.TrimSpace(filter.Operator))
			if _, ok := allowed[filter.Field]; !ok {
				return config, fmt.Errorf(
					"%w：筛选字段 %s 不存在或已停用",
					ErrViewInvalid,
					filter.Field,
				)
			}
			if _, ok := viewFilterOperators[filter.Operator]; !ok {
				return config, fmt.Errorf("%w：不支持的筛选操作 %s", ErrViewInvalid, filter.Operator)
			}
			if (filter.Operator == "in" || filter.Operator == "not_in") && len(filter.Values) == 0 {
				return config, fmt.Errorf("%w：%s 筛选缺少候选值", ErrViewInvalid, filter.Operator)
			}
			if filter.Operator == "between" && (filter.From == nil || filter.To == nil) {
				return config, fmt.Errorf("%w：between 筛选缺少起止值", ErrViewInvalid)
			}
		}
	}

	if len(config.Sorts) > 5 {
		return config, fmt.Errorf("%w：排序字段不能超过 5 个", ErrViewInvalid)
	}
	for index := range config.Sorts {
		config.Sorts[index].Field = strings.TrimSpace(config.Sorts[index].Field)
		config.Sorts[index].Direction = strings.ToLower(strings.TrimSpace(config.Sorts[index].Direction))
		if _, ok := allowed[config.Sorts[index].Field]; !ok {
			return config, fmt.Errorf(
				"%w：排序字段 %s 不存在或已停用",
				ErrViewInvalid,
				config.Sorts[index].Field,
			)
		}
		if config.Sorts[index].Direction == "" {
			config.Sorts[index].Direction = "asc"
		}
		if config.Sorts[index].Direction != "asc" && config.Sorts[index].Direction != "desc" {
			return config, fmt.Errorf("%w：排序方向只能是 asc 或 desc", ErrViewInvalid)
		}
	}
	if len(config.GroupBy) > 3 {
		return config, fmt.Errorf("%w：分组字段不能超过 3 个", ErrViewInvalid)
	}
	config.GroupBy = uniqueStrings(config.GroupBy)
	for _, field := range config.GroupBy {
		if _, ok := allowed[field]; !ok {
			return config, fmt.Errorf("%w：分组字段 %s 不存在或已停用", ErrViewInvalid, field)
		}
	}

	switch viewType {
	case ViewTypeList:
		config.Kanban = nil
		config.Calendar = nil
	case ViewTypeKanban:
		if config.Kanban == nil {
			return config, fmt.Errorf("%w：看板必须选择分列字段", ErrViewInvalid)
		}
		config.Kanban.Field = strings.TrimSpace(config.Kanban.Field)
		field, ok := fieldMap[config.Kanban.Field]
		if !ok || field.Status != model.FieldStatusEnabled || (field.Type != "select" && field.Type != "radio") {
			return config, fmt.Errorf("%w：看板分列字段必须是启用的单选字段", ErrViewInvalid)
		}
		config.Calendar = nil
	case ViewTypeCalendar:
		if config.Calendar == nil {
			return config, fmt.Errorf("%w：日历必须选择日期字段", ErrViewInvalid)
		}
		config.Calendar.DateField = strings.TrimSpace(config.Calendar.DateField)
		field, ok := fieldMap[config.Calendar.DateField]
		if !ok || field.Status != model.FieldStatusEnabled || (field.Type != "date" && field.Type != "datetime") {
			return config, fmt.Errorf("%w：日历字段必须是启用的日期或日期时间字段", ErrViewInvalid)
		}
		config.Kanban = nil
	default:
		return config, fmt.Errorf("%w：视图类型只能是 list、kanban 或 calendar", ErrViewInvalid)
	}
	return config, nil
}

func uniqueStrings(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func viewConfigIssues(
	config EntityViewConfig,
	e *model.Entity,
	fields []model.EntityField,
	visibility FieldVisibility,
) []string {
	issues := make([]string, 0)
	known := fieldIndex(fields)
	check := func(field, purpose string) {
		if field == "" || isDisplaySystemColumn(field) {
			return
		}
		if visibility.Restricts() {
			if field == "title" {
				if !EntityTitleReadable(visibility.policy, e, fields) {
					issues = append(issues, purpose+"当前不可用")
				}
				return
			}
			meta, ok := known[field]
			if !ok || meta.Status != model.FieldStatusEnabled || meta.Type == "masterDetail" ||
				!visibility.CanRead(field) {
				issues = append(issues, purpose+"当前不可用")
			}
			return
		}
		if field == "title" {
			if !EntityTitleReadable(visibility.policy, e, fields) {
				issues = append(issues, purpose+" title 当前不可读")
			}
			return
		}
		meta, ok := known[field]
		if !ok || meta.Status != model.FieldStatusEnabled || meta.Type == "masterDetail" {
			issues = append(issues, purpose+" "+field+" 不存在或已停用")
			return
		}
	}
	checkDisplay := func(field string) {
		if field == "" || isDisplaySystemColumn(field) {
			return
		}
		if field == "title" {
			if !EntityTitleReadable(visibility.policy, e, fields) && !visibility.Restricts() {
				issues = append(issues, "展示字段 title 当前不可读")
			}
			return
		}
		meta, ok := known[field]
		if !ok || meta.Status != model.FieldStatusEnabled || meta.Type == "masterDetail" {
			if visibility.Restricts() {
				issues = append(issues, "展示字段当前不可用")
			} else {
				issues = append(issues, "展示字段 "+field+" 不存在或已停用")
			}
		}
	}
	for _, field := range config.Fields {
		checkDisplay(field)
	}
	for groupIndex, group := range config.FilterGroups {
		if len(group.Filters) == 0 {
			issues = append(issues, fmt.Sprintf("筛选组 %d 缺少条件", groupIndex+1))
			continue
		}
		for _, filter := range group.Filters {
			check(filter.Field, "筛选字段")
		}
	}
	for _, sortItem := range config.Sorts {
		check(sortItem.Field, "排序字段")
	}
	for _, field := range config.GroupBy {
		check(field, "分组字段")
	}
	if config.Kanban != nil {
		check(config.Kanban.Field, "看板字段")
	}
	if config.Calendar != nil {
		check(config.Calendar.DateField, "日历字段")
	}
	if len(issues) == 0 {
		return []string{}
	}
	return uniqueStrings(issues)
}

func readableViewConfig(
	config EntityViewConfig,
	e *model.Entity,
	fields []model.EntityField,
	visibility FieldVisibility,
) EntityViewConfig {
	if !visibility.Restricts() {
		return config
	}
	known := fieldIndex(fields)
	isReadable := func(field string) bool {
		if isDisplaySystemColumn(field) {
			return true
		}
		if field == "title" {
			return EntityTitleReadable(visibility.policy, e, fields)
		}
		meta, ok := known[field]
		return ok &&
			meta.Status == model.FieldStatusEnabled &&
			meta.Type != "masterDetail" &&
			visibility.CanRead(field)
	}
	readable := make([]string, 0, len(config.Fields))
	for _, field := range config.Fields {
		if isReadable(field) {
			readable = append(readable, field)
		}
	}
	config.Fields = readable
	groups := make([]EntityViewFilterGroup, 0, len(config.FilterGroups))
	for _, group := range config.FilterGroups {
		filters := make([]EntityViewFilter, 0, len(group.Filters))
		for _, filter := range group.Filters {
			if isReadable(filter.Field) {
				filters = append(filters, filter)
			}
		}
		group.Filters = filters
		groups = append(groups, group)
	}
	config.FilterGroups = groups
	sorts := make([]EntityViewSort, 0, len(config.Sorts))
	for _, item := range config.Sorts {
		if isReadable(item.Field) {
			sorts = append(sorts, item)
		}
	}
	config.Sorts = sorts
	groupBy := make([]string, 0, len(config.GroupBy))
	for _, field := range config.GroupBy {
		if isReadable(field) {
			groupBy = append(groupBy, field)
		}
	}
	config.GroupBy = groupBy
	if config.Kanban != nil && !isReadable(config.Kanban.Field) {
		config.Kanban = nil
	}
	if config.Calendar != nil && !isReadable(config.Calendar.DateField) {
		config.Calendar = nil
	}
	return config
}

func viewFieldAccess(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid int64,
	isSuper bool,
) (map[string]string, error) {
	viewPolicy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_view")
	if err != nil {
		return nil, err
	}
	editPolicy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_edit")
	if err != nil {
		return nil, err
	}
	canEditErr := CanAccessEntity(db, e, uid, isSuper, "can_edit")
	if canEditErr != nil && !errors.Is(canEditErr, ErrNoPermission) {
		return nil, canEditErr
	}
	canEdit := canEditErr == nil
	access := make(map[string]string, len(fields)+1+len(displaySystemColumns))
	for _, name := range displaySystemColumns {
		access[name] = FieldAccessRead
	}
	readVisibility := NewFieldVisibility(viewPolicy, fields)
	if EntityTitleReadable(viewPolicy, e, fields) {
		if canEdit && editPolicy.CanWrite(e.TitleField) {
			access["title"] = FieldAccessEdit
		} else {
			access["title"] = FieldAccessRead
		}
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled || !readVisibility.CanRead(field.Field) {
			continue
		}
		if canEdit && editPolicy.CanWrite(field.Field) {
			access[field.Field] = FieldAccessEdit
		} else {
			access[field.Field] = FieldAccessRead
		}
	}
	return access, nil
}

// ListEntityViews 返回默认视图和当前账号可见的保存视图。
// asAdmin=true 时仅列出共享视图，个人视图始终只在应用端按用户隔离读取。
func ListEntityViews(
	db *gorm.DB,
	entityID, uid int64,
	isSuper bool,
	asAdmin bool,
) (*EntityViewCatalog, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if !asAdmin {
		if detail.Entity.Status != model.EntityStatusPublished {
			return nil, ErrEntityNotPublished
		}
		if err := CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
			return nil, err
		}
	}
	fieldAccess, err := viewFieldAccess(db, detail.Entity, detail.Fields, uid, isSuper)
	if err != nil {
		return nil, err
	}
	defaultView, err := defaultEntityViewDTO(db, detail, fieldAccess, uid, isSuper)
	if err != nil {
		return nil, err
	}

	query := db.Session(&gorm.Session{NewDB: true}).Where("entity_id = ?", entityID)
	if asAdmin {
		query = query.Where("scope = ?", ViewScopeShared)
	} else {
		roleIDs, roleErr := UserRoleIDs(db, uid)
		if roleErr != nil {
			return nil, roleErr
		}
		if len(roleIDs) > 0 {
			var sharedIDs []int64
			if err := db.Session(&gorm.Session{NewDB: true}).
				Model(&model.EntityViewGrant{}).
				Where("role_id IN ?", roleIDs).
				Distinct().
				Pluck("view_id", &sharedIDs).Error; err != nil {
				return nil, err
			}
			if isSuper {
				query = query.Where(
					"(scope = ? AND owner_uid = ?) OR scope = ?",
					ViewScopePersonal, uid, ViewScopeShared,
				)
			} else {
				query = query.Where(
					"(scope = ? AND owner_uid = ?) OR (scope = ? AND id IN ?)",
					ViewScopePersonal, uid, ViewScopeShared, sharedIDs,
				)
			}
		} else {
			if isSuper {
				query = query.Where(
					"(scope = ? AND owner_uid = ?) OR scope = ?",
					ViewScopePersonal, uid, ViewScopeShared,
				)
			} else {
				query = query.Where("scope = ? AND owner_uid = ?", ViewScopePersonal, uid)
			}
		}
	}
	var records []model.EntityView
	if err := query.Order("is_default DESC, update_time DESC, id ASC").Find(&records).Error; err != nil {
		return nil, err
	}

	policy, err := LoadRuntimeFieldPolicyForOperation(db, detail.Entity, detail.Fields, uid, isSuper, "can_view")
	if err != nil {
		return nil, err
	}
	visibility := NewFieldVisibility(policy, detail.Fields)
	catalog := &EntityViewCatalog{
		EntityID:    entityID,
		DefaultView: defaultView,
		Views:       make([]EntityViewDTO, 0, len(records)),
	}
	for _, record := range records {
		dto, dtoErr := buildEntityViewDTO(db, &record, detail, fieldAccess, uid, isSuper, asAdmin, visibility)
		if dtoErr != nil {
			return nil, dtoErr
		}
		catalog.Views = append(catalog.Views, dto)
		if dto.IsDefault && catalog.PreferredViewID == 0 && dto.Scope == ViewScopePersonal {
			catalog.PreferredViewID = dto.ID
		}
	}
	if catalog.PreferredViewID == 0 {
		for _, view := range catalog.Views {
			if view.IsDefault && view.Scope == ViewScopeShared {
				catalog.PreferredViewID = view.ID
				break
			}
		}
	}
	if catalog.PreferredViewID == 0 {
		catalog.PreferredViewID = defaultView.ID
	}
	return catalog, nil
}

func defaultEntityViewDTO(
	db *gorm.DB,
	detail *EntityDetail,
	fieldAccess map[string]string,
	uid int64,
	isSuper bool,
) (EntityViewDTO, error) {
	config := EntityViewConfig{
		Fields:       []string{},
		FilterLogic:  "and",
		FilterGroups: []EntityViewFilterGroup{},
		Sorts:        []EntityViewSort{},
		GroupBy:      []string{},
	}
	readable := make(map[string]struct{}, len(fieldAccess))
	for field := range fieldAccess {
		readable[field] = struct{}{}
	}
	if _, ok := readable["title"]; ok {
		config.Fields = append(config.Fields, "title")
	}
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled || field.Type == "masterDetail" {
			continue
		}
		if _, ok := readable[field.Field]; ok {
			config.Fields = append(config.Fields, field.Field)
		}
	}
	layout, err := GetLayout(db, detail.Entity.ID, "list")
	if err != nil && !errors.Is(err, ErrLayoutNotFound) {
		return EntityViewDTO{}, err
	}
	if err == nil && layout != nil {
		var layoutFields []map[string]any
		if raw, marshalErr := json.Marshal(layout.SchemaJSON["fields"]); marshalErr == nil {
			if unmarshalErr := jsoncodec.Unmarshal(raw, &layoutFields); unmarshalErr == nil {
				seen := make(map[string]struct{})
				config.Fields = config.Fields[:0]
				for _, item := range layoutFields {
					field, _ := item["field"].(string)
					if field == "" || item["visible"] == false {
						continue
					}
					if _, ok := readable[field]; !ok {
						continue
					}
					if _, duplicate := seen[field]; duplicate {
						continue
					}
					seen[field] = struct{}{}
					config.Fields = append(config.Fields, field)
					if direction, ok := item["defaultSort"].(string); ok &&
						(direction == "asc" || direction == "desc") {
						config.Sorts = append(config.Sorts, EntityViewSort{Field: field, Direction: direction})
					}
					if group, ok := item["group"].(string); ok && strings.TrimSpace(group) != "" {
						config.GroupBy = append(config.GroupBy, field)
					}
				}
				config.GroupBy = uniqueStrings(config.GroupBy)
			}
		}
	}
	now := detail.Entity.UpdateTime
	return EntityViewDTO{
		ID:          0,
		EntityID:    detail.Entity.ID,
		Name:        "默认视图",
		Scope:       "default",
		ViewType:    ViewTypeList,
		Config:      config,
		RoleIDs:     []int64{},
		IsDefault:   true,
		Available:   true,
		Issues:      []string{},
		FieldAccess: fieldAccess,
		CreateTime:  now,
		UpdateTime:  now,
	}, nil
}

func buildEntityViewDTO(
	db *gorm.DB,
	record *model.EntityView,
	detail *EntityDetail,
	fieldAccess map[string]string,
	uid int64,
	isSuper bool,
	asAdmin bool,
	visibility FieldVisibility,
) (EntityViewDTO, error) {
	config, err := decodeViewConfig(record.ConfigJSON)
	if err != nil {
		return EntityViewDTO{}, err
	}
	roleIDs, err := entityViewRoleIDs(db, record.ID)
	if err != nil {
		return EntityViewDTO{}, err
	}
	dto := EntityViewDTO{
		ID:          record.ID,
		EntityID:    record.EntityID,
		Name:        record.Name,
		Scope:       record.Scope,
		OwnerUID:    record.OwnerUID,
		ViewType:    record.ViewType,
		Config:      config,
		RoleIDs:     roleIDs,
		IsDefault:   record.IsDefault,
		Available:   true,
		Issues:      []string{},
		FieldAccess: fieldAccess,
		CanClone:    true,
		CreateUID:   record.CreateUID,
		UpdateUID:   record.UpdateUID,
		CreateTime:  record.CreateTime,
		UpdateTime:  record.UpdateTime,
	}
	dto.CanEdit = record.Scope == ViewScopePersonal && record.OwnerUID == uid
	dto.CanDelete = dto.CanEdit
	if asAdmin {
		dto.CanEdit = record.Scope == ViewScopeShared
		dto.CanDelete = record.Scope == ViewScopeShared
	}
	dto.Config = readableViewConfig(config, detail.Entity, detail.Fields, visibility)
	issues := viewConfigIssues(config, detail.Entity, detail.Fields, visibility)
	if len(issues) > 0 {
		dto.Available = false
		dto.Issues = issues
	}
	return dto, nil
}

func entityViewRoleIDs(db *gorm.DB, viewID int64) ([]int64, error) {
	ids := make([]int64, 0)
	err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityViewGrant{}).
		Where("view_id = ?", viewID).
		Order("role_id ASC").
		Pluck("role_id", &ids).Error
	return ids, err
}

func loadAccessibleEntityView(
	db *gorm.DB,
	entityID, viewID, uid int64,
	isSuper bool,
	asAdmin bool,
) (*model.EntityView, *EntityDetail, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, nil, err
	}
	if !asAdmin {
		if detail.Entity.Status != model.EntityStatusPublished {
			return nil, nil, ErrEntityNotPublished
		}
		if err := CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
			return nil, nil, err
		}
	}
	var view model.EntityView
	if err := db.Session(&gorm.Session{NewDB: true}).
		Where("id = ? AND entity_id = ?", viewID, entityID).
		First(&view).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrViewNotFound
		}
		return nil, nil, err
	}
	if asAdmin {
		if view.Scope != ViewScopeShared {
			return nil, nil, ErrViewNotFound
		}
		return &view, detail, nil
	}
	if view.Scope == ViewScopePersonal {
		if view.OwnerUID != uid {
			return nil, nil, ErrViewNotFound
		}
		return &view, detail, nil
	}
	if isSuper {
		return &view, detail, nil
	}
	roleIDs, err := UserRoleIDs(db, uid)
	if err != nil {
		return nil, nil, err
	}
	if len(roleIDs) == 0 {
		return nil, nil, ErrViewNotFound
	}
	var granted int64
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityViewGrant{}).
		Where("view_id = ? AND role_id IN ?", view.ID, roleIDs).
		Count(&granted).Error; err != nil {
		return nil, nil, err
	}
	if granted == 0 {
		return nil, nil, ErrViewNotFound
	}
	return &view, detail, nil
}

func validateEntityViewRoles(db *gorm.DB, roleIDs []int64) ([]int64, error) {
	roleIDs = normalizeIDList(roleIDs)
	if len(roleIDs) == 0 {
		return []int64{}, nil
	}
	var count int64
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.Role{}).
		Where("id IN ? AND status = ?", roleIDs, 1).
		Count(&count).Error; err != nil {
		return nil, err
	}
	if count != int64(len(roleIDs)) {
		return nil, fmt.Errorf("%w：共享视图角色不存在或已停用", ErrViewInvalid)
	}
	return roleIDs, nil
}

func normalizeIDList(values []int64) []int64 {
	result := make([]int64, 0, len(values))
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

// CreateEntityView 新建个人或共享视图并记录字段级审计。
func CreateEntityView(
	db *gorm.DB,
	entityID, uid int64,
	isSuper bool,
	asAdmin bool,
	input EntityViewInput,
) (*EntityViewDTO, error) {
	return createEntityView(db, entityID, uid, isSuper, asAdmin, input, nil)
}

func createEntityView(
	db *gorm.DB,
	entityID, uid int64,
	isSuper bool,
	asAdmin bool,
	input EntityViewInput,
	source *model.EntityView,
) (*EntityViewDTO, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if !asAdmin {
		if detail.Entity.Status != model.EntityStatusPublished {
			return nil, ErrEntityNotPublished
		}
		if err := CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
			return nil, err
		}
		input.Scope = ViewScopePersonal
		input.RoleIDs = nil
	} else {
		input.Scope = ViewScopeShared
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, fmt.Errorf("%w：视图名称不能为空", ErrViewInvalid)
	}
	if len([]rune(name)) > 128 {
		return nil, fmt.Errorf("%w：视图名称不能超过 128 个字符", ErrViewInvalid)
	}
	if input.ViewType == "" && source != nil {
		input.ViewType = source.ViewType
	}
	if input.ViewType == "" {
		input.ViewType = ViewTypeList
	}
	config := input.Config
	if source != nil {
		config, err = decodeViewConfig(source.ConfigJSON)
		if err != nil {
			return nil, err
		}
	}
	config, err = normalizeEntityViewConfig(detail.Entity, detail.Fields, config, input.ViewType)
	if err != nil {
		return nil, err
	}
	roleIDs := []int64{}
	if asAdmin {
		roleIDs, err = validateEntityViewRoles(db, input.RoleIDs)
		if err != nil {
			return nil, err
		}
	}
	stored, err := encodeViewConfig(config)
	if err != nil {
		return nil, err
	}

	ownerUID := int64(0)
	if input.Scope == ViewScopePersonal {
		ownerUID = uid
	}
	var saved model.EntityView
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		var duplicate int64
		if err := tx.Session(&gorm.Session{NewDB: true}).
			Model(&model.EntityView{}).
			Where(
				"entity_id = ? AND scope = ? AND owner_uid = ? AND name = ?",
				entityID, input.Scope, ownerUID, name,
			).
			Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			return ErrViewNameConflict
		}
		if input.IsDefault {
			if err := clearDefaultEntityViews(tx, entityID, input.Scope, ownerUID, 0, uid); err != nil {
				return err
			}
		}
		saved = model.EntityView{
			EntityID:   entityID,
			Name:       name,
			Scope:      input.Scope,
			OwnerUID:   ownerUID,
			ViewType:   input.ViewType,
			ConfigJSON: stored,
			IsDefault:  input.IsDefault,
			CreateUID:  uid,
			UpdateUID:  uid,
		}
		if err := tx.Create(&saved).Error; err != nil {
			return mapEntityViewWriteError(err)
		}
		if input.Scope == ViewScopeShared && len(roleIDs) > 0 {
			grants := make([]model.EntityViewGrant, 0, len(roleIDs))
			for _, roleID := range roleIDs {
				grants = append(grants, model.EntityViewGrant{ViewID: saved.ID, RoleID: roleID})
			}
			if err := tx.Create(&grants).Error; err != nil {
				return err
			}
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), saved.ID,
			model.LogEventAdd, "view", "", name, uid,
		); err != nil {
			return err
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), saved.ID,
			model.LogEventAdd, "view_type", "", saved.ViewType, uid,
		); err != nil {
			return err
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), saved.ID,
			model.LogEventAdd, "is_default", "", fmt.Sprint(saved.IsDefault), uid,
		); err != nil {
			return err
		}
		if input.Scope == ViewScopeShared {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), saved.ID,
				model.LogEventAdd, "role_ids", "", int64sText(roleIDs), uid,
			); err != nil {
				return err
			}
		}
		return audit.Record(
			tx, model.EntityView{}.TableName(), saved.ID,
			model.LogEventAdd, "config_json", "", viewAuditValue(stored), uid,
		)
	})
	if err != nil {
		return nil, err
	}
	return entityViewDTOAfterWrite(db, &saved, detail, uid, isSuper, asAdmin)
}

func mapEntityViewWriteError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if strings.Contains(pgErr.ConstraintName, "default") {
			return ErrViewVersionConflict
		}
		return ErrViewNameConflict
	}
	return err
}

func clearDefaultEntityViews(
	tx *gorm.DB,
	entityID int64,
	scope string,
	ownerUID, excludeID, uid int64,
) error {
	query := tx.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityView{}).
		Where("entity_id = ? AND scope = ? AND is_default = true", entityID, scope)
	if scope == ViewScopePersonal {
		query = query.Where("owner_uid = ?", ownerUID)
	}
	if excludeID > 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var previous []model.EntityView
	if err := query.Find(&previous).Error; err != nil {
		return err
	}
	for _, view := range previous {
		if err := tx.Model(&model.EntityView{}).
			Where("id = ?", view.ID).
			Updates(map[string]any{"is_default": false, "update_uid": uid, "update_time": time.Now()}).Error; err != nil {
			return err
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventUpdate, "is_default", "true", "false", uid,
		); err != nil {
			return err
		}
	}
	return nil
}

// UpdateEntityView 修订当前账号可维护的视图，支持预期更新时间冲突检测。
func UpdateEntityView(
	db *gorm.DB,
	entityID, viewID, uid int64,
	isSuper bool,
	asAdmin bool,
	input EntityViewInput,
) (*EntityViewDTO, error) {
	view, detail, err := loadAccessibleEntityView(db, entityID, viewID, uid, isSuper, asAdmin)
	if err != nil {
		return nil, err
	}
	if asAdmin {
		if view.Scope != ViewScopeShared {
			return nil, ErrNoPermission
		}
	} else if view.Scope != ViewScopePersonal || view.OwnerUID != uid {
		return nil, ErrNoPermission
	}
	if input.ExpectedUpdateTime != "" {
		expected, parseErr := time.Parse(time.RFC3339Nano, input.ExpectedUpdateTime)
		if parseErr != nil {
			return nil, fmt.Errorf("%w：expected_update_time 格式不正确", ErrViewInvalid)
		}
		if !expected.Equal(view.UpdateTime) {
			return nil, ErrViewVersionConflict
		}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, fmt.Errorf("%w：视图名称不能为空", ErrViewInvalid)
	}
	if len([]rune(name)) > 128 {
		return nil, fmt.Errorf("%w：视图名称不能超过 128 个字符", ErrViewInvalid)
	}
	viewType := input.ViewType
	if viewType == "" {
		viewType = view.ViewType
	}
	config := input.Config
	if config.Fields == nil && len(config.FilterGroups) == 0 && len(config.Sorts) == 0 &&
		len(config.GroupBy) == 0 && config.FilterLogic == "" &&
		config.Kanban == nil && config.Calendar == nil {
		oldConfig, decodeErr := decodeViewConfig(view.ConfigJSON)
		if decodeErr != nil {
			return nil, decodeErr
		}
		config = oldConfig
	}
	config, err = normalizeEntityViewConfig(detail.Entity, detail.Fields, config, viewType)
	if err != nil {
		return nil, err
	}
	stored, err := encodeViewConfig(config)
	if err != nil {
		return nil, err
	}
	roleIDs := []int64{}
	updateRoles := false
	if asAdmin && view.Scope == ViewScopeShared {
		roleIDs, err = validateEntityViewRoles(db, input.RoleIDs)
		if err != nil {
			return nil, err
		}
		updateRoles = true
	}
	oldRoles, err := entityViewRoleIDs(db, view.ID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if !now.After(view.UpdateTime) {
		now = view.UpdateTime.Add(time.Microsecond)
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		var duplicate int64
		if err := tx.Session(&gorm.Session{NewDB: true}).
			Model(&model.EntityView{}).
			Where(
				"entity_id = ? AND scope = ? AND owner_uid = ? AND name = ? AND id <> ?",
				entityID, view.Scope, view.OwnerUID, name, view.ID,
			).
			Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			return ErrViewNameConflict
		}
		if input.IsDefault {
			if err := clearDefaultEntityViews(tx, entityID, view.Scope, view.OwnerUID, view.ID, uid); err != nil {
				return err
			}
		}
		result := tx.Model(&model.EntityView{}).
			Where("id = ? AND update_time = ?", view.ID, view.UpdateTime).
			Updates(map[string]any{
				"name": name, "view_type": viewType, "config_json": stored,
				"is_default": input.IsDefault, "update_uid": uid, "update_time": now,
			})
		if result.Error != nil {
			return mapEntityViewWriteError(result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrViewVersionConflict
		}
		if updateRoles {
			if err := tx.Where("view_id = ?", view.ID).Delete(&model.EntityViewGrant{}).Error; err != nil {
				return err
			}
			if len(roleIDs) > 0 {
				grants := make([]model.EntityViewGrant, 0, len(roleIDs))
				for _, roleID := range roleIDs {
					grants = append(grants, model.EntityViewGrant{ViewID: view.ID, RoleID: roleID})
				}
				if err := tx.Create(&grants).Error; err != nil {
					return err
				}
			}
		}
		if view.Name != name {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventUpdate, "name", view.Name, name, uid,
			); err != nil {
				return err
			}
		}
		if view.ViewType != viewType {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventUpdate, "view_type", view.ViewType, viewType, uid,
			); err != nil {
				return err
			}
		}
		if !sameJSONValue(view.ConfigJSON, map[string]any(stored)) {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventUpdate, "config_json", viewAuditValue(view.ConfigJSON), viewAuditValue(stored), uid,
			); err != nil {
				return err
			}
		}
		if view.IsDefault != input.IsDefault {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventUpdate, "is_default",
				fmt.Sprint(view.IsDefault), fmt.Sprint(input.IsDefault), uid,
			); err != nil {
				return err
			}
		}
		if updateRoles && !sameInt64Slice(oldRoles, roleIDs) {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventUpdate, "role_ids", int64sText(oldRoles), int64sText(roleIDs), uid,
			); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := db.First(view, view.ID).Error; err != nil {
		return nil, err
	}
	return entityViewDTOAfterWrite(db, view, detail, uid, isSuper, asAdmin)
}

func sameInt64Slice(left, right []int64) bool {
	left = normalizeIDList(left)
	right = normalizeIDList(right)
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func int64sText(values []int64) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, fmt.Sprint(value))
	}
	return strings.Join(parts, ",")
}

func viewAuditValue(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

func entityViewDTOAfterWrite(
	db *gorm.DB,
	view *model.EntityView,
	detail *EntityDetail,
	uid int64,
	isSuper bool,
	asAdmin bool,
) (*EntityViewDTO, error) {
	fieldAccess, err := viewFieldAccess(db, detail.Entity, detail.Fields, uid, isSuper)
	if err != nil {
		return nil, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(db, detail.Entity, detail.Fields, uid, isSuper, "can_view")
	if err != nil {
		return nil, err
	}
	dto, err := buildEntityViewDTO(
		db, view, detail, fieldAccess, uid, isSuper, asAdmin,
		NewFieldVisibility(policy, detail.Fields),
	)
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

// DeleteEntityView 删除当前账号可维护的视图。
func DeleteEntityView(
	db *gorm.DB,
	entityID, viewID, uid int64,
	isSuper bool,
	asAdmin bool,
) error {
	view, _, err := loadAccessibleEntityView(db, entityID, viewID, uid, isSuper, asAdmin)
	if err != nil {
		return err
	}
	if asAdmin {
		if view.Scope != ViewScopeShared {
			return ErrNoPermission
		}
	} else if view.Scope != ViewScopePersonal || view.OwnerUID != uid {
		return ErrNoPermission
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		oldRoles, roleErr := entityViewRoleIDs(tx, view.ID)
		if roleErr != nil {
			return roleErr
		}
		if err := tx.Where("view_id = ?", view.ID).Delete(&model.EntityViewGrant{}).Error; err != nil {
			return err
		}
		result := tx.Where("id = ?", view.ID).Delete(&model.EntityView{}).Error
		if result != nil {
			return result
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventDelete, "view", view.Name, "", uid,
		); err != nil {
			return err
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventDelete, "view_type", view.ViewType, "", uid,
		); err != nil {
			return err
		}
		if err := audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventDelete, "is_default", fmt.Sprint(view.IsDefault), "", uid,
		); err != nil {
			return err
		}
		if view.Scope == ViewScopeShared {
			if err := audit.Record(
				tx, model.EntityView{}.TableName(), view.ID,
				model.LogEventDelete, "role_ids", int64sText(oldRoles), "", uid,
			); err != nil {
				return err
			}
		}
		return audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventDelete, "config_json", viewAuditValue(view.ConfigJSON), "", uid,
		)
	})
}

// CloneEntityView 复制视图结构和查询配置，不复制原视图的角色授权。
func CloneEntityView(
	db *gorm.DB,
	entityID, viewID, uid int64,
	isSuper bool,
	asAdmin bool,
	input EntityViewInput,
) (*EntityViewDTO, error) {
	source, _, err := loadAccessibleEntityView(db, entityID, viewID, uid, isSuper, asAdmin)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = source.Name + " 副本"
	}
	input.ViewType = source.ViewType
	input.IsDefault = false
	input.ExpectedUpdateTime = ""
	if !asAdmin {
		input.RoleIDs = nil
	}
	return createEntityView(db, entityID, uid, isSuper, asAdmin, input, source)
}

// SetDefaultEntityView 设置当前作用域的默认打开视图。
func SetDefaultEntityView(
	db *gorm.DB,
	entityID, viewID, uid int64,
	isSuper bool,
	asAdmin bool,
	expectedUpdateTime string,
) (*EntityViewDTO, error) {
	view, detail, err := loadAccessibleEntityView(db, entityID, viewID, uid, isSuper, asAdmin)
	if err != nil {
		return nil, err
	}
	if asAdmin {
		if view.Scope != ViewScopeShared {
			return nil, ErrNoPermission
		}
	} else if view.Scope != ViewScopePersonal || view.OwnerUID != uid {
		return nil, ErrNoPermission
	}
	if expectedUpdateTime != "" {
		expected, parseErr := time.Parse(time.RFC3339Nano, expectedUpdateTime)
		if parseErr != nil {
			return nil, fmt.Errorf("%w：expected_update_time 格式不正确", ErrViewInvalid)
		}
		if !expected.Equal(view.UpdateTime) {
			return nil, ErrViewVersionConflict
		}
	}
	now := time.Now().UTC()
	if !now.After(view.UpdateTime) {
		now = view.UpdateTime.Add(time.Microsecond)
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		if err := clearDefaultEntityViews(tx, entityID, view.Scope, view.OwnerUID, view.ID, uid); err != nil {
			return err
		}
		result := tx.Model(&model.EntityView{}).
			Where("id = ? AND update_time = ?", view.ID, view.UpdateTime).
			Updates(map[string]any{"is_default": true, "update_uid": uid, "update_time": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrViewVersionConflict
		}
		return audit.Record(
			tx, model.EntityView{}.TableName(), view.ID,
			model.LogEventUpdate, "is_default", "false", "true", uid,
		)
	})
	if err != nil {
		return nil, err
	}
	if err := db.First(view, view.ID).Error; err != nil {
		return nil, err
	}
	return entityViewDTOAfterWrite(db, view, detail, uid, isSuper, asAdmin)
}

// ListEntityViewRecords 按保存的视图配置查询记录，并在每次读取时重新应用当前权限。
func ListEntityViewRecords(
	db *gorm.DB,
	entityID, viewID, uid, deptID int64,
	isSuper bool,
	page, limit int,
	keyword string,
) (RecordPage, error) {
	view, detail, err := loadAccessibleEntityView(db, entityID, viewID, uid, isSuper, false)
	if err != nil {
		return RecordPage{}, err
	}
	if err := CanAccessEntity(db, detail.Entity, uid, isSuper, "can_view"); err != nil {
		return RecordPage{}, err
	}
	if err := rejectDraftData(detail.Entity); err != nil {
		return RecordPage{}, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(
		db, detail.Entity, detail.Fields, uid, isSuper, "can_view",
	)
	if err != nil {
		return RecordPage{}, err
	}
	visibility := NewFieldVisibility(policy, detail.Fields)
	config, err := decodeViewConfig(view.ConfigJSON)
	if err != nil {
		return RecordPage{}, err
	}
	if issues := viewConfigIssues(config, detail.Entity, detail.Fields, visibility); len(issues) > 0 {
		return RecordPage{}, fmt.Errorf("%w：%s", ErrViewUnavailable, strings.Join(issues, "；"))
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 20
	}
	table := EntityTableName(detail.Entity.APIName)
	query := recordScope(
		db, detail.Entity, uid, deptID, isSuper,
	).Table(table).Where("is_deleted = 0")
	query, err = applyEntityKeyword(db, query, detail.Entity, detail.Fields, policy, keyword)
	if err != nil {
		return RecordPage{}, err
	}
	query, err = applyEntityViewFilters(query, detail.Fields, config.FilterGroups)
	if err != nil {
		return RecordPage{}, err
	}
	result := RecordPage{List: make([]map[string]any, 0)}
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	order := buildEntityViewOrder(config.Sorts, detail.Fields)
	if err := query.Order(order).Offset((page - 1) * limit).Limit(limit).Find(&result.List).Error; err != nil {
		return result, err
	}
	readableFields := visibility.ReadableFields(detail.Fields)
	for _, row := range result.List {
		normalizeRowForFields(row, readableFields)
		removeRestrictedFields(policy, detail.Fields, row)
		if !EntityTitleReadable(policy, detail.Entity, detail.Fields) {
			delete(row, "title")
		}
	}
	if err := resolveLookupTitles(
		db, readableFields, detail.Relations, result.List, uid, deptID, isSuper,
	); err != nil {
		return result, err
	}
	if err := resolveRecordAuditLabels(db, result.List); err != nil {
		return result, err
	}
	return result, nil
}

func applyEntityViewFilters(
	query *gorm.DB,
	fields []model.EntityField,
	groups []EntityViewFilterGroup,
) (*gorm.DB, error) {
	for _, group := range groups {
		if len(group.Filters) == 0 {
			return nil, fmt.Errorf("%w：筛选组缺少条件", ErrViewUnavailable)
		}
		parts := make([]string, 0, len(group.Filters))
		vars := make([]any, 0, len(group.Filters)*2)
		for _, filter := range group.Filters {
			expression, err := entityViewFilterExpression(fields, filter)
			if err != nil {
				return nil, err
			}
			parts = append(parts, expression.SQL)
			vars = append(vars, expression.Vars...)
		}
		joiner := " AND "
		if group.Logic == "or" {
			joiner = " OR "
		}
		query = query.Where(clause.Expr{
			SQL:  "(" + strings.Join(parts, joiner) + ")",
			Vars: vars,
		})
	}
	return query, nil
}

func entityViewFilterExpression(
	fields []model.EntityField,
	filter EntityViewFilter,
) (clause.Expr, error) {
	column, err := entityViewFilterColumn(filter.Field, fields)
	if err != nil {
		return clause.Expr{}, err
	}
	switch filter.Operator {
	case "eq":
		if filter.Value == nil {
			return clause.Expr{SQL: "(" + column + " IS NULL)"}, nil
		}
		return clause.Expr{
			SQL:  "(" + column + " = ?)",
			Vars: []any{filterQueryValue(filter.Value)},
		}, nil
	case "ne":
		if filter.Value == nil {
			return clause.Expr{SQL: "(" + column + " IS NOT NULL)"}, nil
		}
		return clause.Expr{
			SQL:  "(" + column + " <> ?)",
			Vars: []any{filterQueryValue(filter.Value)},
		}, nil
	case "contains", "not_contains":
		operator := "ILIKE"
		if filter.Operator == "not_contains" {
			operator = "NOT ILIKE"
		}
		return clause.Expr{
			SQL:  "(CAST(" + column + " AS TEXT) " + operator + " ?)",
			Vars: []any{"%" + fmt.Sprint(filterQueryValue(filter.Value)) + "%"},
		}, nil
	case "in", "not_in":
		values := make([]any, 0, len(filter.Values))
		for _, value := range filter.Values {
			values = append(values, filterQueryValue(value))
		}
		operator := "IN"
		if filter.Operator == "not_in" {
			operator = "NOT IN"
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
		return clause.Expr{
			SQL:  "(" + column + " " + operator + " (" + placeholders + "))",
			Vars: values,
		}, nil
	case "gt", "gte", "lt", "lte":
		operator := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[filter.Operator]
		return clause.Expr{
			SQL:  "(" + column + " " + operator + " ?)",
			Vars: []any{filterQueryValue(filter.Value)},
		}, nil
	case "between":
		if filter.From == nil || filter.To == nil {
			return clause.Expr{}, fmt.Errorf("%w：between 缺少起止值", ErrViewInvalid)
		}
		return clause.Expr{
			SQL:  "(" + column + " >= ? AND " + column + " <= ?)",
			Vars: []any{filterQueryValue(*filter.From), filterQueryValue(*filter.To)},
		}, nil
	case "is_empty":
		return clause.Expr{
			SQL: "(" + column + " IS NULL OR CAST(" + column + " AS TEXT) = '')",
		}, nil
	case "is_not_empty":
		return clause.Expr{
			SQL: "(" + column + " IS NOT NULL AND CAST(" + column + " AS TEXT) <> '')",
		}, nil
	default:
		return clause.Expr{}, fmt.Errorf("%w：不支持的筛选操作 %s", ErrViewInvalid, filter.Operator)
	}
}

func entityViewFilterColumn(name string, fields []model.EntityField) (string, error) {
	if name == "title" || isDisplaySystemColumn(name) {
		return name, nil
	}
	for _, field := range fields {
		if field.Field != name || field.Status != model.FieldStatusEnabled {
			continue
		}
		switch field.Type {
		case "lookup":
			return field.Field + "_id", nil
		case "datetimerange":
			return field.Field + "_start", nil
		case "location":
			return field.Field + "_lng", nil
		case "masterDetail":
			return "", fmt.Errorf("%w：子表字段不能筛选", ErrViewInvalid)
		default:
			return field.Field, nil
		}
	}
	return "", fmt.Errorf("%w：筛选字段 %s 不存在或已停用", ErrViewInvalid, name)
}

func buildEntityViewOrder(sorts []EntityViewSort, fields []model.EntityField) string {
	orders := make([]string, 0, len(sorts)+1)
	for _, item := range sorts {
		column := safeOrderColumn(item.Field, fields)
		if column == "" {
			continue
		}
		direction := "asc"
		if item.Direction == "desc" {
			direction = "desc"
		}
		orders = append(orders, column+" "+direction)
	}
	if len(orders) == 0 {
		orders = append(orders, "update_time desc")
	}
	orders = append(orders, "id asc")
	return strings.Join(orders, ", ")
}
