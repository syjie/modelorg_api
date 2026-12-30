// Package apptime 提供业务公式与规则共用的固定时区时钟。
package apptime

import (
	"time"

	"gorm.io/gorm"
)

// Location 是系统业务日期、时间与数据库连接统一使用的时区。
var Location = time.FixedZone("Asia/Shanghai", 8*60*60)

// Now 返回统一业务时区中的当前时间。
func Now() time.Time {
	return time.Now().In(Location).Truncate(time.Millisecond)
}

// businessNowKey 保存一次写事务固定的业务时间。
const businessNowKey = "apptime:business-now"

// WithDB 把固定业务时间绑定到本次 GORM 会话及其派生会话。
func WithDB(db *gorm.DB, now time.Time) *gorm.DB {
	if db == nil {
		return nil
	}
	return db.Set(businessNowKey, now).Session(&gorm.Session{})
}

// FromDB 读取事务固定业务时间；未绑定时生成当前统一业务时间。
func FromDB(db *gorm.DB) time.Time {
	if db != nil {
		if raw, exists := db.Get(businessNowKey); exists {
			if fixed, ok := raw.(time.Time); ok {
				return fixed
			}
		}
	}
	return Now()
}
