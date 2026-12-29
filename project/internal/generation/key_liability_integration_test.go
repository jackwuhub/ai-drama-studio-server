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

func (tx keyLiabilityFixtureTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return tx.Tx.Query(ctx, strings.ReplaceAll(sql, "public.", "pg_temp."), args...)
}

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
		`CREATE TEMP TABLE usage_records (job_id uuid, upstream_call_id uuid, sequence_no int, source text, reconciliation_status text, upstream_event_id text)`,
		`CREATE TEMP TABLE wallet_ledger (id uuid, entry_type text, source_id uuid, user_id uuid, delta_available numeric,
			delta_reserved numeric, available_after numeric, reserved_after numeric, description text)`,
		`CREATE TEMP TABLE wallets (user_id uuid PRIMARY KEY, available_points numeric DEFAULT 0,
			reserved_points numeric DEFAULT 0, version int DEFAULT 0, updated_at timestamptz)`,
		`CREATE TEMP TABLE generation_jobs (id uuid DEFAULT gen_random_uuid(), user_id uuid, api_key_id uuid, reservation_id uuid,
			status text DEFAULT 'submit_unknown', capability text DEFAULT 'video_generation', due_points numeric, quote_id uuid, upstream_request_id text,
			upstream_task_id text, result_reference text, result_expires_at timestamptz, billing_pending_since timestamptz, task_completed_at timestamptz,
			offering_id uuid, price_version_id uuid, model_billing_snapshot jsonb, validated_parameters jsonb,
			error_code text, completed_at timestamptz, updated_at timestamptz DEFAULT now(), created_at timestamptz DEFAULT now(),
			quoted_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0, charged_points numeric DEFAULT 0, refunded_points numeric DEFAULT 0)`,
		`CREATE TEMP TABLE upstream_calls (billing_response_unusable boolean DEFAULT false, billing_disposition text, billing_disposition_reason text, id uuid DEFAULT gen_random_uuid(), job_id uuid, sequence_no int DEFAULT 1, dispatch_review_id uuid,
			dispatch_activation_id uuid, status text DEFAULT 'unknown', reconciliation_status text DEFAULT 'pending',
			upstream_model_id text DEFAULT 'image-model', credential_scope text DEFAULT 'scope', dispatch_pricing jsonb, dispatch_constraints jsonb,
			upstream_request_id text, upstream_task_id text, observed_result jsonb, inline_result bytea, completed_at timestamptz,
			consume_raw numeric DEFAULT 0, refund_raw numeric DEFAULT 0, submitted_at timestamptz, xiaoxiao_statement_quota_per_cny bigint)`,
		`CREATE TEMP TABLE price_versions (id uuid, offering_id uuid, upstream_reference jsonb, pricing_rule jsonb)`,
		`CREATE TEMP TABLE quotes (id uuid, max_points numeric)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks (call_id uuid PRIMARY KEY,checked_at timestamptz,matched_at timestamptz,
			consume_amount numeric,refund_amount numeric)`,
		`CREATE TEMP TABLE xiaoxiao_statement_confirmations (call_id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE aicost_original_bills (call_id uuid PRIMARY KEY)`,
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
	update(`UPDATE api_keys SET points_limit=2 WHERE id=$1`, testKey)
	update(`UPDATE generation_jobs SET capability='text',reserved_points=1,model_billing_snapshot='{"max_points":"99"}' WHERE id=$1`, b)
	update(`UPDATE upstream_calls SET dispatch_activation_id=$2 WHERE job_id=$1`, b, testActivation)
	check("pending text uses the held point instead of either theoretical ceiling", "1", true, nil)
	check("pending text hold cannot be overspent", "1.000001", true, apikey.ErrLimit)
	update(`UPDATE generation_jobs SET due_points=0.25 WHERE id=$1`, b)
	check("pending text does not double count the hold and verified due", "1", true, nil)
	update(`UPDATE generation_jobs SET due_points=1.25 WHERE id=$1`, b)
	check("pending text uses a higher verified due", "1", true, apikey.ErrLimit)
	update(`UPDATE generation_jobs SET reserved_points=0,due_points=NULL WHERE id=$1`, b)
	check("historical unheld text without verified due does not reserve a theoretical ceiling", "1", true, nil)
	update(`UPDATE generation_jobs SET capability='video_generation',model_billing_snapshot=NULL WHERE id=$1`, b)
	update(`UPDATE upstream_calls SET dispatch_activation_id=NULL WHERE job_id=$1`, b)
	update(`UPDATE api_keys SET points_limit=5 WHERE id=$1`, testKey)
	// Account for funds already held for a Xiaoxiao order even before its
	// eventual cost is known; do not add the hold a second time after lookup.
	update(`UPDATE upstream_calls SET xiaoxiao_statement_quota_per_cny=500000 WHERE job_id=$1`, b)
	update(`UPDATE generation_jobs SET reserved_points=4 WHERE id=$1`, b)
	check("statement hold blocks another known provisional liability", "2", true, apikey.ErrLimit)
	check("statement hold permits exactly the unreserved remainder", "1", true, nil)
	update(`UPDATE generation_jobs SET due_points=3 WHERE id=$1`, b)
	check("smaller exact due does not double-count the hold", "1", true, nil)
	update(`UPDATE generation_jobs SET due_points=5 WHERE id=$1`, b)
	check("verified due can exceed the old hold", "1", true, apikey.ErrLimit)
	update(`UPDATE generation_jobs SET reserved_points=0,due_points=NULL WHERE id=$1`, b)
	update(`UPDATE upstream_calls SET xiaoxiao_statement_quota_per_cny=NULL WHERE job_id=$1`, b)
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
	update(`UPDATE upstream_calls SET submitted_at=statement_timestamp()-interval '16 minutes',upstream_request_id='protected',dispatch_activation_id=$2 WHERE job_id=$1`, b, testActivation)
	if changed, err := r.expireUnconfirmed(ctx, pendingDispatch{JobID: b, UserID: testUser}); err != nil || changed {
		t.Fatalf("known request must remain: %t %v", changed, err)
	}
	update(`UPDATE upstream_calls SET upstream_request_id=NULL WHERE job_id=$1`, b)
	if code, err := r.finishMediaDeadline(ctx, pendingDispatch{JobID: b, UserID: testUser}, nil); err != nil || code != mediaSubmitNoChargeCode {
		t.Fatalf("old unknown not closed: %q %v", code, err)
	}
	if code, err := r.finishMediaDeadline(ctx, pendingDispatch{JobID: b, UserID: testUser}, nil); err != nil || code != "" {
		t.Fatalf("expiry not idempotent: %q %v", code, err)
	}
	check("expired job no longer reserves budget", "3", true, nil)
	_ = insertUnknown("4 minutes")
	check("expired and unknown tasks do not trigger a rolling breaker", "3", true, nil)
	stuck := insertUnknown("1 minute")
	update(`UPDATE generation_jobs SET user_id=$1,status='submitting',capability='text',updated_at=statement_timestamp()-interval '4 minutes' WHERE id=$2`, testUser, stuck)
	update(`UPDATE upstream_calls SET status='submitting',submitted_at=NULL,dispatch_activation_id=$2 WHERE job_id=$1`, stuck, testActivation)
	item := pendingDispatch{JobID: stuck, UserID: testUser}
	if changed, err := r.expireUnconfirmed(ctx, item); err != nil || changed {
		t.Fatalf("recent submitting task expired: %t %v", changed, err)
	}
	update(`UPDATE generation_jobs SET updated_at=statement_timestamp()-interval '6 minutes' WHERE id=$1`, stuck)
	if changed, err := r.expireUnconfirmed(ctx, item); err != nil || !changed {
		t.Fatalf("stale submitting task not expired: %t %v", changed, err)
	}
	session := insertUnknown("16 minutes")
	update(`UPDATE generation_jobs SET user_id=$1,api_key_id=NULL WHERE id=$2`, testUser, session)
	if changed, err := r.expireUnconfirmed(ctx, pendingDispatch{JobID: session, UserID: testUser}); err != nil || changed {
		t.Fatalf("historical session without modern provenance expired: %t %v", changed, err)
	}
	update(`UPDATE upstream_calls SET dispatch_activation_id=$2 WHERE job_id=$1`, session, testActivation)
	if code, err := r.finishMediaDeadline(ctx, pendingDispatch{JobID: session, UserID: testUser}, nil); err != nil || code != mediaSubmitNoChargeCode {
		t.Fatalf("stale modern session not closed: %q %v", code, err)
	}

	traceable := insertUnknown("1 hour")
	update(`UPDATE generation_jobs SET user_id=$1,status='submitting',capability='text',updated_at=statement_timestamp()-interval '4 minutes' WHERE id=$2`, testUser, traceable)
	update(`UPDATE upstream_calls SET status='submitting',dispatch_activation_id=$2,upstream_request_id='original-request' WHERE job_id=$1`, traceable, testActivation)
	if recovered, err := r.recoverSubmitting(ctx); err != nil || len(recovered) != 0 {
		t.Fatalf("active traceable submission must not be touched: %v %v", recovered, err)
	}
	update(`UPDATE generation_jobs SET updated_at=statement_timestamp()-interval '6 minutes' WHERE id=$1`, traceable)
	if recovered, err := r.recoverSubmitting(ctx); err != nil || len(recovered) != 1 || recovered[0].JobID != traceable {
		t.Fatalf("exactly the stale traceable submission should be recovered: %v %v", recovered, err)
	}
	var request string
	if err := tx.QueryRow(ctx, `SELECT j.status,c.status,j.upstream_request_id FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id
		WHERE j.id=$1 AND j.upstream_request_id=c.upstream_request_id AND j.billing_pending_since IS NULL`, traceable).Scan(&jobStatus, &callStatus, &request); err != nil ||
		jobStatus != "submit_unknown" || callStatus != "unknown" || request != "original-request" {
		t.Fatalf("expected matching original ID and no delivery/billing state: %s %s %s %v", jobStatus, callStatus, request, err)
	}
	if recovered, err := r.recoverSubmitting(ctx); err != nil || len(recovered) != 0 {
		t.Fatalf("recovery is not idempotent: %v %v", recovered, err)
	}

	lostResult := insertUnknown("2 hours")
	update(`UPDATE generation_jobs SET user_id=$1,status='running',capability='text',due_points=3,updated_at=statement_timestamp()-interval '2 hours' WHERE id=$2`, testUser, lostResult)
	update(`UPDATE upstream_calls SET status='accepted',dispatch_activation_id=$2,upstream_request_id='known-bill',reconciliation_status='matched' WHERE job_id=$1`, lostResult, testActivation)
	queryable := insertUnknown("2 hours")
	update(`UPDATE generation_jobs SET user_id=$1,status='running',updated_at=statement_timestamp()-interval '2 hours' WHERE id=$2`, testUser, queryable)
	update(`UPDATE upstream_calls SET status='accepted',dispatch_activation_id=$2,upstream_task_id='known-task' WHERE job_id=$1`, queryable, testActivation)
	if recovered, err := r.recoverSubmitting(ctx); err != nil || len(recovered) != 1 || recovered[0].JobID != lostResult {
		t.Fatalf("only unqueryable stale running result should be recovered: %v %v", recovered, err)
	}
	if err := tx.QueryRow(ctx, `SELECT j.status,c.status,c.reconciliation_status FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id
		WHERE j.id=$1 AND j.due_points=3 AND j.upstream_request_id='known-bill' AND j.error_code='UPSTREAM_RESULT_UNTRACEABLE'`, lostResult).
		Scan(&jobStatus, &callStatus, &reconciliationStatus); err != nil || jobStatus != "submit_unknown" || callStatus != "unknown" || reconciliationStatus != "matched" {
		t.Fatalf("running recovery cannot change verified money: %s %s %s %v", jobStatus, callStatus, reconciliationStatus, err)
	}
	update(`UPDATE generation_jobs SET capability='video_generation',status='submit_unknown',error_code='UPSTREAM_RESULT_UNTRACEABLE',
		updated_at=statement_timestamp()-interval '2 hours' WHERE id=$1`, lostResult)
	update(`UPDATE upstream_calls SET status='unknown' WHERE job_id=$1`, lostResult)
	update(`UPDATE generation_jobs SET updated_at=statement_timestamp(),reserved_points=2 WHERE id=$1`, queryable)
	update(`UPDATE upstream_calls SET upstream_request_id='known-task-bill' WHERE job_id=$1`, queryable)
	update(`UPDATE upstream_calls SET consume_raw=1 WHERE job_id=$1`, lostResult)
	update(`INSERT INTO usage_records (job_id) VALUES ($1)`, lostResult)
	billedText := insertUnknown("20 minutes")
	update(`UPDATE generation_jobs SET user_id=$1,capability='text' WHERE id=$2`, testUser, billedText)
	update(`UPDATE upstream_calls SET dispatch_activation_id=$2,upstream_request_id='billed-text',consume_raw=1,reconciliation_status='matched' WHERE job_id=$1`, billedText, testActivation)
	update(`INSERT INTO usage_records SELECT job_id,id,1,'upstream_log','matched',upstream_request_id FROM upstream_calls WHERE job_id=$1`, billedText)
	young := insertUnknown("59 minutes")
	observed := insertUnknown("2 hours")
	update(`UPDATE generation_jobs SET user_id=$1,status='running' WHERE id IN ($2,$3)`, testUser, young, observed)
	update(`UPDATE upstream_calls SET status='accepted',dispatch_activation_id=$2,upstream_task_id='task' WHERE job_id IN ($1,$3)`, young, testActivation, observed)
	update(`UPDATE upstream_calls SET observed_result='{}' WHERE job_id=$1`, observed)
	update(`INSERT INTO wallets (user_id,reserved_points) VALUES ($1,2)`, testUser)
	deadlines, err := r.expireTraceableDeliveries(ctx)
	if err != nil || len(deadlines) != 2 {
		t.Fatalf("expected both unfinished text jobs, including the billed one: %v %v", deadlines, err)
	}
	for _, step := range []struct{ id, status, call, task, request, code string }{
		{traceable, "failed", "unknown", "", "original-request", textStreamIncompleteCode},
		{lostResult, "failed", "unknown", "", "known-bill", deliveryDeadlineCode},
		{queryable, "running", "accepted", "known-task", "known-task-bill", ""},
		{young, "running", "accepted", "task", "", ""},
		{observed, "running", "accepted", "task", "", ""},
		{billedText, "failed", "unknown", "", "billed-text", textStreamIncompleteCode},
	} {
		if step.id != traceable && step.id != billedText {
			if code, err := r.finishMediaDeadline(ctx, pendingDispatch{JobID: step.id, UserID: testUser}, nil); err != nil || code != step.code {
				t.Fatalf("media deadline: got %q %v; want %+v", code, err, step)
			}
		}
		var status, call, task, request string
		var deadline bool
		if err := tx.QueryRow(ctx, `SELECT j.status,c.status,COALESCE(c.upstream_task_id,''),COALESCE(c.upstream_request_id,''),
			COALESCE(j.error_code=$2 AND j.completed_at IS NOT NULL,false) FROM generation_jobs j
			JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, step.id, step.code).Scan(&status, &call, &task, &request, &deadline); err != nil ||
			status != step.status || call != step.call || task != step.task || request != step.request || deadline != (step.status == "failed") {
			t.Fatalf("deadline: got %s %s %s %s %t; want %+v; err=%v", status, call, task, request, deadline, step, err)
		}
	}
	var evidence bool
	if err := tx.QueryRow(ctx, `SELECT j.due_points=3 AND c.consume_raw=1 AND c.reconciliation_status='matched' AND
		EXISTS (SELECT 1 FROM usage_records WHERE job_id=$1) AND (SELECT reserved_points=2 FROM generation_jobs WHERE id=$2)
		AND NOT EXISTS (SELECT 1 FROM wallet_ledger WHERE source_id=$2 AND entry_type='generation_release')
		FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, lostResult, queryable).Scan(&evidence); err != nil || !evidence {
		t.Fatalf("deadline changed traceable media hold or verified billing: %t %v", evidence, err)
	}
	if again, err := r.expireTraceableDeliveries(ctx); err != nil || len(again) != 0 {
		t.Fatalf("deadline not idempotent: %v %v", again, err)
	}
	var overdueCall string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, queryable).Scan(&overdueCall); err != nil {
		t.Fatal(err)
	}
	late, err := r.encodeObservation(ctx, &observedGeneration{Reference: "aicost-video:known-task"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.recordObservation(ctx, dispatchRecord{JobID: queryable, CallID: overdueCall}, late); err != nil {
		t.Fatal(err)
	}
	var delivered bool
	if err := tx.QueryRow(ctx, `SELECT status='running' AND result_reference='aicost-video:known-task' AND result_expires_at IS NOT NULL
		FROM generation_jobs WHERE id=$1`, queryable).Scan(&delivered); err != nil || !delivered {
		t.Fatalf("overdue traceable video did not record completion: %t %v", delivered, err)
	}
	for _, tc := range []struct {
		capability, age, status, code, task, want string
		bill                                      bool
	}{
		{"image_generation", "14 minutes", "submit_unknown", "", "", "", false},
		{"image_generation", "16 minutes", "submit_unknown", "", "", "", false},
		{"image_generation", "31 minutes", "submit_unknown", "", "", mediaSubmitNoChargeCode, false},
		{"image_edit", "31 minutes", "submit_unknown", "", "", mediaSubmitNoChargeCode, false},
		{"video_generation", "16 minutes", "submit_unknown", "", "recovered-task", "", false},
		{"image_generation", "2 hours", "submit_unknown", "UPSTREAM_RESPONSE_INCOMPLETE", "known-image", "", false},
		{"image_edit", "2 hours", "submit_unknown", "UPSTREAM_RESPONSE_INCOMPLETE", "known-edit", "", false},
		{"video_generation", "61 minutes", "failed", deliveryDeadlineCode, "", mediaDeliveryNoChargeCode, false},
		{"video_generation", "31 minutes", "submit_unknown", "", "", mediaDeliveryCostAbsorbedCode, true},
		{"video_generation", "61 minutes", "failed", deliveryDeadlineCode, "", mediaDeliveryCostAbsorbedCode, true},
	} {
		id := insertUnknown(tc.age)
		update(`UPDATE generation_jobs SET user_id=$1,capability=$3,status=$4,error_code=NULLIF($5,''),
			completed_at=CASE WHEN $4='failed' THEN now() END,updated_at=statement_timestamp()-$6::interval WHERE id=$2`,
			testUser, id, tc.capability, tc.status, tc.code, tc.age)
		update(`UPDATE upstream_calls SET dispatch_activation_id=$2,upstream_request_id='original',upstream_task_id=NULLIF($3,'') WHERE job_id=$1`, id, testActivation, tc.task)
		releasesHold := tc.want == mediaSubmitNoChargeCode || tc.want == mediaDeliveryNoChargeCode || tc.want == mediaDeliveryCostAbsorbedCode
		if releasesHold || tc.bill {
			update(`UPDATE generation_jobs SET reserved_points=1.155 WHERE id=$1`, id)
			update(`UPDATE wallets SET reserved_points=1.155 WHERE user_id=$1`, testUser)
		}
		var bill *PostpayEvidence
		if tc.bill {
			bill = &PostpayEvidence{Source: "upstream_log", UpstreamEventID: "original", ConsumeRaw: "1", RefundRaw: "0"}
		}
		item := pendingDispatch{JobID: id, UserID: testUser}
		due, err := r.pendingMediaDeadlines(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, candidate := range due {
			found = found || candidate == item
		}
		if found != (tc.want != "") {
			t.Fatalf("media deadline scan: %+v: eligible=%t", tc, found)
		}
		if code, err := r.finishMediaDeadline(ctx, item, bill); err != nil || code != tc.want {
			t.Fatalf("media deadline: %+v: %q, %v", tc, code, err)
		}
		if tc.task != "" {
			var callID string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, id).Scan(&callID); err != nil {
				t.Fatal(err)
			}
			d := dispatchRecord{JobID: id, CallID: callID, TaskID: tc.task}
			if changed, err := r.confirmRunningMedia(ctx, d); err != nil || !changed {
				t.Fatalf("verified media should resume running: %+v: %t, %v", tc, changed, err)
			}
			if failed, err := r.markDispatchFailed(ctx, d, "upstream_cancelled"); err != nil || !failed {
				t.Fatalf("provider terminal status should still fail media: %+v: %t, %v", tc, failed, err)
			}
		}
		if releasesHold {
			if code, err := r.finishMediaDeadline(ctx, item, bill); err != nil || code != "" {
				t.Fatalf("media deadline replay: %+v: %q, %v", tc, code, err)
			}
		}
		if tc.bill {
			var audited bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM unconfirmed_submission_checks a JOIN upstream_calls c ON c.id=a.call_id
				WHERE c.job_id=$1 AND a.consume_amount=1 AND a.refund_amount=0)`, id).Scan(&audited); err != nil || !audited {
				t.Fatalf("provider cost evidence lost for %+v: %t, %v", tc, audited, err)
			}
		}
		if releasesHold || tc.bill {
			var correct bool
			if err := tx.QueryRow(ctx, `SELECT j.charged_points=0 AND
				j.reserved_points=0 AND w.reserved_points=0
				AND (SELECT count(*) FROM wallet_ledger WHERE source_id=j.id AND entry_type='generation_release' AND delta_available=1.155 AND delta_reserved=-1.155)=1
				AND NOT EXISTS (SELECT 1 FROM wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')
				FROM generation_jobs j JOIN wallets w ON w.user_id=j.user_id WHERE j.id=$1`, id).Scan(&correct); err != nil || !correct {
				t.Fatalf("wrong hold disposition for %+v: %t, %v", tc, correct, err)
			}
		}
		if tc.status == "failed" {
			var callID string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, id).Scan(&callID); err != nil {
				t.Fatal(err)
			}
			late := PostpayEvidence{Source: "upstream_log", UpstreamEventID: "original", ConsumeRaw: "1.05", RefundRaw: "0"}
			if ok, err := r.auditLateMediaBill(ctx, unconfirmedLedgerCall{id, testUser, callID, "original"}, late); err != nil || !ok {
				t.Fatalf("late cost audit: %t, %v", ok, err)
			}
			var audited bool
			if err := tx.QueryRow(ctx, `SELECT j.reserved_points=0 AND j.charged_points=0 AND a.consume_amount=1.05
				AND (SELECT count(*) FROM wallet_ledger WHERE source_id=j.id AND entry_type='generation_release' AND delta_available=1.155)=1
				AND NOT EXISTS (SELECT 1 FROM wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')
				FROM generation_jobs j JOIN unconfirmed_submission_checks a ON a.call_id=$2 WHERE j.id=$1`, id, callID).Scan(&audited); err != nil || !audited {
				t.Fatalf("released legacy hold or late audit missing: %t, %v", audited, err)
			}
		}
	}

	for _, complete := range []bool{true, false} {
		stream := insertUnknown("0 seconds")
		update(`UPDATE generation_jobs SET status='submitting',capability='text' WHERE id=$1`, stream)
		update(`UPDATE upstream_calls SET status='submitting' WHERE job_id=$1`, stream)
		d := dispatchRecord{JobID: stream, Status: "running"}
		if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, stream).Scan(&d.CallID); err != nil {
			t.Fatal(err)
		}
		if err := r.recordRequestID(ctx, d, "stream-request"); err != nil {
			t.Fatal(err)
		}
		assertStage := func(job, call string, evidence bool) {
			t.Helper()
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT j.status=$2 AND c.status=$3 AND j.upstream_request_id='stream-request'
			 AND c.upstream_request_id=j.upstream_request_id AND (c.observed_result IS NOT NULL)=$4
			 AND (j.task_completed_at IS NOT NULL)=$4 AND j.due_points IS NULL
			 FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, stream, job, call, evidence).Scan(&ok); err != nil || !ok {
				t.Fatalf("expected job=%s call=%s evidence=%t: %v", job, call, evidence, err)
			}
		}
		assertStage("submitting", "submitting", false)
		if err := r.recordDispatch(ctx, d, "running", nil); err != nil {
			t.Fatal(err)
		}
		assertStage("running", "running", false)
		if complete {
			if err := r.recordDispatch(ctx, d, "accepted", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			assertStage("running", "accepted", true)
		} else {
			d.Status = "submit_unknown"
			if err := r.recordDispatch(ctx, d, "unknown", nil); err != nil {
				t.Fatal(err)
			}
			assertStage("submit_unknown", "unknown", false)
		}
	}

	image := insertUnknown("0 seconds")
	update(`UPDATE generation_jobs SET user_id=$1,status='submitting',capability='image_generation',model_billing_snapshot='{}' WHERE id=$2`, testUser, image)
	var imageCall string
	update(`UPDATE upstream_calls SET status='submitting' WHERE job_id=$1`, image)
	if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, image).Scan(&imageCall); err != nil {
		t.Fatal(err)
	}
	const reference = "https://results.example.test/result.png"
	raw, err := r.encodeObservation(ctx, &observedGeneration{Reference: reference})
	if err != nil {
		t.Fatal(err)
	}
	imageDispatch := dispatchRecord{JobID: image, CallID: imageCall, Status: "running", RequestID: "image-request"}
	imageDispatch.TaskID = "image-task"
	if err := r.recordDispatch(ctx, imageDispatch, "accepted", nil); err != nil {
		t.Fatal(err)
	}
	var completed bool
	if err := tx.QueryRow(ctx, `SELECT task_completed_at IS NOT NULL FROM generation_jobs WHERE id=$1`, image).Scan(&completed); err != nil || completed {
		t.Fatalf("async acknowledgement alone cannot complete the task: %v %v", completed, err)
	}
	if err := r.recordObservation(ctx, imageDispatch, raw); err != nil {
		t.Fatal(err)
	}
	var downloaded, awaitingBill bool
	if err := tx.QueryRow(ctx, `SELECT j.status,c.status,j.result_reference=c.observed_result->>'Reference' AND j.result_expires_at > now(),
		j.billing_pending_since IS NOT NULL AND j.task_completed_at IS NOT NULL AND j.due_points IS NULL AND c.inline_result IS NULL
		FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, image).Scan(&jobStatus, &callStatus, &downloaded, &awaitingBill); err != nil ||
		jobStatus != "running" || callStatus != "accepted" || !downloaded || !awaitingBill {
		t.Fatalf("ack + result + billing timestamp must be stored together: %s %s %t %t %v", jobStatus, callStatus, downloaded, awaitingBill, err)
	}
	assertDownload := func(want bool) {
		t.Helper()
		got, err := r.readDispatch(ctx, testUser, testKey, image, true)
		if err != nil || got.Downloadable != want {
			t.Fatalf("downloadable=%t, want %t: %v", got.Downloadable, want, err)
		}
	}
	assertDownload(true)
	update(`UPDATE generation_jobs SET status='settlement_pending' WHERE id=$1`, image)
	assertDownload(true)
	update(`UPDATE generation_jobs SET status='succeeded' WHERE id=$1`, image)
	assertDownload(true)
	update(`UPDATE generation_jobs SET status='failed' WHERE id=$1`, image)
	assertDownload(false)

	unsent := insertUnknown("0 seconds")
	update(`UPDATE generation_jobs SET user_id=$1,status='submitting',reserved_points=2 WHERE id=$2`, testUser, unsent)
	update(`UPDATE upstream_calls SET status='submitting',upstream_request_id='contradicts-pre-send' WHERE job_id=$1`, unsent)
	update(`UPDATE wallets SET available_points=4,reserved_points=2 WHERE user_id=$1`, testUser)
	var unsentCall string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, unsent).Scan(&unsentCall); err != nil {
		t.Fatal(err)
	}
	d := dispatchRecord{JobID: unsent, CallID: unsentCall}
	if err := r.failUnsentDispatch(ctx, d); !errors.Is(err, ErrTransition) {
		t.Fatalf("persisted request ID must override the provisional local classification: %v", err)
	}
	update(`UPDATE upstream_calls SET upstream_request_id=NULL WHERE job_id=$1`, unsent)
	if err := r.failUnsentDispatch(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := r.failUnsentDispatch(ctx, d); !errors.Is(err, ErrTransition) {
		t.Fatalf("failure not idempotent: %v", err)
	}
	var released bool
	if err := tx.QueryRow(ctx, `SELECT j.status='failed' AND j.error_code='UPSTREAM_NOT_SENT' AND j.reserved_points=0
		AND c.status='failed' AND c.reconciliation_status='not_required' AND w.available_points=6 AND w.reserved_points=0
		AND (SELECT COUNT(*) FROM wallet_ledger WHERE source_id=j.id AND entry_type='generation_release')=1
		FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id JOIN wallets w ON w.user_id=j.user_id WHERE j.id=$1`, unsent).Scan(&released); err != nil || !released {
		t.Fatalf("definite failure did not release exactly once: %t %v", released, err)
	}
	update(`UPDATE generation_jobs SET status='expired' WHERE id=$1`, image)
	assertDownload(false)
	update(`UPDATE generation_jobs SET status='running',result_expires_at=now()-interval '1 second' WHERE id=$1`, image)
	assertDownload(false)
	update(`UPDATE generation_jobs SET result_expires_at=now()+interval '1 day',result_reference='unverified' WHERE id=$1`, image)
	assertDownload(false)

	for _, tc := range []struct {
		request, task, reconciliation string
	}{
		{"", "", "not_required"},
		{"original-request", "", "pending"},
		{"", "original-task", "pending"},
	} {
		id := insertUnknown("0 seconds")
		update(`UPDATE generation_jobs SET user_id=$1,status='running',capability='video_generation',
			upstream_request_id=NULLIF($3,''),upstream_task_id=NULLIF($4,'') WHERE id=$2`, testUser, id, tc.request, tc.task)
		update(`UPDATE upstream_calls SET status='accepted',upstream_request_id=NULLIF($2,''),upstream_task_id=NULLIF($3,'') WHERE job_id=$1`,
			id, tc.request, tc.task)
		var callID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_calls WHERE job_id=$1`, id).Scan(&callID); err != nil {
			t.Fatal(err)
		}
		changed, err := r.markDispatchFailure(ctx, dispatchRecord{JobID: id, CallID: callID}, "upstream_rejected", true)
		if err != nil || !changed {
			t.Fatalf("explicit failure %+v: %t %v", tc, changed, err)
		}
		var status, reconciliation string
		if err := tx.QueryRow(ctx, `SELECT j.status,c.reconciliation_status FROM generation_jobs j
			JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, id).Scan(&status, &reconciliation); err != nil ||
			status != "failed" || reconciliation != tc.reconciliation {
			t.Fatalf("explicit failure %+v: %s %s %v", tc, status, reconciliation, err)
		}
	}
	for _, status := range []string{"submitting", "submit_unknown"} {
		id := insertUnknown("0 seconds")
		update(`UPDATE generation_jobs SET user_id=$1,status=$3,capability='image_generation' WHERE id=$2`, testUser, id, status)
		update(`UPDATE upstream_calls SET status=CASE WHEN $2='submitting' THEN 'submitting' ELSE 'unknown' END,
			dispatch_activation_id=$3 WHERE job_id=$1`, id, status, testActivation)
		code, err := r.finishMediaDeadline(ctx, pendingDispatch{JobID: id, UserID: testUser}, nil)
		if err != nil || (status == "submitting" && code != "") || (status == "submit_unknown" && code != mediaSubmitNoChargeCode) {
			t.Fatalf("untracked media %s: %q %v", status, code, err)
		}
	}
	for _, tc := range []struct {
		status, age string
		seconds     int
	}{
		{"failed", "30 seconds", 5},
		{"failed", "2 minutes", 15},
		{"failed", "11 minutes", 60},
		{"running", "11 minutes", 5},
	} {
		var seconds int
		err := tx.QueryRow(ctx, `SELECT extract(epoch FROM `+xiaoxiaoStatementRetryIntervalSQL+`)::int
			FROM (SELECT $1::text AS status,statement_timestamp()-$2::interval AS completed_at) j`,
			tc.status, tc.age).Scan(&seconds)
		if err != nil || seconds != tc.seconds {
			t.Fatalf("billing backoff %+v: %d %v", tc, seconds, err)
		}
	}
}
