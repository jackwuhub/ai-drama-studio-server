package generation

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type concurrentAdmissionFixtureTx struct{ pgx.Tx }

func (tx concurrentAdmissionFixtureTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "wallet_admission_fixture."), args...)
}

func (tx concurrentAdmissionFixtureTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "wallet_admission_fixture."), args...)
}

func TestConcurrentWalletAdmissionPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA wallet_admission_fixture`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, `DROP SCHEMA wallet_admission_fixture CASCADE`); err != nil {
			t.Errorf("drop admission fixture: %v", err)
		}
	}()
	for _, sql := range []string{
		`CREATE TABLE wallet_admission_fixture.wallets (
			user_id uuid PRIMARY KEY, available_points numeric(20,6) NOT NULL DEFAULT 0,
			reserved_points numeric(20,6) NOT NULL DEFAULT 0, version bigint NOT NULL DEFAULT 0, updated_at timestamptz)`,
		`CREATE TABLE wallet_admission_fixture.wallet_ledger (id uuid PRIMARY KEY, user_id uuid, entry_type text, source_id uuid,
			delta_available numeric(20,6), delta_reserved numeric(20,6), available_after numeric(20,6), reserved_after numeric(20,6), description text,
			UNIQUE(entry_type,source_id))`,
		`CREATE TABLE wallet_admission_fixture.users (id uuid PRIMARY KEY)`,
		`CREATE TABLE wallet_admission_fixture.price_versions (id uuid PRIMARY KEY, offering_id uuid, billing_unit text, pricing_rule jsonb, upstream_reference jsonb)`,
		`CREATE TABLE wallet_admission_fixture.generation_jobs (id uuid PRIMARY KEY, user_id uuid, api_key_id uuid, reservation_id uuid,
			offering_id uuid, price_version_id uuid, status text, capability text, request_fingerprint text DEFAULT 'matches', upstream_request_id text, upstream_task_id text,
			due_points numeric(20,6), charged_points numeric(20,6) DEFAULT 0, reserved_points numeric(20,6), result_reference text,
			result_expires_at timestamptz, error_code text, completed_at timestamptz, updated_at timestamptz)`,
		`CREATE TABLE wallet_admission_fixture.upstream_calls (id uuid PRIMARY KEY, job_id uuid, sequence_no int DEFAULT 1,
			status text, provider text, credential_scope text, request_fingerprint text DEFAULT 'matches', upstream_request_id text, upstream_task_id text, dispatch_constraints jsonb,
			observed_result jsonb, reconciliation_status text, consume_raw numeric, refund_raw numeric, completed_at timestamptz,
			xiaoxiao_statement_quota_per_cny bigint)`,
		`CREATE TABLE wallet_admission_fixture.usage_records (id uuid PRIMARY KEY, job_id uuid, upstream_call_id uuid, sequence_no int,
			source text, upstream_request_id text, upstream_event_id text, usage_dimensions jsonb, upstream_consume numeric, upstream_refund numeric,
			reconciliation_status text, occurred_at timestamptz, user_charged_points numeric(20,6) DEFAULT 0, UNIQUE(job_id,sequence_no))`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	minimum, err := wallet.ParseAmount("2.000001")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		unit       pricing.Unit
		ledger     bool
		minimum    wallet.Amount
		admitted   int
		available  string
		reserved   string
		ledgerRows int
	}{
		{"ledger fee with atomic hold", pricing.Request, true, minimum, 1, "0.000000", "2.000001", 1},
		{"legacy fee with atomic hold", pricing.Request, false, minimum, 1, "0.000000", "2.000001", 1},
		{"unknown usage needs positive balance but no hold", pricing.Token, false, wallet.Amount{}, 2, "2.000001", "0.000000", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `TRUNCATE wallet_admission_fixture.wallet_ledger, wallet_admission_fixture.wallets`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO wallet_admission_fixture.wallets (user_id, available_points) VALUES ($1, 2.000001)`, testUser); err != nil {
				t.Fatal(err)
			}
			admit := func(tx concurrentAdmissionFixtureTx, jobID string) error {
				if err := (repository{tx: tx}).requireWalletFunds(ctx, testUser, tc.minimum); err != nil {
					return err
				}
				if hold := postpayWalletHold(tc.unit, tc.ledger, false, tc.minimum); hold.Sign() > 0 {
					return wallet.HoldPostpayTx(ctx, tx, testUser, jobID, hold)
				}
				return nil
			}
			first, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Rollback(context.Background())
			if err = admit(concurrentAdmissionFixtureTx{first}, testJob); err != nil {
				t.Fatal(err)
			}
			second, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			pid := second.Conn().PgConn().PID()
			result := make(chan error, 1)
			go func() {
				defer second.Rollback(context.Background())
				err := admit(concurrentAdmissionFixtureTx{second}, testCall)
				if err == nil {
					err = second.Commit(ctx)
				}
				result <- err
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting bool
				if err := pool.QueryRow(ctx, `SELECT cardinality(pg_blocking_pids($1)) > 0`, pid).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case early := <-result:
					t.Fatalf("second admission did not wait for the wallet lock: %v", early)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
				}
			}
			if err := first.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-result
			if tc.admitted == 1 && !errors.Is(err, wallet.ErrInsufficientPoints) || tc.admitted == 2 && err != nil {
				t.Fatalf("second admission result: %v", err)
			}
			var available, reserved string
			var ledgerRows int
			err = pool.QueryRow(ctx, `SELECT available_points::text, reserved_points::text,
				(SELECT COUNT(*) FROM wallet_admission_fixture.wallet_ledger) FROM wallet_admission_fixture.wallets WHERE user_id=$1`, testUser).
				Scan(&available, &reserved, &ledgerRows)
			if err != nil || available != tc.available || reserved != tc.reserved || ledgerRows != tc.ledgerRows {
				t.Fatalf("available=%s reserved=%s ledger=%d err=%v", available, reserved, ledgerRows, err)
			}
			if tc.unit == pricing.Request && !tc.ledger {
				testLegacyHeldPostpayLifecycle(t, ctx, pool)
			}
		})
	}
}

func testLegacyHeldPostpayLifecycle(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO wallet_admission_fixture.users VALUES ($1)`, []any{testUser}},
		{`INSERT INTO wallet_admission_fixture.price_versions VALUES ($1,$2,'request','{"unit":"request","per_request":"2.000001"}','{}')`, []any{testPrice, testOffering}},
		{`INSERT INTO wallet_admission_fixture.generation_jobs (id,user_id,offering_id,price_version_id,status,reserved_points)
			VALUES ($1,$2,$3,$4,'running',2.000001)`, []any{testJob, testUser, testOffering, testPrice}},
		{`INSERT INTO wallet_admission_fixture.upstream_calls (id,job_id,status) VALUES ($1,$2,'running')`, []any{testCall, testJob}},
	} {
		if _, err := pool.Exec(ctx, step.sql, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, fail := range []bool{false, true} {
		jobID, callID := testJob, testCall
		if fail {
			jobID, callID = testReservation, testQuote
			for _, step := range []struct {
				sql  string
				args []any
			}{
				{`UPDATE wallet_admission_fixture.wallets SET available_points=0, reserved_points=2.000001 WHERE user_id=$1`, []any{testUser}},
				{`INSERT INTO wallet_admission_fixture.generation_jobs (id,user_id,offering_id,price_version_id,status,reserved_points)
					VALUES ($1,$2,$3,$4,'running',2.000001)`, []any{jobID, testUser, testOffering, testPrice}},
				{`INSERT INTO wallet_admission_fixture.upstream_calls (id,job_id,status) VALUES ($1,$2,'running')`, []any{callID, jobID}},
			} {
				if _, err := pool.Exec(ctx, step.sql, step.args...); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, replay := range []bool{false, true} {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			fixture := concurrentAdmissionFixtureTx{tx}
			if fail {
				changed, err := (repository{tx: fixture}).markDispatchFailed(ctx, dispatchRecord{JobID: jobID, CallID: callID}, "UPSTREAM_FAILED")
				if err != nil || changed == replay {
					t.Fatalf("legacy failure replay=%v changed=%v err=%v", replay, changed, err)
				}
			} else {
				result, err := (Store{}).SettlePostpayTx(ctx, fixture, PostpaySettlementRequest{UserID: testUser, JobID: jobID, CallID: callID,
					Usage: pricing.Usage{Requests: 1}, Evidence: &PostpayEvidence{ResultReference: "verified"}})
				if err != nil || result.Status != Succeeded || result.ChargedPoints.String() != "2.000001" || result.Replayed != replay {
					t.Fatalf("legacy settlement replay=%v result=%+v err=%v", replay, result, err)
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		wantAvailable, entry := "0.000000", "generation_charge"
		if fail {
			wantAvailable, entry = "2.000001", "generation_release"
		}
		var available, reserved, jobHold string
		var postings int
		err := pool.QueryRow(ctx, `SELECT w.available_points::text,w.reserved_points::text,j.reserved_points::text,
			(SELECT COUNT(*) FROM wallet_admission_fixture.wallet_ledger WHERE entry_type=$1 AND source_id=j.id)
			FROM wallet_admission_fixture.wallets w JOIN wallet_admission_fixture.generation_jobs j ON w.user_id=j.user_id WHERE j.id=$2`, entry, jobID).
			Scan(&available, &reserved, &jobHold, &postings)
		if err != nil || available != wantAvailable || reserved != "0.000000" || jobHold != "0.000000" || postings != 1 {
			t.Fatalf("%s: available=%s reserved=%s jobHold=%s postings=%d err=%v", entry, available, reserved, jobHold, postings, err)
		}
	}
}
