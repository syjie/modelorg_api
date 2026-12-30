package entity

import (
	"fmt"
	"slices"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// 只将本实体字段计入依赖。动作来源、目标以及外部接口参数可能使用同名编码。
func collectAutomationReferences(db *gorm.DB, entityID int64, flowIDs []int64, fields map[string]model.EntityField, matches func(string) bool, acc *referenceAccumulator) error {
	var actions []model.EntityAutomationAction
	types := []string{model.AutomationActionCreateRecord, model.AutomationActionUpdateRecord}
	actionQuery := db.Where("entity_id = ?", entityID).
		Or("action_type IN ? AND config_json ->> 'target_entity_id' = ?", types, fmt.Sprint(entityID))
	if len(flowIDs) > 0 {
		keys := make([]string, len(flowIDs))
		for i, id := range flowIDs {
			keys[i] = fmt.Sprint(id)
		}
		actionQuery = actionQuery.Or("action_type = ? AND config_json ->> 'flow_id' IN ?", model.AutomationActionStartFlow, keys)
	}
	if err := actionQuery.Order("automation_id, seq").Find(&actions).Error; err != nil {
		return err
	}
	var ids []int64
	for _, action := range actions {
		if action.EntityID != entityID {
			ids = append(ids, action.AutomationID)
		}
	}
	var automations []model.EntityAutomation
	query := db.Where("entity_id = ?", entityID)
	if len(ids) > 0 {
		query = query.Or("id IN ?", ids)
	}
	if err := query.Order("id asc").Find(&automations).Error; err != nil {
		return err
	}
	byID := map[int64]model.EntityAutomation{}
	add := func(auto model.EntityAutomation, enabled bool, field, path string) {
		item, ok := fields[field]
		if !ok || !matches(field) {
			return
		}
		state, reason := ReferenceStateDraft, "自动化或动作未启用，启用前需修复引用"
		if enabled {
			state, reason = ReferenceStateOnline, "已启用的自动化依赖该字段"
		}
		acc.add(EntityReference{
			EntityID: entityID, FieldID: item.ID, Field: field, Source: ReferenceSourceAutomation, SourceID: auto.ID,
			Name: auto.Name, Version: auto.Version, State: state, Path: path, Blocking: enabled, Reason: reason,
			JumpURL: fmt.Sprintf("/admin/entities/%d?tab=rules&automation=%d", auto.EntityID, auto.ID),
		})
	}
	for _, auto := range automations {
		byID[auto.ID] = auto
		if auto.EntityID != entityID {
			continue
		}
		switch auto.TriggerType {
		case "field_change":
			for i, field := range stringValues(auto.TriggerJSON["fields"]) {
				add(auto, auto.Enabled, field, fmt.Sprintf("trigger_json.fields[%d]", i))
			}
		case "status_change", "date_reached":
			add(auto, auto.Enabled, stringValue(auto.TriggerJSON["field"]), "trigger_json.field")
		}
		for _, ref := range scanMetadataFieldRefs(auto.ConditionJSON, "condition_json") {
			add(auto, auto.Enabled, ref.field, ref.path)
		}
	}
	for _, action := range actions {
		auto, ok := byID[action.AutomationID]
		if !ok {
			continue
		}
		config, err := DecodeAutomationActionConfig(action.ConfigJSON)
		if err != nil {
			return fmt.Errorf("自动化 %d 动作 %d：%w", auto.ID, action.Seq, err)
		}
		enabled := auto.Enabled && action.Enabled
		writesHere := slices.Contains(types, action.ActionType) && config.TargetEntityID == entityID ||
			action.ActionType == model.AutomationActionStartFlow && slices.Contains(flowIDs, config.FlowID)
		path := fmt.Sprintf("actions[%d].config", action.Seq-1)
		if auto.EntityID == entityID && action.ActionType == model.AutomationActionUpdateRecord && strings.HasPrefix(config.RecordRef, "field:") {
			add(auto, enabled, strings.TrimSpace(strings.TrimPrefix(config.RecordRef, "field:")), path+".record_ref")
		}
		for i, mapping := range config.Mapping {
			key := fmt.Sprintf("%s.mapping[%d]", path, i)
			if auto.EntityID == entityID && mapping.Source.Kind == "field" {
				add(auto, enabled, mapping.Source.Field, key+".source.field")
			}
			if writesHere {
				add(auto, enabled, mapping.Target, key+".target")
			}
		}
	}
	return nil
}
