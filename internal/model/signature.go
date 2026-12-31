package model

import "time"

// UserSignature is the current authenticated user's revisioned personal archive.
type UserSignature struct {
	UserID     int64     `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Revision   int64     `json:"revision"`
	Active     bool      `json:"active"`
	Image      []byte    `json:"image,omitempty"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

// TableName returns the personal signature metadata table.
func (UserSignature) TableName() string { return "ya_user_signature" }

// RecordSignature is an immutable signature snapshot for a specific field and record.
type RecordSignature struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	EntityID  int64     `json:"entity_id"`
	FieldID   int64     `json:"field_id"`
	RecordID  int64     `json:"record_id"`
	SignerUID int64     `json:"signer_uid"`
	RequestID string    `json:"-"`
	Source    string    `json:"source"`
	SignedAt  time.Time `json:"signed_at"`
	Image     []byte    `json:"image"`
}

// TableName returns the immutable signature snapshot table.
func (RecordSignature) TableName() string { return "ya_record_signature" }
