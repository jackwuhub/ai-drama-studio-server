package jobs

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	refundJobID = "00000000-0000-0000-0000-000000000010"
	refundKeyID = "00000000-0000-0000-0000-000000000020"
	refundActor = "00000000-0000-0000-0000-000000000030"
	refundAudit = "00000000-0000-0000-0000-000000000040"
)

type refundStep struct {
	sql  string
	args []any
	row  pgx.Row
	tag  string
}

type refundTestTx struct {
	pgx.Tx
	t     *testing.T
	steps []refundStep
}

func (tx *refundTestTx) consume(sql string, args []any) refundStep {
	tx.t.Helper()
	if len(tx.steps) == 0 {
		tx.t.Fatalf("unexpected query %s %#v", sql, args)
	}
	step := tx.steps[0]
	tx.steps = tx.steps[1:]
	if !strings.Contains(sql, step.sql) || !reflect.DeepEqual(step.args, args) {
		tx.t.Fatalf("query %s %#v, want %s %#v", sql, args, step.sql, step.args)
	}
	return step
}

func (tx *refundTestTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return tx.consume(sql, args).row
}

func (tx *refundTestTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "INSERT INTO public.wallet_ledger") {
		// The generated ledger row has its own UUID, distinct from its source.
		if id, ok := args[0].(string); !ok || !validID(id) || id == refundAudit {
			tx.t.Fatalf("invalid ledger ID %#v", args[0])
		}
		args = args[1:]
	}
	return pgconn.NewCommandTag(tx.consume(sql, args).tag), nil
}

func refundLocks(key, charged, refunded string, posted bool) []refundStep {
	return []refundStep{
		{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockReadRow{owner}},
		{sql: "FOR UPDATE OF j", args: []any{refundJobID, owner}, row: mockReadRow{key, charged, refunded, posted}},
	}
}

func TestRefundUsesRemainingSettledChargeAndRepaysWalletAndKey(t *testing.T) {
	steps := append(refundLocks(refundKeyID, "2.100007", "0.100004", true),
		refundStep{sql: "'generation.refunded'", args: []any{refundActor, refundJobID, "确认退还", "2.000003"}, row: mockReadRow{refundAudit}},
		refundStep{sql: "FOR UPDATE", args: []any{owner}, row: mockReadRow{"-1.000002", "7.000001"}},
		refundStep{sql: "AND consumed_points >=", args: []any{refundKeyID, owner, "2.000003"}, tag: "UPDATE 1"},
		refundStep{sql: "UPDATE public.wallets", args: []any{owner, "1.000001", "7.000001"}, tag: "UPDATE 1"},
		refundStep{sql: "INSERT INTO public.wallet_ledger", args: []any{owner, "generation_refund", refundAudit, "2.000003", "0.000000", "1.000001", "7.000001"}, tag: "INSERT 0 1"},
		refundStep{sql: "SET refunded_points=", args: []any{refundJobID, "2.100007"}, tag: "UPDATE 1"},
	)
	tx := &refundTestTx{t: t, steps: steps}
	got, err := refundGeneration(t.Context(), tx, refundActor, refundJobID, "确认退还")
	want := RefundResult{ID: refundJobID, RefundAmount: "2.000003", RefundedPoints: "2.100007"}
	if err != nil || got != want || len(tx.steps) != 0 {
		t.Fatalf("refund = %+v, %v; statements left %d", got, err, len(tx.steps))
	}
}

func TestRefundReplaysWithoutWritingAndRejectsIneligibleJobs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []refundStep
		want  error
	}{
		{"already refunded", refundLocks(refundKeyID, "2.100007", "2.100007", true), nil},
		{"unposted charge", refundLocks("", "2.100007", "0.000000", false), ErrNotRefundable},
		{"over-refunded legacy state", refundLocks("", "2.100007", "2.100008", true), ErrNotRefundable},
		{"zero charge", refundLocks("", "0.000000", "0.000000", false), ErrNotRefundable},
		{"missing", []refundStep{{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockErrorRow{pgx.ErrNoRows}}}, ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &refundTestTx{t: t, steps: tc.steps}
			got, err := refundGeneration(t.Context(), tx, refundActor, refundJobID, "other reason")
			if !errors.Is(err, tc.want) || len(tx.steps) != 0 {
				t.Fatalf("refund = %+v, %v; statements left %d", got, err, len(tx.steps))
			}
			if tc.want == nil && got != (RefundResult{ID: refundJobID, RefundAmount: "0.000000", RefundedPoints: "2.100007", Replayed: true}) {
				t.Fatalf("refund replay = %+v", got)
			}
		})
	}
}

func TestRefundCannotCreditWalletIfKeyAccountingFails(t *testing.T) {
	steps := append(refundLocks(refundKeyID, "2.100007", "0.000000", true),
		refundStep{sql: "'generation.refunded'", args: []any{refundActor, refundJobID, "原因", "2.100007"}, row: mockReadRow{refundAudit}},
		refundStep{sql: "FOR UPDATE", args: []any{owner}, row: mockReadRow{"1.000000", "0.000000"}},
		refundStep{sql: "AND consumed_points >=", args: []any{refundKeyID, owner, "2.100007"}, tag: "UPDATE 0"},
	)
	tx := &refundTestTx{t: t, steps: steps}
	if got, err := refundGeneration(t.Context(), tx, refundActor, refundJobID, "原因"); got != (RefundResult{}) || !errors.Is(err, apikey.ErrLimit) || len(tx.steps) != 0 {
		t.Fatalf("refund = %+v, %v; statements left %d", got, err, len(tx.steps))
	}
}

func TestRefundValidatesOperatorAndInputBeforeDatabase(t *testing.T) {
	s := New(&pgxpool.Pool{}) // No DB calls allowed.
	for _, tc := range []struct {
		actor  auth.Principal
		jobID  string
		reason string
		want   error
	}{
		{auth.Principal{Domain: auth.User, ID: owner}, refundJobID, "原因", auth.ErrUnauthorized},
		{auth.Principal{Domain: auth.Operator, ID: "not-an-id"}, refundJobID, "原因", auth.ErrUnauthorized},
		{auth.Principal{Domain: auth.Operator, ID: refundActor}, "not-an-id", "原因", ErrInvalid},
		{auth.Principal{Domain: auth.Operator, ID: refundActor}, refundJobID, " \n　 ", ErrInvalid},
		{auth.Principal{Domain: auth.Operator, ID: refundActor}, refundJobID, strings.Repeat("退", 257), ErrInvalid},
		{auth.Principal{Domain: auth.Operator, ID: refundActor}, refundJobID, "包含\x00", ErrInvalid},
	} {
		if _, err := s.Refund(t.Context(), tc.actor, tc.jobID, tc.reason); !errors.Is(err, tc.want) {
			t.Fatalf("refund input validation err = %v, want %v", err, tc.want)
		}
	}
}
