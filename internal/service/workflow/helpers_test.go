package workflow

import (
	"testing"
	"time"

	"modelorg-api/internal/pkg/apptime"
)

func TestValueTextAuditTimestampUsesBusinessTimezone(t *testing.T) {
	instant := time.Date(2027, 1, 1, 15, 32, 42, 597000000, time.UTC)
	otherZone := instant.In(time.FixedZone("UTC-5", -5*60*60))
	businessTime := instant.In(apptime.Location)
	const want = "2027-01-01T23:32:42.597+08:00"
	for _, value := range []any{instant, &instant, otherZone, &otherZone, businessTime, &businessTime} {
		if got := valueText(value); got != want {
			t.Errorf("valueText(%v) = %q, want %q", value, got, want)
		}
	}
	if change := fieldChangeOf("finish_time", &instant, &businessTime); change.Old != change.New {
		t.Fatalf("equivalent timestamps generated a false audit change: %+v", change)
	}
	if got := valueText((*time.Time)(nil)); got != "" {
		t.Fatalf("nil timestamp = %q, want empty", got)
	}
	if got := valueText("2027-01-01T15:32:42.597Z"); got != "2027-01-01T15:32:42.597Z" {
		t.Fatalf("original string was unexpectedly rewritten: %q", got)
	}
}
