package wecomnotify

import (
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/opsstats"
)

func TestDailyRechargeSummary(t *testing.T) {
	now := time.Date(2026, 12, 31, 21, 0, 0, 0, businessZone)
	registered := int64(12)
	snapshot := opsstats.NotificationSnapshot{GeneratedAt: now, Days: []opsstats.NotificationDay{{
		Date: "2026-12-31", NewUsers: &registered, ActiveUsers: 86,
		Recharge: &opsstats.RechargeSummary{Count: 15, AmountFen: 128000},
	}}}
	text, ok := FormatDaily(snapshot)
	for _, want := range []string{"禹创工坊", "新增用户　12 人", "活跃用户　86 人", "充值次数　15 次", "充值金额　¥1280.00"} {
		if !ok || !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
}
