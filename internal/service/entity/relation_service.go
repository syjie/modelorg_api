package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func quoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// RelationGraphEdge 是关系图中的一条有向关系。
type RelationGraphEdge struct {
	RelationID          int64  `json:"relation_id"`
	SourceEntityID      int64  `json:"source_entity_id"`
	SourceEntityName    string `json:"source_entity_name"`
	TargetEntityID      int64  `json:"target_entity_id"`
	TargetEntityName    string `json:"target_entity_name"`
	Type                string `json:"type"`
	Field               string `json:"field"`
	Direction           string `json:"direction"`
	Cardinality         string `json:"cardinality"`
	RelationName        string `json:"relation_name"`
	InverseRelationName string `json:"inverse_relation_name"`
	TitleField          string `json:"title_field"`
	CascadeDelete       bool   `json:"cascade_delete"`
	ReferenceCount      int64  `json:"reference_count"`
}

// RelationGraph 是当前实体为中心的关系图和列表替代视图共用的数据。
type RelationGraph struct {
	EntityID      int64               `json:"entity_id"`
	EntityName    string              `json:"entity_name"`
	OutgoingCount int                 `json:"outgoing_count"`
	IncomingCount int                 `json:"incoming_count"`
	Edges         []RelationGraphEdge `json:"edges"`
}

// RelationCandidatePage 是按目标权限与关系过滤条件求交集后的候选记录。
type RelationCandidatePage struct {
	RelationID       int64          `json:"relation_id"`
	TargetEntityID   int64          `json:"target_entity_id"`
	TargetEntityName string         `json:"target_entity_name"`
	TitleField       string         `json:"title_field"`
	TitleFieldLabel  string         `json:"title_field_label"`
	Filters          map[string]any `json:"filters"`
	Records          RecordPage     `json:"records"`
}

// GetRelationGraph 返回以当前实体为中心的双向关系列表及引用数量。
func GetRelationGraph(db *gorm.DB, entityID int64) (*RelationGraph, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	var incoming []model.EntityRelation
	if err := db.Where("target_entity_id = ?", entityID).
		Order("id ASC").Find(&incoming).Error; err != nil {
		return nil, err
	}
	entityIDs := map[int64]struct{}{entityID: {}}
	for _, relation := range detail.Relations {
		entityIDs[relation.TargetEntityID] = struct{}{}
	}
	for _, relation := range incoming {
		entityIDs[relation.EntityID] = struct{}{}
	}
	ids := make([]int64, 0, len(entityIDs))
	for id := range entityIDs {
		ids = append(ids, id)
	}
	var entities []model.Entity
	if err := db.Where("id IN ?", ids).Find(&entities).Error; err != nil {
		return nil, err
	}
	entityByID := make(map[int64]model.Entity, len(entities))
	for _, entity := range entities {
		entityByID[entity.ID] = entity
	}
	fieldIDs := make([]int64, 0, len(detail.Relations)+len(incoming))
	for _, relation := range append(append([]model.EntityRelation{}, detail.Relations...), incoming...) {
		if relation.FieldID > 0 {
			fieldIDs = append(fieldIDs, relation.FieldID)
		}
	}
	var fields []model.EntityField
	if len(fieldIDs) > 0 {
		if err := db.Where("id IN ?", fieldIDs).Find(&fields).Error; err != nil {
			return nil, err
		}
	}
	fieldByID := make(map[int64]model.EntityField, len(fields))
	for _, field := range fields {
		fieldByID[field.ID] = field
	}
	edges := make([]RelationGraphEdge, 0, len(detail.Relations)+len(incoming))
	for _, relation := range detail.Relations {
		edge, edgeErr := relationGraphEdge(db, relation, "outgoing", entityByID, fieldByID)
		if edgeErr != nil {
			return nil, edgeErr
		}
		edges = append(edges, edge)
	}
	for _, relation := range incoming {
		edge, edgeErr := relationGraphEdge(db, relation, "incoming", entityByID, fieldByID)
		if edgeErr != nil {
			return nil, edgeErr
		}
		edges = append(edges, edge)
	}
	return &RelationGraph{
		EntityID:      entityID,
		EntityName:    detail.Entity.Name,
		OutgoingCount: len(detail.Relations),
		IncomingCount: len(incoming),
		Edges:         edges,
	}, nil
}

func relationGraphEdge(
	db *gorm.DB,
	relation model.EntityRelation,
	direction string,
	entities map[int64]model.Entity,
	fields map[int64]model.EntityField,
) (RelationGraphEdge, error) {
	source := entities[relation.EntityID]
	target := entities[relation.TargetEntityID]
	fieldCode := ""
	if field, exists := fields[relation.FieldID]; exists {
		fieldCode = field.Field
	}
	cardinality := "many-to-one"
	countQuery := db.Table(EntityTableName(source.APIName)).Where("is_deleted = 0")
	if IsMasterDetailRelationType(relation.Type) {
		cardinality = "one-to-many"
		countQuery = db.Table(EntityTableName(target.APIName)).Where("is_deleted = 0")
		countQuery = countQuery.Where("master_id <> 0")
	} else if fieldCode != "" {
		countQuery = countQuery.Where(quoteIdentifier(fieldCode+"_id") + " <> 0")
	}
	var count int64
	if source.ID > 0 && target.ID > 0 && source.Status != model.EntityStatusDraft && target.Status != model.EntityStatusDraft &&
		(fieldCode != "" || IsMasterDetailRelationType(relation.Type)) {
		if err := countQuery.Count(&count).Error; err != nil {
			return RelationGraphEdge{}, err
		}
	}
	return RelationGraphEdge{
		RelationID: relation.ID, SourceEntityID: relation.EntityID,
		SourceEntityName: source.Name, TargetEntityID: relation.TargetEntityID,
		TargetEntityName: target.Name, Type: relation.Type, Field: fieldCode,
		Direction: direction, Cardinality: cardinality,
		RelationName: relation.RelationName, InverseRelationName: relation.InverseRelationName,
		TitleField: relation.TitleField, CascadeDelete: relation.CascadeDelete,
		ReferenceCount: count,
	}, nil
}

// RelationPreviewPrincipal 是一个参与查找候选范围交集的身份。
type RelationPreviewPrincipal struct {
	UID     int64
	DeptID  int64
	IsSuper bool
}

// PreviewRelationCandidates 返回目标权限、软删除状态和配置过滤条件的交集。
func PreviewRelationCandidates(
	db *gorm.DB,
	sourceEntityID, relationID, uid, deptID int64,
	isSuper bool,
	keyword string,
	page, limit int,
	sourceFields ...string,
) (*RelationCandidatePage, error) {
	return PreviewRelationCandidatesForPrincipals(
		db, sourceEntityID, relationID,
		[]RelationPreviewPrincipal{{UID: uid, DeptID: deptID, IsSuper: isSuper}},
		keyword, page, limit, sourceFields...,
	)
}

// PreviewRelationCandidatesForPrincipals 返回所有身份均可读取的查找候选交集。
func PreviewRelationCandidatesForPrincipals(
	db *gorm.DB,
	sourceEntityID, relationID int64,
	principals []RelationPreviewPrincipal,
	keyword string,
	page, limit int,
	sourceFields ...string,
) (*RelationCandidatePage, error) {
	if len(principals) == 0 {
		return nil, errors.New("查找候选身份不能为空")
	}
	source, err := GetEntity(db, sourceEntityID)
	if err != nil {
		return nil, err
	}
	for _, principal := range principals {
		if err := CanAccessEntity(
			db, source.Entity, principal.UID, principal.IsSuper, "can_view",
		); err != nil {
			return nil, err
		}
	}
	var relation model.EntityRelation
	if err := db.First(&relation, relationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("关联关系不存在")
		}
		return nil, err
	}
	if relation.EntityID != sourceEntityID || relation.Type != "lookup" {
		return nil, errors.New("该关系不是当前实体的查找关联")
	}
	var sourceCode string
	for _, field := range source.Fields {
		if field.ID == relation.FieldID && field.Type == "lookup" && field.Status == model.FieldStatusEnabled {
			sourceCode = field.Field
			sourceFields = append(sourceFields, lookupReferenceCodes(field)...)
			break
		}
	}
	if sourceCode == "" {
		return nil, ErrNoPermission
	}
	for _, principal := range principals {
		policy, err := LoadRuntimeFieldPolicyForOperation(db, source.Entity, source.Fields, principal.UID, principal.IsSuper, "can_view")
		if err != nil {
			return nil, err
		}
		if !FieldValueReadable(policy, source.Fields, sourceCode) {
			return nil, ErrNoPermission
		}
	}
	return relationCandidatesForTarget(db, &relation, principals, keyword, page, limit, sourceFields...)
}

// PreviewDraftRelationCandidates 在指定草稿修订内查询已配置关联的授权候选。
func PreviewDraftRelationCandidates(db *gorm.DB, entityID, relationID, revision int64, principal RelationPreviewPrincipal, keyword string, page, limit int, ownedChild ...int64) (*RelationCandidatePage, error) {
	return PreviewDraftRelationCandidatesAs(db, entityID, relationID, revision, principal, 0, keyword, page, limit, ownedChild...)
}

// PreviewDraftRelationCandidatesAs checks the saved draft and selected identity
// before reading live candidate records.
func PreviewDraftRelationCandidatesAs(db *gorm.DB, entityID, relationID, revision int64, manager RelationPreviewPrincipal, identityUID int64, keyword string, page, limit int, ownedChild ...int64) (*RelationCandidatePage, error) {
	var result *RelationCandidatePage
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		draft, err := GetDesignDraft(tx, entityID)
		if err != nil {
			return err
		}
		if draft == nil {
			return ErrDesignDraftRequired
		}
		if draft.Revision != revision {
			return &DraftConflict{Current: *draft}
		}
		if err := CheckDesignManager(tx, entityID, manager.UID, manager.IsSuper); err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		principal, err := draftSimulationPrincipal(tx, manager, identityUID)
		if err != nil {
			return err
		}
		sourceID := entityID
		if len(ownedChild) > 0 && ownedChild[0] > 0 {
			snapshot, err = draftChildSnapshot(tx, snapshot, ownedChild[0], principal)
			if err != nil {
				return err
			}
			sourceID = ownedChild[0]
		}
		for _, relation := range snapshot.Relations {
			if relation.ID != relationID || relation.EntityID != sourceID || relation.Type != "lookup" {
				continue
			}
			for _, field := range snapshot.Fields {
				if field.ID == relation.FieldID && field.EntityID == sourceID && field.Type == "lookup" && field.Status == model.FieldStatusEnabled {
					policy, allowed, err := draftSnapshotPolicy(tx, snapshot, principal, "can_view")
					if err != nil {
						return err
					}
					if !allowed || !policy.CanRead(field.Field) {
						return ErrNoPermission
					}
					result, err = relationCandidatesForTarget(tx, &relation, []RelationPreviewPrincipal{principal}, keyword, page, limit, lookupReferenceCodes(field)...)
					return err
				}
			}
		}
		return ErrRelationNotFound
	})
	return result, err
}

func relationCandidatesForTarget(db *gorm.DB, relation *model.EntityRelation, principals []RelationPreviewPrincipal, keyword string, page, limit int, sourceFields ...string) (*RelationCandidatePage, error) {
	target, err := GetEntity(db, relation.TargetEntityID)
	if err != nil {
		return nil, err
	}
	if target.Entity.Status != model.EntityStatusPublished {
		return nil, errors.New("关联目标已停用，不能继续选择新记录")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if page <= 0 {
		page = 1
	}
	relationTitleField := relation.TitleField
	if relationTitleField == "" {
		relationTitleField = target.Entity.TitleField
	}
	if relationTitleField == "" {
		relationTitleField = "title"
	}
	records, err := listRecordsWithRelationFilters(
		db, target.Entity, target.Fields, target.Relations, principals,
		page, limit, keyword,
		relation.FieldFiltersJSON, relationTitleField, relation.SortJSON,
	)
	if err != nil {
		return nil, err
	}
	allowedColumns := map[string]struct{}{"id": {}, relationTitleField: {}}
	// 只允许显式请求的单值来源。记录已按所有身份的字段权限交集裁剪。
	byCode := fieldIndex(target.Fields)
	for _, code := range sourceFields {
		if field, ok := byCode[code]; ok && IsLookupRuleSource(field) {
			allowedColumns[code] = struct{}{}
		}
	}
	for _, field := range relation.DisplayFieldsJSON {
		allowedColumns[field] = struct{}{}
	}
	for _, rawSource := range relation.WritebackJSON {
		if source, _, ok := lookupWritebackMapping(rawSource); ok {
			allowedColumns[source] = struct{}{}
		}
	}
	for _, row := range records.List {
		for column := range row {
			if _, keep := allowedColumns[column]; !keep {
				delete(row, column)
			}
		}
	}
	titleLabel := "标题"
	for _, field := range target.Fields {
		if field.Field == relationTitleField {
			titleLabel = field.Label
			break
		}
	}
	return &RelationCandidatePage{
		RelationID: relation.ID, TargetEntityID: target.Entity.ID,
		TargetEntityName: target.Entity.Name,
		TitleField:       relationTitleField, TitleFieldLabel: titleLabel,
		Filters: relation.FieldFiltersJSON, Records: records,
	}, nil
}

// IsLookupRuleSource 限定动态带出与候选接口可共用的业务单值列。
func IsLookupRuleSource(field model.EntityField) bool {
	return !field.IsSystem && lookupColumn(field)
}

func lookupColumn(field model.EntityField) bool {
	if field.Status != model.FieldStatusEnabled || propsBool(field.PropsJSON, "multiple") {
		return false
	}
	switch field.Type {
	case "input", "textarea", "richtext", "number", "date", "datetime", "time", "select", "radio", "switch", "serial", "region", "member", "department", "dataSource":
		return true
	}
	return false
}

func checkLookupTitle(fields map[string]model.EntityField, policy RuntimeFieldPolicy, code string) error {
	if code != "title" && !lookupColumn(fields[code]) {
		return fmt.Errorf("%w：关联标题字段 %s 不存在、已停用或不是单值列", ErrValidateFailed, code)
	}
	if !FieldOrTitleReadable(policy, mapFieldValues(fields), code) {
		return fmt.Errorf("%w：关联标题或排序字段 %s 不可见", ErrNoPermission, code)
	}
	return nil
}

func listRecordsWithRelationFilters(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	relations []model.EntityRelation,
	principals []RelationPreviewPrincipal,
	page, limit int,
	keyword string,
	filters map[string]any,
	titleField string,
	sortConfig map[string]any,
) (RecordPage, error) {
	policies := make([]RuntimeFieldPolicy, 0, len(principals))
	for _, principal := range principals {
		if err := CanAccessEntity(
			db, e, principal.UID, principal.IsSuper, "can_view",
		); err != nil {
			return RecordPage{}, err
		}
		policy, err := LoadRuntimeFieldPolicyForOperation(
			db, e, fields, principal.UID, principal.IsSuper, "can_view",
		)
		if err != nil {
			return RecordPage{}, err
		}
		policies = append(policies, policy)
	}
	policy := intersectRuntimeFieldPolicies(policies...)
	visibility := NewFieldVisibility(policy, fields)
	fieldByCode := fieldIndex(fields)
	query := recordScopeForPrincipals(db, e, principals).Table(EntityTableName(e.APIName)).
		Where("is_deleted = 0 AND status = 1")
	titleSortField := titleField
	if titleSortField == "" {
		titleSortField = e.TitleField
	}
	if titleSortField == "" {
		titleSortField = "title"
	}
	if err := checkLookupTitle(fieldByCode, policy, titleSortField); err != nil {
		return RecordPage{}, err
	}
	for fieldCode, value := range filters {
		field, exists := fieldByCode[fieldCode]
		if !exists || !lookupColumn(field) {
			return RecordPage{}, fmt.Errorf("关联过滤字段 %s 不存在或已停用", fieldCode)
		}
		if !visibility.CanRead(field.Field) {
			return RecordPage{}, fmt.Errorf("%w：无权按字段 %s 过滤候选记录", ErrNoPermission, fieldCode)
		}
		query = applySimpleFilter(query, field, value)
	}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		if field, exists := fieldByCode[titleSortField]; exists && !field.IsSystem {
			query = query.Where(quoteIdentifier(field.Field)+"::text ILIKE ?", "%"+keyword+"%")
		} else {
			query = query.Where("title ILIKE ?", "%"+keyword+"%")
		}
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return RecordPage{}, err
	}
	orders, err := relationCandidateOrders(
		fieldByCode, policy, titleSortField, sortConfig,
	)
	if err != nil {
		return RecordPage{}, err
	}
	for _, order := range orders {
		query = query.Order(order)
	}
	var rows []map[string]any
	if err := query.Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return RecordPage{}, err
	}
	for _, row := range rows {
		normalizeRowForFields(row, visibility.ReadableFields(fields))
		removeRestrictedFields(policy, fields, row)
	}
	if err := resolveLookupTitlesForPrincipals(
		db, visibility.ReadableFields(fields), relations, rows, principals,
	); err != nil {
		return RecordPage{}, err
	}
	return RecordPage{Total: total, List: rows}, nil
}

func relationCandidateOrders(
	fields map[string]model.EntityField,
	policy RuntimeFieldPolicy,
	titleField string,
	sortConfig map[string]any,
) ([]string, error) {
	orders := make([]string, 0, 2)
	if sortField, _ := sortConfig["field"].(string); sortField != "" {
		field, exists := fields[sortField]
		if !exists || !lookupColumn(field) {
			return nil, fmt.Errorf("关联排序字段 %s 不存在或已停用", sortField)
		}
		if !FieldValueReadable(policy, mapFieldValues(fields), field.Field) {
			return nil, fmt.Errorf("%w：无权按字段 %s 排序候选记录", ErrNoPermission, sortField)
		}
		direction := "ASC"
		if value, _ := sortConfig["direction"].(string); strings.EqualFold(value, "desc") {
			direction = "DESC"
		}
		orders = append(orders, quoteIdentifier(field.Field)+" "+direction)
	}
	if len(orders) == 0 {
		if field, exists := fields[titleField]; exists && !field.IsSystem {
			if !FieldValueReadable(policy, mapFieldValues(fields), field.Field) {
				return nil, fmt.Errorf("%w：关联标题或排序字段 %s 不可见", ErrNoPermission, field.Field)
			}
			orders = append(orders, quoteIdentifier(field.Field))
		} else {
			orders = append(orders, "id DESC")
		}
	}
	orders = append(orders, "id DESC")
	return orders, nil
}

func mapFieldValues(fields map[string]model.EntityField) []model.EntityField {
	result := make([]model.EntityField, 0, len(fields))
	for _, field := range fields {
		result = append(result, field)
	}
	return result
}

func validSimpleFilter(value any) bool {
	scalar := func(v any) bool {
		switch v.(type) {
		case string, bool, int, int32, int64, float32, float64, json.Number:
			return true
		}
		return false
	}
	if item, ok := value.(map[string]any); ok {
		switch item["op"] {
		case nil, "", "eq", "=":
			return scalar(item["value"])
		case "in":
			value = item["value"]
		default:
			return false
		}
	} else if scalar(value) {
		return true
	}
	switch list := value.(type) {
	case []any:
		for _, entry := range list {
			if !scalar(entry) {
				return false
			}
		}
		return len(list) > 0
	case []string:
		return len(list) > 0
	}
	return false
}

func applySimpleFilter(query *gorm.DB, field model.EntityField, value any) *gorm.DB {
	if !validSimpleFilter(value) {
		return query.Where("1 = 0")
	}
	column := quoteIdentifier(field.Field)
	switch typed := value.(type) {
	case []any:
		if len(typed) > 0 {
			return query.Where(column+" IN ?", typed)
		}
	case []string:
		if len(typed) > 0 {
			return query.Where(column+" IN ?", typed)
		}
	case map[string]any:
		if op, _ := typed["op"].(string); op == "in" {
			return query.Where(column+" IN ?", typed["value"])
		}
		if value, exists := typed["value"]; exists {
			return query.Where(column+" = ?", value)
		}
	default:
		return query.Where(column+" = ?", typed)
	}
	return query
}

// ValidateLookupSelection 按正式写入的条件复验带出动作使用的记录。
func ValidateLookupSelection(db *gorm.DB, detail *EntityDetail, field model.EntityField, id, uid, deptID int64, isSuper bool) error {
	return validateLookupReferences(db, detail.Entity, []model.EntityField{field}, uid, deptID, isSuper, map[string]any{field.Field: id})
}

func validateLookupReferences(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	values map[string]any,
) error {
	var relations []model.EntityRelation
	if err := db.Where("entity_id = ? AND type = ?", e.ID, "lookup").Find(&relations).Error; err != nil {
		return err
	}
	return validateLookupReferencesForRelations(db, relations, fields, uid, deptID, isSuper, values)
}

func validateLookupReferencesForRelations(db *gorm.DB, relations []model.EntityRelation, fields []model.EntityField,
	uid, deptID int64, isSuper bool, values map[string]any) error {
	fieldByID := make(map[int64]model.EntityField, len(fields))
	for _, field := range fields {
		fieldByID[field.ID] = field
	}
	for _, relation := range relations {
		if relation.Type != "lookup" {
			continue
		}
		field, exists := fieldByID[relation.FieldID]
		if !exists || field.Status != model.FieldStatusEnabled {
			continue
		}
		raw, present := values[field.Field]
		if !present || isEmpty(raw) {
			continue
		}
		recordID, err := toInt64Safe(raw)
		if err != nil || recordID <= 0 {
			return fmt.Errorf("%w：%s 的关联记录 ID 不合法", ErrValidateFailed, field.Label)
		}
		var target model.Entity
		if err := db.First(&target, relation.TargetEntityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w：%s 的关联目标不存在", ErrValidateFailed, field.Label)
			}
			return err
		}
		if target.Status != model.EntityStatusPublished {
			return fmt.Errorf("%w：%s 的关联目标已停用", ErrValidateFailed, field.Label)
		}
		if err := CanAccessEntity(db, &target, uid, isSuper, "can_view"); err != nil {
			if errors.Is(err, ErrNoPermission) {
				return fmt.Errorf("%w：无权选择 %s 的关联记录", ErrValidateFailed, field.Label)
			}
			return err
		}
		var targetFields []model.EntityField
		if err := db.Where("entity_id = ? AND status = ?", target.ID, model.FieldStatusEnabled).
			Find(&targetFields).Error; err != nil {
			return err
		}
		targetPolicy, err := LoadRuntimeFieldPolicyForOperation(
			db, &target, targetFields, uid, isSuper, "can_view",
		)
		if err != nil {
			return err
		}
		targetFieldByCode := fieldIndex(targetFields)
		title := relation.TitleField
		if title == "" {
			title = target.TitleField
		}
		if title == "" {
			title = "title"
		}
		if err := checkLookupTitle(targetFieldByCode, targetPolicy, title); err != nil {
			return err
		}
		query := recordScope(db, &target, uid, deptID, isSuper).
			Table(EntityTableName(target.APIName)).
			Where("id = ? AND is_deleted = 0 AND status = 1", recordID)
		for fieldCode, filterValue := range relation.FieldFiltersJSON {
			filterField, ok := targetFieldByCode[fieldCode]
			if !ok || !lookupColumn(filterField) {
				return fmt.Errorf("%w：关联过滤字段 %s 已停用", ErrValidateFailed, fieldCode)
			}
			if !FieldValueReadable(targetPolicy, targetFields, filterField.Field) {
				return fmt.Errorf("%w：无权按关联过滤字段 %s 校验记录", ErrNoPermission, fieldCode)
			}
			query = applySimpleFilter(query, filterField, filterValue)
		}
		var count int64
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%w：%s 选中的记录不可见、不符合过滤条件、已停用或已删除", ErrValidateFailed, field.Label)
		}
	}
	return nil
}

// validateMasterDetailRelation 阻止单个 master_id 解释多个父关系以及主从环路。
func validateMasterDetailRelation(
	db *gorm.DB,
	entityID, targetEntityID, excludeRelationID int64,
) error {
	if entityID == targetEntityID {
		return ErrSelfRelation
	}
	lockIDs := []int64{entityID, targetEntityID}
	sort.Slice(lockIDs, func(i, j int) bool { return lockIDs[i] < lockIDs[j] })
	for _, ID := range lockIDs {
		var entity model.Entity
		err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&entity, ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRelationTarget
		}
		if err != nil {
			return err
		}
	}
	incomingQuery := db.Model(&model.EntityRelation{}).
		Where(
			"target_entity_id = ? AND type IN ?",
			targetEntityID, MasterDetailRelationTypes(),
		)
	if excludeRelationID > 0 {
		incomingQuery = incomingQuery.Where("id <> ?", excludeRelationID)
	}
	var incoming int64
	if err := incomingQuery.Count(&incoming).Error; err != nil {
		return err
	}
	if incoming > 0 {
		return errors.New("目标实体已有主从归属，单个 master_id 无法区分多个父关系")
	}
	parentIncomingQuery := db.Model(&model.EntityRelation{}).
		Where(
			"target_entity_id = ? AND type IN ?",
			entityID, MasterDetailRelationTypes(),
		)
	if excludeRelationID > 0 {
		parentIncomingQuery = parentIncomingQuery.Where(
			"id <> ?", excludeRelationID,
		)
	}
	var parentIncoming int64
	if err := parentIncomingQuery.Count(&parentIncoming).Error; err != nil {
		return err
	}
	if parentIncoming > 0 {
		return errors.New("仅支持一级主从明细，明细实体不能再配置子表")
	}
	targetOutgoingQuery := db.Model(&model.EntityRelation{}).
		Where(
			"entity_id = ? AND type IN ?",
			targetEntityID, MasterDetailRelationTypes(),
		)
	if excludeRelationID > 0 {
		targetOutgoingQuery = targetOutgoingQuery.Where(
			"id <> ?", excludeRelationID,
		)
	}
	var targetOutgoing int64
	if err := targetOutgoingQuery.Count(&targetOutgoing).Error; err != nil {
		return err
	}
	if targetOutgoing > 0 {
		return errors.New("仅支持一级主从明细，目标实体不能已有子表")
	}
	relationsQuery := db.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("type IN ?", MasterDetailRelationTypes())
	if excludeRelationID > 0 {
		relationsQuery = relationsQuery.Where("id <> ?", excludeRelationID)
	}
	var relations []model.EntityRelation
	if err := relationsQuery.Find(&relations).Error; err != nil {
		return err
	}
	edges := make(map[int64][]int64)
	for _, relation := range relations {
		edges[relation.EntityID] = append(edges[relation.EntityID], relation.TargetEntityID)
	}
	visited := make(map[int64]bool)
	var reaches func(int64) bool
	reaches = func(id int64) bool {
		if id == entityID {
			return true
		}
		if visited[id] {
			return false
		}
		visited[id] = true
		for _, next := range edges[id] {
			if reaches(next) {
				return true
			}
		}
		return false
	}
	if reaches(targetEntityID) {
		return errors.New("主从关系不能形成环路")
	}
	return nil
}

func deleteMasterDetailChildren(
	tx *gorm.DB,
	parentEntityID, parentRecordID, uid, deptID int64,
	isSuper bool,
	depth int,
) error {
	if depth > 8 {
		return errors.New("主从级联删除超过允许层级")
	}
	var relations []model.EntityRelation
	if err := tx.Where(
		"entity_id = ? AND type IN ?",
		parentEntityID, MasterDetailRelationTypes(),
	).
		Order("id ASC").Find(&relations).Error; err != nil {
		return err
	}
	for _, relation := range relations {
		var child model.Entity
		if err := tx.First(&child, relation.TargetEntityID).Error; err != nil {
			return fmt.Errorf("读取主从目标实体 %d：%w", relation.TargetEntityID, err)
		}
		if child.Status == model.EntityStatusDraft {
			continue
		}
		table := EntityTableName(child.APIName)
		var childIDs []int64
		if err := tx.Table(table).Where("master_id = ? AND is_deleted = 0", parentRecordID).
			Pluck("id", &childIDs).Error; err != nil {
			return err
		}
		if len(childIDs) == 0 {
			continue
		}
		if !relation.CascadeDelete {
			return fmt.Errorf("%w：存在 %d 条主从明细，未启用级联删除", ErrEntityInUse, len(childIDs))
		}
		if err := CanAccessEntity(tx, &child, uid, isSuper, "can_delete"); err != nil {
			return fmt.Errorf("无权级联删除明细 %s：%w", child.Name, err)
		}
		var accessible int64
		if err := recordScope(tx, &child, uid, deptID, isSuper).Table(table).
			Where("id IN ? AND is_deleted = 0", childIDs).Count(&accessible).Error; err != nil {
			return err
		}
		if accessible != int64(len(childIDs)) {
			return fmt.Errorf("%w：部分明细不在当前账号可删除范围内", ErrNoPermission)
		}
		for _, childID := range childIDs {
			if err := deleteMasterDetailChildren(
				tx, child.ID, childID, uid, deptID, isSuper, depth+1,
			); err != nil {
				return err
			}
		}
		result := tx.Table(table).Where("id IN ? AND is_deleted = 0", childIDs).
			Updates(map[string]any{"is_deleted": 1, "update_uid": uid, "update_time": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		for _, childID := range childIDs {
			if err := audit.Record(tx, table, childID, model.LogEventDelete, "record", "", "1", uid); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateRelationDesign 检查主从关系和查找关系结构，供设计检查接口统一返回。
func ValidateRelationDesign(db *gorm.DB, detail *EntityDetail) []design.Issue {
	issues := make([]design.Issue, 0)
	for _, relation := range detail.Relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		if err := validateMasterDetailRelation(
			db, relation.EntityID, relation.TargetEntityID, relation.ID,
		); err != nil {
			code := "relation.master_detail_invalid"
			if strings.Contains(err.Error(), "环路") {
				code = "relation.master_detail_cycle"
			} else if strings.Contains(err.Error(), "master_id") {
				code = "relation.master_detail_ambiguous"
			} else if strings.Contains(err.Error(), "一级") {
				code = "relation.master_detail_nesting"
			}
			issues = append(issues, design.Issue{
				Rule: code, Severity: design.SeverityError, Step: "relations",
				EntityID: detail.Entity.ID, RelationID: relation.ID,
				Path:    fmt.Sprintf("relations.%d.target_entity_id", relation.ID),
				Message: err.Error(),
			})
		}
		config, err := MasterDetailSubtableConfigOf(relation)
		if err == nil {
			err = validateMasterDetailSubtableConfigForTarget(
				db, config, relation.TargetEntityID,
			)
		}
		if err != nil {
			issues = append(issues, design.Issue{
				Rule:       "relation.subtable_invalid",
				Severity:   design.SeverityError,
				Step:       "relations",
				EntityID:   detail.Entity.ID,
				RelationID: relation.ID,
				Path: fmt.Sprintf(
					"relations.%d.subtable_json", relation.ID,
				),
				Message: err.Error(),
			})
		}
	}
	return issues
}

// Reference fields are metadata on a lookup field, so no separate business
// column is allocated for a live display node.
func lookupReferenceCodes(field model.EntityField) []string {
	codes, err := toStrSlice(field.PropsJSON["reference_fields"])
	if err != nil {
		return nil
	}
	return codes
}
