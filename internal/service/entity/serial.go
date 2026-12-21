package entity

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// NextSerial 生成 serial 流水号并推进计数（同实体同字段同周期内并发安全）。
// props：prefix（前缀）、date_format（Ymd|Ym|Y|""）、digits（序列号位数，默认 4，范围 1-14）、
// autoFillDigits（自动补零，默认 true）、template（段式模板，支持 {YYYY}/{YY}/{MM}/{DD}/{seq}/{SEQ}，
// 配置后优先于 prefix/date_format）。
func NextSerial(db *gorm.DB, entityID int64, field string, props map[string]any) (string, error) {
	prefix := propsString(props, "prefix", "")
	dateFormat := propsString(props, "date_format", "Ymd")
	template := propsString(props, "template", "")
	digits, autoFill := serialNumberSettings(props)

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

	if template != "" {
		return renderSerialTemplate(template, now, seq, digits, autoFill), nil
	}
	b := strings.Builder{}
	b.WriteString(prefix)
	if layout != "" {
		b.WriteString(now.Format(layout))
	}
	b.WriteString(formatSerialSeq(seq, digits, autoFill))
	return b.String(), nil
}

// renderSerialTemplate 渲染流水号段式模板；未知占位符原样保留，便于后续扩展。
func renderSerialTemplate(template string, now time.Time, seq int64, digits int, autoFill bool) string {
	replacer := strings.NewReplacer(
		"{YYYY}", now.Format("2006"),
		"{YY}", now.Format("06"),
		"{MM}", now.Format("01"),
		"{DD}", now.Format("02"),
		"{seq}", formatSerialSeq(seq, digits, autoFill),
		"{SEQ}", fmt.Sprintf("%d", seq),
	)
	return replacer.Replace(template)
}

const (
	defaultSerialDigits = 4
	minSerialDigits     = 1
	maxSerialDigits     = 14
)

func serialNumberSettings(props map[string]any) (int, bool) {
	digits := defaultSerialDigits
	if props != nil {
		if value, ok := props["digits"]; ok {
			if number, err := toInt(value); err == nil {
				switch {
				case number < minSerialDigits:
					digits = defaultSerialDigits
				case number > maxSerialDigits:
					digits = maxSerialDigits
				default:
					digits = number
				}
			}
		}
	}
	autoFill := true
	if props != nil {
		if value, ok := props["autoFillDigits"].(bool); ok {
			autoFill = value
		}
	}
	return digits, autoFill
}

func formatSerialSeq(seq int64, digits int, autoFill bool) string {
	text := strconv.FormatInt(seq, 10)
	if !autoFill || len(text) >= digits {
		return text
	}
	return strings.Repeat("0", digits-len(text)) + text
}
