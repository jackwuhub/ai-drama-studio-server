package generation

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type pendingQueryCapture struct {
	pgx.Tx
	sql string
}

type emptyPendingRows struct{ pgx.Rows }

func (emptyPendingRows) Next() bool { return false }
func (emptyPendingRows) Close()     {}
func (emptyPendingRows) Err() error { return nil }

func (q *pendingQueryCapture) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.sql = sql
	return emptyPendingRows{}, nil
}

func TestBillingQueueExcludesFinalStatement(t *testing.T) {
	q := &pendingQueryCapture{}
	_, err := (repository{tx: q}).pendingDispatchLaneForScope(t.Context(), "", "billing", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"AND NOT " + dispatchStatementFinalSQL,
		"f.call_id=c.id", "l.source_id=j.id AND l.entry_type='generation_charge'",
		"interval '5 seconds'",
	} {
		if !strings.Contains(q.sql, fragment) {
			t.Errorf("billing query missing %q", fragment)
		}
	}
	if strings.Contains(q.sql, "interval '30 minutes'") {
		t.Fatal("final statements must not be scheduled for refund rechecks")
	}
}

func TestXiaoxiaoBillingRetryUsesSharedInterval(t *testing.T) {
	q := &pendingQueryCapture{}
	if _, err := (repository{tx: q}).pendingDispatchLaneForScope(t.Context(), "", "billing", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Count(q.sql, xiaoxiaoStatementRetryIntervalSQL) != 1 {
		t.Fatal("statement scan must use the shared claim retry interval")
	}
	if _, err := (repository{tx: q}).pendingDispatchLaneForScope(t.Context(), "", responseBillingLane, "channel:xiaoxiao"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(q.sql, "xiaoxiao_statement_checked_at") || !strings.Contains(q.sql, "c.observed_result IS NOT NULL") ||
		!strings.Contains(q.sql, "NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations") || !strings.Contains(q.sql, dispatchResponsePricedSQL) {
		t.Errorf("response scan must ignore the statement claim, skip verified rows and include frozen response pricing: %s", q.sql)
	}
}
