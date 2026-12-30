package workflow

import (
	"testing"
	"time"
)

// TestValueTextNormalizesTimeZone 验证同一时刻无论以何种时区传入，
// 审计文本都一致，避免数据库会话时区不同（如 UTC）导致比对失败。
func TestValueTextNormalizesTimeZone(t *testing.T) {
	utc := time.Date(2026, 12, 30, 12, 27, 0, 410_000_000, time.UTC)
	shanghai := utc.In(time.FixedZone("Asia/Shanghai", 8*60*60))

	if got, want := valueText(utc), valueText(shanghai); got != want {
		t.Fatalf("valueText 时区未归一化: UTC=%q Asia/Shanghai=%q", got, want)
	}
	if got, want := valueText(&utc), valueText(&shanghai); got != want {
		t.Fatalf("valueText 指针时区未归一化: UTC=%q Asia/Shanghai=%q", got, want)
	}
	if got := valueText((*time.Time)(nil)); got != "" {
		t.Fatalf("valueText(nil 时间指针) = %q, 期望空字符串", got)
	}
}
