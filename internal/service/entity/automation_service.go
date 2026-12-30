package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

// ErrAutomationNotFound 表示实体自动化不存在或不属于当前实体。
var ErrAutomationNotFound = errors.New("自动化不存在")

// EntityAutomationInput 是保存自动化配置的入参。
type EntityAutomationInput struct {
	Name            string                         `json:"name"`
	TriggerType     string                         `json:"trigger_type"`
	TriggerJSON     map[string]any                 `json:"trigger_json"`
	ConditionJSON   map[string]any                 `json:"condition_json"`
	Enabled         bool                           `json:"enabled"`
	RunAsUID        int64                          `json:"run_as_uid"`
	FailurePolicy   string                         `json:"failure_policy"`
	ExpectedVersion int                            `json:"expected_version"`
	Actions         *[]EntityAutomationActionInput `json:"actions,omitempty"`
}

// EntityAutomationView 返回配置和最近运行状态。
type EntityAutomationView struct {
	model.EntityAutomation
	RecentRun *model.EntityAutomationRun `json:"recent_run"`
}

// ListEntityAutomations 返回实体自动化及最近一次运行摘要。
func ListEntityAutomations(db *gorm.DB, entityID int64) ([]EntityAutomationView, error) {
	var rows []model.EntityAutomation
	if err := db.Where("entity_id = ?", entityID).Order("id desc").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]EntityAutomationView, 0, len(rows))
	for _, row := range rows {
		view := EntityAutomationView{EntityAutomation: row}
		var run model.EntityAutomationRun
		err := db.Where("automation_id = ?", row.ID).Order("id desc").Take(&run).Error
		if err == nil {
			view.RecentRun = &run
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		result = append(result, view)
	}
	return result, nil
}

// SaveEntityAutomation 新建或按预期版本更新自动化；启停与配置调整都会推进版本。
func SaveEntityAutomation(db *gorm.DB, uid, entityID, automationID int64, input EntityAutomationInput) (*EntityAutomationView, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.FailurePolicy = strings.TrimSpace(input.FailurePolicy)
	if input.FailurePolicy == "" {
		input.FailurePolicy = "pause"
	}
	var saved model.EntityAutomation
	err := db.Transaction(func(tx *gorm.DB) error {
		detail, err := GetEntity(tx, entityID)
		if err != nil {
			return err
		}
		if err := validateAutomationInput(tx, detail, input); err != nil {
			return err
		}
		if automationID > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND entity_id = ?", automationID, entityID).First(&saved).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAutomationNotFound
				}
				return err
			}
			if input.ExpectedVersion != saved.Version {
				return ErrVersionConflict
			}
			old := saved
			saved.Name = input.Name
			saved.TriggerType = input.TriggerType
			saved.TriggerJSON = model.JSONObject(input.TriggerJSON)
			saved.ConditionJSON = model.JSONObject(input.ConditionJSON)
			saved.Enabled = input.Enabled
			saved.RunAsUID = input.RunAsUID
			saved.FailurePolicy = input.FailurePolicy
			saved.Version++
			saved.UpdateUID = uid
			saved.UpdateTime = time.Now()
			var actionConfigs []AutomationActionConfig
			if input.Actions != nil {
				var prepareErr error
				actionConfigs, prepareErr = prepareAutomationActions(tx, detail, &saved, *input.Actions)
				if prepareErr != nil {
					return prepareErr
				}
			} else if saved.Enabled {
				if err := validateExistingAutomationActions(tx, detail, &saved); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.EntityAutomation{}).Where("id = ? AND version = ?", saved.ID, old.Version).Updates(map[string]any{
				"name": saved.Name, "trigger_type": saved.TriggerType, "trigger_json": saved.TriggerJSON,
				"condition_json": saved.ConditionJSON, "enabled": saved.Enabled, "run_as_uid": saved.RunAsUID,
				"failure_policy": saved.FailurePolicy, "version": saved.Version, "update_uid": uid, "update_time": saved.UpdateTime,
			}).Error; err != nil {
				return err
			}
			for field, values := range map[string][2]any{
				"name": {old.Name, saved.Name}, "trigger_type": {old.TriggerType, saved.TriggerType},
				"trigger_json": {old.TriggerJSON, saved.TriggerJSON}, "condition_json": {old.ConditionJSON, saved.ConditionJSON},
				"enabled": {old.Enabled, saved.Enabled}, "run_as_uid": {old.RunAsUID, saved.RunAsUID},
				"failure_policy": {old.FailurePolicy, saved.FailurePolicy}, "version": {old.Version, saved.Version},
			} {
				if !sameJSONValue(values[0], values[1]) {
					if err := audit.Record(tx, saved.TableName(), saved.ID, model.LogEventUpdate, field, fmt.Sprint(values[0]), fmt.Sprint(values[1]), uid); err != nil {
						return err
					}
				}
			}
			if input.Actions != nil {
				if _, err := replaceAutomationActions(tx, uid, entityID, saved.ID, *input.Actions, actionConfigs); err != nil {
					return err
				}
			}
			reason := "自动化已更新，旧版本计划已取消"
			if !saved.Enabled {
				reason = "自动化已停用，计划已取消"
			}
			if err := cancelAutomationRuns(tx, saved.ID, nil, reason, saved.UpdateTime); err != nil {
				return err
			}
		} else {
			if input.ExpectedVersion != 0 {
				return ErrVersionConflict
			}
			var duplicate int64
			if err := tx.Model(&model.EntityAutomation{}).Where("entity_id = ? AND name = ?", entityID, input.Name).Count(&duplicate).Error; err != nil {
				return err
			}
			if duplicate > 0 {
				return fmt.Errorf("%w：自动化名称已存在", ErrValidateFailed)
			}
			saved = model.EntityAutomation{EntityID: entityID, Name: input.Name, TriggerType: input.TriggerType,
				TriggerJSON: model.JSONObject(input.TriggerJSON), ConditionJSON: model.JSONObject(input.ConditionJSON),
				Enabled: input.Enabled, Version: 1, RunAsUID: input.RunAsUID, FailurePolicy: input.FailurePolicy,
				CreateUID: uid, UpdateUID: uid}
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
			if input.Actions != nil {
				actionConfigs, err := prepareAutomationActions(tx, detail, &saved, *input.Actions)
				if err != nil {
					return err
				}
				if _, err := replaceAutomationActions(tx, uid, entityID, saved.ID, *input.Actions, actionConfigs); err != nil {
					return err
				}
			}
			if err := audit.Record(tx, saved.TableName(), saved.ID, model.LogEventAdd, "automation", "", saved.Name, uid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &EntityAutomationView{EntityAutomation: saved}, nil
}

func validateAutomationInput(tx *gorm.DB, detail *EntityDetail, input EntityAutomationInput) error {
	if input.Name == "" || len([]rune(input.Name)) > 128 {
		return fmt.Errorf("%w：自动化名称不能为空且不超过 128 字", ErrValidateFailed)
	}
	mustBeRunnable := input.Enabled
	switch input.TriggerType {
	case "after_create":
	case "field_change":
		fields := stringList(input.TriggerJSON["fields"])
		if len(fields) == 0 {
			return fmt.Errorf("%w：字段变化触发至少选择一个字段", ErrValidateFailed)
		}
		if mustBeRunnable {
			for _, field := range fields {
				if !hasEnabledAutomationField(detail.Fields, field) {
					return fmt.Errorf("%w：触发字段 %s 不存在或已停用", ErrValidateFailed, field)
				}
			}
		}
	case "status_change":
		field := automationString(input.TriggerJSON["field"])
		if field == "" {
			return fmt.Errorf("%w：状态变化触发需要启用的状态字段", ErrValidateFailed)
		}
		if mustBeRunnable && !hasEnabledAutomationField(detail.Fields, field) {
			return fmt.Errorf("%w：状态变化触发需要启用的状态字段", ErrValidateFailed)
		}
	case "date_reached":
		field := automationString(input.TriggerJSON["field"])
		if field == "" {
			return fmt.Errorf("%w：日期触发字段 %s 不存在或已停用", ErrValidateFailed, field)
		}
		if mustBeRunnable {
			if !hasEnabledAutomationField(detail.Fields, field) {
				return fmt.Errorf("%w：日期触发字段 %s 不存在或已停用", ErrValidateFailed, field)
			}
			for _, candidate := range detail.Fields {
				if candidate.Field == field && candidate.Type != "date" && candidate.Type != "datetime" {
					return fmt.Errorf("%w：日期触发只能选择日期或日期时间字段", ErrValidateFailed)
				}
			}
		}
	default:
		return fmt.Errorf("%w：不支持的触发类型 %s", ErrValidateFailed, input.TriggerType)
	}
	switch input.FailurePolicy {
	case "pause", "retry", "continue":
	default:
		return fmt.Errorf("%w：不支持的失败策略", ErrValidateFailed)
	}
	if mustBeRunnable {
		var user model.User
		if err := tx.Select("id", "status").First(&user, input.RunAsUID).Error; err != nil || user.Status != model.UserStatusEnabled {
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			return fmt.Errorf("%w：执行身份不存在或已停用", ErrValidateFailed)
		}
	}
	var condition rules.Condition
	raw, err := json.Marshal(input.ConditionJSON)
	if err != nil {
		return fmt.Errorf("%w：条件格式不正确", ErrValidateFailed)
	}
	if err := json.Unmarshal(raw, &condition); err != nil {
		return fmt.Errorf("%w：条件格式不正确", ErrValidateFailed)
	}
	if mustBeRunnable {
		for _, field := range conditionFields(condition) {
			if !hasEnabledAutomationField(detail.Fields, field) {
				return fmt.Errorf("%w：条件字段 %s 不存在或已停用", ErrValidateFailed, field)
			}
		}
	}
	if _, err := rules.Match(condition, map[string]any{}); err != nil {
		return fmt.Errorf("%w：条件表达式不合法：%v", ErrValidateFailed, err)
	}
	return nil
}

func hasEnabledAutomationField(fields []model.EntityField, name string) bool {
	for _, field := range fields {
		if field.Field == name && field.Status == model.FieldStatusEnabled {
			return true
		}
	}
	return false
}

func automationString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func stringList(value any) []string {
	switch items := value.(type) {
	case []string:
		return items
	case []any:
		result := make([]string, 0, len(items))
		for _, item := range items {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				result = append(result, strings.TrimSpace(text))
			}
		}
		return result
	default:
		return nil
	}
}

func conditionFields(condition rules.Condition) []string {
	result := make([]string, 0)
	var walk func(rules.Condition)
	walk = func(current rules.Condition) {
		if current.Field != "" {
			result = append(result, current.Field)
		}
		if current.RightField != "" {
			result = append(result, current.RightField)
		}
		if current.Left != nil && current.Left.Field != "" {
			result = append(result, current.Left.Field)
		}
		if current.Right != nil && current.Right.Field != "" {
			result = append(result, current.Right.Field)
		}
		for _, child := range current.All {
			walk(child)
		}
		for _, child := range current.Any {
			walk(child)
		}
	}
	walk(condition)
	return result
}
