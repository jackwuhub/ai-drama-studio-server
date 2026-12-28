package generation

import (
	"context"
	"os"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Keep the real repository and wallet SQL confined to session-local tables.
type closureTempTx struct{ pgx.Tx }

func (tx closureTempTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (tx closureTempTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func TestFailedSubmissionClosurePostgres(t *testing.T) {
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
	for _, sql := range []string{
		`CREATE TEMP TABLE users(id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE generation_jobs(id uuid PRIMARY KEY,user_id uuid,status text,error_code text,reservation_id uuid,
		 charged_points numeric,refunded_points numeric,due_points numeric,reserved_points numeric,result_reference text,
		 task_completed_at timestamptz,upstream_task_id text,upstream_request_id text,request_fingerprint text,updated_at timestamptz)`,
		`CREATE TEMP TABLE upstream_calls(id uuid PRIMARY KEY,job_id uuid,sequence_no int,provider text,credential_scope text,
		 request_fingerprint text,status text,reconciliation_status text,upstream_request_id text,upstream_model_id text,
		 upstream_task_id text,observed_result jsonb,inline_result bytea,consume_raw numeric,refund_raw numeric,completed_at timestamptz)`,
		`CREATE TEMP TABLE usage_records(job_id uuid)`,
		`CREATE TEMP TABLE xiaoxiao_statement_confirmations(call_id uuid)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks(call_id uuid,matched_at timestamptz,consume_amount numeric,refund_amount numeric)`,
		`CREATE TEMP TABLE wallets(user_id uuid PRIMARY KEY,available_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,version int DEFAULT 0,updated_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger(id uuid,user_id uuid,entry_type text,source_id uuid,delta_available numeric,delta_reserved numeric,
		 available_after numeric,reserved_after numeric,description text,UNIQUE(entry_type,source_id))`,
		`CREATE TEMP TABLE audit_events(id uuid,actor_type text,action text,resource_type text,resource_id uuid,outcome text,metadata jsonb)`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, change string
		close        bool
	}{
		{"old rejected submission", "", true},
		{"old gateway submission", "UPDATE generation_jobs SET error_code='UPSTREAM_BAD_GATEWAY'", true},
		{"recent submission", "UPDATE upstream_calls SET completed_at=now()", false},
		{"task accepted", "UPDATE upstream_calls SET upstream_task_id='task'", false},
		{"result observed", "UPDATE upstream_calls SET observed_result='{}'", false},
		{"usage exists", "INSERT INTO usage_records SELECT id FROM generation_jobs", false},
		{"statement exists", "INSERT INTO xiaoxiao_statement_confirmations SELECT id FROM upstream_calls", false},
		{"wallet charge exists", "INSERT INTO wallet_ledger(user_id,entry_type,source_id) SELECT user_id,'generation_charge',id FROM generation_jobs", false},
		{"financial check exists", "INSERT INTO unconfirmed_submission_checks SELECT id,now(),1,0 FROM upstream_calls", false},
		{"identity mismatch", "UPDATE upstream_calls SET request_fingerprint='different'", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Rollback(context.Background())
			for _, stmt := range []struct {
				sql  string
				args []any
			}{
				{"INSERT INTO users VALUES($1)", []any{testUser}},
				{`INSERT INTO generation_jobs(id,user_id,status,error_code,charged_points,refunded_points,reserved_points,request_fingerprint,upstream_request_id)
				  VALUES($1,$2,'failed','upstream_rejected',0,0,0.8151,'same','request')`, []any{testJob, testUser}},
				{`INSERT INTO upstream_calls(id,job_id,sequence_no,provider,credential_scope,request_fingerprint,status,reconciliation_status,
				  upstream_request_id,upstream_model_id,consume_raw,refund_raw,completed_at)
				  VALUES($1,$2,1,'xiaoxiao','channel:xiaoxiao','same','failed','pending','request','model',0,0,now()-interval '31 minutes')`, []any{testCall, testJob}},
				{"INSERT INTO wallets(user_id,available_points,reserved_points) VALUES($1,9.1849,0.8151)", []any{testUser}},
				{"INSERT INTO wallet_ledger(user_id,entry_type,source_id) VALUES($1,'generation_reserve',$2)", []any{testUser, testJob}},
			} {
				if _, err := sub.Exec(ctx, stmt.sql, stmt.args...); err != nil {
					t.Fatal(err)
				}
			}
			if tc.change != "" {
				if _, err := sub.Exec(ctx, tc.change); err != nil {
					t.Fatal(err)
				}
			}
			closed, err := (repository{tx: closureTempTx{sub}}).closeUnbilledSubmission(ctx, testUser,
				dispatchRecord{JobID: testJob, CallID: testCall, RequestID: "request", Model: "model", Capability: "video_generation"})
			if err != nil || closed != tc.close {
				t.Fatalf("closed=%t err=%v", closed, err)
			}
			var held, available string
			if err := sub.QueryRow(ctx, "SELECT reserved_points::text,available_points::text FROM wallets").Scan(&held, &available); err != nil {
				t.Fatal(err)
			}
			if tc.close && (strings.TrimRight(held, "0") != "0." || !strings.HasPrefix(available, "10.")) {
				t.Fatalf("wallet %s %s", held, available)
			}
			if !tc.close && (held != "0.8151" || available != "9.1849") {
				t.Fatalf("wallet changed: %s %s", held, available)
			}
		})
	}
}
