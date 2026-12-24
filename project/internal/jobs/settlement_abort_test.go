package jobs

import (
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/jobstate"
	"github.com/jackc/pgx/v5"
)

type missingSettlementRow struct{}

func (missingSettlementRow) Scan(...any) error { return pgx.ErrNoRows }

func TestSettlementAbortInputRejectsUnscopedOrDuplicateJobs(t *testing.T) {
	for _, ids := range [][]string{nil, {"invalid"}, {refundJobID, strings.ToUpper(refundJobID)}, make([]string, 51)} {
		if _, _, err := settlementAbortInput(ids, "reviewed"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid selection: %v", err)
		}
	}
	if _, _, err := settlementAbortInput([]string{refundJobID}, "  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted missing audit reason: %v", err)
	}
}

func TestSettlementAbortRechecksEligibilityBeforeAudit(t *testing.T) {
	for _, eligible := range []bool{true, false} {
		step := refundStep{sql: abortSettlementSQL, args: []any{refundJobID, jobstate.SettlementAbortedCode}}
		if eligible {
			step.row = mockReadRow{refundJobID}
		} else {
			step.row = missingSettlementRow{}
		}
		ids := []string{refundJobID}
		steps := []refundStep{
			{sql: "SET LOCAL lock_timeout", tag: "SET"},
			{sql: "ORDER BY u.id FOR NO KEY UPDATE", args: []any{ids}, tag: "SELECT 1"},
			{sql: "SELECT id::text FROM public.generation_jobs", args: []any{refundJobID}, row: mockReadRow{refundJobID}},
			{sql: "ORDER BY sequence_no FOR UPDATE", args: []any{refundJobID}, tag: "SELECT 1"},
			step,
		}
		if eligible {
			steps = append(steps, refundStep{sql: "'generation.settlement_aborted'", args: []any{refundJobID, "reviewed"}, tag: "INSERT 0 1"})
		} else {
			steps = append(steps, refundStep{sql: abortDeliveredSettlementSQL, args: []any{refundJobID, jobstate.SettlementAbortedCode}, row: missingSettlementRow{}})
		}
		tx := &refundTestTx{t: t, steps: steps}
		err := abortUnverifiedSettlements(t.Context(), tx, ids, "reviewed")
		if eligible && err != nil || !eligible && !errors.Is(err, ErrSettlementNotAbortable) || len(tx.steps) != 0 {
			t.Fatalf("eligible=%v: err=%v, remaining=%d", eligible, err, len(tx.steps))
		}
	}
}
