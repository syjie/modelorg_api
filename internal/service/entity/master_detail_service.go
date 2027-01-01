package entity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	masterDetailOperationCreate = "create"
	masterDetailOperationUpdate = "update"
	masterDetailOperationDelete = "delete"

	maxMasterDetailChanges = 500
	maxMasterDetailRows    = 2000
)

// MasterDetailChange 是一个主从关系下本次需要原子写入的行操作。
// 请求中未出现的关系保持原样，Rows 为空也不会清空已有明细。
type MasterDetailChange struct {
	RelationID int64             `json:"relation_id"`
	Rows       []MasterDetailRow `json:"rows"`
}

// MasterDetailRow 描述一行新增、更新或删除操作。
// 新增行使用 ClientRowID 定位并返回真实 ID；更新和删除必须携带真实 ID 与 update_time。
type MasterDetailRow struct {
	Operation   string         `json:"op"`
	ClientRowID string         `json:"client_row_id,omitempty"`
	ID          int64          `json:"id,omitempty"`
	UpdateTime  any            `json:"update_time,omitempty"`
	SortNo      *int           `json:"sort_no,omitempty"`
	Fields      map[string]any `json:"fields,omitempty"`
}

// MasterDetailCreatedRow 返回新增临时行标识与服务端真实行标识的映射。
type MasterDetailCreatedRow struct {
	ClientRowID string `json:"client_row_id"`
	ID          int64  `json:"id"`
}

// MasterDetailSavedRelation 是一个关系本次新增行的保存结果。
type MasterDetailSavedRelation struct {
	RelationID int64                    `json:"relation_id"`
	Created    []MasterDetailCreatedRow `json:"created"`
}

// MasterDetailSaveResult 是主从聚合写入结果，也是相同幂等请求的重放响应。
type MasterDetailSaveResult struct {
	ID         int64                       `json:"id,omitempty"`
	UpdateTime *time.Time                  `json:"update_time,omitempty"`
	Details    []MasterDetailSavedRelation `json:"details"`
}

// MasterDetailVersionConflict 携带冲突定位信息，供前端保留本地输入并刷新差异。
type MasterDetailVersionConflict struct {
	Scope             string `json:"scope"`
	RelationID        int64  `json:"relation_id,omitempty"`
	RowID             int64  `json:"row_id,omitempty"`
	ClientRowID       string `json:"client_row_id,omitempty"`
	CurrentUpdateTime any    `json:"current_update_time,omitempty"`
}

// Error 返回统一乐观锁错误语义。
func (e *MasterDetailVersionConflict) Error() string {
	return ErrVersionConflict.Error()
}

// Unwrap 使 errors.Is 能识别 ErrVersionConflict。
func (e *MasterDetailVersionConflict) Unwrap() error {
	return ErrVersionConflict
}

// Data 返回可直接写入统一响应 data 的冲突定位信息。
func (e *MasterDetailVersionConflict) Data() any {
	return e
}

// MasterDetailSummary 是当前账号可见的父表已保存聚合结果。
type MasterDetailSummary struct {
	Field string `json:"field"`
	Label string `json:"label"`
	Value any    `json:"value"`
}

// MasterDetailList 是主实体详情中的一个相关明细列表。
type MasterDetailList struct {
	Summaries       []MasterDetailSummary      `json:"summaries,omitempty"`
	RelationID      int64                      `json:"relation_id"`
	Field           string                     `json:"field"`
	TargetEntityID  int64                      `json:"target_entity_id"`
	TargetEntity    string                     `json:"target_entity_name"`
	TitleField      string                     `json:"title_field"`
	Fields          []model.EntityField        `json:"fields"`
	FieldAccess     map[string]string          `json:"field_access"`
	Rows            []map[string]any           `json:"rows"`
	Total           int64                      `json:"total"`
	Page            int                        `json:"page"`
	Limit           int                        `json:"limit"`
	RowVersionField string                     `json:"row_version_field"`
	Subtable        MasterDetailSubtableConfig `json:"subtable"`
}

// MasterDetailWriteScope 限定主从写入幂等键的调用作用域。
// 流程入口使用作用域键，避免不同流程或动作复用同一 request_id 时互相碰撞。
type MasterDetailWriteScope struct {
	Type string
	ID   int64
	Ref  int64
}

func (s MasterDetailWriteScope) normalized() MasterDetailWriteScope {
	return MasterDetailWriteScope{
		Type: strings.TrimSpace(s.Type),
		ID:   s.ID,
		Ref:  s.Ref,
	}
}

// CreateRecordWithDetails 创建主记录并原子写入明细。
// changes 非 nil 表示请求携带了 details（空切片或 null 同样视为携带）；
// 请求携带 relation_id 时表示对应关系发生变更；未携带的关系不会改变。
func CreateRecordWithDetails(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	data map[string]any,
	changes []MasterDetailChange,
	requestID string,
) (MasterDetailSaveResult, error) {
	return CreateRecordWithDetailsScoped(
		db, e, fields, uid, deptID, isSuper, data,
		changes, requestID, MasterDetailWriteScope{},
	)
}

// CreateRecordWithDetailsScoped 在指定作用域内幂等创建主记录并原子写入明细。
func CreateRecordWithDetailsScoped(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	data map[string]any,
	changes []MasterDetailChange,
	requestID string,
	scope MasterDetailWriteScope,
) (MasterDetailSaveResult, error) {
	if e.OwnerEntityID != nil {
		return MasterDetailSaveResult{}, ErrMasterDetailOwnership
	}
	scope = scope.normalized()
	requestID = strings.TrimSpace(requestID)
	if !masterDetailProtocolRequested(changes, requestID) {
		id, err := CreateRecord(db, e, fields, uid, deptID, isSuper, data)
		return MasterDetailSaveResult{ID: id}, err
	}
	if err := validateMasterDetailWriteRequest(requestID, changes); err != nil {
		return MasterDetailSaveResult{}, err
	}
	if err := verifyMasterDetailWriteAccess(
		db, e, uid, deptID, isSuper, "can_create", 0,
	); err != nil {
		return MasterDetailSaveResult{}, err
	}
	if err := rejectMasterOwnershipKey(data); err != nil {
		return MasterDetailSaveResult{}, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(
		db, e, fields, uid, isSuper, "can_create",
	)
	if err != nil {
		return MasterDetailSaveResult{}, err
	}
	if err := validateWritablePatch(policy, fields, data, e); err != nil {
		return MasterDetailSaveResult{}, err
	}
	if err := rejectComputedFieldPatchForWrite(db, fields, data); err != nil {
		return MasterDetailSaveResult{}, err
	}
	digest, err := masterDetailDigest(
		masterDetailOperationCreate, e.ID, uid, 0, data, nil, changes,
	)
	if err != nil {
		return MasterDetailSaveResult{}, err
	}
	var result MasterDetailSaveResult
	err = db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		op, duplicate, err := claimMasterDetailOperation(
			tx, scope, e.ID, uid, requestID,
			masterDetailOperationCreate, digest,
		)
		if err != nil {
			return err
		}
		if duplicate {
			result, err = loadMasterDetailOperationResult(tx, op)
			return err
		}
		recordID, err := reserveMasterDetailParentID(tx, e)
		if err != nil {
			return err
		}
		created, audits, err := applyMasterDetailChanges(
			tx, e.ID, recordID, uid, deptID, isSuper,
			"can_create", changes,
		)
		if err != nil {
			return err
		}
		if err := finalizeMasterDetailParentCreate(
			tx, e, fields, policy, uid, deptID, isSuper, recordID, data,
		); err != nil {
			return err
		}
		updateTime, err := masterDetailRecordVersion(
			tx, EntityTableName(e.APIName), recordID,
		)
		if err != nil {
			return err
		}
		if err := finishMasterDetailOperation(
			tx, op, recordID, updateTime, created,
		); err != nil {
			return err
		}
		result = masterDetailResult(recordID, &updateTime, created)
		return recordMasterDetailAudits(
			tx, e.ID, recordID, uid, audits,
		)
	})
	return result, err
}

// UpdateRecordWithDetails 更新主记录并原子写入明细，主记录与每行都以 update_time 做乐观锁。
// changes 非 nil 表示请求携带了 details（空切片或 null 同样视为携带）。
func UpdateRecordWithDetails(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	patch map[string]any,
	expectTime any,
	changes []MasterDetailChange,
	requestID string,
) (MasterDetailSaveResult, error) {
	return UpdateRecordWithDetailsScoped(
		db, e, fields, uid, deptID, isSuper, recordID, patch, expectTime,
		changes, requestID, MasterDetailWriteScope{},
	)
}

// UpdateRecordWithDetailsScoped 在指定作用域内幂等更新主记录并原子写入明细。
func UpdateRecordWithDetailsScoped(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	patch map[string]any,
	expectTime any,
	changes []MasterDetailChange,
	requestID string,
	scope MasterDetailWriteScope,
) (MasterDetailSaveResult, error) {
	scope = scope.normalized()
	requestID = strings.TrimSpace(requestID)
	if !masterDetailProtocolRequested(changes, requestID) {
		err := UpdateRecord(
			db, e, fields, uid, deptID, isSuper, recordID, patch, expectTime,
		)
		return MasterDetailSaveResult{ID: recordID}, err
	}
	if err := validateMasterDetailWriteRequest(requestID, changes); err != nil {
		return MasterDetailSaveResult{}, err
	}
	if expectTime == nil {
		return MasterDetailSaveResult{}, fmt.Errorf(
			"%w：主从聚合更新必须携带主记录 update_time",
			ErrMasterDetailRequest,
		)
	}
	if err := verifyMasterDetailWriteAccess(
		db, e, uid, deptID, isSuper, "can_edit", recordID,
	); err != nil {
		return MasterDetailSaveResult{}, err
	}
	digest, err := masterDetailDigest(
		masterDetailOperationUpdate,
		e.ID,
		uid,
		recordID,
		patch,
		expectTime,
		changes,
	)
	if err != nil {
		return MasterDetailSaveResult{}, err
	}
	var result MasterDetailSaveResult
	err = db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		op, duplicate, err := claimMasterDetailOperation(
			tx, scope, e.ID, uid, requestID,
			masterDetailOperationUpdate, digest,
		)
		if err != nil {
			return err
		}
		if duplicate {
			result, err = loadMasterDetailOperationResult(tx, op)
			return err
		}
		if err := lockMasterDetailParent(
			tx, e, uid, deptID, isSuper, recordID, expectTime,
		); err != nil {
			return err
		}
		created, audits, err := applyMasterDetailChanges(
			tx, e.ID, recordID, uid, deptID, isSuper,
			"can_edit", changes,
		)
		if err != nil {
			return err
		}
		if err := updateRecordWithoutVersionCheck(
			tx, e, fields, uid, deptID, isSuper, recordID, patch,
		); err != nil {
			return err
		}
		updateTime, err := masterDetailRecordVersion(
			tx, EntityTableName(e.APIName), recordID,
		)
		if err != nil {
			return err
		}
		if err := finishMasterDetailOperation(
			tx, op, recordID, updateTime, created,
		); err != nil {
			return err
		}
		result = masterDetailResult(recordID, &updateTime, created)
		return recordMasterDetailAudits(
			tx, e.ID, recordID, uid, audits,
		)
	})
	return result, err
}

func masterDetailProtocolRequested(
	changes []MasterDetailChange,
	requestID string,
) bool {
	return strings.TrimSpace(requestID) != "" || changes != nil
}

// 先预留序列号供明细引用，聚合完成后只插入一次，避免空父行误触唯一索引。
func reserveMasterDetailParentID(tx *gorm.DB, e *model.Entity) (int64, error) {
	var id int64
	err := tx.Model(&model.Entity{}).Where("id = ?", e.ID).
		Select("nextval(pg_get_serial_sequence(?, 'id'))", EntityTableName(e.APIName)).Scan(&id).Error
	if err != nil {
		return 0, err
	}
	if id <= 0 {
		return 0, ErrEntityNotFound
	}
	return id, nil
}

// finalizeMasterDetailParentCreate 在完整明细落库后执行新建时的最终求值：
// 聚合、规则、公式、关联引用与字段校验全部基于最终状态，再写回父记录。
func finalizeMasterDetailParentCreate(
	tx *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	policy RuntimeFieldPolicy,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	data map[string]any,
) error {
	tx = apptime.WithDB(tx, apptime.FromDB(tx))
	now := apptime.FromDB(tx)
	prepared := prepareCreateValues(fields, data, uid, deptID, now)
	signatures, err := prepareSignatureInputs(tx, fields, prepared, nil, uid)
	if err != nil {
		return err
	}
	prepared["id"] = recordID
	detail := &EntityDetail{Entity: e, Fields: fields}
	values, err := EvaluateEntityValues(
		tx, detail, policy, prepared, uid, deptID, isSuper, nil,
	)
	if err != nil {
		return err
	}
	if err := validateLookupReferences(
		tx, e, fields, uid, deptID, isSuper, values,
	); err != nil {
		return err
	}
	if err := validateOrganizationValues(tx, fields, values, nil, deptID); err != nil {
		return err
	}
	if err := bindDesignerAttachments(tx, e, fields, recordID, uid, values, nil); err != nil {
		return err
	}
	if err := resolveSignatureWrites(tx, e, recordID, uid, values, signatures); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	columns := make(map[string]any, len(fields))
	for index := range fields {
		field := &fields[index]
		if field.Status != model.FieldStatusEnabled ||
			field.Type == "masterDetail" {
			continue
		}
		if field.Type == "signature" && deferSerials(tx) {
			continue
		}
		value := values[field.Field]
		if field.Type == "serial" {
			if deferSerials(tx) {
				continue
			}
			seq, err := NextSerial(tx, e.ID, field.Field, field.PropsJSON)
			if err != nil {
				return err
			}
			value = seq
		}
		if err := validateNewChoices(field, value, nil); err != nil {
			return err
		}
		if err := validateFieldValue(field, value); err != nil {
			return err
		}
		if isEmpty(value) {
			continue
		}
		converted, err := convertForInsert(field, value)
		if err != nil {
			return err
		}
		for key, columnValue := range converted {
			columns[key] = columnValue
		}
	}
	title := titleOf(values, fields, columns, e)
	if len([]rune(title)) > 255 {
		return ErrTitleTooLong
	}
	columns["id"] = recordID
	columns["title"] = title
	columns["owner"], columns["owner_dept"] = uid, deptID
	columns["create_uid"], columns["update_uid"] = uid, uid
	columns["create_time"], columns["update_time"] = now, now
	if err := tx.Transaction(func(write *gorm.DB) error {
		_, err := rawInsertReturningID(write, table, columns)
		return err
	}); err != nil {
		return mapUniqueRuleViolation(tx, e, err)
	}
	changeKey := fmt.Sprintf("create-%d", recordID)
	if err := enqueueRecordAutomationRuns(
		tx, e, recordID, "create", nil, changeKey, uid,
	); err != nil {
		return err
	}
	if err := enqueueDateAutomationRuns(
		tx, e, recordID, values, automationFieldNames(fields), changeKey, uid,
	); err != nil {
		return err
	}
	return audit.Record(
		tx, table, recordID, model.LogEventAdd, "record", "", title, uid,
	)
}

func verifyMasterDetailWriteAccess(
	db *gorm.DB,
	e *model.Entity,
	uid, deptID int64,
	isSuper bool,
	permission string,
	recordID int64,
) error {
	if err := CanAccessEntity(db, e, uid, isSuper, permission); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	if recordID <= 0 {
		return nil
	}
	var count int64
	if err := recordScope(db, e, uid, deptID, isSuper).
		Table(EntityTableName(e.APIName)).
		Where("id = ? AND is_deleted = 0", recordID).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrRecordNotFound
	}
	return nil
}

// ListMasterDetailRows 返回当前主记录下、当前账号有权查看的相关明细列表。
// relationID 大于零时只返回指定关系，用于按主记录进入子表。
func ListMasterDetailRows(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	relations []model.EntityRelation,
	recordID, relationID, uid, deptID int64,
	isSuper bool,
	page, limit int,
) ([]MasterDetailList, error) {
	parentRecord, err := GetRecord(
		db, e, fields, relations, recordID, uid, deptID, isSuper,
	)
	if err != nil {
		return nil, err
	}
	parentPolicy, err := LoadRuntimeFieldPolicyForOperation(
		db, e, fields, uid, isSuper, "can_view",
	)
	if err != nil {
		return nil, err
	}
	parentVisibility := NewFieldVisibility(parentPolicy, fields)
	parentCanEdit := true
	if err := CanAccessEntity(db, e, uid, isSuper, "can_edit"); err != nil {
		if !errors.Is(err, ErrNoPermission) {
			return nil, err
		}
		parentCanEdit = false
	}
	parentEditPolicy := RuntimeFieldPolicy{}
	if parentCanEdit {
		parentEditPolicy, err = LoadRuntimeFieldPolicyForOperation(
			db, e, fields, uid, isSuper, "can_edit",
		)
		if err != nil {
			return nil, err
		}
	}
	fieldByID := make(map[int64]model.EntityField, len(fields))
	for _, field := range fields {
		fieldByID[field.ID] = field
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 100
	}
	foundRelation := relationID == 0
	result := make([]MasterDetailList, 0)
	for _, relation := range relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		if relationID > 0 && relation.ID != relationID {
			continue
		}
		foundRelation = true
		mdField, exists := fieldByID[relation.FieldID]
		if !exists || !parentVisibility.CanRead(mdField.Field) {
			if relationID > 0 {
				return nil, ErrNoPermission
			}
			continue
		}
		childDetail, err := GetEntity(db, relation.TargetEntityID)
		if err != nil {
			return nil, err
		}
		if err := rejectDraftData(childDetail.Entity); err != nil {
			if errors.Is(err, ErrEntityNotPublished) {
				if relationID > 0 {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		if err := CanAccessEntity(
			db, childDetail.Entity, uid, isSuper, "can_view",
		); err != nil {
			if errors.Is(err, ErrNoPermission) {
				if relationID > 0 {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		childPolicy, err := LoadRuntimeFieldPolicyForOperation(
			db, childDetail.Entity,
			childDetail.Fields,
			uid,
			isSuper,
			"can_view",
		)
		if err != nil {
			return nil, err
		}
		childCanEdit := parentCanEdit &&
			parentEditPolicy.CanWrite(mdField.Field) &&
			mdField.Status == model.FieldStatusEnabled && !mdField.IsSystem
		if childCanEdit {
			if err := CanAccessEntity(
				db, childDetail.Entity, uid, isSuper, "can_edit",
			); err != nil {
				if !errors.Is(err, ErrNoPermission) {
					return nil, err
				}
				childCanEdit = false
			}
		}
		childEditPolicy := RuntimeFieldPolicy{}
		if childCanEdit {
			childEditPolicy, err = LoadRuntimeFieldPolicyForOperation(
				db, childDetail.Entity,
				childDetail.Fields,
				uid,
				isSuper,
				"can_edit",
			)
			if err != nil {
				return nil, err
			}
		}
		subtable, err := MasterDetailSubtableConfigOf(relation)
		if err != nil {
			return nil, fmt.Errorf(
				"%w：关系 %d 的子表配置无效：%v",
				ErrMasterDetailRequest, relation.ID, err,
			)
		}
		childVisibility := NewFieldVisibility(childPolicy, childDetail.Fields)
		readableFields := childVisibility.ReadableFields(childDetail.Fields)
		table := EntityTableName(childDetail.Entity.APIName)
		query := recordScope(
			db, childDetail.Entity, uid, deptID, isSuper,
		).Table(table).Where("master_id = ? AND is_deleted = 0", recordID)
		var total int64
		if err := query.Count(&total).Error; err != nil {
			return nil, err
		}
		rows := make([]map[string]any, 0)
		if total > 0 {
			if err := query.Order("sort_no ASC, id ASC").
				Offset((page - 1) * limit).
				Limit(limit).
				Find(&rows).Error; err != nil {
				return nil, err
			}
		}
		for _, row := range rows {
			normalizeRowForFields(row, readableFields)
			removeRestrictedFields(childPolicy, childDetail.Fields, row)
			if !EntityTitleReadable(
				childPolicy, childDetail.Entity, childDetail.Fields,
			) {
				delete(row, "title")
			}
		}
		if err := resolveLookupTitles(
			db,
			readableFields,
			childDetail.Relations,
			rows,
			uid,
			deptID,
			isSuper,
		); err != nil {
			return nil, err
		}
		for _, row := range rows {
			removeMasterDetailHiddenFields(row, childDetail.Fields, subtable)
		}
		metaFields := orderedMasterDetailFields(readableFields, subtable)
		fieldAccess := make(map[string]string, len(readableFields))
		for _, field := range metaFields {
			fieldAccess[field.Field] = masterDetailConfiguredFieldAccess(
				subtable,
				field,
				masterDetailEffectiveFieldAccess(
					childCanEdit, childEditPolicy, field,
				),
			)
		}
		titleField := readableMasterDetailTitleField(
			relation, childDetail, readableFields, childPolicy, subtable,
		)
		entityTitleField := strings.TrimSpace(childDetail.Entity.TitleField)
		if entityTitleField == "" {
			entityTitleField = "title"
		}
		hiddenEntityTitle :=
			masterDetailColumnPermission(
				subtable, entityTitleField,
			) == MasterDetailColumnHidden
		if titleField == "" || hiddenEntityTitle {
			for _, row := range rows {
				delete(row, "title")
			}
		}
		var summaries []MasterDetailSummary
		if subtable.SummaryPosition != masterDetailSummaryNone {
			allActiveRowsVisible, err := masterDetailSummaryRowsVisible(
				db, childDetail.Entity, recordID, uid, deptID, isSuper,
			)
			if err != nil {
				return nil, err
			}
			if allActiveRowsVisible {
				for _, column := range metaFields {
					function, _ := column.PropsJSON["column_summary"].(string)
					if function == "" || function == "none" || column.Type != "number" || !childVisibility.CanRead(column.Field) {
						continue
					}
					var allRows []map[string]any
					if err := recordScope(db, childDetail.Entity, uid, deptID, isSuper).Table(table).
						Select(column.Field).Where("master_id = ? AND is_deleted = 0 AND status = 1", recordID).Find(&allRows).Error; err != nil {
						return nil, err
					}
					target := column
					if function == "count" {
						target.PropsJSON = model.JSONObject{"scale": 0}
					}
					value, err := aggregateDetailRows(allRows, column.Field, column, target, MasterDetailAggregateConfig{Function: function})
					if err != nil {
						return nil, err
					}
					label := map[string]string{"sum": "合计", "avg": "平均", "max": "最大", "min": "最小", "count": "计数"}[function]
					summaries = append(summaries, MasterDetailSummary{Field: "column_" + column.Field, Label: column.Label + label, Value: value})
				}
			}
			for _, field := range fields {
				if !allActiveRowsVisible || field.Status != model.FieldStatusEnabled || !parentVisibility.CanRead(field.Field) {
					continue
				}
				config, ok, err := FieldMasterDetailAggregate(field)
				if err != nil {
					return nil, err
				}
				if !ok || config.RelationField != mdField.Field {
					continue
				}
				if !masterDetailAggregateSourceVisible(
					config, childDetail.Fields, childVisibility, subtable,
				) {
					continue
				}
				if value, present := parentRecord[field.Field]; present {
					summaries = append(summaries, MasterDetailSummary{Field: field.Field, Label: field.Label, Value: value})
				}
			}
		}
		result = append(result, MasterDetailList{
			Summaries:       summaries,
			RelationID:      relation.ID,
			Field:           mdField.Field,
			TargetEntityID:  childDetail.Entity.ID,
			TargetEntity:    childDetail.Entity.Name,
			TitleField:      titleField,
			Fields:          metaFields,
			FieldAccess:     fieldAccess,
			Rows:            rows,
			Total:           total,
			Page:            page,
			Limit:           limit,
			RowVersionField: "update_time",
			Subtable: visibleMasterDetailSubtableConfig(
				subtable, metaFields, fieldAccess,
			),
		})
	}
	if !foundRelation {
		return nil, fmt.Errorf(
			"%w：关系 %d 不是当前实体的主从关系",
			ErrMasterDetailRequest, relationID,
		)
	}
	return result, nil
}

func masterDetailSummaryRowsVisible(
	db *gorm.DB, child *model.Entity, recordID, uid, deptID int64, isSuper bool,
) (bool, error) {
	if isSuper {
		return true, nil
	}
	query := db.Table(EntityTableName(child.APIName)).Where(
		"master_id = ? AND is_deleted = 0 AND status = 1", recordID,
	)
	switch child.AclMode {
	case model.AclModePrivate:
		query = query.Where("owner <> ?", uid)
	case model.AclModeDept:
		query = query.Where("owner_dept <> ?", deptID)
	default:
		return true, nil
	}
	var hiddenCount int64
	if err := query.Count(&hiddenCount).Error; err != nil {
		return false, err
	}
	return hiddenCount == 0, nil
}

func masterDetailAggregateSourceVisible(
	config *MasterDetailAggregateConfig,
	childFields []model.EntityField,
	visibility FieldVisibility,
	subtable MasterDetailSubtableConfig,
) bool {
	if config == nil {
		return false
	}
	source := config.SourceField
	if source == "" {
		return config.Function == "count"
	}
	field, exists := fieldIndex(childFields)[source]
	if !exists || field.Status != model.FieldStatusEnabled {
		return false
	}
	if !visibility.CanRead(source) {
		return false
	}
	return masterDetailColumnPermission(subtable, source) != MasterDetailColumnHidden
}

func masterDetailFieldAccess(
	policy RuntimeFieldPolicy,
	field model.EntityField,
) string {
	if policy.CanWrite(field.Field) && IsRuleWritableField(field) {
		return FieldAccessEdit
	}
	return FieldAccessRead
}

func masterDetailEffectiveFieldAccess(
	canEdit bool,
	policy RuntimeFieldPolicy,
	field model.EntityField,
) string {
	if !canEdit {
		return FieldAccessRead
	}
	return masterDetailFieldAccess(policy, field)
}

func readableMasterDetailTitleField(
	relation model.EntityRelation,
	child *EntityDetail,
	readableFields []model.EntityField,
	policy RuntimeFieldPolicy,
	config MasterDetailSubtableConfig,
) string {
	candidates := []string{
		relation.TitleField,
		child.Entity.TitleField,
		"title",
	}
	readableNames := make(map[string]bool, len(readableFields))
	for _, field := range readableFields {
		if field.Status == model.FieldStatusEnabled &&
			masterDetailColumnPermission(
				config, field.Field,
			) != MasterDetailColumnHidden {
			readableNames[field.Field] = true
		}
	}
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		if candidate == "title" {
			entityTitleField := strings.TrimSpace(child.Entity.TitleField)
			entityTitleVisible := masterDetailColumnPermission(config, "title") != MasterDetailColumnHidden &&
				(entityTitleField == "" || masterDetailColumnPermission(config, entityTitleField) != MasterDetailColumnHidden)
			if entityTitleVisible &&
				EntityTitleReadable(policy, child.Entity, child.Fields) {
				return "title"
			}
			continue
		}
		if readableNames[candidate] {
			return candidate
		}
	}
	return ""
}

func validateMasterDetailWriteRequest(
	requestID string,
	changes []MasterDetailChange,
) error {
	if requestID == "" {
		return fmt.Errorf(
			"%w：携带 details 时必须提供 request_id",
			ErrMasterDetailRequest,
		)
	}
	if len([]rune(requestID)) > 128 {
		return fmt.Errorf(
			"%w：request_id 不能超过 128 个字符",
			ErrMasterDetailRequest,
		)
	}
	if len(changes) > maxMasterDetailChanges {
		return fmt.Errorf(
			"%w：单次最多提交 %d 个关系",
			ErrMasterDetailRequest, maxMasterDetailChanges,
		)
	}
	seenRelations := make(map[int64]bool, len(changes))
	totalRows := 0
	for index, change := range changes {
		if change.RelationID <= 0 {
			return fmt.Errorf(
				"%w：details[%d].relation_id 必须是正整数",
				ErrMasterDetailRequest, index,
			)
		}
		if seenRelations[change.RelationID] {
			return fmt.Errorf(
				"%w：关系 %d 重复出现",
				ErrMasterDetailRequest, change.RelationID,
			)
		}
		seenRelations[change.RelationID] = true
		totalRows += len(change.Rows)
		if totalRows > maxMasterDetailRows {
			return fmt.Errorf(
				"%w：单次最多提交 %d 行明细",
				ErrMasterDetailRequest, maxMasterDetailRows,
			)
		}
		clientIDs := make(map[string]bool)
		recordIDs := make(map[int64]bool)
		for rowIndex, row := range change.Rows {
			location := fmt.Sprintf(
				"details[%d].rows[%d]", index, rowIndex,
			)
			if err := rejectMasterOwnershipKey(row.Fields); err != nil {
				return fmt.Errorf("%w：%s", err, location)
			}
			if row.SortNo != nil && (*row.SortNo < 0 || *row.SortNo > 1_000_000_000) {
				return fmt.Errorf(
					"%w：%s.sort_no 必须在 0 到 1000000000 之间",
					ErrMasterDetailRequest, location,
				)
			}
			switch strings.ToLower(strings.TrimSpace(row.Operation)) {
			case masterDetailOperationCreate:
				clientID := strings.TrimSpace(row.ClientRowID)
				if clientID == "" {
					return fmt.Errorf(
						"%w：%s 新增行缺少 client_row_id",
						ErrMasterDetailRequest, location,
					)
				}
				if len([]rune(clientID)) > 128 {
					return fmt.Errorf(
						"%w：%s.client_row_id 不能超过 128 个字符",
						ErrMasterDetailRequest, location,
					)
				}
				if clientIDs[clientID] {
					return fmt.Errorf(
						"%w：%s.client_row_id 在本关系内重复",
						ErrMasterDetailRequest, location,
					)
				}
				if row.ID != 0 || row.UpdateTime != nil {
					return fmt.Errorf(
						"%w：%s 新增行不能携带 id 或 update_time",
						ErrMasterDetailRequest, location,
					)
				}
				clientIDs[clientID] = true
			case masterDetailOperationUpdate, masterDetailOperationDelete:
				if row.ID <= 0 {
					return fmt.Errorf(
						"%w：%s 更新或删除行必须携带正整数 id",
						ErrMasterDetailRequest, location,
					)
				}
				if row.UpdateTime == nil {
					return fmt.Errorf(
						"%w：%s 更新或删除行必须携带 update_time",
						ErrMasterDetailRequest, location,
					)
				}
				if recordIDs[row.ID] {
					return fmt.Errorf(
						"%w：%s.id 在同关系请求内重复",
						ErrMasterDetailRequest, location,
					)
				}
				recordIDs[row.ID] = true
				if strings.EqualFold(
					strings.TrimSpace(row.Operation),
					masterDetailOperationDelete,
				) && (len(row.Fields) > 0 || row.SortNo != nil) {
					return fmt.Errorf(
						"%w：%s 删除行不能携带 fields 或 sort_no",
						ErrMasterDetailRequest, location,
					)
				}
			default:
				return fmt.Errorf(
					"%w：%s.op 只支持 create、update、delete",
					ErrMasterDetailRequest, location,
				)
			}
		}
	}
	return nil
}

func rejectMasterOwnershipKey(values map[string]any) error {
	if values == nil {
		return nil
	}
	if _, exists := values["master_id"]; exists {
		return ErrMasterDetailReadOnly
	}
	if _, exists := values["sort_no"]; exists {
		return ErrMasterDetailReadOnly
	}
	return nil
}

func masterDetailDigest(
	operation string,
	entityID, uid, recordID int64,
	fields map[string]any,
	expectTime any,
	changes []MasterDetailChange,
) (string, error) {
	raw, err := json.Marshal(struct {
		Operation  string               `json:"operation"`
		EntityID   int64                `json:"entity_id"`
		UID        int64                `json:"uid"`
		RecordID   int64                `json:"record_id"`
		Fields     map[string]any       `json:"fields"`
		ExpectTime any                  `json:"expect_time"`
		Changes    []MasterDetailChange `json:"changes"`
	}{
		Operation:  operation,
		EntityID:   entityID,
		UID:        uid,
		RecordID:   recordID,
		Fields:     fields,
		ExpectTime: expectTime,
		Changes:    changes,
	})
	if err != nil {
		return "", fmt.Errorf(
			"%w：无法计算请求摘要：%v",
			ErrMasterDetailRequest, err,
		)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func claimMasterDetailOperation(
	tx *gorm.DB,
	scope MasterDetailWriteScope,
	entityID, uid int64,
	requestID, operation, digest string,
) (*model.EntityMasterDetailOperation, bool, error) {
	record := model.EntityMasterDetailOperation{
		EntityID:      entityID,
		RequestUID:    uid,
		RequestID:     requestID,
		ScopeType:     scope.Type,
		ScopeID:       scope.ID,
		ScopeRef:      scope.Ref,
		OperationType: operation,
		PayloadHash:   digest,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 1 {
		return &record, false, nil
	}
	var existing model.EntityMasterDetailOperation
	if err := tx.Where(
		"entity_id = ? AND request_uid = ? AND request_id = ? "+
			"AND scope_type = ? AND scope_id = ? AND scope_ref = ?",
		entityID, uid, requestID,
		scope.Type, scope.ID, scope.Ref,
	).First(&existing).Error; err != nil {
		return nil, false, err
	}
	if existing.PayloadHash != digest ||
		existing.OperationType != operation {
		return nil, false, fmt.Errorf(
			"%w：request_id=%s",
			ErrMasterDetailIdempotency, requestID,
		)
	}
	return &existing, true, nil
}

func finishMasterDetailOperation(
	tx *gorm.DB,
	operation *model.EntityMasterDetailOperation,
	recordID int64,
	updateTime time.Time,
	created map[int64][]MasterDetailCreatedRow,
) error {
	if err := tx.Model(operation).Updates(map[string]any{
		"parent_record_id":   recordID,
		"result_update_time": updateTime,
	}).Error; err != nil {
		return err
	}
	relationIDs := make([]int64, 0, len(created))
	for relationID := range created {
		relationIDs = append(relationIDs, relationID)
	}
	sort.Slice(relationIDs, func(i, j int) bool {
		return relationIDs[i] < relationIDs[j]
	})
	rows := make([]model.EntityMasterDetailOperationRow, 0)
	for _, relationID := range relationIDs {
		for _, row := range created[relationID] {
			rows = append(rows, model.EntityMasterDetailOperationRow{
				OperationID: operation.ID,
				RelationID:  relationID,
				ClientRowID: row.ClientRowID,
				RecordID:    row.ID,
			})
		}
	}
	if len(rows) > 0 {
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
	}
	return nil
}

func loadMasterDetailOperationResult(
	tx *gorm.DB,
	operation *model.EntityMasterDetailOperation,
) (MasterDetailSaveResult, error) {
	var rows []model.EntityMasterDetailOperationRow
	if err := tx.Where("operation_id = ?", operation.ID).
		Order("relation_id ASC, id ASC").
		Find(&rows).Error; err != nil {
		return MasterDetailSaveResult{}, err
	}
	created := make(map[int64][]MasterDetailCreatedRow)
	for _, row := range rows {
		created[row.RelationID] = append(
			created[row.RelationID],
			MasterDetailCreatedRow{
				ClientRowID: row.ClientRowID,
				ID:          row.RecordID,
			},
		)
	}
	var updateTime *time.Time
	if operation.ResultUpdateTime != nil {
		value := *operation.ResultUpdateTime
		updateTime = &value
	}
	result := masterDetailResult(
		operation.ParentRecordID, updateTime, created,
	)
	return result, nil
}

// FindMasterDetailSaveResult 按实体写入幂等键读取已保存的主从写入结果。
// parentRecordID 大于零时要求结果所属主记录一致；未找到返回 ok=false。
func FindMasterDetailSaveResult(
	db *gorm.DB,
	entityID, uid int64,
	requestID string,
	parentRecordID int64,
	operation string,
) (*MasterDetailSaveResult, bool, error) {
	return FindMasterDetailSaveResultScoped(
		db, entityID, uid, requestID, parentRecordID, operation,
		MasterDetailWriteScope{},
	)
}

// FindMasterDetailSaveResultScoped 在指定作用域内读取已保存的主从写入结果。
func FindMasterDetailSaveResultScoped(
	db *gorm.DB,
	entityID, uid int64,
	requestID string,
	parentRecordID int64,
	operation string,
	scope MasterDetailWriteScope,
) (*MasterDetailSaveResult, bool, error) {
	scope = scope.normalized()
	requestID = strings.TrimSpace(requestID)
	operation = strings.TrimSpace(operation)
	if entityID <= 0 || uid <= 0 || requestID == "" {
		return nil, false, nil
	}
	var op model.EntityMasterDetailOperation
	query := db.Where(
		"entity_id = ? AND request_uid = ? AND request_id = ? "+
			"AND scope_type = ? AND scope_id = ? AND scope_ref = ?",
		entityID, uid, requestID,
		scope.Type, scope.ID, scope.Ref,
	)
	if operation != "" {
		query = query.Where("operation_type = ?", operation)
	}
	err := query.Take(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if op.ParentRecordID <= 0 ||
		(parentRecordID > 0 && op.ParentRecordID != parentRecordID) {
		return nil, false, nil
	}
	result, err := loadMasterDetailOperationResult(db, &op)
	if err != nil {
		return nil, false, err
	}
	return &result, true, nil
}

func masterDetailResult(
	recordID int64,
	updateTime *time.Time,
	created map[int64][]MasterDetailCreatedRow,
) MasterDetailSaveResult {
	relationIDs := make([]int64, 0, len(created))
	for relationID := range created {
		relationIDs = append(relationIDs, relationID)
	}
	sort.Slice(relationIDs, func(i, j int) bool {
		return relationIDs[i] < relationIDs[j]
	})
	details := make([]MasterDetailSavedRelation, 0, len(relationIDs))
	for _, relationID := range relationIDs {
		rows := append([]MasterDetailCreatedRow{}, created[relationID]...)
		sort.Slice(rows, func(i, j int) bool {
			return rows[i].ClientRowID < rows[j].ClientRowID
		})
		details = append(details, MasterDetailSavedRelation{
			RelationID: relationID,
			Created:    rows,
		})
	}
	return MasterDetailSaveResult{
		ID:         recordID,
		UpdateTime: updateTime,
		Details:    details,
	}
}

func lockMasterDetailParent(
	tx *gorm.DB,
	e *model.Entity,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	expectTime any,
) error {
	if err := CanAccessEntity(tx, e, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	var rows []map[string]any
	if err := recordScope(tx, e, uid, deptID, isSuper).
		Table(EntityTableName(e.APIName)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND is_deleted = 0", recordID).
		Limit(1).
		Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrRecordNotFound
	}
	if masterID, _ := toInt64Safe(rows[0]["master_id"]); masterID > 0 {
		return ErrMasterDetailOwnership
	}
	expected, ok := parseTime(expectTime)
	if !ok {
		return fmt.Errorf(
			"%w：update_time 格式不正确", ErrMasterDetailRequest,
		)
	}
	current, ok := parseTime(rows[0]["update_time"])
	if !ok || !expected.Equal(current) {
		conflict := &MasterDetailVersionConflict{Scope: "master"}
		if ok {
			conflict.CurrentUpdateTime = current
		}
		return conflict
	}
	return nil
}

type masterDetailAuditCount struct {
	RelationID int64
	Create     int
	Update     int
	Delete     int
}

func applyMasterDetailChanges(
	tx *gorm.DB,
	parentEntityID, parentRecordID, uid, deptID int64,
	isSuper bool,
	operation string,
	changes []MasterDetailChange,
) (
	map[int64][]MasterDetailCreatedRow,
	[]masterDetailAuditCount,
	error,
) {
	created := make(map[int64][]MasterDetailCreatedRow)
	audits := make([]masterDetailAuditCount, 0, len(changes))
	parentDetail, err := GetEntity(tx, parentEntityID)
	if err != nil {
		return nil, nil, err
	}
	parentPolicy, err := LoadRuntimeFieldPolicyForOperation(
		tx, parentDetail.Entity, parentDetail.Fields, uid, isSuper, operation,
	)
	if err != nil {
		return nil, nil, err
	}
	parentVisibility := NewFieldVisibility(
		parentPolicy, parentDetail.Fields,
	)
	parentFields := make(map[int64]model.EntityField, len(parentDetail.Fields))
	for _, field := range parentDetail.Fields {
		parentFields[field.ID] = field
	}
	for _, change := range changes {
		if len(change.Rows) == 0 {
			continue
		}
		var relation model.EntityRelation
		if err := tx.Where(
			"id = ? AND entity_id = ? AND type IN ?",
			change.RelationID, parentEntityID,
			MasterDetailRelationTypes(),
		).First(&relation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil, fmt.Errorf(
					"%w：关系 %d 不是当前实体的主从关系",
					ErrMasterDetailRequest, change.RelationID,
				)
			}
			return nil, nil, err
		}
		relationField, exists := parentFields[relation.FieldID]
		if !exists ||
			relationField.Type != "masterDetail" ||
			relationField.Status != model.FieldStatusEnabled {
			return nil, nil, fmt.Errorf(
				"%w：关系 %d 未绑定启用的主从字段",
				ErrMasterDetailRequest, change.RelationID,
			)
		}
		if !parentVisibility.CanWrite(relationField.Field) {
			return nil, nil, fmt.Errorf(
				"%w：主从字段 %s 不可写",
				ErrNoPermission, relationField.Field,
			)
		}
		childDetail, err := GetEntity(tx, relation.TargetEntityID)
		if err != nil {
			return nil, nil, err
		}
		subtable, err := MasterDetailSubtableConfigOf(relation)
		if err != nil {
			return nil, nil, fmt.Errorf(
				"%w：关系 %d 的子表配置无效：%v",
				ErrMasterDetailRequest, relation.ID, err,
			)
		}
		auditCount := masterDetailAuditCount{
			RelationID: change.RelationID,
		}
		for _, row := range change.Rows {
			switch strings.ToLower(strings.TrimSpace(row.Operation)) {
			case masterDetailOperationCreate:
				if !subtable.AllowAdd {
					return nil, nil, fmt.Errorf(
						"%w：关系 %d 不允许新增明细",
						ErrNoPermission, change.RelationID,
					)
				}
				if row.SortNo != nil && !subtable.AllowSort {
					return nil, nil, fmt.Errorf(
						"%w：关系 %d 不允许调整明细顺序",
						ErrNoPermission, change.RelationID,
					)
				}
				if err := validateMasterDetailWritableColumns(
					subtable, row.Fields,
				); err != nil {
					return nil, nil, err
				}
				clientRowID, err := createMasterDetailRow(
					tx,
					childDetail.Entity,
					childDetail.Fields,
					parentRecordID,
					uid,
					deptID,
					isSuper,
					row.SortNo,
					row.Fields,
				)
				if err != nil {
					return nil, nil, fmt.Errorf(
						"关系 %d 新增行 %s：%w",
						change.RelationID, row.ClientRowID, err,
					)
				}
				created[change.RelationID] = append(
					created[change.RelationID],
					MasterDetailCreatedRow{
						ClientRowID: strings.TrimSpace(row.ClientRowID),
						ID:          clientRowID,
					},
				)
				auditCount.Create++
			case masterDetailOperationUpdate:
				if row.SortNo != nil && !subtable.AllowSort {
					return nil, nil, fmt.Errorf(
						"%w：关系 %d 不允许调整明细顺序",
						ErrNoPermission, change.RelationID,
					)
				}
				if err := validateMasterDetailWritableColumns(
					subtable, row.Fields,
				); err != nil {
					return nil, nil, err
				}
				if err := updateMasterDetailRow(
					tx,
					childDetail.Entity,
					childDetail.Fields,
					change.RelationID,
					parentRecordID,
					row,
					uid,
					deptID,
					isSuper,
				); err != nil {
					return nil, nil, err
				}
				auditCount.Update++
			case masterDetailOperationDelete:
				if !subtable.AllowDelete {
					return nil, nil, fmt.Errorf(
						"%w：关系 %d 不允许删除明细",
						ErrNoPermission, change.RelationID,
					)
				}
				if err := deleteMasterDetailRow(
					tx,
					childDetail.Entity,
					change.RelationID,
					parentRecordID,
					row,
					uid,
					deptID,
					isSuper,
				); err != nil {
					return nil, nil, err
				}
				auditCount.Delete++
			}
		}
		audits = append(audits, auditCount)
	}
	if err := validateMasterDetailRowCounts(
		tx, parentEntityID, parentRecordID,
	); err != nil {
		return nil, nil, err
	}
	return created, audits, nil
}

func createMasterDetailRow(
	tx *gorm.DB,
	child *model.Entity,
	fields []model.EntityField,
	parentRecordID, uid, deptID int64,
	isSuper bool,
	sortNo *int,
	data map[string]any,
) (int64, error) {
	recordID, err := CreateRecord(
		createOwnedRecordContext(tx, child.ID), child, fields, uid, deptID, isSuper, data,
	)
	if err != nil {
		return 0, err
	}
	table := EntityTableName(child.APIName)
	rowSortNo := 0
	if sortNo == nil {
		var current struct {
			Value int64
		}
		if err := tx.Table(table).
			Select("COALESCE(MAX(sort_no), -1) AS value").
			Where("master_id = ? AND is_deleted = 0", parentRecordID).
			Scan(&current).Error; err != nil {
			return 0, err
		}
		rowSortNo = int(current.Value + 1)
	} else {
		rowSortNo = *sortNo
	}
	result := tx.Table(table).
		Where("id = ? AND master_id = 0 AND is_deleted = 0", recordID).
		Updates(map[string]any{
			"master_id":   parentRecordID,
			"sort_no":     rowSortNo,
			"update_time": time.Now(),
		})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, ErrMasterDetailOwnership
	}
	if err := audit.Record(
		tx,
		table,
		recordID,
		model.LogEventUpdate,
		"master_id",
		"0",
		fmt.Sprintf("%d", parentRecordID),
		uid,
	); err != nil {
		return 0, err
	}
	if err := audit.Record(
		tx,
		table,
		recordID,
		model.LogEventUpdate,
		"sort_no",
		"0",
		fmt.Sprintf("%d", rowSortNo),
		uid,
	); err != nil {
		return 0, err
	}
	return recordID, nil
}

func updateMasterDetailRow(
	tx *gorm.DB,
	child *model.Entity,
	fields []model.EntityField,
	relationID int64,
	parentRecordID int64,
	row MasterDetailRow,
	uid, deptID int64,
	isSuper bool,
) error {
	if err := CanAccessEntity(tx, child, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	currentSortNo, err := lockOwnedMasterDetailRow(
		tx, child, relationID, parentRecordID, row, uid, deptID, isSuper,
	)
	if err != nil {
		return err
	}
	if row.SortNo != nil && *row.SortNo != currentSortNo {
		table := EntityTableName(child.APIName)
		if err := tx.Table(table).
			Where("id = ? AND master_id = ? AND is_deleted = 0", row.ID, parentRecordID).
			Updates(map[string]any{
				"sort_no":     *row.SortNo,
				"update_time": time.Now(),
			}).Error; err != nil {
			return fmt.Errorf("更新明细 %d 顺序：%w", row.ID, err)
		}
		if err := audit.Record(
			tx,
			table,
			row.ID,
			model.LogEventUpdate,
			"sort_no",
			fmt.Sprintf("%d", currentSortNo),
			fmt.Sprintf("%d", *row.SortNo),
			uid,
		); err != nil {
			return err
		}
	}
	if len(row.Fields) > 0 {
		if err := updateRecordWithoutVersionCheck(
			tx,
			child,
			fields,
			uid,
			deptID,
			isSuper,
			row.ID,
			row.Fields,
		); err != nil {
			return fmt.Errorf("更新明细 %d：%w", row.ID, err)
		}
	}
	return nil
}

func deleteMasterDetailRow(
	tx *gorm.DB,
	child *model.Entity,
	relationID int64,
	parentRecordID int64,
	row MasterDetailRow,
	uid, deptID int64,
	isSuper bool,
) error {
	if _, err := lockOwnedMasterDetailRow(
		tx, child, relationID, parentRecordID, row, uid, deptID, isSuper,
	); err != nil {
		return err
	}
	if err := deleteRecord(
		tx, child, uid, deptID, isSuper, row.ID, parentRecordID,
	); err != nil {
		return fmt.Errorf("删除明细 %d：%w", row.ID, err)
	}
	return nil
}

func lockOwnedMasterDetailRow(
	tx *gorm.DB,
	child *model.Entity,
	relationID int64,
	parentRecordID int64,
	row MasterDetailRow,
	uid, deptID int64,
	isSuper bool,
) (int, error) {
	var rows []map[string]any
	if err := recordScope(tx, child, uid, deptID, isSuper).
		Table(EntityTableName(child.APIName)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(
			"id = ? AND master_id = ? AND is_deleted = 0",
			row.ID, parentRecordID,
		).
		Limit(1).
		Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, fmt.Errorf(
			"%w：关系行 %d", ErrMasterDetailOwnership, row.ID,
		)
	}
	expected, ok := parseTime(row.UpdateTime)
	if !ok {
		return 0, fmt.Errorf(
			"%w：明细 %d 的 update_time 格式不正确",
			ErrMasterDetailRequest, row.ID,
		)
	}
	current, ok := parseTime(rows[0]["update_time"])
	if !ok || !expected.Equal(current) {
		conflict := &MasterDetailVersionConflict{
			Scope:       "detail",
			RelationID:  relationID,
			RowID:       row.ID,
			ClientRowID: row.ClientRowID,
		}
		if ok {
			conflict.CurrentUpdateTime = current
		}
		return 0, conflict
	}
	currentSortNo, _ := toInt64Safe(rows[0]["sort_no"])
	return int(currentSortNo), nil
}

func validateMasterDetailRowCounts(
	tx *gorm.DB,
	parentEntityID, parentRecordID int64,
) error {
	parentDetail, err := GetEntity(tx, parentEntityID)
	if err != nil {
		return err
	}
	parentFields := make(map[int64]model.EntityField, len(parentDetail.Fields))
	for _, field := range parentDetail.Fields {
		parentFields[field.ID] = field
	}
	for _, relation := range parentDetail.Relations {
		if !IsMasterDetailRelationType(relation.Type) {
			continue
		}
		relationField, exists := parentFields[relation.FieldID]
		if !exists ||
			relationField.Type != "masterDetail" ||
			relationField.Status != model.FieldStatusEnabled {
			continue
		}
		config, err := MasterDetailSubtableConfigOf(relation)
		if err != nil {
			return fmt.Errorf(
				"%w：关系 %d 的子表配置无效：%v",
				ErrMasterDetailRequest, relation.ID, err,
			)
		}
		child, err := GetEntity(tx, relation.TargetEntityID)
		if err != nil {
			return err
		}
		var total int64
		table := EntityTableName(child.Entity.APIName)
		if err := tx.Table(table).
			Where("master_id = ? AND is_deleted = 0", parentRecordID).
			Count(&total).Error; err != nil {
			return err
		}
		if total < int64(config.MinRows) {
			return fmt.Errorf(
				"%w：关系 %d 至少需要 %d 行明细，当前 %d 行",
				ErrMasterDetailRequest, relation.ID, config.MinRows, total,
			)
		}
		if config.MaxRows > 0 && total > int64(config.MaxRows) {
			return fmt.Errorf(
				"%w：关系 %d 最多允许 %d 行明细，当前 %d 行",
				ErrMasterDetailRequest, relation.ID, config.MaxRows, total,
			)
		}
		if total > maxMasterDetailRows {
			return fmt.Errorf(
				"%w：关系 %d 明细超过 %d 行上限",
				ErrMasterDetailRequest, relation.ID, maxMasterDetailRows,
			)
		}
	}
	return nil
}

func masterDetailRecordVersion(
	db *gorm.DB,
	table string,
	recordID int64,
) (time.Time, error) {
	var rows []map[string]any
	if err := db.Table(table).
		Where("id = ? AND is_deleted = 0", recordID).
		Limit(1).
		Find(&rows).Error; err != nil {
		return time.Time{}, err
	}
	if len(rows) == 0 {
		return time.Time{}, ErrRecordNotFound
	}
	value, ok := parseTime(rows[0]["update_time"])
	if !ok {
		return time.Time{}, errors.New("记录缺少合法的 update_time")
	}
	return value, nil
}

func recordMasterDetailAudits(
	tx *gorm.DB,
	parentEntityID, parentRecordID, uid int64,
	audits []masterDetailAuditCount,
) error {
	if len(audits) == 0 {
		return nil
	}
	parent, err := GetEntity(tx, parentEntityID)
	if err != nil {
		return err
	}
	table := EntityTableName(parent.Entity.APIName)
	for _, item := range audits {
		summary := fmt.Sprintf(
			"create=%d,update=%d,delete=%d",
			item.Create, item.Update, item.Delete,
		)
		if err := audit.Record(
			tx,
			table,
			parentRecordID,
			model.LogEventUpdate,
			fmt.Sprintf("master_detail.%d", item.RelationID),
			"",
			summary,
			uid,
		); err != nil {
			return err
		}
	}
	return nil
}
