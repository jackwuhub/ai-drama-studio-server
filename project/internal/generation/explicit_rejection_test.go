package generation

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type closureQueryCapture struct {
	*storeTx
	closureSQL string
}

func (tx *closureQueryCapture) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "SELECT c.id::text,j.reserved_points::text") {
		tx.closureSQL = sql
	}
	return tx.storeTx.QueryRow(ctx, sql, args...)
}

func TestDefinitiveUpstreamRejection(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"error":{"code":"invalid_request"}}`, true},
		{422, `{"message":"invalid input"}`, true},
		{429, `{"error":"rate limited"}`, true},
		{502, `{"error":"bad gateway"}`, false},
		{502, `{"error":{"code":"provider_rejected","message":"rejected"}}`, true},
		{502, `{"code":502,"error":"rejected"}`, true},
		{502, `{"error":{"code":null,"message":"bad gateway"}}`, false},
		{502, `{"error":{"code":""}}`, false},
		{502, `{"code":502,"error":null}`, false},
		{502, `{"error":{"code":1234}}`, true},
		{502, `<html>bad gateway</html>`, false},
		{504, `{"error":{"code":"timeout"}}`, false},
		{504, `{"error":"timeout"}`, false},
		{408, `{"error":"timeout"}`, false},
		{422, `{"error":null}`, false},
		{400, `<html>bad request</html>`, false},
		{200, `{"error":"partial response"}`, false},
	} {
		if got := definitiveUpstreamRejection(tc.status, []byte(tc.body)); got != tc.want {
			t.Errorf("status %d: got %t, want %t", tc.status, got, tc.want)
		}
	}
}

func TestExplicitRejectionClosesOnlyWithoutFinancialEvidence(t *testing.T) {
	for _, noEvidence := range []bool{true, false} {
		finalSQL := "SET status='failed',error_code=$2"
		if noEvidence {
			finalSQL = "reserved_points=0"
		}
		steps := []storeStep{
			rowStep("FOR NO KEY UPDATE OF u", testUser),
			rowStep("FOR UPDATE", "0.000000"),
			writeStep("UPDATE public.upstream_calls"),
			{sql: "reconciliation_status='not_required'", exec: func([]any) (pgconn.CommandTag, error) {
				if noEvidence {
					return pgconn.NewCommandTag("UPDATE 1"), nil
				}
				return pgconn.NewCommandTag("UPDATE 0"), nil
			}},
			rowStep("SELECT xiaoxiao_statement_quota_per_cny", true),
			writeStep(finalSQL),
		}
		tx := &storeTx{t: t, steps: steps}
		changed, err := (repository{tx: tx}).markDispatchFailure(context.Background(),
			dispatchRecord{JobID: testJob, CallID: testCall}, "upstream_rejected", true)
		if err != nil || !changed || len(tx.steps) != 0 {
			t.Fatalf("noEvidence=%t: changed=%t err=%v remaining=%d", noEvidence, changed, err, len(tx.steps))
		}
	}
}

func TestFailedSubmissionRetainsIdentityAndAuditsClosure(t *testing.T) {
	if got := upstreamFailureCode("rejected", upstreamBadGatewayCode); got != upstreamBadGatewayCode {
		t.Fatalf("lost gateway classification: %s", got)
	}
	tx := &storeTx{t: t, steps: []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("c.completed_at <= statement_timestamp()-interval '30 minutes'", testCall, "0.000000"),
		writeStep("reconciliation_status='not_required'"),
		writeStep("generation.billing_wait_closed"),
	}}
	capture := &closureQueryCapture{storeTx: tx}
	closed, err := (repository{tx: capture}).closeUnbilledSubmission(context.Background(), testUser,
		dispatchRecord{JobID: testJob, CallID: testCall, RequestID: "request", Model: "model"})
	if err != nil || !closed || len(tx.steps) != 0 {
		t.Fatalf("closure: closed=%t err=%v remaining=%d", closed, err, len(tx.steps))
	}
	for _, guard := range []string{
		"j.error_code IN ('UPSTREAM_BAD_GATEWAY','upstream_rejected')",
		"c.request_fingerprint=j.request_fingerprint", "NULLIF(c.upstream_task_id,'') IS NULL",
		"c.observed_result IS NULL", "c.completed_at <= statement_timestamp()-interval '30 minutes'",
		"NOT EXISTS (SELECT 1 FROM public.usage_records", "public.xiaoxiao_statement_confirmations",
	} {
		if !strings.Contains(capture.closureSQL, guard) {
			t.Errorf("closure missing guard %q", guard)
		}
	}
}

func TestFailedSubmissionReleasesHeldPoints(t *testing.T) {
	tx := &storeTx{t: t, steps: []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("c.completed_at <= statement_timestamp()-interval '30 minutes'", testCall, "0.815100"),
		writeStep("INSERT INTO public.wallets"),
		rowStep("SELECT available_points::text", "9.184900", "0.815100"),
		{sql: "UPDATE public.wallets", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[1] != "10.000000" || args[2] != "0.000000" {
				t.Fatalf("unexpected wallet amounts: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}},
		{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_release" || args[3] != testJob || args[4] != "0.815100" || args[5] != "-0.815100" {
				t.Fatalf("unexpected release: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 1"), nil
		}},
		writeStep("reserved_points=0"),
		writeStep("reconciliation_status='not_required'"),
		writeStep("generation.billing_wait_closed"),
	}}
	closed, err := (repository{tx: tx}).closeUnbilledSubmission(t.Context(), testUser,
		dispatchRecord{JobID: testJob, CallID: testCall, RequestID: "request", Model: "model", Capability: "video_generation"})
	if err != nil || !closed || len(tx.steps) != 0 {
		t.Fatalf("closure: %t %v remaining=%d", closed, err, len(tx.steps))
	}
}

func TestTerminalRejectionReleasesHeldPoints(t *testing.T) {
	for _, capability := range []string{"text", "image_generation", "image_edit", "video_generation"} {
		t.Run(capability, func(t *testing.T) {
			tx := &storeTx{t: t, steps: []storeStep{
				rowStep("FOR NO KEY UPDATE OF u", testUser),
				rowStep("FOR UPDATE", "0.004829"),
				writeStep("UPDATE public.upstream_calls"),
				{sql: "reconciliation_status='not_required'", exec: func([]any) (pgconn.CommandTag, error) {
					return pgconn.NewCommandTag("UPDATE 1"), nil
				}},
				rowStep("SELECT xiaoxiao_statement_quota_per_cny", true),
				writeStep("INSERT INTO public.wallets"),
				rowStep("SELECT available_points::text", "9.995171", "0.004829"),
				{sql: "UPDATE public.wallets", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[1] != "10.000000" || args[2] != "0.000000" {
						t.Fatalf("unexpected wallet amounts: %v", args)
					}
					return pgconn.NewCommandTag("UPDATE 1"), nil
				}},
				{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[2] != "generation_release" || args[4] != "0.004829" || args[5] != "-0.004829" {
						t.Fatalf("unexpected release ledger: %v", args)
					}
					return pgconn.NewCommandTag("INSERT 1"), nil
				}},
				writeStep("reserved_points=0"),
			}}
			changed, err := (repository{tx: tx}).markDispatchFailure(context.Background(),
				dispatchRecord{JobID: testJob, CallID: testCall, Capability: capability}, "upstream_rejected", true)
			if err != nil || !changed || len(tx.steps) != 0 {
				t.Fatalf("changed=%t err=%v remaining=%d", changed, err, len(tx.steps))
			}
		})
	}
}
