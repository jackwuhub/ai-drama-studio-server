package opsstats

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNormalizeDays(t *testing.T) {
	for input, want := range map[int]int{-1: 7, 0: 7, 1: 1, 30: 30, 90: 90, 91: 90} {
		if got := normalizeDays(input); got != want {
			t.Errorf("normalizeDays(%d) = %d, want %d", input, got, want)
		}
	}
}

func TestFinanceResponseKeepsOnlyUsedTotalsAndDailyFields(t *testing.T) {
	raw, err := json.Marshal(Report{Trend: []Day{{}}})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Finance map[string]json.RawMessage
		Trend   []map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Finance) != 3 || out.Finance["net_points"] == nil || out.Finance["matched_upstream_usd"] == nil || out.Finance["verified_difference_usd"] == nil {
		t.Fatalf("unexpected totals: %s", raw)
	}
	for _, key := range []string{"matched_jobs", "unknown_jobs", "matched_net_points", "unknown_net_points"} {
		if _, exists := out.Trend[0][key]; exists {
			t.Fatalf("unused field %s in daily report", key)
		}
	}
	for _, key := range []string{"matched_points_usd", "coverage_ratio"} {
		if _, exists := out.Trend[0][key]; !exists {
			t.Fatalf("missing daily chart field %s", key)
		}
	}
}

func TestUnknownValuesEncodeAsNull(t *testing.T) {
	data, err := json.Marshal(Report{Trend: []Day{{}}, Models: []Model{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"generated_at", "queue"} {
		if value, ok := m[key]; !ok || value != nil {
			t.Errorf("%s: want explicit null, got %v (present=%v)", key, value, ok)
		}
	}
	finance := m["finance"].(map[string]any)
	for _, fields := range []struct {
		values map[string]any
		keys   []string
	}{
		{finance, []string{"matched_upstream_usd", "verified_difference_usd"}},
		{m["trend"].([]any)[0].(map[string]any), []string{"matched_points_usd", "coverage_ratio"}},
	} {
		for _, key := range fields.keys {
			if value, ok := fields.values[key]; !ok || value != nil {
				t.Errorf("%s: want explicit null, got %v (present=%v)", key, value, ok)
			}
		}
	}
}

func TestRefreshUsesFrozenConversionForCurrentAndLegacyJobs(t *testing.T) {
	for _, required := range []string{
		`LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id`,
		`CASE WHEN p.id IS NOT NULL THEN p.upstream_reference #>> '{aicost_billing,points_per_usd}'`,
		`ELSE to_jsonb(j) #>> '{model_billing_snapshot,upstream_reference,aicost_billing,points_per_usd}'`,
		`WHEN billing.rate ~ '^[0-9]{1,30}(\.[0-9]{1,30})?$'`,
	} {
		if !strings.Contains(refreshSQL, required) {
			t.Errorf("refresh SQL missing %q", required)
		}
	}
}

type rollbackDB struct{ pgx.Tx }

func (db rollbackDB) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	return db.Begin(ctx)
}

// Use a dedicated empty local integration database. All migration and fixture
// transactions are savepoints inside a rollback-only outer transaction.
func TestPostgresReport(t *testing.T) {
	url := os.Getenv("OPS_STATS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("OPS_STATS_TEST_DATABASE_URL not set")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	defer tx.Rollback(context.Background()) //nolint:errcheck
	var empty bool
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public')`).Scan(&empty); err != nil || !empty {
		t.Fatalf("operations test requires an empty public schema (err=%v)", err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	execFile := func(path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`SET LOCAL TIME ZONE 'America/New_York'`)
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrations missing: %v", err)
	}
	for _, file := range files {
		if filepath.Base(file) == "000028_ops_stats_charts.sql" {
			// A v27 projection does not contain the new chart metrics; the
			// upgrade must not advertise its generated_at as valid chart data.
			exec(`INSERT INTO public.ops_stats_refresh (generated_at) VALUES (transaction_timestamp())`)
		}
		execFile(file)
	}
	s := &Service{db: rollbackDB{tx}}
	read := func() Report {
		t.Helper()
		report, err := s.Read(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if blank := read(); blank.GeneratedAt != nil || len(blank.Trend) != 0 || blank.Finance.VerifiedDifferenceUSD != nil ||
		blank.ModelRankings.Calls == nil || blank.ModelRankings.Failed == nil || blank.ModelRankings.NetPoints == nil {
		t.Fatalf("report before collection: %+v", blank)
	}
	if queue, err := s.ReadQueue(ctx); err != nil || queue.FlowFailed != 0 {
		t.Fatalf("empty failure snapshot: %+v, %v", queue, err)
	}
	execFile("testdata/seed.sql")
	// Keep cutoff just after the test transaction's start even if it began on
	// an exact midnight, without relying on client/DB clock synchronization.
	var stamp time.Time
	if err := tx.QueryRow(ctx, `SELECT transaction_timestamp()+interval '1 microsecond'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		t.Helper()
		if err := s.refresh(ctx, &stamp); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	first := read()
	if first.GeneratedAt == nil || !first.GeneratedAt.Equal(stamp) || len(first.Trend) != 2 || first.Trend[0].Jobs != 4 || first.Trend[0].Calls != 1 || first.Trend[0].Failed != 1 || first.Trend[1].Calls != 3 || first.Trend[1].SettlementPending != 1 {
		t.Fatalf("unexpected Beijing buckets: generated=%v trend=%+v", first.GeneratedAt, first.Trend)
	}
	const offering = "00000000-0000-0000-0000-000000000003"
	if len(first.Models) != 1 || first.Models[0].Calls != 4 || first.Models[0].ModelName != "Test Model" || first.Models[0].OfferingID != offering {
		t.Fatalf("upstream calls ranking: %+v", first.Models)
	}
	if first.Trend[0].ActiveUsers != 1 || first.Trend[1].ActiveUsers != 1 || first.Trend[1].CallsByType["text"] != 3 ||
		first.Trend[0].ChargedPoints != "18.000000" || first.Trend[0].RefundedPoints != "0.000000" ||
		deref(first.Trend[0].MatchedPointsUSD) != "10.000000000000" || first.Trend[1].MatchedPointsUSD != nil ||
		first.Trend[0].CoverageRatio == nil || *first.Trend[0].CoverageRatio != 1.0/3.0 ||
		first.Trend[1].CoverageRatio == nil || *first.Trend[1].CoverageRatio != 0 {
		t.Fatalf("chart cohorts: %+v", first.Trend)
	}
	f := first.Finance
	if f.NetPoints != "18.000000" || deref(f.MatchedUpstreamUSD) != "2.500000000000" || deref(f.VerifiedDifferenceUSD) != "7.500000000000" {
		t.Fatalf("partial match finance: %+v", f)
	}
	q := first.Queue
	if q == nil || q.Queued != 1 || q.SubmitUnknownStale != 1 || q.SettlementPendingStale != 1 || q.OldestSettlementPendingAt == nil || q.OldestSubmitUnknownAt == nil || q.BillingPending != 1 {
		t.Fatalf("live queue including old job outside reporting dates: %+v", q)
	}
	if q.FlowRunning != 2 || q.FlowSubmitUnknown != 1 {
		t.Fatalf("flow must include active jobs regardless of age: %+v", q)
	}
	if q.FlowFailed != 0 {
		t.Fatalf("failure snapshot should exclude jobs without a recent completion: %+v", q)
	}
	// A result waiting for the upstream bill is not a verified pending debit.
	// Retry/progress updates must not restart the persisted billing clock.
	exec(`UPDATE public.upstream_calls SET observed_result='{}' WHERE job_id='00000000-0000-0000-0000-000000000013';
         UPDATE public.generation_jobs SET status='running',due_points=NULL,updated_at=statement_timestamp() WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingEvidence != 1 || state.BillingAwaitingBill != 0 || state.BillingPending != 0 {
		t.Fatalf("result without usable bill counted as due: %+v, %v", state, err)
	}
	exec(`UPDATE public.upstream_calls SET upstream_request_id='stats-waiting-bill',reconciliation_status='mismatch' WHERE job_id='00000000-0000-0000-0000-000000000013';
         UPDATE public.generation_jobs SET billing_pending_since=statement_timestamp()-interval '31 minutes' WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingBill != 1 || state.BillingAwaitingBillStale != 1 || state.BillingMismatch != 1 || state.SettlementPendingStale != 0 {
		t.Fatalf("overdue upstream bill and mismatch must be visible separately from pending debit: %+v, %v", state, err)
	}
	exec(`UPDATE public.generation_jobs SET billing_pending_since=statement_timestamp()-interval '1 minute' WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingBill != 1 || state.BillingAwaitingBillStale != 0 || state.BillingMismatch != 1 {
		t.Fatalf("a fresh wait is not overdue even if the bill mismatches: %+v, %v", state, err)
	}
	exec(`UPDATE public.upstream_calls SET upstream_request_id=NULL,reconciliation_status='matched' WHERE job_id='00000000-0000-0000-0000-000000000013'`)
	exec(`UPDATE public.generation_jobs SET status='settlement_pending',due_points=2 WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingBill != 0 || state.BillingPending != 1 || state.SettlementPendingStale != 0 || state.BillingAwaitingBillStale != 0 || state.BillingMismatch != 0 {
		t.Fatalf("verified due should start its own timer: %+v, %v", state, err)
	}
	execFile("testdata/late.sql")
	if interim := read(); deref(interim.Finance.MatchedUpstreamUSD) != "2.500000000000" || interim.Queue == nil || interim.Queue.SettlementPending != 0 {
		t.Fatalf("live queue should change before materialized history: %+v", interim)
	}
	refresh()
	second := read()
	f = second.Finance
	if second.Trend[0].NetPoints != "14.000000" || second.Trend[0].RefundedPoints != "4.000000" ||
		second.Trend[1].NetPoints != "4.000000" || f.NetPoints != "18.000000" ||
		deref(f.MatchedUpstreamUSD) != "7.500000000000" || deref(f.VerifiedDifferenceUSD) != "10.500000000000" {
		t.Fatalf("late settlement/refund did not revise original cohorts: %+v, %+v", second.Trend, f)
	}
	refresh()
	// Materialized history must be idempotent; the independent live queue
	// includes a fresh server-side sampling time on every read.
	again, stable := read(), second
	again.Queue, stable.Queue = nil, nil
	if !reflect.DeepEqual(stable, again) {
		t.Fatalf("recomputation is not idempotent: %+v != %+v", second, again)
	}
	// A successful batch from before midnight cannot establish today's zeroes.
	exec(`UPDATE public.ops_stats_refresh SET generated_at=date_trunc('day',now(),'Asia/Shanghai')-interval '1 second'`)
	if stale := read(); len(stale.Trend) != 1 || stale.Trend[0].Date != second.Trend[0].Date {
		t.Fatalf("stale report displayed uncovered day: %+v", stale.Trend)
	}
	execFile("testdata/rankings.sql")
	refresh()
	charts := read()
	previousDay, today := charts.Trend[0], charts.Trend[1]
	if previousDay.ActiveUsers != 1 || today.ActiveUsers != 2 || previousDay.Calls != 43 ||
		previousDay.CallsByType["text"] != 1 || previousDay.CallsByType["image_generation"] != 42 || len(previousDay.CallsByType) != 2 {
		t.Fatalf("daily exact deduplication across model/half-hour and mixed call types: %+v", charts.Trend)
	}
	callsBefore := charts.ModelRankings.Calls
	if !reflect.DeepEqual(callsBefore, charts.Models) || len(callsBefore) != 20 || callsBefore[0].OfferingID != offering {
		t.Fatalf("calls Top 20 across all buckets: %+v", callsBefore)
	}
	for i, m := range callsBefore[1:] {
		if m.Jobs != 2 || (i > 0 && m.OfferingID <= callsBefore[i].OfferingID) {
			t.Fatalf("tied calls must stay distinct and sort by UUID: %+v", callsBefore)
		}
	}
	failed, points := charts.ModelRankings.Failed, charts.ModelRankings.NetPoints
	if len(failed) != 2 || failed[0].OfferingID == offering || failed[0].Failed != 2 || failed[0].Jobs != 2 ||
		failed[0].Calls != 0 || failed[0].Succeeded != 0 || len(points) != 20 || points[0].OfferingID != failed[0].OfferingID ||
		points[0].NetPoints != "50.000000" || points[1].OfferingID != offering || points[1].NetPoints != "18.000000" {
		t.Fatalf("independent rankings cannot be cut from calls Top 20: failed=%+v points=%+v", failed, points)
	}
	// Queue does not depend on the history tables being present.
	exec(`DROP TABLE public.ops_stats_model_half_hour`)
	exec(`UPDATE public.generation_jobs SET charged_points=1 WHERE idempotency_key='14';
        INSERT INTO public.wallet_ledger (id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
        VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000014',-1,0,0,0)`)
	// Leave one legacy failure unclassified. Include direct closure from
	// submitting and two failures with the same code but different sources.
	exec(`UPDATE public.generation_jobs SET status=CASE idempotency_key
           WHEN 'chart-22-1' THEN 'queued' WHEN 'chart-22-2' THEN 'submit_unknown' ELSE status END
         WHERE idempotency_key IN ('chart-22-1','chart-22-2');
         UPDATE public.generation_jobs SET status='failed',error_code='DELIVERY_DEADLINE_EXCEEDED',completed_at=statement_timestamp()
         WHERE idempotency_key IN ('chart-22-1','chart-22-2');
         UPDATE public.generation_jobs SET status='expired',error_code='SUBMIT_TIMEOUT_UNCONFIRMED',completed_at=statement_timestamp()
         WHERE idempotency_key='chart-21-1';
         UPDATE public.generation_jobs SET completed_at=statement_timestamp() WHERE idempotency_key='16'`)
	if queue, err := s.ReadQueue(ctx); err != nil || queue.Queued != 1 || queue.FlowSubmitUnknown != 1 || queue.SubmitUnknown != 0 || queue.DeliveryReview < 1 || queue.SubmitTimeout24h != 1 {
		t.Fatalf("queue depends on missing history: %+v, %v", queue, err)
	} else if queue.FlowFailed != 4 || queue.FlowFailedFromSubmitting != 1 || queue.FlowFailedFromRunning != 1 || queue.FlowFailedFromUnknown != 1 {
		t.Fatalf("failure snapshot should count each actual entry branch and keep unknown sources only in the total: %+v", queue)
	}
	exec(`UPDATE public.generation_jobs SET completed_at=statement_timestamp()-interval '6 seconds', updated_at=statement_timestamp()
         WHERE idempotency_key IN ('16','chart-21-1','chart-22-1')`)
	if queue, err := s.ReadQueue(ctx); err != nil || queue.FlowFailed != 1 || queue.FlowFailedFromSubmitting != 0 || queue.FlowFailedFromRunning != 0 || queue.FlowFailedFromUnknown != 1 {
		t.Fatalf("only the recent review failure should still light its branch: %+v, %v", queue, err)
	}
	exec(`UPDATE public.generation_jobs SET completed_at=statement_timestamp()-interval '6 seconds', updated_at=statement_timestamp()
         WHERE idempotency_key='chart-22-2'`)
	if queue, err := s.ReadQueue(ctx); err != nil || queue.FlowFailed != 0 || queue.FlowFailedFromSubmitting != 0 || queue.FlowFailedFromRunning != 0 || queue.FlowFailedFromUnknown != 0 || queue.SubmitTimeout24h != 1 {
		t.Fatalf("failed jobs outside the five-second window should not light the flow: %+v, %v", queue, err)
	}
	exec(`INSERT INTO public.api_keys (id,user_id,alias,key_prefix,secret_hash) VALUES
		('00000000-0000-0000-0000-000000000333','00000000-0000-0000-0000-000000000001','queue fixture','queue',decode('3344','hex'));
		INSERT INTO public.async_text_queue(user_id,api_key_id,offering_id,item_key,request_fingerprint,protocol,quota_scope,acceptance_snapshot,
		payload_envelope,queued_at,queue_expires_at,idempotency_until,status,claim_token,claim_until,failure_code,failed_at)
		SELECT '00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000333',
		'00000000-0000-0000-0000-000000000003',name,repeat('a',64),'openai','fixture','{"fixture":true}',
		CASE WHEN status<>'failed' THEN decode('01','hex') END,
		statement_timestamp()-age,statement_timestamp()+interval '1 hour',statement_timestamp()+interval '2 hours',status,
		CASE WHEN status='claimed' THEN gen_random_uuid() END,CASE WHEN status='claimed' THEN statement_timestamp()+interval '1 minute' END,
		CASE WHEN status='failed' THEN 'ASYNC_QUEUE_TIMEOUT' END,statement_timestamp()-failed_ago
		FROM (VALUES ('first','pending',interval '3 minutes',NULL::interval),('second','claimed',interval '2 minutes',NULL::interval),
		('fresh','failed',interval '1 hour',interval '1 second'),('old','failed',interval '1 hour',interval '6 seconds')) q(name,status,age,failed_ago);`)
	platform, err := s.ReadQueue(ctx)
	if err != nil || platform.PlatformQueued == nil || *platform.PlatformQueued != 2 || platform.Queued != 1 || platform.FlowFailedFromPlatformQueued == nil ||
		*platform.FlowFailedFromPlatformQueued != 1 || platform.FlowFailed != 1 || platform.OldestPlatformQueuedAt == nil || platform.PlatformQueueSampledAt == nil ||
		platform.PlatformQueueSampledAt.Sub(*platform.OldestPlatformQueuedAt) < 3*time.Minute {
		t.Fatalf("platform queue uses independent current counts and recent failure timestamps: %+v %v", platform, err)
	}
	exec(`ALTER TABLE public.async_text_queue RENAME TO async_text_queue_old_schema_fixture`)
	platform, err = s.ReadQueue(ctx)
	if err != nil || platform.PlatformQueued != nil || platform.FlowFailedFromPlatformQueued != nil || platform.PlatformQueueSampledAt != nil || platform.Queued != 1 {
		t.Fatalf("old schema must still expose legacy live counters without reporting platform zero: %+v %v", platform, err)
	}
	exec(`ALTER TABLE public.async_text_queue_old_schema_fixture RENAME TO async_text_queue`)
	exec(`UPDATE public.async_text_queue SET failed_at=statement_timestamp()-interval '6 seconds' WHERE status='failed'`)
	// A verified positive bill is delivery evidence only for synchronous text;
	// it does not need to have posted locally, and it can supersede a deadline.
	exec(`UPDATE public.generation_jobs SET status='submit_unknown' WHERE idempotency_key='chart-22-1';
         INSERT INTO public.upstream_calls (id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,
            upstream_request_id,consume_raw,refund_raw,reconciliation_status)
         SELECT gen_random_uuid(),id,1,'test','test','unknown',request_fingerprint,idempotency_key,1,0,'matched'
         FROM public.generation_jobs WHERE idempotency_key IN ('14','chart-22-1');
         INSERT INTO public.usage_records (id,job_id,upstream_call_id,sequence_no,source,upstream_event_id,usage_dimensions,reconciliation_status,occurred_at)
         SELECT gen_random_uuid(),job_id,id,1,'upstream_log',upstream_request_id,'{}','matched',statement_timestamp()
         FROM public.upstream_calls WHERE upstream_request_id IN ('14','chart-22-1')`)
	assertUnknown := func(want int64) {
		t.Helper()
		if queue, err := s.ReadQueue(ctx); err != nil || queue.FlowSubmitUnknown != want {
			t.Fatalf("unexpected submission-review count (want %d): %+v, %v", want, queue, err)
		}
	}
	assertUnknown(1) // Media still needs its result.
	exec(`UPDATE public.upstream_calls SET refund_raw=consume_raw WHERE upstream_request_id='14'`)
	assertUnknown(2) // A fully refunded bill does not establish delivery.
	exec(`UPDATE public.upstream_calls SET refund_raw=0,upstream_task_id='async' WHERE upstream_request_id='14'`)
	assertUnknown(2) // A text request with an asynchronous task still needs a result.
	exec(`UPDATE public.upstream_calls SET upstream_task_id=NULL WHERE upstream_request_id='14';
         UPDATE public.generation_jobs SET status='failed',error_code='DELIVERY_DEADLINE_EXCEEDED',completed_at=statement_timestamp() WHERE idempotency_key='14'`)
	if queue, err := s.ReadQueue(ctx); err != nil || queue.FlowFailed != 0 {
		t.Fatalf("a billed synchronous text stream should not remain a delivery failure: %+v, %v", queue, err)
	}

	var retired bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.generation_flow_events') IS NULL`).Scan(&retired); err != nil || !retired {
		t.Fatalf("flow event table was not retired: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM information_schema.columns
	  WHERE table_schema='public' AND table_name='generation_jobs' AND column_name='processing_entered_at')`).Scan(&retired); err != nil || !retired {
		t.Fatalf("processing transition stamp was not retired: %v", err)
	}
}

func deref(value *string) string {
	if value == nil {
		return "<null>"
	}
	return *value
}
