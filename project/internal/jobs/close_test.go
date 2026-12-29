package jobs

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestClosePostedUndeliveredOnPostgres(t *testing.T) {
	dsn := os.Getenv("JOBS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("JOBS_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	for _, query := range []string{
		`CREATE TEMP TABLE generation_jobs(id uuid, user_id uuid, capability text DEFAULT 'text', status text, completed_at timestamptz, reservation_id uuid, reserved_points numeric DEFAULT 0,
          result_reference text, upstream_task_id text, upstream_request_id text, due_points numeric, charged_points numeric DEFAULT 0, refunded_points numeric DEFAULT 0,
          error_code text, created_at timestamptz DEFAULT now(), updated_at timestamptz DEFAULT now())`,
		`CREATE TEMP TABLE upstream_calls(id uuid, job_id uuid, sequence_no int, status text, reconciliation_status text, completed_at timestamptz,
          observed_result jsonb, inline_result bytea, upstream_task_id text, consume_raw numeric DEFAULT 0, refund_raw numeric DEFAULT 0,
          upstream_request_id text, submitted_at timestamptz)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks(call_id uuid, matched_at timestamptz, checked_at timestamptz, consume_amount numeric, refund_amount numeric)`,
		`CREATE TEMP TABLE usage_records(job_id uuid,upstream_call_id uuid,sequence_no int,source text,upstream_event_id text,reconciliation_status text)`,
		`CREATE TEMP TABLE wallet_ledger(user_id uuid, source_id uuid, entry_type text, delta_available numeric, delta_reserved numeric)`,
		`CREATE TEMP TABLE xiaoxiao_billing_adjustments(id uuid,job_id uuid,call_id uuid,request_id text)`,
		`INSERT INTO generation_jobs(id,user_id,status,upstream_request_id,due_points,charged_points) VALUES ('` + refundJobID + `','` + owner + `','submit_unknown','original',2,2)`,
		`INSERT INTO upstream_calls(id,job_id,sequence_no,status,reconciliation_status,upstream_request_id,submitted_at) VALUES
          (gen_random_uuid(),'` + refundJobID + `',1,'unknown','matched','original',now()-interval '20 minutes')`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	lookup := detailFixtureReader{tx}
	var id string
	if err := lookup.QueryRow(ctx, closeGenerationSQL, refundJobID).Scan(&id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unposted liability cannot be closed: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO wallet_ledger VALUES ($1,$2,'generation_charge',-2,0)`, owner, refundJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_calls SET consume_raw=2;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO usage_records SELECT job_id,id,1,'upstream_log','original','matched' FROM upstream_calls`); err != nil {
		t.Fatal(err)
	}
	if err := lookup.QueryRow(ctx, closeGenerationSQL, refundJobID).Scan(&id); err != nil || id != refundJobID {
		t.Fatalf("verified charge may close only delivery: %s, %v", id, err)
	}
	var untouched bool
	if err := tx.QueryRow(ctx, `SELECT j.status='expired' AND j.charged_points=2 AND j.due_points=2 AND c.status='unknown'
	  AND c.upstream_request_id='original' AND (SELECT count(*) FROM wallet_ledger)=1
	  FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id`).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("closing delivery changed the charge or provider evidence: %t, %v", untouched, err)
	}
}

func TestCloseGenerationPreservesChargesAndProviderEvidence(t *testing.T) {
	tx := &refundTestTx{t: t, steps: []refundStep{
		{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockReadRow{owner}},
		{sql: "FOR UPDATE", args: []any{refundJobID, owner}, row: mockReadRow{"submit_unknown", "UPSTREAM_RESPONSE_INCOMPLETE"}},
		{sql: "ORDER BY sequence_no FOR UPDATE", args: []any{refundJobID}},
		{sql: closeGenerationSQL, args: []any{refundJobID}, row: mockReadRow{refundJobID}},
		{sql: "'generation.closed'", args: []any{"operator", refundActor, refundJobID, "关单原因", "UPSTREAM_RESPONSE_INCOMPLETE"}, tag: "INSERT 0 1"},
	}}
	want := CloseResult{ID: refundJobID, Status: "expired", StatusReason: "operator_closed"}
	if got, err := closeGeneration(t.Context(), tx, refundJobID, "关单原因", "operator", refundActor); err != nil || got != want || len(tx.steps) != 0 {
		t.Fatalf("close = %+v, %v; remaining statements=%d", got, err, len(tx.steps))
	}
}

func TestCloseGenerationRechecksStateAndReplaysWithoutWrite(t *testing.T) {
	for _, tc := range []struct {
		status, code string
		want         error
	}{
		{"expired", "OPERATOR_CLOSED", nil},
		{"expired", "SUBMIT_TIMEOUT_UNCONFIRMED", ErrNotClosable},
		{"running", "", ErrNotClosable},
		{"succeeded", "", ErrNotClosable},
		{"settlement_pending", "", ErrNotClosable},
		{"submit_unknown", "", ErrNotClosable}, // changed evidence, reservation, or billing
	} {
		t.Run(tc.status+tc.code, func(t *testing.T) {
			steps := []refundStep{
				{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockReadRow{owner}},
				{sql: "FOR UPDATE", args: []any{refundJobID, owner}, row: mockReadRow{tc.status, tc.code}},
			}
			if tc.status == "submit_unknown" {
				steps = append(steps, refundStep{sql: "ORDER BY sequence_no FOR UPDATE", args: []any{refundJobID}},
					refundStep{sql: closeGenerationSQL, args: []any{refundJobID}, row: mockErrorRow{pgx.ErrNoRows}})
			}
			tx := &refundTestTx{t: t, steps: steps}
			got, err := closeGeneration(t.Context(), tx, refundJobID, "不同原因", "operator", refundActor)
			if !errors.Is(err, tc.want) || got.Replayed != (tc.want == nil) || len(tx.steps) != 0 {
				t.Fatalf("close = %+v, %v; remaining statements=%d", got, err, len(tx.steps))
			}
		})
	}
}

func TestCloseValidatesBeforeWrite(t *testing.T) {
	s := New(&pgxpool.Pool{})
	op := auth.Principal{Domain: auth.Operator, ID: refundActor}
	for _, reason := range []string{"　", strings.Repeat("关", 257), "关\x00"} {
		if _, err := s.Close(t.Context(), op, refundJobID, reason); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, err := s.Close(t.Context(), auth.Principal{Domain: auth.User, ID: owner}, refundJobID, "原因"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := s.CloseReviewedBatch(t.Context(), []string{refundJobID, refundJobID}, "原因"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
