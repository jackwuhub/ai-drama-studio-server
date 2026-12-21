package generation

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type keyLiabilityFixtureTx struct{ pgx.Tx }

func (tx keyLiabilityFixtureTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

func (tx keyLiabilityFixtureTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.Tx.Exec(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

// GENERATION_TEST_DATABASE_URL points at a disposable local PostgreSQL
// database. These fixtures only use temporary relations, without migrations.
func TestKeyLiabilitiesUnidentifiedSubmissionsPostgres(t *testing.T) {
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
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	setup := []string{
		`CREATE TEMP TABLE api_keys (id uuid, user_id uuid, model_access_mode text DEFAULT 'allowlist', points_limit numeric, consumed_points numeric DEFAULT 0,
			reserved_points numeric DEFAULT 0, status text DEFAULT 'active', expires_at timestamptz)`,
		`CREATE TEMP TABLE api_key_allowed_models (api_key_id uuid, offering_id uuid)`,
		`CREATE TEMP TABLE users (id uuid)`,
		`CREATE TEMP TABLE usage_records (job_id uuid)`,
		`CREATE TEMP TABLE wallet_ledger (entry_type text, source_id uuid)`,
		`CREATE TEMP TABLE generation_jobs (id uuid DEFAULT gen_random_uuid(), user_id uuid, api_key_id uuid, reservation_id uuid,
			status text DEFAULT 'submit_unknown', capability text DEFAULT 'video_generation', due_points numeric, quote_id uuid, upstream_request_id text,
			upstream_task_id text, result_reference text, error_code text, completed_at timestamptz, updated_at timestamptz DEFAULT now(),
			reserved_points numeric DEFAULT 0, charged_points numeric DEFAULT 0, refunded_points numeric DEFAULT 0)`,
		`CREATE TEMP TABLE upstream_calls (id uuid DEFAULT gen_random_uuid(), job_id uuid, sequence_no int DEFAULT 1, dispatch_review_id uuid,
			dispatch_activation_id uuid, status text DEFAULT 'unknown', reconciliation_status text DEFAULT 'pending',
			upstream_request_id text, upstream_task_id text, observed_result jsonb, inline_result bytea, completed_at timestamptz,
			consume_raw numeric DEFAULT 0, refund_raw numeric DEFAULT 0, submitted_at timestamptz)`,
		`CREATE TEMP TABLE quotes (id uuid, max_points numeric)`,
		`CREATE TEMP TABLE model_publication_reviews (id uuid, max_points numeric)`,
		`CREATE TEMP TABLE model_activation_contracts (id uuid, max_points numeric)`,
	}
	for _, sql := range setup {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO api_keys (id,user_id) VALUES ($1,$2)`, []any{testKey, testUser}},
		{`INSERT INTO model_activation_contracts VALUES ($1,3)`, []any{testActivation}},
	} {
		if _, err := tx.Exec(ctx, step.sql, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	insertUnknown := func(age string) string {
		t.Helper()
		var id string
		err := tx.QueryRow(ctx, `WITH job AS (INSERT INTO generation_jobs (api_key_id) VALUES ($1) RETURNING id)
			INSERT INTO upstream_calls (job_id, submitted_at) SELECT id, statement_timestamp()-$2::interval FROM job RETURNING job_id::text`, testKey, age).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	r := repository{tx: keyLiabilityFixtureTx{tx}}
	check := func(name, maximum string, activation bool, want error) {
		t.Helper()
		if got := r.checkKeyLiabilities(ctx, testKey, testUser, testOffering, maximum, activation); !errors.Is(got, want) {
			t.Fatalf("%s: got %v, want %v", name, got, want)
		}
	}
	update := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	check("allowlist-mode key denies without whitelist row", "", true, ErrAdmission)
	update(`UPDATE api_keys SET model_access_mode='all' WHERE id=$1`, testKey)
	check("all-mode key admits without whitelist row", "", true, nil)
	update(`UPDATE api_keys SET status='revoked' WHERE id=$1`, testKey)
	check("all-mode key still requires active status", "", true, ErrAdmission)
	update(`UPDATE api_keys SET status='active' WHERE id=$1`, testKey)
	update(`UPDATE api_keys SET model_access_mode='allowlist' WHERE id=$1`, testKey)
	update(`INSERT INTO api_key_allowed_models VALUES ($1,$2)`, testKey, testOffering)
	check("allowlist-mode key admits listed offering", "", true, nil)
	a := insertUnknown("30 seconds")
	check("recent unknown does not block", "", true, nil)
	update(`UPDATE generation_jobs SET capability='text' WHERE id=$1`, a)
	check("single unidentifiable text timeout on uncapped Key does not block", "", true, nil)
	update(`UPDATE generation_jobs SET capability='video_generation' WHERE id=$1`, a)
	update(`UPDATE upstream_calls SET submitted_at=statement_timestamp()-interval '5 minutes' WHERE job_id=$1`, a)
	check("isolated old unknown", "", false, nil)
	check("isolated old unknown with activation schema", "", true, nil)
	b := insertUnknown("4 minutes")
	check("multiple media unknowns do not block", "3", true, nil)
	update(`UPDATE generation_jobs SET capability='text' WHERE id IN ($1,$2)`, a, b)
	check("two past unidentified text attempts do not freeze an uncapped Key", "", true, nil)
	update(`UPDATE upstream_calls SET upstream_request_id='still-traceable' WHERE job_id=$1`, b)
	check("traceable text remains reconcilable without blocking admission", "", true, nil)
	update(`UPDATE upstream_calls SET upstream_request_id=NULL WHERE job_id=$1`, b)
	update(`UPDATE generation_jobs SET capability='video_generation' WHERE id IN ($1,$2)`, a, b)
	update(`UPDATE upstream_calls SET submitted_at=statement_timestamp()-interval '2 hours' WHERE job_id=$1`, a)
	check("rolling breaker recovers", "", true, nil)
	for _, updatePair := range [][2]string{
		{`UPDATE upstream_calls SET upstream_request_id='request' WHERE job_id=$1`, `UPDATE upstream_calls SET upstream_request_id=NULL WHERE job_id=$1`},
		{`UPDATE generation_jobs SET upstream_task_id='task' WHERE id=$1`, `UPDATE generation_jobs SET upstream_task_id=NULL WHERE id=$1`},
		{`UPDATE upstream_calls SET observed_result='{}' WHERE job_id=$1`, `UPDATE upstream_calls SET observed_result=NULL WHERE job_id=$1`},
		{`UPDATE upstream_calls SET inline_result=decode('00','hex') WHERE job_id=$1`, `UPDATE upstream_calls SET inline_result=NULL WHERE job_id=$1`},
		{`UPDATE generation_jobs SET due_points=2 WHERE id=$1`, `UPDATE generation_jobs SET due_points=NULL WHERE id=$1`},
		{`UPDATE generation_jobs SET status='submitting' WHERE id=$1`, `UPDATE generation_jobs SET status='submit_unknown' WHERE id=$1`},
		{`UPDATE generation_jobs SET status='settlement_pending' WHERE id=$1`, `UPDATE generation_jobs SET status='submit_unknown' WHERE id=$1`},
		{`UPDATE upstream_calls SET reconciliation_status='mismatch' WHERE job_id=$1`, `UPDATE upstream_calls SET reconciliation_status='pending' WHERE job_id=$1`},
	} {
		update(updatePair[0], b)
		check(updatePair[0], "", true, nil)
		update(updatePair[1], b)
	}
	update(`UPDATE api_keys SET points_limit=5 WHERE id=$1`, testKey)
	check("isolated old unbounded unknown does not permanently lock a capped Key", "2", true, nil)
	update(`UPDATE upstream_calls SET dispatch_activation_id=$2 WHERE job_id=$1`, b, testActivation)
	check("known ceiling fits exact Key budget", "2", true, nil)
	check("known ceiling still counts against capped Key", "3", true, apikey.ErrLimit)
	update(`UPDATE api_keys SET model_access_mode='all' WHERE id=$1`, testKey)
	check("all-mode key still enforces capped liabilities", "3", true, apikey.ErrLimit)
	update(`UPDATE api_keys SET model_access_mode='allowlist' WHERE id=$1`, testKey)
	check("unbounded request allowed with budget remaining after known liabilities", "", true, nil)
	update(`UPDATE api_keys SET points_limit=3 WHERE id=$1`, testKey)
	check("known liability consumes all remaining budget", "", true, apikey.ErrLimit)
	update(`UPDATE api_keys SET points_limit=5 WHERE id=$1`, testKey)
	var jobStatus, callStatus, reconciliationStatus string
	if err := tx.QueryRow(ctx, `SELECT j.status,c.status,c.reconciliation_status FROM generation_jobs j
		JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, b).Scan(&jobStatus, &callStatus, &reconciliationStatus); err != nil ||
		jobStatus != "submit_unknown" || callStatus != "unknown" || reconciliationStatus != "pending" {
		t.Fatalf("admission must not mutate old unknown: %s %s %s, %v", jobStatus, callStatus, reconciliationStatus, err)
	}
	update(`INSERT INTO users VALUES ($1)`, testUser)
	update(`UPDATE generation_jobs SET user_id=$1 WHERE id=$2`, testUser, b)
	update(`UPDATE upstream_calls SET submitted_at=statement_timestamp()-interval '16 minutes',upstream_request_id='protected' WHERE job_id=$1`, b)
	if changed, err := r.expireUnconfirmed(ctx, pendingDispatch{JobID: b, UserID: testUser}); err != nil || changed {
		t.Fatalf("known request must remain: %t %v", changed, err)
	}
	update(`UPDATE upstream_calls SET upstream_request_id=NULL WHERE job_id=$1`, b)
	if changed, err := r.expireUnconfirmed(ctx, pendingDispatch{JobID: b, UserID: testUser}); err != nil || !changed {
		t.Fatalf("old unknown not expired: %t %v", changed, err)
	}
	if changed, err := r.expireUnconfirmed(ctx, pendingDispatch{JobID: b, UserID: testUser}); err != nil || changed {
		t.Fatalf("expiry not idempotent: %t %v", changed, err)
	}
	check("expired job no longer reserves budget", "3", true, nil)
	_ = insertUnknown("4 minutes")
	check("expired and unknown tasks do not trigger a rolling breaker", "3", true, nil)
	stuck := insertUnknown("1 minute")
	update(`UPDATE generation_jobs SET user_id=$1,status='submitting',capability='text',updated_at=statement_timestamp()-interval '4 minutes' WHERE id=$2`, testUser, stuck)
	update(`UPDATE upstream_calls SET status='submitting',submitted_at=NULL WHERE job_id=$1`, stuck)
	item := pendingDispatch{JobID: stuck, UserID: testUser}
	if changed, err := r.expireUnconfirmed(ctx, item); err != nil || changed {
		t.Fatalf("recent submitting task expired: %t %v", changed, err)
	}
	update(`UPDATE generation_jobs SET updated_at=statement_timestamp()-interval '6 minutes' WHERE id=$1`, stuck)
	if changed, err := r.expireUnconfirmed(ctx, item); err != nil || !changed {
		t.Fatalf("stale submitting task not expired: %t %v", changed, err)
	}
}
