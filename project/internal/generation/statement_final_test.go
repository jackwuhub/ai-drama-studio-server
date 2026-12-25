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
		"AND NOT (" + dispatchStatementPricedSQL + " AND " + dispatchStatementFinalSQL + ")",
		"f.call_id=c.id", "l.source_id=j.id AND l.entry_type='generation_charge'",
		"NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations",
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
	if strings.Count(q.sql, xiaoxiaoStatementRetryIntervalSQL) != 2 {
		t.Fatal("both pending billing branches must use the shared retry interval")
	}
}
