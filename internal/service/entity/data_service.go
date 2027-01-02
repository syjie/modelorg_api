package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/pkg/decimal"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrNoPermission            = errors.New("无权限操作该实体")
	ErrRecordNotFound          = errors.New("记录不存在")
	ErrRecordDeleted           = errors.New("记录已删除")
	ErrVersionConflict         = errors.New("记录已被他人修改，请刷新后重试")
	ErrUnknownField            = errors.New("字段不存在或已停用")
	ErrEntityNotPublished      = errors.New("实体未发布，无法操作数据")
	ErrTitleTooLong            = errors.New("标题不能超过 255 个字符")
	ErrValidateFailed          = errors.New("校验不通过")
	ErrMasterDetailChild       = errors.New("masterDetail 不产生父表列")
	ErrMasterDetailOwnership   = errors.New("明细记录不存在或不属于当前主记录")
	ErrMasterDetailRequest     = errors.New("主从写入请求不合法")
	ErrMasterDetailReadOnly    = errors.New("禁止直接提交 master_id 修改明细归属")
	ErrMasterDetailIdempotency = errors.New("同一请求标识对应了不同的写入内容")
	ErrComputedFieldReadonly   = errors.New("计算字段由公式自动生成，不可手动写入")
	ErrUniqueConflict          = errors.New("唯一性冲突")
	ErrUniqueRuleNotFound      = errors.New("唯一规则不存在")
	ErrMaintenanceTaskNotFound = errors.New("维护任务不存在")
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
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityAcl{}).
		Where("entity_id = ?", e.ID).
		Count(&count).Error; err != nil {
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
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityAcl{}).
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
	if err := db.Session(&gorm.Session{NewDB: true}).
		Table("ya_user_role").
		Where("user_id = ?", uid).
		Pluck("role_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// CreateRecord 新建实体记录（字段白名单 + 校验 + 默认值 + 流水号）。
func CreateRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, data map[string]any) (int64, error) {
	if !allowOwnedRecordCreate(db, e) {
		return 0, ErrMasterDetailOwnership
	}
	db = apptime.WithDB(db, apptime.FromDB(db))
	if err := CanAccessEntity(db, e, uid, isSuper, "can_create"); err != nil {
		return 0, err
	}
	if err := rejectDraftData(e); err != nil {
		return 0, err
	}
	if err := rejectMasterOwnershipKey(data); err != nil {
		return 0, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_create")
	if err != nil {
		return 0, err
	}
	if err := validateWritablePatch(policy, fields, data, e); err != nil {
		return 0, err
	}
	if err := rejectComputedFieldPatchForWrite(db, fields, data); err != nil {
		return 0, err
	}
	var recordID int64
	if err := db.Transaction(func(tx *gorm.DB) error {
		detail := &EntityDetail{Entity: e, Fields: fields}
		prepared := prepareCreateValues(fields, data, uid, deptID, apptime.FromDB(tx))
		signatures, err := prepareSignatureInputs(tx, fields, prepared, nil, uid)
		if err != nil {
			return err
		}
		values, err := EvaluateEntityValues(
			tx, detail, policy, prepared, uid, deptID, isSuper, nil,
		)
		if err != nil {
			return err
		}
		if err := validateLookupReferences(tx, e, fields, uid, deptID, isSuper, values); err != nil {
			return err
		}
		if err := validateOrganizationValues(tx, fields, values, nil, deptID); err != nil {
			return err
		}
		insert := make(map[string]any, len(fields)+6)
		for _, f := range fields {
			if f.Status != model.FieldStatusEnabled {
				continue
			}
			if f.Type == "signature" && deferSerials(tx) {
				continue
			}
			if f.Type == "masterDetail" {
				continue // 子表数据走从实体，父表不落列
			}
			v := values[f.Field]
			if f.Type == "serial" {
				if deferSerials(tx) {
					continue
				}
				seq, err := NextSerial(tx, e.ID, f.Field, f.PropsJSON)
				if err != nil {
					return err
				}
				v = seq
			}
			if err := validateNewChoices(&f, v, nil); err != nil {
				return err
			}
			if err := validateFieldValue(&f, v); err != nil {
				return err
			}
			if isEmpty(v) || f.Type == "signature" {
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
		title := titleOf(values, fields, insert, e)
		if len([]rune(title)) > 255 {
			return ErrTitleTooLong
		}
		insert["title"] = title
		insert["owner"] = uid
		insert["owner_dept"] = deptID
		insert["create_uid"] = uid
		insert["update_uid"] = uid
		// PostgreSQL 唯一冲突后先回滚保存点，外层事务才能读取冲突规则。
		if err := tx.Transaction(func(write *gorm.DB) error {
			id, err := rawInsertReturningID(write, EntityTableName(e.APIName), insert)
			recordID = id
			return err
		}); err != nil {
			return mapUniqueRuleViolation(tx, e, err)
		}
		if err := bindDesignerAttachments(tx, e, fields, recordID, uid, values, nil); err != nil {
			return err
		}
		if err := resolveSignatureWrites(tx, e, recordID, uid, values, signatures); err != nil {
			return err
		}
		for _, signature := range signatures {
			code := signature.field.Field
			if err := tx.Table(EntityTableName(e.APIName)).Where("id = ?", recordID).UpdateColumn(code, values[code]).Error; err != nil {
				return err
			}
			if err := audit.Record(tx, EntityTableName(e.APIName), recordID, model.LogEventUpdate, code, "", fmt.Sprint(values[code]), uid); err != nil {
				return err
			}
		}
		for _, field := range fields {
			if field.Type == "masterDetail" && field.Status == model.FieldStatusEnabled {
				if err := validateMasterDetailRowCounts(tx, e.ID, recordID); err != nil {
					return err
				}
				break
			}
		}
		if err := audit.Record(tx, EntityTableName(e.APIName), recordID, model.LogEventAdd, "record", "", title, uid); err != nil {
			return err
		}
		changeKey := fmt.Sprintf("create-%d", recordID)
		if err := enqueueRecordAutomationRuns(tx, e, recordID, "create", nil, changeKey, uid); err != nil {
			return err
		}
		return enqueueDateAutomationRuns(
			tx, e, recordID, values, automationFieldNames(fields), changeKey, uid,
		)
	}); err != nil {
		return 0, err
	}
	return recordID, nil
}

func prepareCreateValues(
	fields []model.EntityField,
	data map[string]any,
	uid, deptID int64,
	now time.Time,
) map[string]any {
	prepared := cloneMap(data)
	for index := range fields {
		field := &fields[index]
		if field.Status != model.FieldStatusEnabled || field.Type == "masterDetail" || field.Type == "signature" {
			continue
		}
		if value, exists := prepared[field.Field]; exists && !isEmpty(value) {
			continue
		}
		if defaultValue := ComputeDefaultAt(field, uid, deptID, now); defaultValue != nil {
			prepared[field.Field] = defaultValue
		}
	}
	return prepared
}

// UpdateRecord 更新记录（单格 patch 或整行 patch；字段白名单 + 乐观锁 + 审计）。
func UpdateRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, recordID int64, patch map[string]any, expectTime any) error {
	if expectTime == nil {
		return fmt.Errorf("%w：更新记录必须携带 update_time", ErrValidateFailed)
	}
	return updateRecord(db, e, fields, uid, deptID, isSuper, recordID, patch, expectTime, true)
}

// UpdateRecordByAutomation 供自动化执行器写入经授权的目标记录。
// 仍执行实体与字段权限、规则和唯一约束校验；事务内先锁定目标行，保证并发动作顺序执行。
func UpdateRecordByAutomation(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, recordID int64, patch map[string]any) error {
	for _, field := range fields {
		if _, exists := patch[field.Field]; exists && field.Type == "signature" {
			return fieldValidationError(field.Label, "自动化不能代替本人签署")
		}
	}
	table := EntityTableName(e.APIName)
	return db.Transaction(func(tx *gorm.DB) error {
		var lockedID int64
		err := recordScope(tx, e, uid, deptID, isSuper).
			Table(table).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").
			Where("id = ? AND is_deleted = 0", recordID).
			Take(&lockedID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRecordNotFound
		}
		if err != nil {
			return err
		}
		if lockedID == 0 {
			return ErrRecordNotFound
		}
		return updateRecordWithoutVersionCheck(
			tx, e, fields, uid, deptID, isSuper, recordID, patch,
		)
	})
}

// ValidateAutomationUpdate performs the same permission, record-scope and
// writable-field checks as UpdateRecordByAutomation without writing data.
// It is used by read-only simulations to report the failure a real run would hit.
func ValidateAutomationUpdate(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	patch map[string]any,
) error {
	if err := ValidateAutomationUpdateFields(
		db, e, fields, uid, isSuper, patch,
	); err != nil {
		return err
	}
	var lockedID int64
	err := recordScope(db, e, uid, deptID, isSuper).
		Table(EntityTableName(e.APIName)).
		Select("id").
		Where("id = ? AND is_deleted = 0", recordID).
		Take(&lockedID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrRecordNotFound
	}
	return err
}

// ValidateAutomationUpdateFields validates entity access and writable target
// fields without requiring a persisted record. Read-only simulation uses it for
// updates to the current in-memory record.
func ValidateAutomationUpdateFields(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid int64,
	isSuper bool,
	patch map[string]any,
) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	if err := rejectMasterOwnershipKey(patch); err != nil {
		return err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(
		db, e, fields, uid, isSuper, "can_edit",
	)
	if err != nil {
		return err
	}
	if err := validateWritablePatch(policy, fields, patch, e); err != nil {
		return err
	}
	if err := rejectComputedFieldPatchForWrite(db, fields, patch); err != nil {
		return err
	}
	return nil
}

// updateRecordWithoutVersionCheck 仅供已在事务内锁定记录的内部写入复用，不允许直接暴露给接口。
func updateRecordWithoutVersionCheck(db *gorm.DB, e *model.Entity, fields []model.EntityField, uid, deptID int64, isSuper bool, recordID int64, patch map[string]any) error {
	return updateRecord(db, e, fields, uid, deptID, isSuper, recordID, patch, nil, false)
}

func updateRecord(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	uid, deptID int64,
	isSuper bool,
	recordID int64,
	patch map[string]any,
	expectTime any,
	checkVersion bool,
) error {
	db = apptime.WithDB(db, apptime.FromDB(db))
	if err := CanAccessEntity(db, e, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	if err := rejectMasterOwnershipKey(patch); err != nil {
		return err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_edit")
	if err != nil {
		return err
	}
	if err := validateWritablePatch(policy, fields, patch, e); err != nil {
		return err
	}
	if err := rejectComputedFieldPatchForWrite(db, fields, patch); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	return db.Transaction(func(tx *gorm.DB) error {
		var expectedTime time.Time
		if checkVersion {
			parsed, ok := parseTime(expectTime)
			if !ok {
				return errors.New("update_time 格式不正确")
			}
			expectedTime = parsed
		}
		var old map[string]any
		if err := recordScope(tx, e, uid, deptID, isSuper).Table(table).
			Where("id = ? AND is_deleted = 0", recordID).Scan(&old).Error; err != nil {
			return err
		}
		if old == nil {
			return ErrRecordNotFound
		}
		if masterID, _ := toInt64Safe(old["master_id"]); checkVersion && masterID > 0 {
			return ErrMasterDetailOwnership
		}
		if checkVersion {
			current, ok := parseTime(old["update_time"])
			if !ok || !expectedTime.Equal(current) {
				return ErrVersionConflict
			}
		}

		previousValues := recordRuleValues(fields, old)
		patch = cloneMap(patch)
		signatures, err := prepareSignatureInputs(tx, fields, patch, previousValues, uid)
		if err != nil {
			return err
		}
		if err := resolveSignatureWrites(tx, e, recordID, uid, patch, signatures); err != nil {
			return err
		}
		merged := cloneMap(previousValues)
		merged["id"] = recordID
		changedFields := make(map[string]bool, len(patch))
		for key, value := range patch {
			if key == "title" {
				continue
			}
			if _, exists := fieldIndex(fields)[key]; exists {
				merged[key] = value
				if !sameJSONValue(previousValues[key], value) {
					changedFields[key] = true
				}
			}
		}
		beforeRules := cloneMap(merged)
		detail := &EntityDetail{Entity: e, Fields: fields}
		ruleValues, err := EvaluateEntityValues(
			tx, detail, policy, merged, uid, deptID, isSuper, changedFields,
		)
		if err != nil {
			return err
		}
		effectivePatch := cloneMap(patch)
		for _, field := range fields {
			if field.Status != model.FieldStatusEnabled {
				continue
			}
			if sameJSONValue(beforeRules[field.Field], ruleValues[field.Field]) {
				continue
			}
			effectivePatch[field.Field] = ruleValues[field.Field]
		}
		if err := validateLookupReferences(tx, e, fields, uid, deptID, isSuper, effectivePatch); err != nil {
			return err
		}
		for _, field := range fields {
			if value, changed := effectivePatch[field.Field]; changed {
				if err := validateNewChoices(&field, value, previousValues[field.Field]); err != nil {
					return err
				}
			}
		}
		if err := validateOrganizationValues(tx, fields, effectivePatch, previousValues, deptID); err != nil {
			return err
		}
		if err := bindDesignerAttachments(tx, e, fields, recordID, uid, effectivePatch, previousValues); err != nil {
			return err
		}
		updates, err := buildRecordUpdates(fields, effectivePatch)
		if err != nil {
			return err
		}
		if title, sync := updatedRecordTitle(e, fields, ruleValues, effectivePatch); sync {
			if len([]rune(title)) > 255 {
				return ErrTitleTooLong
			}
			if title != toStr(old["title"]) {
				updates["title"] = title
			} else {
				delete(updates, "title")
			}
		}
		dbUpdates := make(map[string]any, len(updates)+2)
		for k, v := range updates {
			dbUpdates[k] = columnUpdateValue(v)
		}
		dbUpdates["update_uid"] = uid
		updateTime := apptime.FromDB(tx)
		if current, ok := parseTime(old["update_time"]); ok && !updateTime.After(current) {
			updateTime = current.Add(time.Microsecond)
		}
		dbUpdates["update_time"] = updateTime
		updateQuery := tx.Table(table).Where("id = ? AND is_deleted = 0", recordID)
		if checkVersion {
			updateQuery = updateQuery.Where("update_time = ?", expectedTime)
		}
		var res *gorm.DB
		if err := tx.Transaction(func(*gorm.DB) error {
			res = updateQuery.Updates(dbUpdates)
			return res.Error
		}); err != nil {
			return mapUniqueRuleViolation(tx, e, err)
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
		fieldByKey := fieldIndex(fields)
		changedAutomationFields := make([]string, 0, len(effectivePatch))
		for key := range effectivePatch {
			field, exists := fieldByKey[key]
			if !exists || field.Status != model.FieldStatusEnabled {
				continue
			}
			if !sameJSONValue(previousValues[key], ruleValues[key]) {
				changedAutomationFields = append(changedAutomationFields, key)
			}
		}
		if len(changedAutomationFields) == 0 {
			return nil
		}
		if err := cancelDateAutomationRuns(
			tx, e, recordID, changedAutomationFields,
			"日期已调整，原计划已取消", updateTime,
		); err != nil {
			return err
		}
		changeKey := fmt.Sprintf("update-%d", updateTime.UnixNano())
		if err := enqueueRecordAutomationRuns(
			tx, e, recordID, "update", changedAutomationFields, changeKey, uid,
		); err != nil {
			return err
		}
		return enqueueDateAutomationRuns(
			tx, e, recordID, ruleValues, changedAutomationFields, changeKey, uid,
		)
	})
}

// GetRecordForAutomation 返回流程条件、审批人等服务端执行所需的完整记录。
// 该方法仍校验实体操作权和记录级范围，但不裁剪字段；返回值不得直接作为接口响应。
func GetRecordForAutomation(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	recordID, uid, deptID int64,
	isSuper bool,
) (map[string]any, error) {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_view"); err != nil {
		return nil, err
	}
	if err := rejectDraftData(e); err != nil {
		return nil, err
	}
	var row map[string]any
	if err := recordScope(db, e, uid, deptID, isSuper).
		Table(EntityTableName(e.APIName)).
		Where("id = ? AND is_deleted = 0", recordID).
		Scan(&row).Error; err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrRecordNotFound
	}
	normalizeRowForFields(row, fields)
	return row, nil
}

// CanAccessRecord 校验实体操作权、发布状态和记录级范围，不读取业务字段。
func CanAccessRecord(
	db *gorm.DB,
	e *model.Entity,
	recordID, uid, deptID int64,
	isSuper bool,
) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_view"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	if recordID <= 0 {
		return ErrRecordNotFound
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

// resolveRecordAuditLabels runs only after record-level authorization. It adds
// display names for the already-visible creator/updater IDs, not directory access.
func resolveRecordAuditLabels(db *gorm.DB, rows []map[string]any) error {
	names := map[int64]string{}
	ids := make([]int64, 0)
	for _, row := range rows {
		for _, key := range []string{"create_uid", "update_uid"} {
			id, err := toInt64Safe(row[key])
			if err != nil || id <= 0 {
				continue
			}
			if _, seen := names[id]; !seen {
				names[id] = ""
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var users []model.User
	if err := db.Select("id", "nickname").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return err
	}
	for _, user := range users {
		names[user.ID] = user.Nickname
	}
	for _, row := range rows {
		labels := map[string]string{}
		for _, key := range []string{"create_uid", "update_uid"} {
			id, err := toInt64Safe(row[key])
			if err == nil && names[id] != "" {
				labels[key] = names[id]
			}
		}
		if len(labels) > 0 {
			row["__record_system_labels"] = labels
		}
	}
	return nil
}

// GetRecord 记录详情。
func GetRecord(db *gorm.DB, e *model.Entity, fields []model.EntityField, relations []model.EntityRelation, recordID, uid, deptID int64, isSuper bool) (map[string]any, error) {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_view"); err != nil {
		return nil, err
	}
	if err := rejectDraftData(e); err != nil {
		return nil, err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_view")
	if err != nil {
		return nil, err
	}
	readableFields := NewFieldVisibility(policy, fields).ReadableFields(fields)
	var row map[string]any
	if err := recordScope(db, e, uid, deptID, isSuper).Table(EntityTableName(e.APIName)).
		Where("id = ? AND is_deleted = 0", recordID).Scan(&row).Error; err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrRecordNotFound
	}
	normalizeRowForFields(row, readableFields)
	removeRestrictedFields(policy, fields, row)
	if !EntityTitleReadable(policy, e, fields) {
		delete(row, "title")
	}
	if err := resolveLookupTitles(db, readableFields, relations, []map[string]any{row}, uid, deptID, isSuper); err != nil {
		return nil, err
	}
	if err := resolveRecordAuditLabels(db, []map[string]any{row}); err != nil {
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
	policy, err := LoadRuntimeFieldPolicyForOperation(db, e, fields, uid, isSuper, "can_view")
	if err != nil {
		return RecordPage{}, err
	}
	if err := validateQueryFieldAccess(policy, fields, filters, sort, e); err != nil {
		return RecordPage{}, err
	}
	readableFields := NewFieldVisibility(policy, fields).ReadableFields(fields)
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 20
	}
	table := EntityTableName(e.APIName)
	q := recordScope(db, e, uid, deptID, isSuper).Table(table).Where("is_deleted = 0")
	q, err = applyEntityKeyword(db, q, e, fields, policy, keyword)
	if err != nil {
		return RecordPage{}, err
	}
	if err := applyFilters(q, fields, filters); err != nil {
		return RecordPage{}, err
	}
	if sort == "" {
		sort = "-update_time"
	}
	order := buildOrder(sort, fields)

	result := RecordPage{List: make([]map[string]any, 0)}
	if err := q.Count(&result.Total).Error; err != nil {
		return result, err
	}
	if err := q.Order(order).Offset((page - 1) * limit).Limit(limit).Find(&result.List).Error; err != nil {
		return result, err
	}
	for _, row := range result.List {
		normalizeRowForFields(row, readableFields)
		removeRestrictedFields(policy, fields, row)
		if !EntityTitleReadable(policy, e, fields) {
			delete(row, "title")
		}
	}
	if err := resolveLookupTitles(db, readableFields, relations, result.List, uid, deptID, isSuper); err != nil {
		return result, err
	}
	if err := resolveRecordAuditLabels(db, result.List); err != nil {
		return result, err
	}
	return result, nil
}

// DeleteRecord 软删除记录。
func DeleteRecord(db *gorm.DB, e *model.Entity, uid, deptID int64, isSuper bool, recordID int64) error {
	return deleteRecord(db, e, uid, deptID, isSuper, recordID, 0)
}

func deleteRecord(db *gorm.DB, e *model.Entity, uid, deptID int64, isSuper bool, recordID, parentID int64) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_delete"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	return db.Transaction(func(tx *gorm.DB) error {
		var rows []map[string]any
		if err := recordScope(tx, e, uid, deptID, isSuper).Table(table).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND is_deleted = 0", recordID).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrRecordNotFound
		}
		if masterID, _ := toInt64Safe(rows[0]["master_id"]); masterID != parentID {
			return ErrMasterDetailOwnership
		}
		if err := deleteMasterDetailChildren(tx, e.ID, recordID, uid, deptID, isSuper, 0); err != nil {
			return err
		}
		res := tx.Table(table).
			Where("id = ? AND is_deleted = 0", recordID).
			Updates(map[string]any{"is_deleted": 1, "update_uid": uid, "update_time": time.Now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrRecordNotFound
		}
		return audit.Record(tx, table, recordID, model.LogEventDelete, "record", "", "1", uid)
	})
}

// RestoreRecord 恢复软删除记录，并重新触发数据库唯一约束校验。
func RestoreRecord(db *gorm.DB, e *model.Entity, uid, deptID int64, isSuper bool, recordID int64) error {
	if err := CanAccessEntity(db, e, uid, isSuper, "can_edit"); err != nil {
		return err
	}
	if err := rejectDraftData(e); err != nil {
		return err
	}
	table := EntityTableName(e.APIName)
	return db.Transaction(func(tx *gorm.DB) error {
		var rows []map[string]any
		if err := recordScope(tx, e, uid, deptID, isSuper).Table(table).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND is_deleted = 1", recordID).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrRecordNotFound
		}
		if masterID, _ := toInt64Safe(rows[0]["master_id"]); masterID > 0 {
			return ErrMasterDetailOwnership
		}
		var res *gorm.DB
		if err := tx.Transaction(func(write *gorm.DB) error {
			res = write.Table(table).Where("id = ? AND is_deleted = 1", recordID).
				Updates(map[string]any{
					"is_deleted": 0, "update_uid": uid, "update_time": time.Now(),
				})
			return res.Error
		}); err != nil {
			return mapUniqueRuleViolation(tx, e, err)
		}
		if res.RowsAffected == 0 {
			return ErrVersionConflict
		}
		return audit.Record(
			tx, table, recordID, model.LogEventUpdate,
			"is_deleted", "1", "0", uid,
		)
	})
}

func recordRuleValues(fields []model.EntityField, row map[string]any) map[string]any {
	copyRow := make(map[string]any, len(row))
	for key, value := range row {
		copyRow[key] = value
	}
	normalizeRowForFields(copyRow, fields)
	result := make(map[string]any, len(fields))
	for _, field := range fields {
		if field.Type == "lookup" {
			if _, exists := copyRow[field.Field]; !exists {
				if id, ok := copyRow[field.Field+"_id"]; ok {
					copyRow[field.Field] = id
				}
			}
		}
		if value, exists := copyRow[field.Field]; exists {
			result[field.Field] = value
		}
	}
	return result
}

// applyLookupWriteback 在关联值被选择或规则赋值后复制授权来源字段到本实体真实列。
func applyLookupWriteback(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	policy RuntimeFieldPolicy,
	values map[string]any,
	changedLookups map[string]bool,
	uid, deptID int64,
	isSuper bool,
	guard LookupReadGuard,
) error {
	var relations []model.EntityRelation
	if err := db.Where("entity_id = ? AND type = ?", e.ID, "lookup").Find(&relations).Error; err != nil {
		return err
	}
	return applyLookupWritebackForRelations(db, relations, fields, policy, values, changedLookups, uid, deptID, isSuper, guard)
}

func applyLookupWritebackForRelations(db *gorm.DB, relations []model.EntityRelation, fields []model.EntityField,
	policy RuntimeFieldPolicy, values map[string]any, changedLookups map[string]bool, uid, deptID int64,
	isSuper bool, guard LookupReadGuard) error {
	fieldByID := make(map[int64]model.EntityField, len(fields))
	fieldByCode := fieldIndex(fields)
	for _, field := range fields {
		fieldByID[field.ID] = field
	}
	for _, relation := range relations {
		if relation.Type != "lookup" || len(relation.WritebackJSON) == 0 {
			continue
		}
		lookupField, exists := fieldByID[relation.FieldID]
		if !exists || lookupField.Status != model.FieldStatusEnabled {
			continue
		}
		if !changedLookups[lookupField.Field] {
			continue
		}
		raw, selected := values[lookupField.Field]
		if !selected || isEmpty(raw) {
			continue
		}
		recordID, err := toInt64Safe(raw)
		if err != nil || recordID <= 0 {
			continue
		}
		target, err := GetEntity(db, relation.TargetEntityID)
		if err != nil {
			if errors.Is(err, ErrEntityNotFound) {
				return fmt.Errorf("%w：读取关联带出目标失败", ErrValidateFailed)
			}
			return err
		}
		if target.Entity.Status != model.EntityStatusPublished {
			return fmt.Errorf("%w：%s 的关联目标已停用", ErrValidateFailed, lookupField.Label)
		}
		targetFieldByCode := fieldIndex(target.Fields)
		type writebackCopy struct {
			targetField string
			sourceField string
			overwrite   bool
			operator    string
		}
		copies := make([]writebackCopy, 0, len(relation.WritebackJSON))
		sourceFields := make(map[string]struct{}, len(relation.WritebackJSON))
		for targetField, rawMapping := range relation.WritebackJSON {
			mapping := parseLookupWritebackMapping(rawMapping)
			if targetField == "" || mapping.source == "" {
				return fmt.Errorf("%w：关联带出映射缺少目标或来源字段", ErrValidateFailed)
			}
			if !lookupWritebackOperatorValid(mapping.operator) {
				return fmt.Errorf(
					"%w：关联带出运算符 %s 不受支持",
					ErrValidateFailed, mapping.operator,
				)
			}
			field, exists := fieldByCode[targetField]
			if !exists || field.Status != model.FieldStatusEnabled {
				return fmt.Errorf("%w：关联带出目标字段 %s 已停用", ErrValidateFailed, targetField)
			}
			if !policy.CanWrite(field.Field) {
				return fmt.Errorf("%w：关联带出目标字段 %s 无写权限", ErrNoPermission, targetField)
			}
			if !IsLookupRuleSource(field) || !IsRuleWritableField(field) {
				return fmt.Errorf("%w：关联带出不能写入只读字段 %s", ErrValidateFailed, field.Label)
			}
			source, exists := targetFieldByCode[mapping.source]
			if !exists || source.Status != model.FieldStatusEnabled ||
				!IsLookupRuleSource(source) {
				return fmt.Errorf(
					"%w：关联带出来源字段 %s 不存在、已停用或不是单值业务列",
					ErrValidateFailed, mapping.source,
				)
			}
			if !writebackFieldTypesCompatible(source, field) {
				return fmt.Errorf(
					"%w：关联带出来源字段 %s 与目标字段 %s 类型不兼容",
					ErrValidateFailed, mapping.source, targetField,
				)
			}
			if mapping.operator != "replace" &&
				(field.Type != "number" || source.Type != "number") {
				return fmt.Errorf(
					"%w：增加或减少关联带出的来源与目标字段都必须是数字",
					ErrValidateFailed,
				)
			}
			copies = append(copies, writebackCopy{
				targetField: targetField,
				sourceField: mapping.source,
				overwrite:   mapping.overwrite,
				operator:    mapping.operator,
			})
			sourceFields[mapping.source] = struct{}{}
		}
		if guard != nil {
			for sourceField := range sourceFields {
				if err := guard(target.Entity, recordID, sourceField); err != nil {
					return err
				}
			}
		}
		targetRow, err := GetRecord(
			db, target.Entity, target.Fields, target.Relations,
			recordID, uid, deptID, isSuper,
		)
		if err != nil {
			if errors.Is(err, ErrNoPermission) ||
				errors.Is(err, ErrRecordNotFound) {
				return fmt.Errorf(
					"%w：%s 的关联记录不存在或当前账号不可读",
					ErrNoPermission, lookupField.Label,
				)
			}
			return err
		}
		for _, copy := range copies {
			value, readable := targetRow[copy.sourceField]
			if !readable {
				return fmt.Errorf(
					"%w：关联带出来源字段 %s 不可读",
					ErrNoPermission, copy.sourceField,
				)
			}
			if copy.operator == "replace" {
				if !copy.overwrite && !isEmpty(values[copy.targetField]) {
					continue
				}
				values[copy.targetField] = value
				continue
			}
			current := values[copy.targetField]
			left := new(big.Rat)
			if !isEmpty(current) {
				parsed, ok := decimal.Parse(current)
				if !ok {
					return fmt.Errorf(
						"%w：关联带出目标字段 %s 的当前值不是数字",
						ErrValidateFailed, copy.targetField,
					)
				}
				left = parsed
			}
			right := new(big.Rat)
			if !isEmpty(value) {
				parsed, ok := decimal.Parse(value)
				if !ok {
					return fmt.Errorf(
						"%w：关联带出来源字段 %s 不是数字",
						ErrValidateFailed, copy.sourceField,
					)
				}
				right = parsed
			}
			if copy.operator == "increase" {
				left.Add(left, right)
			} else {
				left.Sub(left, right)
			}
			normalized, ok := decimal.Normalize(left)
			if !ok {
				return fmt.Errorf(
					"%w：关联带出数字结果无法规范化",
					ErrValidateFailed,
				)
			}
			values[copy.targetField] = normalized
		}
	}
	return nil
}

func lookupWritebackMapping(raw any) (string, bool, bool) {
	mapping := parseLookupWritebackMapping(raw)
	return mapping.source, mapping.overwrite, mapping.source != ""
}

type lookupWritebackOperation struct {
	source    string
	overwrite bool
	operator  string
}

func parseLookupWritebackMapping(raw any) lookupWritebackOperation {
	switch typed := raw.(type) {
	case string:
		field := strings.TrimSpace(typed)
		return lookupWritebackOperation{source: field, operator: "replace"}
	case map[string]any:
		field := ""
		for _, key := range []string{"source", "source_field", "field"} {
			if value, ok := typed[key].(string); ok && strings.TrimSpace(value) != "" {
				field = strings.TrimSpace(value)
				break
			}
		}
		overwrite, _ := typed["overwrite"].(bool)
		operator, _ := typed["operator"].(string)
		operator = strings.ToLower(strings.TrimSpace(operator))
		if operator == "" {
			operator = "replace"
		}
		return lookupWritebackOperation{
			source: field, overwrite: overwrite, operator: operator,
		}
	default:
		return lookupWritebackOperation{}
	}
}

func lookupWritebackOperatorValid(operator string) bool {
	switch operator {
	case "replace", "increase", "decrease":
		return true
	default:
		return false
	}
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

func recordScopeForPrincipals(
	db *gorm.DB, e *model.Entity, principals []RelationPreviewPrincipal,
) *gorm.DB {
	for _, principal := range principals {
		db = recordScope(
			db, e, principal.UID, principal.DeptID, principal.IsSuper,
		)
	}
	return db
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

// updatedRecordTitle 返回自定义标题应同步的新值。配置字段非空时优先；清空时使用本次显式标题或空值。
func updatedRecordTitle(e *model.Entity, fields []model.EntityField, values, patch map[string]any) (string, bool) {
	if e.TitleField == "" || e.TitleField == "title" {
		return "", false
	}
	_, fieldUpdated := patch[e.TitleField]
	_, titleUpdated := patch["title"]
	if isEmpty(values[e.TitleField]) && !fieldUpdated && !titleUpdated {
		return "", false
	}
	titleValues := cloneMap(values)
	titleValues["title"] = patch["title"]
	return titleOf(titleValues, fields, nil, e), true
}

func titleOf(data map[string]any, fields []model.EntityField, insert map[string]any, e *model.Entity) string {
	if e.TitleField != "" && e.TitleField != "title" {
		if v, ok := data[e.TitleField]; ok && !isEmpty(v) {
			return toStr(v)
		}
		if v, ok := insert[e.TitleField]; ok && !isEmpty(v) {
			return toStr(v)
		}
		if v := data["title"]; !isEmpty(v) {
			return toStr(v)
		}
		return ""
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
			col = textFieldColumn(*f)
		} else {
			// 系统列筛选（owner/status 等）
			col = strings.TrimSpace(key)
			if !isSafeColumn(col) {
				continue
			}
		}
		if rng, ok := v.(map[string]any); ok {
			if from, ok := rng["from"]; ok && !isEmpty(from) {
				q = q.Where(col+" >= ?", filterQueryValue(from))
			}
			if to, ok := rng["to"]; ok && !isEmpty(to) {
				q = q.Where(col+" <= ?", filterQueryValue(to))
			}
			continue
		}
		q = q.Where(col+" = ?", filterQueryValue(v))
	}
	return nil
}

func filterQueryValue(value any) any {
	if number, ok := value.(json.Number); ok {
		return number.String()
	}
	return value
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

func buildOrder(sort string, fields []model.EntityField) string {
	parts := make([]string, 0)
	for _, raw := range strings.Split(sort, ",") {
		name := strings.TrimPrefix(raw, "-")
		column := safeOrderColumn(name, fields)
		if column == "" {
			continue
		}
		direction := " asc"
		if strings.HasPrefix(raw, "-") {
			direction = " desc"
		}
		parts = append(parts, column+direction)
	}
	if len(parts) == 0 {
		return "update_time desc"
	}
	return strings.Join(parts, ", ") + ", id asc"
}

func safeOrderColumn(name string, fields []model.EntityField) string {
	for _, c := range append(systemColumns, "id") {
		if name == c {
			return name
		}
	}
	for _, field := range fields {
		if field.Status != model.FieldStatusEnabled || name != field.Field {
			continue
		}
		switch field.Type {
		case "lookup":
			return field.Field + "_id"
		case "datetimerange":
			return field.Field + "_start"
		case "location":
			return field.Field + "_lng"
		case "masterDetail":
			return ""
		default:
			return field.Field
		}
	}
	return ""
}

// normalizeRowForFields 把驱动返回值规整为前端友好结构（数组解析、定点数值文本化、location 合并）。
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
		case "date":
			if managedTemporal(f) {
				if parsed, ok := parseManagedDate(raw); ok {
					row[f.Field] = temporalDateAnchor(f, parsed)
				}
			}
		case "datetime":
			if managedTemporal(f) {
				if parsed, ok := parseManagedTime(raw, "datetime"); ok {
					row[f.Field] = parsed.Format(time.RFC3339)
				}
			}
		case "checkbox", "cascader", "attachment":
			row[f.Field] = ParsePgArray(raw)
		case "datetimerange":
			row[f.Field] = []any{row[f.Field+"_start"], row[f.Field+"_end"]}
			if managedTemporal(f) {
				kind := "datetime"
				if f.PropsJSON["range_mode"] == "date" {
					kind = "date"
				}
				if start, ok := parseManagedTime(row[f.Field+"_start"], kind); ok {
					if end, ok := parseManagedTime(row[f.Field+"_end"], kind); ok {
						if kind == "date" {
							row[f.Field] = []any{start.Format("2006-01-02"), end.Format("2006-01-02")}
						} else {
							row[f.Field] = []any{start.Format(time.RFC3339), end.Format(time.RFC3339)}
						}
					}
				}
			}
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
			if number, err := formula.NormalizeNumber(raw); err == nil {
				row[f.Field] = number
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
func resolveLookupTitles(
	db *gorm.DB,
	fields []model.EntityField,
	relations []model.EntityRelation,
	rows []map[string]any,
	uid int64,
	deptID int64,
	isSuper bool,
) error {
	return resolveLookupTitlesForPrincipals(
		db, fields, relations, rows,
		[]RelationPreviewPrincipal{{UID: uid, DeptID: deptID, IsSuper: isSuper}},
	)
}

func resolveLookupTitlesForPrincipals(
	db *gorm.DB,
	fields []model.EntityField,
	relations []model.EntityRelation,
	rows []map[string]any,
	principals []RelationPreviewPrincipal,
) error {
	if len(rows) == 0 {
		return nil
	}
	if err := resolveOrganizationLabels(db, fields, rows); err != nil {
		return err
	}
	type targetInfo struct {
		table      string
		titleField string
		display    []string
		references []string
		filters    map[string]any
		fields     map[string]model.EntityField
		readable   bool
		available  bool
		entity     model.Entity
	}
	targetOfField := make(map[int64]targetInfo) // fieldID → target
	for _, rel := range relations {
		if rel.Type != "lookup" {
			continue
		}
		var t model.Entity
		if err := db.First(&t, rel.TargetEntityID).Error; err != nil {
			return fmt.Errorf("读取关联目标实体 %d：%w", rel.TargetEntityID, err)
		}
		tf := rel.TitleField
		if tf == "" {
			tf = t.TitleField
		}
		if tf == "" {
			tf = "title"
		}
		available := t.Status == model.EntityStatusPublished
		for _, principal := range principals {
			if !available {
				break
			}
			if accessErr := CanAccessEntity(
				db, &t, principal.UID, principal.IsSuper, "can_view",
			); accessErr != nil {
				if !errors.Is(accessErr, ErrNoPermission) {
					return fmt.Errorf("校验关联目标实体权限：%w", accessErr)
				}
				available = false
			}
		}
		readable := available
		var display []string
		var references []string
		var byCode map[string]model.EntityField
		if readable {
			var targetFields []model.EntityField
			if err := db.Where("entity_id = ? AND status = ?", t.ID, model.FieldStatusEnabled).
				Find(&targetFields).Error; err != nil {
				return fmt.Errorf("读取关联目标字段策略：%w", err)
			}
			byCode = fieldIndex(targetFields)
			var policies []RuntimeFieldPolicy
			for _, principal := range principals {
				targetPolicy, err := LoadRuntimeFieldPolicy(
					db, &t, targetFields, principal.UID, principal.IsSuper,
				)
				if err != nil {
					return fmt.Errorf("计算关联目标字段策略：%w", err)
				}
				policies = append(policies, targetPolicy)
			}
			policy := intersectRuntimeFieldPolicies(policies...)
			visibility := NewFieldVisibility(policy, targetFields)
			readable = checkLookupTitle(byCode, policy, tf) == nil
			for code := range rel.FieldFiltersJSON {
				if !lookupColumn(byCode[code]) || !visibility.CanRead(code) {
					readable = false
				}
			}
			for _, lookup := range fields {
				if lookup.ID != rel.FieldID {
					continue
				}
				for _, code := range lookupReferenceCodes(lookup) {
					if targetField, exists := byCode[code]; exists && lookupColumn(targetField) && visibility.CanRead(code) {
						references = append(references, code)
					}
				}
			}
			for _, code := range rel.DisplayFieldsJSON {
				field, exists := byCode[code]
				if !exists || code == tf || !visibility.CanRead(code) || !lookupColumn(field) {
					continue
				}
				display = append(display, code)
			}
		}
		targetOfField[rel.FieldID] = targetInfo{
			table:      EntityTableName(t.APIName),
			titleField: tf,
			display:    display,
			references: references,
			filters:    rel.FieldFiltersJSON,
			fields:     byCode,
			readable:   readable,
			available:  available,
			entity:     t,
		}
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
		if !info.available || !info.readable {
			for _, row := range rows {
				if id, _ := toInt64Safe(row[f.Field]); id > 0 {
					row[f.Field+"_title"] = "[受限记录]"
				}
			}
			continue
		}
		var found []map[string]any
		query := recordScopeForPrincipals(db, &info.entity, principals).Table(info.table).
			Select(append(append([]string{"id", info.titleField}, info.display...), info.references...)).
			Where("id IN ? AND is_deleted = 0 AND status = 1", ids)
		for code, filter := range info.filters {
			query = applySimpleFilter(query, info.fields[code], filter)
		}
		if err := query.Find(&found).Error; err != nil {
			return fmt.Errorf("解析关联字段 %s 标题：%w", f.Field, err)
		}
		titleMap := make(map[int64]string, len(found))
		referenceMap := make(map[int64]map[string]any, len(found))
		for _, m := range found {
			id, _ := toInt64Safe(m["id"])
			parts := []string{toStr(m[info.titleField])}
			for _, code := range info.display {
				if value := toStr(m[code]); value != "" {
					parts = append(parts, info.fields[code].Label+"："+value)
				}
			}
			titleMap[id] = strings.Join(parts, " · ")
			if len(info.references) > 0 {
				referenceMap[id] = make(map[string]any, len(info.references))
				for _, code := range info.references {
					referenceMap[id][code] = toStr(m[code])
				}
			}
		}
		for _, row := range rows {
			id, _ := toInt64Safe(row[f.Field])
			if title, ok := titleMap[id]; ok {
				row[f.Field+"_title"] = title
				if reference := referenceMap[id]; len(reference) > 0 {
					group, _ := row["__lookup_references"].(map[string]any)
					if group == nil {
						group = map[string]any{}
						row["__lookup_references"] = group
					}
					group[f.Field] = reference
				}
			} else if id > 0 {
				row[f.Field+"_title"] = "[受限记录]"
			}
		}
	}
	return nil
}

func parseTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case *time.Time:
		if x == nil {
			return time.Time{}, false
		}
		return *x, true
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
	normalized, err := normalizeManagedTemporal(*f, v)
	if err != nil {
		return err
	}
	v = normalized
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
		if isManagedRichText(*f) {
			_, content, err := inspectRichText(toStr(v))
			if err != nil {
				return fieldValidationError(label, err.Error())
			}
			if !content && (ruleBool(vr, "required") || ruleBool(vr, "require")) {
				return fieldValidationError(label, "必填！")
			}
		}
		text := normalizeComponentText(f, toStr(v))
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
		number, ok := decimal.Parse(v)
		if !ok {
			return fieldValidationErrorWithRules(vr, label, "必须是数字")
		}
		if min, text, ok := ruleDecimal(vr, "min_value", "min"); ok && number.Cmp(min) < 0 {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("不能小于%s", text))
		}
		if max, text, ok := ruleDecimal(vr, "max_value", "max"); ok && number.Cmp(max) > 0 {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("不能大于%s", text))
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
	case "region":
		if f.PropsJSON["designer_component"] == "region" {
			level, ok := ruleInt(f.PropsJSON, "region_level")
			if !ok {
				level = 3
			}
			if !validRegionCode(toStr(v), level) {
				return fieldValidationError(label, "行政区划代码无效或与选择精度不符")
			}
		}
	case "signature":
		if id, err := toInt64Safe(v); err != nil || id <= 0 {
			return fieldValidationError(label, "签署内容无效")
		}
	case "cascader":
		values, err := toStrSlice(v)
		if err != nil || len(values) != 2 || strings.TrimSpace(values[0]) == "" || strings.TrimSpace(values[1]) == "" {
			return fieldValidationErrorWithRules(vr, label, "必须是两级选项")
		}
	case "select", "radio":
		if !fieldOptionAllowed(f, scalarTextOrEmpty(v)) {
			return fieldValidationErrorWithRules(vr, label, "不在可选范围内")
		}
	case "checkbox":
		values, err := toStrSlice(v)
		if err != nil {
			return fieldValidationErrorWithRules(vr, label, "选项格式不正确")
		}
		if min, ok := ruleInt(vr, "min_items"); ok && len(values) < min {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("至少选择 %d 项", min))
		}
		if max, ok := ruleInt(vr, "max_items"); ok && max > 0 && len(values) > max {
			return fieldValidationErrorWithRules(vr, label, fmt.Sprintf("最多选择 %d 项", max))
		}
		for _, value := range values {
			if !fieldOptionAllowed(f, value) {
				return fieldValidationErrorWithRules(vr, label, "包含不可选的值")
			}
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

// ValidateFieldValue 暴露实体字段值校验，供流程预览和模拟复用同一规则。
func ValidateFieldValue(field *model.EntityField, value any) error {
	return validateFieldValue(field, value)
}

func fieldOptionAllowed(field *model.EntityField, value string) bool {
	if len(field.OptionsJSON) == 0 {
		return true
	}
	for _, option := range field.OptionsJSON {
		raw, exists := option["value"]
		if !exists {
			raw = option["label"]
		}
		if toStr(raw) == value {
			return true
		}
	}
	return false
}

func scalarTextOrEmpty(value any) string {
	text, _ := scalarText(value)
	return text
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
	case string, []byte, bool, int, int64, float32, float64, json.Number:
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

func ruleDecimal(rules map[string]any, keys ...string) (*big.Rat, string, bool) {
	for _, key := range keys {
		if value, ok := rules[key]; ok {
			if number, parsed := decimal.Parse(value); parsed {
				text, _ := decimal.Text(value)
				return number, text, true
			}
		}
	}
	return nil, "", false
}

func normalizeComponentText(field *model.EntityField, text string) string {
	if field.Type != "input" || field.PropsJSON["designer_component"] == nil {
		return text
	}
	text = strings.TrimSpace(text)
	if field.PropsJSON["designer_component"] == "url" && text != "" && !strings.Contains(text, "://") && !strings.Contains(text, ":") {
		text = "https://" + text
	}
	return text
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
	case "landline":
		if !regexp.MustCompile(`^[0-9+\-() ]{6,20}$`).MatchString(text) || len(regexp.MustCompile(`[0-9]`).FindAllString(text, -1)) < 6 {
			return "联系电话格式不正确"
		}
	case "url":
		parsed, err := url.Parse(text)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || strings.ContainsAny(text, " \t\r\n") {
			return "网址必须是有效的 HTTP 或 HTTPS 地址"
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
	normalized, err := normalizeManagedTemporal(*f, v)
	if err != nil {
		return nil, err
	}
	v = normalized
	out := make(map[string]any, 2)
	multi := propsBool(f.PropsJSON, "multiple")
	switch f.Type {
	case "switch":
		out[f.Field] = toBool(v)
	case "number":
		if v == nil {
			out[f.Field] = nil
			break
		}
		number, err := formula.NormalizeNumber(v)
		if err != nil {
			return nil, fmt.Errorf("%s：%s 必须是数字", f.Label, toStr(v))
		}
		out[f.Field] = number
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
	case "signature":
		id, err := toInt64Safe(v)
		if err != nil || id <= 0 {
			return nil, fieldValidationError(f.Label, "签署内容无效")
		}
		out[f.Field] = id
	case "masterDetail":
		return nil, ErrMasterDetailChild
	case "input":
		out[f.Field] = normalizeComponentText(f, toStr(v))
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
	case "number", "date", "datetime", "time", "signature":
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
	case json.Number:
		return strconv.ParseFloat(strings.TrimSpace(x.String()), 64)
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
	case json.Number:
		value, err := strconv.ParseInt(strings.TrimSpace(x.String()), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("not an int: %v", v)
		}
		return value, nil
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
