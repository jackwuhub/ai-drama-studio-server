package jobs

import (
	"context"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/jobstate"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBillingPlanBarriersPreserveProjection(t *testing.T) {
	for _, pair := range [][2]string{{adminListSQL, adminBillingListSQL}, {adminStatusCountsSQL, adminBillingStatusCountsSQL}} {
		if !strings.Contains(pair[1], "OFFSET 0) state_evidence") || !strings.Contains(pair[1], "OFFSET 0) job_state") {
			t.Fatal("missing projection barriers")
		}
		restored := strings.ReplaceAll(pair[1], " OFFSET 0) state_evidence", ") state_evidence")
		restored = strings.ReplaceAll(restored, " OFFSET 0) job_state", ") job_state")
		if restored != pair[0] || !strings.Contains(restored, jobstate.Join) {
			t.Fatal("billing plan changed projection")
		}
	}
}

func TestBillingFilterSelectsPlan(t *testing.T) {
	for _, status := range []string{"", "awaiting_accounting"} {
		q := &mockQueryer{rows: &mockReadRows{}}
		s := NewWithQueryer(&pgxpool.Pool{}, q)
		if _, err := s.AdminList(context.Background(), AdminFilter{SettlementStatus: status}, "", 10); err != nil {
			t.Fatal(err)
		}
		list, counts := adminListSQL, adminStatusCountsSQL
		if status != "" {
			list, counts = adminBillingListSQL, adminBillingStatusCountsSQL
		}
		if q.query != list || q.countQuery != counts {
			t.Fatalf("unexpected plan for %q", status)
		}
	}
}
