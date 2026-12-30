package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
)

// MaxAutomationActions 是单个自动化允许配置的最大动作数。
const MaxAutomationActions = 20

// AutomationActionSource 描述动作输入值的来源：记录字段、系统值或配置常量。
type AutomationActionSource struct {
	Kind  string `json:"kind"`
	Field string `json:"field,omitempty"`
	Name  string `json:"name,omitempty"`
	Value any    `json:"value,omitempty"`
}

// AutomationActionMapping 描述一个目标字段的取值、目标以及缺值处理方式。
type AutomationActionMapping struct {
	Source  AutomationActionSource `json:"source"`
	Target  string                 `json:"target"`
	Type    string                 `json:"type,omitempty"`
	Missing string                 `json:"missing"`
	Default any                    `json:"default,omitempty"`
}

// AutomationActionConfig 是动作的配置元数据；不保存业务记录值。
type AutomationActionConfig struct {
	TargetEntityID int64                     `json:"target_entity_id,omitempty"`
	RecordRef      string                    `json:"record_ref,omitempty"`
	FlowID         int64                     `json:"flow_id,omitempty"`
	ConnectionID   int64                     `json:"connection_id,omitempty"`
	OperationID    int64                     `json:"operation_id,omitempty"`
	Mapping        []AutomationActionMapping `json:"mapping"`
}

// EntityAutomationActionInput 是保存动作配置的入参。
type EntityAutomationActionInput struct {
	ActionType string         `json:"action_type"`
	Enabled    *bool          `json:"enabled"`
	Config     map[string]any `json:"config"`
}

// ListEntityAutomationActions 返回自动化动作配置。
func ListEntityAutomationActions(db *gorm.DB, entityID, automationID int64) ([]model.EntityAutomationAction, error) {
	var automation model.EntityAutomation
	if err := db.Select("id").Where("id = ? AND entity_id = ?", automationID, entityID).First(&automation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAutomationNotFound
		}
		return nil, err
	}
	rows := make([]model.EntityAutomationAction, 0)
	if err := db.Where("automation_id = ?", automationID).Order("seq asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// DecodeAutomationActionConfig 将存储或入参的配置 JSON 解码为强类型配置。
func DecodeAutomationActionConfig(raw map[string]any) (AutomationActionConfig, error) {
	var config AutomationActionConfig
	bytes, err := json.Marshal(raw)
	if err != nil {
		return config, fmt.Errorf("%w：动作配置格式不正确", ErrValidateFailed)
	}
	if err := json.Unmarshal(bytes, &config); err != nil {
		return config, fmt.Errorf("%w：动作配置格式不正确", ErrValidateFailed)
	}
	return config, nil
}

// SaveEntityAutomationActions 以整体替换方式保存自动化动作，并推进自动化版本。
func SaveEntityAutomationActions(
	db *gorm.DB,
	uid, entityID, automationID int64,
	expectedVersion int,
	inputs []EntityAutomationActionInput,
) ([]model.EntityAutomationAction, error) {
	if len(inputs) > MaxAutomationActions {
		return nil, fmt.Errorf("%w：单个自动化最多配置 %d 个动作", ErrValidateFailed, MaxAutomationActions)
	}
	var saved []model.EntityAutomationAction
	err := db.Transaction(func(tx *gorm.DB) error {
		source, err := GetEntity(tx, entityID)
		if err != nil {
			return err
		}
		var automation model.EntityAutomation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND entity_id = ?", automationID, entityID).First(&automation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAutomationNotFound
			}
			return err
		}
		if expectedVersion != automation.Version {
			return ErrVersionConflict
		}
		configs, err := prepareAutomationActions(tx, source, &automation, inputs)
		if err != nil {
			return err
		}
		saved, err = replaceAutomationActions(tx, uid, entityID, automationID, inputs, configs)
		if err != nil {
			return err
		}
		nextVersion := automation.Version + 1
		updateTime := time.Now()
		if err := tx.Model(&model.EntityAutomation{}).Where("id = ? AND version = ?", automation.ID, automation.Version).
			Updates(map[string]any{"version": nextVersion, "update_uid": uid, "update_time": updateTime}).Error; err != nil {
			return err
		}
		if err := cancelAutomationRuns(
			tx, automation.ID, nil,
			"自动化动作已更新，旧版本计划已取消", updateTime,
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func prepareAutomationActions(
	tx *gorm.DB,
	source *EntityDetail,
	automation *model.EntityAutomation,
	inputs []EntityAutomationActionInput,
) ([]AutomationActionConfig, error) {
	if len(inputs) > MaxAutomationActions {
		return nil, fmt.Errorf("%w：单个自动化最多配置 %d 个动作", ErrValidateFailed, MaxAutomationActions)
	}
	configs := make([]AutomationActionConfig, len(inputs))
	for index := range inputs {
		config, err := DecodeAutomationActionConfig(inputs[index].Config)
		if err != nil {
			return nil, err
		}
		if err := validateAutomationAction(tx, source, automation, index+1, inputs[index].ActionType, config); err != nil {
			return nil, err
		}
		configs[index] = config
	}
	return configs, nil
}

func replaceAutomationActions(
	tx *gorm.DB,
	uid, entityID, automationID int64,
	inputs []EntityAutomationActionInput,
	configs []AutomationActionConfig,
) ([]model.EntityAutomationAction, error) {
	var previous []model.EntityAutomationAction
	if err := tx.Where("automation_id = ?", automationID).Order("seq asc").Find(&previous).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("automation_id = ?", automationID).Delete(&model.EntityAutomationAction{}).Error; err != nil {
		return nil, err
	}
	saved := make([]model.EntityAutomationAction, 0, len(inputs))
	for index, input := range inputs {
		enabled := true
		if input.Enabled != nil {
			enabled = *input.Enabled
		}
		configJSON, err := automationConfigObject(configs[index])
		if err != nil {
			return nil, err
		}
		row := model.EntityAutomationAction{
			AutomationID: automationID,
			EntityID:     entityID,
			Seq:          index + 1,
			ActionType:   input.ActionType,
			Enabled:      enabled,
			ConfigJSON:   configJSON,
			CreateUID:    uid,
			UpdateUID:    uid,
		}
		if err := tx.Create(&row).Error; err != nil {
			return nil, err
		}
		saved = append(saved, row)
	}
	if err := auditAutomationActionChanges(tx, uid, automationID, previous, saved); err != nil {
		return nil, err
	}
	return saved, nil
}

type automationActionAuditField struct {
	Key   string
	Value string
}

func automationActionAuditFields(row model.EntityAutomationAction) []automationActionAuditField {
	fields := []automationActionAuditField{
		{Key: "action_type", Value: row.ActionType},
		{Key: "enabled", Value: strconv.FormatBool(row.Enabled)},
	}
	for key, value := range row.ConfigJSON {
		encoded, err := json.Marshal(value)
		if err != nil {
			encoded = []byte(fmt.Sprint(value))
		}
		fields = append(fields, automationActionAuditField{Key: "config." + key, Value: string(encoded)})
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
	return fields
}

func automationActionAuditMap(row model.EntityAutomationAction) map[string]string {
	fields := automationActionAuditFields(row)
	result := make(map[string]string, len(fields))
	for _, field := range fields {
		result[field.Key] = field.Value
	}
	return result
}

func auditAutomationActionChanges(tx *gorm.DB, uid, automationID int64, previous, current []model.EntityAutomationAction) error {
	table := model.EntityAutomation{}.TableName()
	oldBySeq := make(map[int]model.EntityAutomationAction, len(previous))
	for _, row := range previous {
		oldBySeq[row.Seq] = row
	}
	for _, row := range current {
		old, exists := oldBySeq[row.Seq]
		if !exists {
			for _, field := range automationActionAuditFields(row) {
				if err := audit.Record(tx, table, automationID, model.LogEventAdd,
					fmt.Sprintf("action[%d].%s", row.Seq, field.Key), "", field.Value, uid); err != nil {
					return err
				}
			}
			continue
		}
		delete(oldBySeq, row.Seq)
		oldFields := automationActionAuditMap(old)
		newFields := automationActionAuditMap(row)
		keys := make([]string, 0, len(oldFields)+len(newFields))
		seen := make(map[string]struct{}, len(oldFields)+len(newFields))
		for key := range oldFields {
			keys = append(keys, key)
			seen[key] = struct{}{}
		}
		for key := range newFields {
			if _, ok := seen[key]; !ok {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			if oldFields[key] == newFields[key] {
				continue
			}
			if err := audit.Record(tx, table, automationID, model.LogEventUpdate,
				fmt.Sprintf("action[%d].%s", row.Seq, key), oldFields[key], newFields[key], uid); err != nil {
				return err
			}
		}
	}
	for seq := range oldBySeq {
		for _, field := range automationActionAuditFields(oldBySeq[seq]) {
			if err := audit.Record(tx, table, automationID, model.LogEventDelete,
				fmt.Sprintf("action[%d].%s", seq, field.Key), field.Value, "", uid); err != nil {
				return err
			}
		}
	}
	return nil
}

func automationConfigObject(config AutomationActionConfig) (model.JSONObject, error) {
	bytes, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("%w：动作配置格式不正确", ErrValidateFailed)
	}
	var object model.JSONObject
	if err := json.Unmarshal(bytes, &object); err != nil {
		return nil, fmt.Errorf("%w：动作配置格式不正确", ErrValidateFailed)
	}
	return object, nil
}

func validateAutomationAction(
	tx *gorm.DB,
	source *EntityDetail,
	automation *model.EntityAutomation,
	seq int,
	actionType string,
	config AutomationActionConfig,
) error {
	switch actionType {
	case model.AutomationActionCreateRecord, model.AutomationActionUpdateRecord,
		model.AutomationActionSendMessage, model.AutomationActionStartFlow, model.AutomationActionCallConnection:
	default:
		return fmt.Errorf("%w：第 %d 个动作类型不受支持", ErrValidateFailed, seq)
	}
	for _, mapping := range config.Mapping {
		if err := validateAutomationMappingShape(source, mapping, seq, automation.Enabled); err != nil {
			return err
		}
	}
	if !automation.Enabled {
		return nil
	}
	switch actionType {
	case model.AutomationActionCreateRecord:
		if config.TargetEntityID <= 0 {
			return fmt.Errorf("%w：第 %d 个动作缺少目标实体", ErrValidateFailed, seq)
		}
		target, err := GetEntity(tx, config.TargetEntityID)
		if err != nil {
			return fmt.Errorf("%w：第 %d 个动作目标实体不存在", ErrValidateFailed, seq)
		}
		if target.Entity.Status == model.EntityStatusDraft {
			return fmt.Errorf("%w：第 %d 个动作目标实体尚未发布", ErrValidateFailed, seq)
		}
		if len(config.Mapping) == 0 {
			return fmt.Errorf("%w：第 %d 个动作至少需要一条字段映射", ErrValidateFailed, seq)
		}
		return validateMappingTargetsTarget(source, config.Mapping, target.Fields, seq)
	case model.AutomationActionUpdateRecord:
		if config.TargetEntityID <= 0 {
			return fmt.Errorf("%w：第 %d 个动作缺少目标实体", ErrValidateFailed, seq)
		}
		target, err := GetEntity(tx, config.TargetEntityID)
		if err != nil {
			return fmt.Errorf("%w：第 %d 个动作目标实体不存在", ErrValidateFailed, seq)
		}
		if target.Entity.Status == model.EntityStatusDraft {
			return fmt.Errorf("%w：第 %d 个动作目标实体尚未发布", ErrValidateFailed, seq)
		}
		if len(config.Mapping) == 0 {
			return fmt.Errorf("%w：第 %d 个动作至少需要一条字段映射", ErrValidateFailed, seq)
		}
		if err := validateRecordRef(source, target, config, seq); err != nil {
			return err
		}
		return validateMappingTargetsTarget(source, config.Mapping, target.Fields, seq)
	case model.AutomationActionSendMessage:
		if len(config.Mapping) == 0 {
			return fmt.Errorf("%w：第 %d 个站内消息动作至少需要接收人映射", ErrValidateFailed, seq)
		}
		hasReceiver := false
		for _, mapping := range config.Mapping {
			expectedType := ""
			switch mapping.Target {
			case "receiver":
				hasReceiver = true
				expectedType = "number"
			case "title", "content":
				expectedType = "input"
			default:
				return fmt.Errorf("%w：第 %d 个站内消息动作目标 %s 不受支持", ErrValidateFailed, seq, mapping.Target)
			}
			if mapping.Type != expectedType {
				return fmt.Errorf("%w：第 %d 个站内消息动作映射目标 %s 的类型应为 %s", ErrValidateFailed, seq, mapping.Target, expectedType)
			}
			if err := validateAutomationMappingSourceType(source, mapping, expectedType, seq); err != nil {
				return err
			}
		}
		if !hasReceiver {
			return fmt.Errorf("%w：第 %d 个站内消息动作缺少接收人映射", ErrValidateFailed, seq)
		}
		return nil
	case model.AutomationActionStartFlow:
		var flow model.FlowDefinition
		if err := tx.Select("id", "entity_id", "status").First(&flow, config.FlowID).Error; err != nil {
			return fmt.Errorf("%w：第 %d 个发起流程动作的流程不存在", ErrValidateFailed, seq)
		}
		if flow.Status != model.FlowStatusPublished {
			return fmt.Errorf("%w：第 %d 个发起流程动作的流程尚未发布", ErrValidateFailed, seq)
		}
		if len(config.Mapping) == 0 {
			if flow.EntityID != source.Entity.ID {
				return fmt.Errorf("%w：第 %d 个动作跨实体发起流程必须配置字段映射", ErrValidateFailed, seq)
			}
			return nil
		}
		target, err := GetEntity(tx, flow.EntityID)
		if err != nil {
			return fmt.Errorf("%w：第 %d 个动作目标流程实体不存在", ErrValidateFailed, seq)
		}
		return validateMappingTargetsTarget(source, config.Mapping, target.Fields, seq)
	case model.AutomationActionCallConnection:
		var connection model.ExternalConnection
		if err := tx.First(&connection, config.ConnectionID).Error; err != nil {
			return fmt.Errorf("%w：第 %d 个外部请求动作的连接不存在", ErrValidateFailed, seq)
		}
		if !connection.Enabled {
			return fmt.Errorf("%w：第 %d 个外部请求动作的连接未启用", ErrValidateFailed, seq)
		}
		var operation model.ExternalOperation
		if err := tx.First(&operation, config.OperationID).Error; err != nil {
			return fmt.Errorf("%w：第 %d 个外部请求动作的操作不存在", ErrValidateFailed, seq)
		}
		if operation.ConnectionID != connection.ID || !operation.Enabled {
			return fmt.Errorf("%w：第 %d 个外部请求动作的操作未启用或不属于该连接", ErrValidateFailed, seq)
		}
		if len(config.Mapping) == 0 {
			return fmt.Errorf("%w：第 %d 个外部请求动作至少需要一条请求映射", ErrValidateFailed, seq)
		}
		for _, mapping := range config.Mapping {
			if strings.TrimSpace(mapping.Target) == "" {
				return fmt.Errorf("%w：第 %d 个动作的映射目标不能为空", ErrValidateFailed, seq)
			}
			if err := validateAutomationMappingSourceType(source, mapping, mapping.Type, seq); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

func validateAutomationMappingShape(source *EntityDetail, mapping AutomationActionMapping, seq int, strict bool) error {
	if strings.TrimSpace(mapping.Target) == "" {
		return fmt.Errorf("%w：第 %d 个动作的映射目标不能为空", ErrValidateFailed, seq)
	}
	mappingType := strings.TrimSpace(mapping.Type)
	if mappingType == "" {
		return fmt.Errorf("%w：第 %d 个动作的映射必须声明目标类型", ErrValidateFailed, seq)
	}
	switch mapping.Missing {
	case "skip", "error":
	case "default":
		if mapping.Default == nil {
			return fmt.Errorf("%w：第 %d 个动作的缺省值策略缺少默认值", ErrValidateFailed, seq)
		}
	default:
		return fmt.Errorf("%w：第 %d 个动作的缺值处理必须为 skip、default 或 error", ErrValidateFailed, seq)
	}
	switch mapping.Source.Kind {
	case "field":
		if strings.TrimSpace(mapping.Source.Field) == "" {
			return fmt.Errorf("%w：第 %d 个动作的来源字段不能为空", ErrValidateFailed, seq)
		}
		var sourceType string
		for index := range source.Fields {
			if source.Fields[index].Field == mapping.Source.Field {
				sourceType = source.Fields[index].Type
				break
			}
		}
		if sourceType == "" {
			if strict {
				return fmt.Errorf("%w：第 %d 个动作的来源字段 %s 不存在或已停用", ErrValidateFailed, seq, mapping.Source.Field)
			}
		} else if !automationMappingTypeCompatible(sourceType, mappingType) {
			return fmt.Errorf("%w：第 %d 个动作的来源字段 %s (%s) 与声明类型 %s 不兼容", ErrValidateFailed, seq, mapping.Source.Field, sourceType, mappingType)
		}
		if strict && !hasEnabledAutomationField(source.Fields, mapping.Source.Field) {
			return fmt.Errorf("%w：第 %d 个动作的来源字段 %s 不存在或已停用", ErrValidateFailed, seq, mapping.Source.Field)
		}
	case "system":
		switch mapping.Source.Name {
		case "record.id", "record.title", "run_as.uid", "run_as.dept_id":
		default:
			return fmt.Errorf("%w：第 %d 个动作的系统来源 %s 不受支持", ErrValidateFailed, seq, mapping.Source.Name)
		}
		sourceType := map[string]string{
			"record.id": "number", "record.title": "input",
			"run_as.uid": "number", "run_as.dept_id": "number",
		}[mapping.Source.Name]
		if !automationMappingTypeCompatible(sourceType, mappingType) {
			return fmt.Errorf("%w：第 %d 个动作的系统来源 %s (%s) 与声明类型 %s 不兼容", ErrValidateFailed, seq, mapping.Source.Name, sourceType, mappingType)
		}
	case "literal":
		if !automationLiteralTypeCompatible(mapping.Source.Value, mappingType) {
			return fmt.Errorf("%w：第 %d 个动作的固定值类型与目标类型 %s 不兼容", ErrValidateFailed, seq, mappingType)
		}
	default:
		return fmt.Errorf("%w：第 %d 个动作的来源类型不受支持", ErrValidateFailed, seq)
	}
	return nil
}

func validateMappingTargetsTarget(source *EntityDetail, mapping []AutomationActionMapping, fields []model.EntityField, seq int) error {
	for _, item := range mapping {
		var targetField *model.EntityField
		for index := range fields {
			if fields[index].Field == item.Target && fields[index].Status == model.FieldStatusEnabled {
				targetField = &fields[index]
				break
			}
		}
		if targetField == nil {
			return fmt.Errorf("%w：第 %d 个动作的目标字段 %s 不存在或已停用", ErrValidateFailed, seq, item.Target)
		}
		if item.Type != targetField.Type {
			return fmt.Errorf("%w：第 %d 个动作映射目标 %s 的类型应为 %s", ErrValidateFailed, seq, item.Target, targetField.Type)
		}
		if err := validateAutomationMappingSourceType(source, item, targetField.Type, seq); err != nil {
			return err
		}
	}
	return nil
}

func validateAutomationMappingSourceType(source *EntityDetail, mapping AutomationActionMapping, targetType string, seq int) error {
	switch mapping.Source.Kind {
	case "field":
		for index := range source.Fields {
			field := source.Fields[index]
			if field.Field != mapping.Source.Field {
				continue
			}
			if !automationMappingTypeCompatible(field.Type, targetType) {
				return fmt.Errorf("%w：第 %d 个动作的来源字段 %s (%s) 与目标类型 %s 不兼容", ErrValidateFailed, seq, field.Field, field.Type, targetType)
			}
			return nil
		}
	case "system":
		sourceType := map[string]string{
			"record.id": "number", "record.title": "input",
			"run_as.uid": "number", "run_as.dept_id": "number",
		}[mapping.Source.Name]
		if sourceType == "" {
			return fmt.Errorf("%w：第 %d 个动作的系统来源 %s 不受支持", ErrValidateFailed, seq, mapping.Source.Name)
		}
		if !automationMappingTypeCompatible(sourceType, targetType) {
			return fmt.Errorf("%w：第 %d 个动作的系统来源 %s (%s) 与目标类型 %s 不兼容", ErrValidateFailed, seq, mapping.Source.Name, sourceType, targetType)
		}
	case "literal":
		return nil
	}
	return nil
}

func automationLiteralTypeCompatible(value any, targetType string) bool {
	if value == nil {
		return false
	}
	switch targetType {
	case "number", "serial":
		switch value.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64,
			float32, float64, json.Number:
			return true
		default:
			return false
		}
	case "switch":
		_, ok := value.(bool)
		return ok
	case "date", "datetime", "time", "input", "textarea", "richtext", "select", "radio":
		_, ok := value.(string)
		return ok
	default:
		return false
	}
}

func automationMappingTypeCompatible(sourceType, targetType string) bool {
	if sourceType == "" || targetType == "" || sourceType == targetType {
		return true
	}
	textTargets := map[string]bool{"input": true, "textarea": true, "richtext": true}
	scalarSources := map[string]bool{
		"input": true, "textarea": true, "richtext": true, "number": true, "select": true,
		"radio": true, "switch": true, "date": true, "datetime": true, "time": true, "serial": true,
	}
	if textTargets[targetType] && scalarSources[sourceType] {
		return true
	}
	numeric := map[string]bool{"number": true, "serial": true}
	return numeric[targetType] && numeric[sourceType]
}

func validateRecordRef(source, target *EntityDetail, config AutomationActionConfig, seq int) error {
	recordRef := strings.TrimSpace(config.RecordRef)
	if recordRef == "" || recordRef == "current" {
		if config.TargetEntityID != source.Entity.ID {
			return fmt.Errorf("%w：第 %d 个动作更新其他实体时必须通过字段或记录 ID 定位目标记录", ErrValidateFailed, seq)
		}
		return nil
	}
	if strings.HasPrefix(recordRef, "id:") {
		parsed, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(recordRef, "id:")), 10, 64)
		if err != nil || parsed <= 0 {
			return fmt.Errorf("%w：第 %d 个动作的目标记录 ID 无效", ErrValidateFailed, seq)
		}
		return nil
	}
	if !strings.HasPrefix(recordRef, "field:") {
		return fmt.Errorf("%w：第 %d 个动作的记录定位方式不受支持", ErrValidateFailed, seq)
	}
	name := strings.TrimSpace(strings.TrimPrefix(recordRef, "field:"))
	var field *model.EntityField
	for index := range source.Fields {
		if source.Fields[index].Field == name {
			field = &source.Fields[index]
			break
		}
	}
	if field == nil {
		return fmt.Errorf("%w：第 %d 个动作的记录定位字段 %s 不存在", ErrValidateFailed, seq, name)
	}
	if field.Status != model.FieldStatusEnabled {
		return fmt.Errorf("%w：第 %d 个动作的记录定位字段 %s 已停用", ErrValidateFailed, seq, name)
	}
	switch field.Type {
	case "lookup":
		var relation *model.EntityRelation
		for index := range source.Relations {
			if source.Relations[index].FieldID == field.ID {
				relation = &source.Relations[index]
				break
			}
		}
		if relation == nil {
			return fmt.Errorf("%w：第 %d 个动作的定位字段 %s 缺少关系配置", ErrValidateFailed, seq, name)
		}
		if relation.TargetEntityID != target.Entity.ID {
			return fmt.Errorf("%w：第 %d 个动作的定位字段 %s 关联的目标实体与更新目标不一致", ErrValidateFailed, seq, name)
		}
	case "number", "serial":
	default:
		return fmt.Errorf("%w：第 %d 个动作的定位字段必须为 lookup、number 或 serial 类型", ErrValidateFailed, seq)
	}
	return nil
}

func validateExistingAutomationActions(tx *gorm.DB, source *EntityDetail, automation *model.EntityAutomation) error {
	var rows []model.EntityAutomationAction
	if err := tx.Where("automation_id = ?", automation.ID).Order("seq asc").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		config, err := DecodeAutomationActionConfig(row.ConfigJSON)
		if err != nil {
			return err
		}
		if err := validateAutomationAction(tx, source, automation, row.Seq, row.ActionType, config); err != nil {
			return err
		}
	}
	return nil
}
