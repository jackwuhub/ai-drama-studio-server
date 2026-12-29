package generation

import (
	"context"
	"os"
	"testing"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDeliveryEndPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("disposable PostgreSQL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		`CREATE TEMP TABLE users(id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE generation_jobs(id uuid PRIMARY KEY,user_id uuid,capability text,status text,
		 reservation_id uuid, result_reference text,upstream_request_id text,upstream_task_id text,
		 error_code text,completed_at timestamptz,updated_at timestamptz,
		 created_at timestamptz DEFAULT now(),model_billing_snapshot jsonb,due_points numeric,
		 charged_points numeric DEFAULT 0,refunded_points numeric DEFAULT 0)`,
		`CREATE TEMP TABLE upstream_calls(id uuid PRIMARY KEY,job_id uuid,sequence_no int,status text,
		 upstream_request_id text,upstream_task_id text,observed_result jsonb,inline_result bytea,
		 completed_at timestamptz,submitted_at timestamptz,reconciliation_status text DEFAULT 'pending',
		 dispatch_review_id uuid,dispatch_activation_id uuid,credential_scope text)`,
		`CREATE TEMP TABLE aicost_original_bills(call_id uuid)`,
		`CREATE TEMP TABLE xiaoxiao_statement_confirmations(call_id uuid)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks(call_id uuid,matched_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger(user_id uuid,source_id uuid,entry_type text)`,
		`CREATE TEMP TABLE usage_records(job_id uuid)`,
	} {
		exec(sql)
	}
	exec(`INSERT INTO users VALUES ($1)`, testUser)
	exec(`INSERT INTO generation_jobs(id,user_id,capability,status,model_billing_snapshot,updated_at)
	 VALUES ($1,$2,'text','submit_unknown','{}',now())`, testJob, testUser)
	exec(`INSERT INTO upstream_calls(id,job_id,sequence_no,status,upstream_request_id,submitted_at)
	 VALUES ($1,$2,1,'unknown','original',now())`, testCall, testJob)
	r := repository{tx: keyLiabilityFixtureTx{tx}}
	d := dispatchRecord{JobID: testJob, CallID: testCall}
	changed, err := r.finishIncompleteText(ctx, d)
	if err != nil || !changed {
		t.Fatalf("finish: %t %v", changed, err)
	}
	var valid bool
	if err := tx.QueryRow(ctx, `SELECT j.status='failed' AND j.error_code=$3 AND j.completed_at IS NOT NULL
	 AND c.status='unknown' AND c.reconciliation_status='pending' AND c.upstream_request_id='original'
	 FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1 AND c.id=$2`,
		testJob, testCall, textStreamIncompleteCode).Scan(&valid); err != nil || !valid {
		t.Fatalf("delivery and accounting: %t %v", valid, err)
	}
	if changed, err = r.finishIncompleteText(ctx, d); err != nil || changed {
		t.Fatalf("replay: %t %v", changed, err)
	}
	exec(`UPDATE generation_jobs SET capability='video_generation',status='running',
	 completed_at=NULL,error_code=NULL,updated_at=now() WHERE id=$1`, testJob)
	exec(`UPDATE upstream_calls SET status='accepted',submitted_at=now()-interval '31 minutes',
	 upstream_task_id='task' WHERE id=$1`, testCall)
	count := func() int {
		t.Helper()
		var n int
		if err := r.tx.QueryRow(ctx, `SELECT count(*) FROM public.generation_jobs j
		 JOIN public.upstream_calls c ON c.job_id=j.id WHERE `+mediaDeadlineCandidateSQL).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("known task must remain queryable: %d", n)
	}
	exec(`UPDATE upstream_calls SET upstream_task_id=NULL WHERE id=$1`, testCall)
	if n := count(); n != 1 {
		t.Fatalf("request-only timeout must use original submission time: %d", n)
	}
}
