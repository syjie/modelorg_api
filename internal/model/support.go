package model

import "time"

// Attachment 附件记录（文件落本地磁盘，元数据存表）。
type Attachment struct {
	ID           int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name         string    `gorm:"size:255;not null" json:"name"`
	OriginalName string    `gorm:"size:255;not null" json:"original_name"`
	Mime         string    `gorm:"size:128;not null" json:"mime"`
	Ext          string    `gorm:"size:32;not null" json:"ext"`
	Size         int64     `gorm:"not null;default:0" json:"size"`
	StoragePath  string    `gorm:"size:512;not null" json:"storage_path"`
	EntityID     int64     `gorm:"not null;default:0;index" json:"entity_id"`
	RecordID     int64     `gorm:"not null;default:0" json:"record_id"`
	UploadUID    int64     `gorm:"not null;default:0;index" json:"upload_uid"`
	IsDeleted    bool      `gorm:"not null;default:false" json:"is_deleted"`
	CreateTime   time.Time `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 返回附件表名。
func (Attachment) TableName() string { return "ya_attachment" }

// Message 站内消息（每个接收者一条记录）。
type Message struct {
	ID          int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	Title       string     `gorm:"size:255;not null;default:''" json:"title"`
	Content     string     `gorm:"type:text;not null;default:''" json:"content"`
	Type        string     `gorm:"size:16;not null;default:'system'" json:"type"`
	SenderUID   int64      `gorm:"not null;default:0;index" json:"sender_uid"`
	ReceiverUID int64      `gorm:"not null;default:0;index" json:"receiver_uid"`
	BizType     string     `gorm:"size:64;not null;default:''" json:"biz_type"`
	BizID       int64      `gorm:"not null;default:0" json:"biz_id"`
	IsRead      bool       `gorm:"not null;default:false" json:"is_read"`
	ReadTime    *time.Time `json:"read_time"`
	IsDeleted   bool       `gorm:"not null;default:false" json:"is_deleted"`
	CreateTime  time.Time  `gorm:"autoCreateTime" json:"create_time"`
}

// TableName 返回消息表名。
func (Message) TableName() string { return "ya_message" }

// 站内消息类型。
const (
	MessageTypeSystem = "system"
	MessageTypeTodo   = "todo"
	MessageTypeAudit  = "audit"
)
