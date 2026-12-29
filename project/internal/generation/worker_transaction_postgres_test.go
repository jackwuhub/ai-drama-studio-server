package generation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Verify rollback, retry and replay against real SQL in the private fixture.
func TestWorkerTransactionRetryPostgres(t *testing.T) {
	dir := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if dir == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("requires disposable migration fixture")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-xiaoxiao-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("requires private disposable socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + dir + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != dir || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires isolated socket")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var isolated bool
	if err := tx.QueryRow(ctx, "SELECT isolated FROM public.xiaoxiao_video_test_marker").Scan(&isolated); err != nil || !isolated {
		t.Fatal("requires isolated database marker")
	}
	for _, table := range []string{"users", "generation_jobs", "upstream_calls", "wallets", "wallet_ledger", "usage_records", "xiaoxiao_statement_confirmations"} {
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+table+" AS SELECT * FROM public."+table+" WITH NO DATA"); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		"CREATE UNIQUE INDEX ON pg_temp.wallets(user_id)",
		"CREATE UNIQUE INDEX ON pg_temp.wallet_ledger(id)",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO pg_temp.users(id) VALUES($1)", testUser); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pg_temp.generation_jobs(id,user_id,status,reserved_points,charged_points,refunded_points)
		VALUES($1,$2,'running',2,0,0)`, testJob, testUser); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pg_temp.upstream_calls(id,job_id,status,consume_raw,refund_raw)
		VALUES($1,$2,'accepted',0,0)`, testCall, testJob); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO pg_temp.wallets(user_id,available_points,reserved_points,version) VALUES($1,8,2,0)", testUser); err != nil {
		t.Fatal(err)
	}

	injected := errors.New("simulated failure before commit")
	run := func(kind taskKind, rollback bool) (bool, error) {
		var changed bool
		err := runFixtureWorker(ctx, kind, pendingDispatch{JobID: testJob, UserID: testUser}, func(ctx context.Context) error {
			sub, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			defer sub.Rollback(context.Background())
			r := repository{tx: keyLiabilityFixtureTx{sub}}
			changed, err = r.markDispatchFailed(ctx, dispatchRecord{JobID: testJob, CallID: testCall}, "UPSTREAM_FAILED")
			if err != nil {
				return err
			}
			if rollback {
				return injected
			}
			return sub.Commit(ctx)
		})
		return changed, err
	}
	check := func(status string, available, reserved float64, releases int) {
		t.Helper()
		var s string
		var a, r float64
		var n int
		err := tx.QueryRow(ctx, `SELECT j.status,w.available_points::float8,w.reserved_points::float8,
			(SELECT count(*) FROM pg_temp.wallet_ledger WHERE source_id=j.id AND entry_type='generation_release')
			FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id WHERE j.id=$1`, testJob).Scan(&s, &a, &r, &n)
		if err != nil || s != status || a != available || r != reserved || n != releases {
			t.Fatalf("state=%s wallet=%v/%v releases=%d err=%v", s, a, r, n, err)
		}
	}
	if _, err := run(taskProcessing, true); !errors.Is(err, injected) {
		t.Fatalf("first attempt: %v", err)
	}
	check("running", 8, 2, 0)
	if changed, err := run(taskProcessingFailed, false); err != nil || !changed {
		t.Fatalf("retry: %v %v", changed, err)
	}
	check("failed", 10, 0, 1)
	if changed, err := run(taskProcessing, false); err != nil || changed {
		t.Fatalf("restart replay: %v %v", changed, err)
	}
	check("failed", 10, 0, 1)
	// A terminal provider failure with no financial evidence releases the hold,
	// even when the request has a frozen Xiaoxiao statement quota. An
	// unverified failure or existing financial evidence retains the hold.
	for _, tc := range []struct {
		name                string
		explicit, evidence  bool
		available, reserved float64
		releases            int
	}{
		{"terminal_without_evidence", true, false, 10, 0, 1},
		{"unverified_failure", false, false, 8, 2, 0},
		{"terminal_with_evidence", true, true, 8, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Rollback(context.Background())
			for _, sql := range []string{
				"DELETE FROM pg_temp.wallet_ledger",
				"UPDATE pg_temp.generation_jobs SET status='running',reserved_points=2,charged_points=0,refunded_points=0,due_points=NULL,result_reference=NULL",
				"UPDATE pg_temp.wallets SET available_points=8,reserved_points=2",
				"UPDATE pg_temp.upstream_calls SET status='accepted',reconciliation_status='pending',observed_result=NULL,inline_result=NULL,consume_raw=0,refund_raw=0,xiaoxiao_statement_quota_per_cny=500000,upstream_request_id='request'",
			} {
				if _, err := sub.Exec(ctx, sql); err != nil {
					t.Fatal(err)
				}
			}
			if tc.evidence {
				if _, err := sub.Exec(ctx, "INSERT INTO pg_temp.usage_records(job_id) VALUES($1)", testJob); err != nil {
					t.Fatal(err)
				}
			}
			err = runFixtureWorker(ctx, taskProcessing, pendingDispatch{JobID: testJob}, func(ctx context.Context) error {
				r := repository{tx: keyLiabilityFixtureTx{sub}}
				changed, err := r.markDispatchFailure(ctx, dispatchRecord{JobID: testJob, CallID: testCall}, "UPSTREAM_FAILED", tc.explicit)
				if err == nil && !changed {
					return errors.New("failure transition did not occur")
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			var status string
			var available, reserved float64
			var releases, charges int
			err = sub.QueryRow(ctx, `SELECT j.status,w.available_points::float8,w.reserved_points::float8,
			 (SELECT count(*) FROM pg_temp.wallet_ledger WHERE source_id=j.id AND entry_type='generation_release'),
			 (SELECT count(*) FROM pg_temp.wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')
			 FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id WHERE j.id=$1`, testJob).Scan(&status, &available, &reserved, &releases, &charges)
			if err != nil || status != "failed" || available != tc.available || reserved != tc.reserved || releases != tc.releases || charges != 0 {
				t.Fatalf("status=%s wallet=%v/%v releases=%d charges=%d err=%v", status, available, reserved, releases, charges, err)
			}
		})
	}

}
