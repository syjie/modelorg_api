package support

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// MessageDTO 站内消息对外数据结构。
type MessageDTO struct {
	ID                 int64      `json:"id"`
	Title              string     `json:"title"`
	Content            string     `json:"content"`
	Type               string     `json:"type"`
	SenderUID          int64      `json:"sender_uid"`
	SenderName         string     `json:"sender_name"`
	InstanceTitle      string     `json:"instance_title,omitempty"`
	InstanceAccessible bool       `json:"instance_accessible,omitempty"`
	ReceiverUID        int64      `json:"receiver_uid"`
	BizType            string     `json:"biz_type"`
	BizID              int64      `json:"biz_id"`
	IsRead             bool       `json:"is_read"`
	ReadTime           *time.Time `json:"read_time"`
	CreateTime         time.Time  `json:"create_time"`
}

// MessagePage 站内消息分页结果。
type MessagePage struct {
	Total       int64        `json:"total"`
	UnreadCount int64        `json:"unread_count"`
	List        []MessageDTO `json:"list"`
}

// SendMessageInput 发送站内消息入参。
type SendMessageInput struct {
	Title        string
	Content      string
	Type         string
	ReceiverUIDs []int64
	BizType      string
	BizID        int64
}

// CanSendTo 判断发送者是否可向指定接收者发送消息：本人、同部门或超管。
func CanSendTo(senderUID, senderDeptID int64, isSuper bool, receiver *model.User) bool {
	if receiver == nil || receiver.ID <= 0 {
		return false
	}
	if isSuper {
		return true
	}
	if receiver.ID == senderUID {
		return true
	}
	return senderDeptID > 0 && receiver.DeptID > 0 && receiver.DeptID == senderDeptID
}

// ValidateReceiverAccess 批量校验发送者对接收者的权限。
func ValidateReceiverAccess(senderUID, senderDeptID int64, isSuper bool, receivers []model.User) error {
	for i := range receivers {
		if !CanSendTo(senderUID, senderDeptID, isSuper, &receivers[i]) {
			return fmt.Errorf("%w：仅可发送给本人或同部门用户", ErrForbidden)
		}
	}
	return nil
}

// SendMessage 发送站内消息：每个接收者各建一行（含审计，单事务）。
func SendMessage(db *gorm.DB, senderUID, senderDeptID int64, isSuper bool, in SendMessageInput) ([]int64, error) {
	normalized, receiverIDs, err := normalizeSendInput(in)
	if err != nil {
		return nil, err
	}
	var users []model.User
	if err := db.Where("id IN ?", receiverIDs).Find(&users).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]model.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	ordered := make([]model.User, 0, len(receiverIDs))
	for _, id := range receiverIDs {
		u, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w：%d", ErrMessageReceiverMissing, id)
		}
		ordered = append(ordered, u)
	}
	if err := ValidateReceiverAccess(senderUID, senderDeptID, isSuper, ordered); err != nil {
		return nil, err
	}

	ids := make([]int64, 0, len(ordered))
	now := time.Now()
	err = db.Transaction(func(tx *gorm.DB) error {
		for i := range ordered {
			m := &model.Message{
				Title:       normalized.Title,
				Content:     normalized.Content,
				Type:        normalized.Type,
				SenderUID:   senderUID,
				ReceiverUID: ordered[i].ID,
				BizType:     normalized.BizType,
				BizID:       normalized.BizID,
				CreateTime:  now,
			}
			if err := tx.Create(m).Error; err != nil {
				return err
			}
			if err := audit.Record(tx, model.Message{}.TableName(), m.ID, model.LogEventAdd, "message", "", m.Title, senderUID); err != nil {
				return err
			}
			ids = append(ids, m.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// ListMessages 分页查询当前用户收到的消息（可只看未读）。
func ListMessages(db *gorm.DB, uid int64, page, limit int, unreadOnly bool) (*MessagePage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var unreadCount int64
	if err := db.Model(&model.Message{}).
		Where("receiver_uid = ? AND is_deleted = false AND is_read = false", uid).
		Count(&unreadCount).Error; err != nil {
		return nil, err
	}
	q := db.Model(&model.Message{}).Where("receiver_uid = ? AND is_deleted = false", uid)
	if unreadOnly {
		q = q.Where("is_read = false")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []model.Message
	if err := q.Order("create_time desc, id desc").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	list := make([]MessageDTO, 0, len(rows))
	senderIDs := make([]int64, 0, len(rows))
	instanceIDs := make([]int64, 0, len(rows))
	for i := range rows {
		senderIDs = append(senderIDs, rows[i].SenderUID)
		if rows[i].BizType == "flow_instance" && rows[i].BizID > 0 {
			instanceIDs = append(instanceIDs, rows[i].BizID)
		}
	}
	senderNames := make(map[int64]string)
	if ids := uniquePositiveIDs(senderIDs); len(ids) > 0 {
		var senders []model.User
		if err := db.Select("id", "nickname", "username").Where("id IN ?", ids).Find(&senders).Error; err != nil {
			return nil, err
		}
		for _, sender := range senders {
			name := strings.TrimSpace(sender.Nickname)
			if name == "" {
				name = sender.Username
			}
			senderNames[sender.ID] = name
		}
	}
	instanceTitles := make(map[int64]string)
	accessible := make(map[int64]bool)
	if ids := uniquePositiveIDs(instanceIDs); len(ids) > 0 {
		var receiver model.User
		if err := db.Select("id", "is_super").First(&receiver, uid).Error; err != nil {
			return nil, err
		}
		var instances []model.FlowInstance
		if err := db.Select("id", "entity_id", "applicant_uid", "title").Where("id IN ?", ids).Find(&instances).Error; err != nil {
			return nil, err
		}
		var assignedIDs, ccIDs []int64
		if err := db.Model(&model.FlowTask{}).Where("instance_id IN ? AND assignee_uid = ?", ids, uid).Pluck("instance_id", &assignedIDs).Error; err != nil {
			return nil, err
		}
		if err := db.Model(&model.FlowCc{}).Where("instance_id IN ? AND uid = ?", ids, uid).Pluck("instance_id", &ccIDs).Error; err != nil {
			return nil, err
		}
		participants := make(map[int64]bool)
		for _, id := range append(assignedIDs, ccIDs...) {
			participants[id] = true
		}
		titleAccess := make(map[int64]bool)
		for _, inst := range instances {
			if !receiver.IsSuper && inst.ApplicantUID != uid && !participants[inst.ID] {
				continue
			}
			accessible[inst.ID] = true
			readable, checked := titleAccess[inst.EntityID]
			if !checked {
				var err error
				readable, err = entity.CanViewEntityTitle(db, inst.EntityID, uid, receiver.IsSuper)
				if err != nil {
					return nil, err
				}
				titleAccess[inst.EntityID] = readable
			}
			if readable {
				instanceTitles[inst.ID] = inst.Title
			}
		}
	}
	for i := range rows {
		dto := toMessageDTO(&rows[i])
		dto.SenderName = senderNames[dto.SenderUID]
		if dto.BizType == "flow_instance" {
			dto.InstanceTitle = instanceTitles[dto.BizID]
			dto.InstanceAccessible = accessible[dto.BizID]
		}
		list = append(list, dto)
	}
	return &MessagePage{Total: total, UnreadCount: unreadCount, List: list}, nil
}

// UnreadMessageCount 当前用户未读消息数。
func UnreadMessageCount(db *gorm.DB, uid int64) (int64, error) {
	var count int64
	err := db.Model(&model.Message{}).
		Where("receiver_uid = ? AND is_deleted = false AND is_read = false", uid).
		Count(&count).Error
	return count, err
}

// MarkMessageRead 标记单条消息已读（仅接收者，幂等）。
func MarkMessageRead(db *gorm.DB, uid, id int64) error {
	var m model.Message
	if err := db.Where("id = ? AND is_deleted = false", id).First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMessageNotFound
		}
		return err
	}
	if m.ReceiverUID != uid {
		return fmt.Errorf("%w：仅接收者可操作该消息", ErrForbidden)
	}
	if m.IsRead {
		return nil
	}
	return db.Model(&model.Message{}).
		Where("id = ? AND receiver_uid = ? AND is_deleted = false", id, uid).
		Updates(map[string]any{"is_read": true, "read_time": time.Now()}).Error
}

// MarkAllMessagesRead 将当前用户全部未读消息置为已读，返回更新条数。
func MarkAllMessagesRead(db *gorm.DB, uid int64) (int64, error) {
	res := db.Model(&model.Message{}).
		Where("receiver_uid = ? AND is_deleted = false AND is_read = false", uid).
		Updates(map[string]any{"is_read": true, "read_time": time.Now()})
	return res.RowsAffected, res.Error
}

// DeleteMessage 软删除消息（仅接收者），含审计。
func DeleteMessage(db *gorm.DB, uid, id int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var m model.Message
		if err := tx.Where("id = ? AND is_deleted = false", id).First(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMessageNotFound
			}
			return err
		}
		if m.ReceiverUID != uid {
			return fmt.Errorf("%w：仅接收者可删除消息", ErrForbidden)
		}
		res := tx.Model(&model.Message{}).Where("id = ? AND receiver_uid = ? AND is_deleted = false", id, uid).Update("is_deleted", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMessageNotFound
		}
		return audit.Record(tx, model.Message{}.TableName(), id, model.LogEventDelete, "is_deleted", "0", "1", uid)
	})
}

func normalizeSendInput(in SendMessageInput) (SendMessageInput, []int64, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return in, nil, ErrMessageTitleRequired
	}
	if utf8.RuneCountInString(in.Title) > 255 {
		return in, nil, ErrMessageTitleTooLong
	}
	if strings.TrimSpace(in.Content) == "" {
		return in, nil, ErrMessageContentRequired
	}
	in.Type = strings.TrimSpace(in.Type)
	if in.Type == "" {
		in.Type = model.MessageTypeSystem
	}
	if in.Type != model.MessageTypeSystem && in.Type != model.MessageTypeTodo && in.Type != model.MessageTypeAudit {
		return in, nil, ErrMessageTypeInvalid
	}
	in.BizType = strings.TrimSpace(in.BizType)
	if utf8.RuneCountInString(in.BizType) > 64 {
		return in, nil, ErrMessageBizTypeTooLong
	}
	if in.BizID < 0 {
		return in, nil, errors.New("biz_id 不能为负数")
	}
	receiverIDs := uniquePositiveIDs(in.ReceiverUIDs)
	if len(receiverIDs) == 0 {
		return in, nil, ErrMessageReceiverInvalid
	}
	return in, receiverIDs, nil
}

func toMessageDTO(m *model.Message) MessageDTO {
	return MessageDTO{
		ID:          m.ID,
		Title:       m.Title,
		Content:     m.Content,
		Type:        m.Type,
		SenderUID:   m.SenderUID,
		ReceiverUID: m.ReceiverUID,
		BizType:     m.BizType,
		BizID:       m.BizID,
		IsRead:      m.IsRead,
		ReadTime:    m.ReadTime,
		CreateTime:  m.CreateTime,
	}
}
