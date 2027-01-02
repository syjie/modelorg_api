package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func lockForUpdate() clause.Locking {
	return clause.Locking{Strength: "UPDATE"}
}

func auditUpdateTx(tx *gorm.DB, table string, pk int64, uid int64, changes []fieldChange) error {
	for _, ch := range changes {
		if ch.Old == ch.New {
			continue
		}
		if err := audit.Record(tx, table, pk, model.LogEventUpdate, ch.Field, ch.Old, ch.New, uid); err != nil {
			return err
		}
	}
	return nil
}

func auditAddTx(tx *gorm.DB, table string, pk, uid int64, field, value string) error {
	return audit.Record(tx, table, pk, model.LogEventAdd, field, "", value, uid)
}

func fieldChangeOf(field string, oldVal, newVal any) fieldChange {
	return fieldChange{Field: field, Old: valueText(oldVal), New: valueText(newVal)}
}

type fieldChange struct {
	Field string
	Old   string
	New   string
}

// valueText keeps audit timestamp strings in the business timezone, independent
// of the database session or OS timezone used to load the timestamp.
func valueText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case time.Time:
		return x.In(apptime.Location).Format(time.RFC3339Nano)
	case *time.Time:
		if x == nil {
			return ""
		}
		return x.In(apptime.Location).Format(time.RFC3339Nano)
	default:
		raw, err := json.Marshal(x)
		if err == nil {
			return string(raw)
		}
		return ""
	}
}

func jsonText(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func appendLogTx(tx *gorm.DB, instanceID int64, action, nodeKey string, uid int64, content string) error {
	return tx.Create(&model.FlowLog{
		InstanceID: instanceID,
		Action:     action,
		NodeKey:    nodeKey,
		UID:        uid,
		Content:    content,
		CreateTime: apptime.FromDB(tx),
	}).Error
}

// appendConditionLogsTx 仅记录实际经过的条件节点，不把条件字段值或未选分支写入可见日志。
func appendConditionLogsTx(tx *gorm.DB, instanceID int64, uid int64, transitions []transitionTrace) error {
	for _, transition := range transitions {
		if transition.NodeType != model.FlowNodeTypeCondition {
			continue
		}
		if err := appendLogTx(tx, instanceID, "condition", transition.From, uid, "条件判断完成"); err != nil {
			return err
		}
	}
	return nil
}

// notifyFlowMessageTx 在流程事务内给接收者写入一条站内消息（不给自己发）。
func notifyFlowMessageTx(
	tx *gorm.DB,
	senderUID, receiverUID int64,
	msgType, title, content string,
	instanceID int64,
) error {
	if receiverUID <= 0 || receiverUID == senderUID {
		return nil
	}
	return tx.Create(&model.Message{
		Title:       truncateRunes(title, 255),
		Content:     content,
		Type:        msgType,
		SenderUID:   senderUID,
		ReceiverUID: receiverUID,
		BizType:     "flow_instance",
		BizID:       instanceID,
		CreateTime:  apptime.FromDB(tx),
	}).Error
}

func appendCommentTx(tx *gorm.DB, instanceID, taskID int64, nodeKey string, uid int64, action, content string) (*model.FlowComment, error) {
	comment := &model.FlowComment{
		InstanceID: instanceID,
		TaskID:     taskID,
		NodeKey:    nodeKey,
		UID:        uid,
		Action:     action,
		Content:    content,
		CreateTime: apptime.FromDB(tx),
	}
	if err := tx.Create(comment).Error; err != nil {
		return nil, err
	}
	if err := auditAddTx(tx, model.FlowComment{}.TableName(), comment.ID, uid, "content", content); err != nil {
		return nil, err
	}
	return comment, nil
}

func loadDefinitionByID(db *gorm.DB, id int64) (*model.FlowDefinition, error) {
	var def model.FlowDefinition
	if err := db.Session(&gorm.Session{NewDB: true}).
		First(&def, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionNotFound
		}
		return nil, err
	}
	return &def, nil
}

func lockDefinitionByID(tx *gorm.DB, id int64) (*model.FlowDefinition, error) {
	var def model.FlowDefinition
	if err := tx.Session(&gorm.Session{NewDB: true}).
		Clauses(lockForUpdate()).
		First(&def, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionNotFound
		}
		return nil, err
	}
	return &def, nil
}

func lockInstanceByID(tx *gorm.DB, id int64) (*model.FlowInstance, error) {
	instanceIDs := []int64{id}
	currentID := id
	for currentID > 0 {
		var relation struct {
			ID               int64
			ParentInstanceID int64
		}
		err := tx.Session(&gorm.Session{NewDB: true}).
			Model(&model.FlowInstance{}).
			Select("id", "parent_instance_id").
			Where("id = ?", currentID).
			Take(&relation).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrInstanceNotFound
			}
			return nil, err
		}
		if relation.ParentInstanceID <= 0 {
			break
		}
		currentID = relation.ParentInstanceID
		instanceIDs = append(instanceIDs, currentID)
	}
	for index := len(instanceIDs) - 1; index >= 0; index-- {
		var locked struct {
			ID int64
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).
			Clauses(lockForUpdate()).
			Model(&model.FlowInstance{}).
			Select("id").
			Where("id = ?", instanceIDs[index]).
			Take(&locked).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrInstanceNotFound
			}
			return nil, err
		}
	}
	var inst model.FlowInstance
	if err := tx.Session(&gorm.Session{NewDB: true}).
		First(&inst, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceNotFound
		}
		return nil, err
	}
	return &inst, nil
}

func loadFlowNodes(db *gorm.DB, flowID int64) ([]FlowNodeDTO, error) {
	var rows []model.FlowNode
	if err := db.Session(&gorm.Session{NewDB: true}).
		Where("flow_id = ?", flowID).
		Order("sort asc, id asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]FlowNodeDTO, 0, len(rows))
	for i := range rows {
		dto, err := nodeDTOFromModel(&rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, dto)
	}
	return out, nil
}

func normalizeNodes(nodes []FlowNodeDTO) ([]FlowNodeDTO, error) {
	out := make([]FlowNodeDTO, len(nodes))
	for i, n := range nodes {
		out[i] = n
		out[i].NodeKey = strings.TrimSpace(n.NodeKey)
		out[i].Name = strings.TrimSpace(n.Name)
		out[i].Type = strings.TrimSpace(n.Type)
		out[i].ApproverType = strings.TrimSpace(n.ApproverType)
		if n.ConditionJSON != nil {
			c := *n.ConditionJSON
			c.Field = strings.TrimSpace(c.Field)
			c.Op = strings.TrimSpace(c.Op)
			out[i].ConditionJSON = &c
		}
		if n.SettingsJSON != nil {
			s := *n.SettingsJSON
			s.NextNodeKey = strings.TrimSpace(s.NextNodeKey)
			s.ElseNodeKey = strings.TrimSpace(s.ElseNodeKey)
			out[i].SettingsJSON = &s
		}
		if n.ApproverIDsJSON != nil {
			ids := make([]int64, len(n.ApproverIDsJSON))
			copy(ids, n.ApproverIDsJSON)
			out[i].ApproverIDsJSON = ids
		}
		if n.EdgeJSON != nil {
			out[i].EdgeJSON = sanitizeSensitiveFlowNodePropertyMap(n.EdgeJSON)
		}
		nodeTypeNum := out[i].NodeTypeNum
		if nodeTypeNum == 0 {
			nodeTypeNum = nodeTypeNumFromString(out[i].Type)
		}
		prop, err := sanitizeFlowNodeProperty(nodeTypeNum, n.NodePropertyJSON)
		if err != nil {
			return nil, err
		}
		out[i].NodePropertyJSON = prop
	}
	return out, nil
}

func requireDefinitionManage(def *model.FlowDefinition, actor Actor) error {
	if actor.IsSuper || def.CreateUID == actor.UID {
		return nil
	}
	return ErrNoPermission
}
