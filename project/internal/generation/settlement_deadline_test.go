package generation

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/upstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUnverifiedSettlementDeadlinePostgres(t *testing.T) {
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
	if err = testdb.VerifyConnected(ctx, pool); err != nil {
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
          task_completed_at timestamptz,completed_at timestamptz,updated_at timestamptz)`,
		`CREATE TEMP TABLE upstream_calls(id uuid PRIMARY KEY,job_id uuid,sequence_no int,provider text,status text,
          reconciliation_status text,consume_raw numeric,refund_raw numeric,observed_result jsonb,inline_result bytea)`,
		`CREATE TEMP TABLE usage_records(job_id uuid)`,
		`CREATE TEMP TABLE xiaoxiao_statement_confirmations(call_id uuid)`,
		`CREATE TEMP TABLE aicost_original_bills(call_id uuid)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks(call_id uuid,matched_at timestamptz,consume_amount numeric,refund_amount numeric)`,
		`CREATE TEMP TABLE wallets(user_id uuid PRIMARY KEY,available_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,version int DEFAULT 0,updated_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger(id uuid,user_id uuid,entry_type text,source_id uuid,delta_available numeric,delta_reserved numeric,
          available_after numeric,reserved_after numeric,description text,UNIQUE(entry_type,source_id))`,
		`CREATE TEMP TABLE audit_events(id uuid,actor_type text,action text,resource_type text,resource_id uuid,outcome text,metadata jsonb)`,
	} {
		if _, err = tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, change string
		close        bool
	}{
		{"aicost", "UPDATE upstream_calls SET provider='aicost'", true},
		{"xiaoxiao", "UPDATE upstream_calls SET provider='xiaoxiao'", true},
		{"other", "UPDATE upstream_calls SET provider='platform'", true},
		{"recent", "UPDATE generation_jobs SET completed_at=now()-interval '29 minutes'", false},
		{"delivered", "UPDATE generation_jobs SET task_completed_at=now()", false},
		{"result", "UPDATE upstream_calls SET observed_result='{}'", false},
		{"verified zero", "UPDATE upstream_calls SET reconciliation_status='matched'", false},
		{"due", "UPDATE generation_jobs SET due_points=0", false},
		{"charged", "UPDATE generation_jobs SET charged_points=1", false},
		{"usage", "INSERT INTO usage_records VALUES ('95000000-0000-4000-8000-000000000001')", false},
		{"statement", "INSERT INTO xiaoxiao_statement_confirmations VALUES ('95000000-0000-4000-8000-000000000003')", false},
		{"original bill", "INSERT INTO aicost_original_bills VALUES ('95000000-0000-4000-8000-000000000003')", false},
		{"audit evidence", "INSERT INTO unconfirmed_submission_checks(call_id,matched_at) VALUES ('95000000-0000-4000-8000-000000000003',now())", false},
		{"charge ledger", "INSERT INTO wallet_ledger(user_id,entry_type,source_id) VALUES ('95000000-0000-4000-8000-000000000002','generation_charge','95000000-0000-4000-8000-000000000001')", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Rollback(ctx)
			for _, sql := range []string{
				`INSERT INTO users VALUES ('95000000-0000-4000-8000-000000000002')`,
				`INSERT INTO generation_jobs VALUES ('95000000-0000-4000-8000-000000000001','95000000-0000-4000-8000-000000000002','failed','DELIVERY_DEADLINE_EXCEEDED',NULL,0,0,NULL,3,NULL,NULL,now()-interval '31 minutes',now())`,
				`INSERT INTO upstream_calls VALUES ('95000000-0000-4000-8000-000000000003','95000000-0000-4000-8000-000000000001',1,'test','unknown','pending',0,0,NULL,NULL)`,
				`INSERT INTO wallets(user_id,available_points,reserved_points) VALUES ('95000000-0000-4000-8000-000000000002',7,3)`,
				tc.change,
			} {
				if _, err = sub.Exec(ctx, sql); err != nil {
					t.Fatal(err)
				}
			}
			repo := repository{tx: closureTempTx{sub}}
			item := pendingDispatch{JobID: "95000000-0000-4000-8000-000000000001", UserID: "95000000-0000-4000-8000-000000000002"}
			for range 2 {
				if err = repo.finishUnverifiedSettlement(ctx, item); err != nil {
					t.Fatal(err)
				}
			}
			var closed bool
			var available, reserved float64
			var releases, audits int
			err = sub.QueryRow(ctx, `SELECT error_code='DELIVERY_TIMEOUT_SETTLEMENT_ABORTED',w.available_points::float8,w.reserved_points::float8,
          (SELECT count(*) FROM wallet_ledger WHERE entry_type='generation_release'),(SELECT count(*) FROM audit_events)
          FROM generation_jobs j JOIN wallets w ON w.user_id=j.user_id`).Scan(&closed, &available, &reserved, &releases, &audits)
			if err != nil {
				t.Fatal(err)
			}
			if closed != tc.close || (tc.close && (available != 10 || reserved != 0 || releases != 1 || audits != 1)) ||
				(!tc.close && (available != 7 || reserved != 3 || releases != 0 || audits != 0)) {
				t.Fatalf("closed=%v wallet=%v/%v releases=%d audits=%d", closed, available, reserved, releases, audits)
			}
		})
	}
}

func TestBillingUnverifiedRetryUsesFailurePool(t *testing.T) {
	for _, failure := range []error{upstream.ErrUnreconciled, upstream.ErrUsageRateLimited, errors.New("database failure")} {
		ctx, cancel := context.WithCancel(t.Context())
		normal, failed := make(chan func(), 1), make(chan func(), 1)
		e := &taskExecutor{ctx: ctx, queues: map[taskKind]chan func(){taskBilling: normal, taskBillingFailed: failed}}
		ticks := make(chan time.Time)
		done := make(chan struct{})
		go func() {
			defer close(done)
			runReconciliationScheduler(ctx, ticks, reconciliationScheduler{
				executor: e, kind: taskBilling, concurrency: 1, timeout: time.Second,
				scan: func(context.Context, string) ([]pendingDispatch, error) {
					return []pendingDispatch{{JobID: "job"}}, nil
				},
				refresh: func(context.Context, pendingDispatch) error { return failure },
			})
		}()
		select {
		case run := <-normal:
			run()
		case <-time.After(time.Second):
			t.Fatal("initial billing not scheduled")
		}
		ticks <- time.Now()
		select {
		case run := <-failed:
			run()
		case <-time.After(time.Second):
			t.Fatal("retry not routed to billing failure pool")
		}
		cancel()
		<-done
	}
	if taskBillingFailed.retryKind() != taskBillingFailed {
		t.Fatal("billing failure retry routed to wrong pool")
	}
}

// Keep the real repository and wallet SQL confined to session-local tables.
type closureTempTx struct{ pgx.Tx }

func (tx closureTempTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (tx closureTempTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}
