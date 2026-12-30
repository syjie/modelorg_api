package audit

import (
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
)

// Record 写一条字段级审计日志（对照参考项目 LogService 口径）。
func Record(db *gorm.DB, tableName string, pkID int64, event, field, oldValue, newValue string, uid int64) error {
	return db.Create(&model.SystemLog{
		Table:      tableName,
		PKID:       pkID,
		Event:      event,
		Field:      field,
		OldValue:   oldValue,
		NewValue:   newValue,
		CreateUID:  uid,
		CreateTime: apptime.FromDB(db),
	}).Error
}
