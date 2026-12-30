package automation

import (
	"encoding/json"
	"fmt"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"
)

// Identity 是自动化执行时使用的受限身份。
type Identity = entity.AutomationIdentity

// PlannedMapping 是一次只读试运行中单个映射的解析结果。
type PlannedMapping = entity.PlannedMapping

// PlannedAction 是只读试运行中展示的拟执行动作。
type PlannedAction struct {
	Seq        int                           `json:"seq"`
	ActionType string                        `json:"action_type"`
	Enabled    bool                          `json:"enabled"`
	Config     entity.AutomationActionConfig `json:"config"`
	Mappings   []PlannedMapping              `json:"mappings"`
	Summary    string                        `json:"summary"`
	Error      string                        `json:"error,omitempty"`
}

// ConditionMatched 使用与运行时相同的规则引擎判定自动化条件。
func ConditionMatched(automation *model.EntityAutomation, values map[string]any) (bool, error) {
	if automation == nil {
		return false, nil
	}
	if len(automation.ConditionJSON) == 0 {
		return true, nil
	}
	var condition rules.Condition
	raw, err := json.Marshal(automation.ConditionJSON)
	if err != nil {
		return false, fmt.Errorf("自动化条件格式不正确")
	}
	if err := json.Unmarshal(raw, &condition); err != nil {
		return false, fmt.Errorf("自动化条件格式不正确")
	}
	return rules.Match(condition, values)
}

// ResolveMappings 按映射配置从记录行与执行身份中解析目标值。
// 缺值策略 skip / default / error 由映射配置决定，来源字段本身不写回记录。
func ResolveMappings(
	config entity.AutomationActionConfig,
	row map[string]any,
	identity Identity,
) (map[string]any, []PlannedMapping, error) {
	return entity.ResolveAutomationMappings(config, row, identity)
}

func emptyValue(value any) bool {
	return entity.AutomationValueEmpty(value)
}

func planAction(seq int, row model.EntityAutomationAction, values map[string]any, identity Identity) PlannedAction {
	config, err := entity.DecodeAutomationActionConfig(map[string]any(row.ConfigJSON))
	planned := PlannedAction{Seq: seq, ActionType: row.ActionType, Enabled: row.Enabled, Config: config}
	if err != nil {
		planned.Error = err.Error()
		planned.Summary = actionSummary(row.ActionType, config)
		return planned
	}
	_, mappings, resolveErr := ResolveMappings(config, values, identity)
	planned.Mappings = mappings
	if resolveErr != nil {
		planned.Error = resolveErr.Error()
	}
	planned.Summary = actionSummary(row.ActionType, config)
	return planned
}

func actionSummary(actionType string, config entity.AutomationActionConfig) string {
	switch actionType {
	case model.AutomationActionCreateRecord:
		return fmt.Sprintf("在实体 #%d 创建记录", config.TargetEntityID)
	case model.AutomationActionUpdateRecord:
		ref := config.RecordRef
		if ref == "" {
			ref = "current"
		}
		return fmt.Sprintf("更新实体 #%d 的单条记录（%s）", config.TargetEntityID, ref)
	case model.AutomationActionSendMessage:
		return "发送站内消息"
	case model.AutomationActionStartFlow:
		return fmt.Sprintf("发起流程 #%d", config.FlowID)
	case model.AutomationActionCallConnection:
		return fmt.Sprintf("调用连接 #%d 的操作 #%d", config.ConnectionID, config.OperationID)
	}
	return actionType
}
