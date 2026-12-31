package jobstate

import (
	"context"
	"os"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestClosedUnbilledSubmissionPostgres(t *testing.T) {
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
	_, err = tx.Exec(ctx, `
	  CREATE TEMP TABLE generation_jobs (
	    id text, user_id text, reservation_id text, offering_id text, price_version_id text,
	    status text, error_code text, capability text, created_at timestamptz,
	    due_points numeric, charged_points numeric, refunded_points numeric, reserved_points numeric,
	    upstream_request_id text, upstream_task_id text, result_reference text);
	  CREATE TEMP TABLE upstream_calls (
	    id text, job_id text, sequence_no int, provider text, status text, submitted_at timestamptz, completed_at timestamptz,
	    upstream_request_id text, upstream_task_id text, observed_result jsonb, inline_result jsonb,
	    reconciliation_status text, aicost_credential_ref text);
	  CREATE TEMP TABLE price_versions (id text, offering_id text, upstream_reference jsonb, billing_unit text);
	  CREATE TEMP TABLE wallet_ledger (source_id text, user_id text, entry_type text,
	    delta_available numeric, delta_reserved numeric);
	  CREATE TEMP TABLE usage_records (job_id text);
	  CREATE TEMP TABLE xiaoxiao_billing_adjustments (id text, job_id text);
	  INSERT INTO generation_jobs VALUES
	    ('job','user',NULL,'offering','price','expired','SUBMIT_TIMEOUT_UNCONFIRMED','text',now(),
	     NULL,0,0,0,NULL,NULL,NULL);
	  INSERT INTO upstream_calls VALUES
	    ('call','job',1,'aicost','unknown',now(),NULL,NULL,NULL,NULL,NULL,'pending','credential');
	  ALTER TABLE upstream_calls ADD COLUMN consume_raw numeric DEFAULT 0, ADD COLUMN refund_raw numeric DEFAULT 0,
	    ADD COLUMN billing_disposition text;
	  INSERT INTO price_versions VALUES ('price','offering','{"billing_mode":"response_usage"}','token');
	`)
	if err != nil {
		t.Fatal(err)
	}
	join := strings.ReplaceAll(Join, "public.", "pg_temp.")
	check := func(t *testing.T, want string) {
		t.Helper()
		var got string
		if err := tx.QueryRow(ctx, "SELECT job_state.settlement_status FROM pg_temp.generation_jobs j "+join).Scan(&got); err != nil || got != want {
			t.Fatalf("settlement = %q, want %q: %v", got, want, err)
		}
	}
	exec := func(t *testing.T, sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, provider := range []string{"aicost", "xiaoxiao", "other"} {
		t.Run(provider, func(t *testing.T) {
			exec(t, "UPDATE upstream_calls SET provider='"+provider+"', aicost_credential_ref=NULL")
			if provider == "aicost" {
				exec(t, "UPDATE upstream_calls SET aicost_credential_ref='credential'")
			}
			check(t, "not_applicable")
			exec(t, "UPDATE upstream_calls SET billing_disposition='failed'")
			check(t, "failed")
			exec(t, "UPDATE upstream_calls SET billing_disposition=NULL")
			exec(t, "INSERT INTO upstream_calls(id,job_id,sequence_no,provider,upstream_request_id) VALUES ('second','job',2,'other','request')")
			check(t, "awaiting_evidence")
			exec(t, "DELETE FROM upstream_calls WHERE sequence_no=2")
			exec(t, "UPDATE upstream_calls SET upstream_request_id='request'")
			check(t, "awaiting_bill")
			exec(t, "UPDATE upstream_calls SET upstream_request_id=NULL, upstream_task_id='task'")
			check(t, "awaiting_evidence")
			exec(t, "UPDATE upstream_calls SET upstream_task_id=NULL")
			exec(t, "INSERT INTO usage_records VALUES ('job')")
			check(t, "awaiting_evidence")
			exec(t, "DELETE FROM usage_records")
			exec(t, "UPDATE upstream_calls SET consume_raw=1")
			check(t, "awaiting_evidence")
			exec(t, "UPDATE upstream_calls SET consume_raw=0")
			exec(t, "UPDATE generation_jobs SET due_points=2")
			if provider == "aicost" {
				check(t, "awaiting_evidence")
			} else {
				check(t, "pending")
			}
			exec(t, "UPDATE generation_jobs SET due_points=NULL")
			exec(t, "UPDATE generation_jobs SET charged_points=2")
			exec(t, "INSERT INTO wallet_ledger VALUES ('job','user','generation_charge',-2,0)")
			exec(t, "UPDATE upstream_calls SET reconciliation_status='matched'")
			check(t, "settled")
			exec(t, "DELETE FROM wallet_ledger")
			exec(t, "UPDATE generation_jobs SET charged_points=0, reserved_points=1")
			if provider == "aicost" {
				check(t, "awaiting_evidence")
			}
			exec(t, "UPDATE generation_jobs SET reserved_points=0")
			exec(t, "UPDATE upstream_calls SET reconciliation_status='pending'")
			exec(t, "UPDATE generation_jobs SET status='submit_unknown'")
			if provider == "aicost" {
				check(t, "awaiting_evidence")
			} else {
				check(t, "processing")
			}
			exec(t, "UPDATE generation_jobs SET status='expired'")
		})
	}
}
