package generation

import (
	"errors"
	"testing"

	"ai-drama-studio-server/internal/textstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestDefinitivePreSendFailureRequiresNoProviderEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, request, task string
		err                 error
		want                bool
	}{
		{"dial before any attempt", "", "", errors.Join(textstream.ErrTransport, textstream.ErrNotSent), true},
		{"local request", "", "", textstream.ErrRequest, true},
		{"local credential", "", "", textstream.ErrCredential, true},
		{"ambiguous transport", "", "", textstream.ErrTransport, false},
		{"received HTTP failure without ID", "", "", textstream.ErrStatus, false},
		{"incomplete response", "", "", textstream.ErrResponse, false},
		{"has request ID", "request", "", textstream.ErrNotSent, false},
		{"has task ID", "", "task", textstream.ErrNotSent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := dispatchRecord{Capability: "text", RequestID: tc.request, TaskID: tc.task}
			if got := definitivePreSendFailure(d, tc.err); got != tc.want {
				t.Fatalf("definitivePreSendFailure=%t, want %t", got, tc.want)
			}
		})
	}
}

func TestDefinitivePreSendSettlementReleasesOnlyUnsentHold(t *testing.T) {
	d := dispatchRecord{JobID: testJob, CallID: testCall}
	user := rowStep("FOR NO KEY UPDATE OF u", testUser)
	const evidence = "AND c.consume_raw=0 AND c.refund_raw=0 AND c.reconciliation_status='pending'"
	conflict := &storeTx{t: t, steps: []storeStep{user, {sql: evidence, row: storeRow{err: pgx.ErrNoRows}}}}
	if err := (repository{tx: conflict}).failUnsentDispatch(t.Context(), d); !errors.Is(err, ErrTransition) || len(conflict.steps) != 0 {
		t.Fatalf("conflicting evidence: err=%v, %d remaining steps", err, len(conflict.steps))
	}
	steps := []storeStep{user, rowStep(evidence, "2.000000"), writeStep("INSERT INTO public.wallets"),
		rowStep("FROM public.wallets", "4.000000", "2.000000"), writeStep("UPDATE public.wallets"),
		{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_release" || args[3] != testJob || args[4] != "2.000000" || args[5] != "-2.000000" {
				t.Fatalf("not a release of the original hold: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("reconciliation_status='not_required'"), writeStep("error_code='UPSTREAM_NOT_SENT'")}
	tx := &storeTx{t: t, steps: steps}
	if err := (repository{tx: tx}).failUnsentDispatch(t.Context(), d); err != nil || len(tx.steps) != 0 {
		t.Fatalf("release: err=%v, %d remaining steps", err, len(tx.steps))
	}
}
