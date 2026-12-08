package entity

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// NextSerial 生成 serial 流水号并推进计数（同实体同字段同周期内并发安全）。
// props：prefix（前缀）、date_format（Ymd|Ym|Y|""）、digits（序列号位数，默认 5）。
func NextSerial(db *gorm.DB, entityID int64, field string, props map[string]any) (string, error) {
	prefix := propsString(props, "prefix", "")
	dateFormat := propsString(props, "date_format", "Ymd")
	digits := 5
	if v, ok := props["digits"]; ok {
		if n, err := toInt(v); err == nil && n >= 1 && n <= 20 {
			digits = n
		}
	}

	now := time.Now()
	year, month, day := now.Year(), int(now.Month()), now.Day()
	layout := ""
	switch dateFormat {
	case "Ymd":
		layout = "20060102"
	case "Ym":
		layout = "200601"
	case "Y":
		layout = "2006"
	case "":
		// 无日期段：计数器周期为全年（year 保留，month/day 归零避免混淆）
		month, day = 0, 0
	default:
		return "", fmt.Errorf("流水号 date_format 不支持：%s", dateFormat)
	}

	var seq int64
	err := db.Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`
			INSERT INTO ya_entity_serial (entity_id, field, year, month, day, seq)
			VALUES (?, ?, ?, ?, ?, 1)
			ON CONFLICT (entity_id, field, year, month, day)
			DO UPDATE SET seq = ya_entity_serial.seq + 1
			RETURNING seq`, entityID, field, year, month, day).Scan(&seq).Error
	})
	if err != nil {
		return "", err
	}

	b := strings.Builder{}
	b.WriteString(prefix)
	if layout != "" {
		b.WriteString(now.Format(layout))
	}
	b.WriteString(fmt.Sprintf("%0*d", digits, seq))
	return b.String(), nil
}
