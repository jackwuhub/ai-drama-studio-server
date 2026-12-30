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

func TestQueueOmitsSettlementBreakdown(t *testing.T) {
	raw, err := json.Marshal(Queue{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"billing_awaiting_bill", "billing_awaiting_evidence", "flow_billing_ready", "billing_pending"} {
		if _, ok := fields[key]; ok {
			t.Errorf("unexpected settlement breakdown field %s", key)
		}
	}
	for _, key := range []string{"flow_settling", "billing_awaiting_bill_stale", "billing_mismatch"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing retained field %s", key)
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

func TestRefreshUsesNominalPointsForBothProviders(t *testing.T) {
	if !strings.Contains(refreshSQL, "CASE WHEN upstream.only_xiaoxiao OR upstream.only_aicost THEN 1::numeric END AS rate") || strings.Contains(refreshSQL, "points_per_usd") {
		t.Fatal("refresh must use nominal points without legacy exchange rates")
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
		// Each fixture read observes mutations in this transaction. Production
		// requests share a five-second cache, covered by the live queue tests.
		s.liveMu.Lock()
		s.liveAttempt = time.Time{}
		s.liveMu.Unlock()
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
	if q == nil || q.Queued != 1 || q.SubmitUnknownStale != 1 || q.SettlementPendingStale != 1 || q.OldestSettlementPendingAt == nil || q.OldestSubmitUnknownAt == nil {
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
	if state, err := s.ReadQueue(ctx); err != nil || state.FlowSettling < 1 {
		t.Fatalf("result without usable bill counted as due: %+v, %v", state, err)
	}
	exec(`UPDATE public.upstream_calls SET upstream_request_id='stats-waiting-bill',reconciliation_status='mismatch' WHERE job_id='00000000-0000-0000-0000-000000000013';
         UPDATE public.generation_jobs SET billing_pending_since=statement_timestamp()-interval '31 minutes' WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingBillStale != 1 || state.BillingMismatch != 1 || state.SettlementPendingStale != 0 {
		t.Fatalf("overdue upstream bill and mismatch must be visible separately from pending debit: %+v, %v", state, err)
	}
	exec(`UPDATE public.generation_jobs SET billing_pending_since=statement_timestamp()-interval '1 minute' WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.BillingAwaitingBillStale != 0 || state.BillingMismatch != 1 {
		t.Fatalf("a fresh wait is not overdue even if the bill mismatches: %+v, %v", state, err)
	}
	exec(`UPDATE public.upstream_calls SET upstream_request_id=NULL,reconciliation_status='matched' WHERE job_id='00000000-0000-0000-0000-000000000013'`)
	exec(`UPDATE public.generation_jobs SET status='settlement_pending',due_points=2 WHERE idempotency_key='13'`)
	if state, err := s.ReadQueue(ctx); err != nil || state.SettlementPendingStale != 0 || state.BillingAwaitingBillStale != 0 || state.BillingMismatch != 0 {
		t.Fatalf("verified due should start its own timer: %+v, %v", state, err)
	}
	execFile("testdata/late.sql")
	// A request within the cache window sees the previous sample even when
	// the underlying transaction has changed.
	s.liveMu.Lock()
	s.liveAttempt = time.Now()
	s.liveMu.Unlock()
	if cached := s.LiveQueueOnDemand(ctx); cached.Queue != first.Queue {
		t.Fatal("live queue was not reused inside the cache window")
	}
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
	// The production live channel has its own real generation records. Keep
	// response usage and video acceptance distinct from one another.
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope)
	      SELECT id,model,model,capability,'00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000002','channel:xiaoxiao'
	      FROM (VALUES ('10000000-0000-0000-0000-000000000001'::uuid,'glm-5.3-flash','text'),
	                   ('10000000-0000-0000-0000-000000000002'::uuid,'h3-video','video_generation')) scope(id,model,capability);
	      INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
	      SELECT p.id,o.id,1,unit,'{}','{"billing_mode":"response_usage"}','CNY',statement_timestamp(),'00000000-0000-0000-0000-000000000002'
	      FROM public.model_offerings o JOIN (VALUES ('11000000-0000-0000-0000-000000000001'::uuid,'text','token'),
	           ('11000000-0000-0000-0000-000000000002'::uuid,'video_generation','second')) p(id,capability,unit) ON p.capability=o.capability
	      WHERE o.channel_scope='channel:xiaoxiao';
	      INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,
	        validated_parameters,quoted_points,error_code,created_at,completed_at,updated_at)
	      SELECT gen_random_uuid(),'00000000-0000-0000-0000-000000000001',o.id,p.id,j.capability,j.status,j.name,repeat('b',64),'{}',0,j.err,
	          statement_timestamp()-interval '48 hours',statement_timestamp()-j.finished_ago,statement_timestamp()-coalesce(j.finished_ago,interval '48 hours')
	      FROM (VALUES ('xx-request','text','submitting',NULL::text,NULL::interval),('xx-result','text','running',NULL,NULL),
	                   ('xx-video','video_generation','running',NULL,NULL),('xx-expired','text','expired','SUBMIT_TIMEOUT_UNCONFIRMED',interval '1 second'),
	                   ('xx-deadline','text','failed','DELIVERY_DEADLINE_EXCEEDED',interval '2 days'),
	                   ('xx-past','text','succeeded',NULL,interval '3 days')) j(name,capability,status,err,finished_ago)
	      JOIN public.model_offerings o ON o.channel_scope='channel:xiaoxiao' AND o.capability=j.capability
	      JOIN public.price_versions p ON p.offering_id=o.id;
	      INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,upstream_task_id,status,request_fingerprint,observed_result)
	      SELECT gen_random_uuid(),j.id,1,'xiaoxiao','channel:xiaoxiao',o.upstream_model_id,
	        CASE WHEN j.idempotency_key='xx-video' THEN 'video-fixture-id' END,'running',j.request_fingerprint,
	        CASE WHEN j.idempotency_key='xx-result' THEN '{"input_tokens":3,"output_tokens":4}'::jsonb END
	      FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id
	      WHERE j.idempotency_key IN ('xx-video','xx-result');
	`)
	current, err := s.WithLiveChannel("channel:xiaoxiao").ReadQueue(ctx)
	if err != nil || current.FlowSubmitting != 1 || current.FlowRunning != 1 || current.FlowSettling != 2 ||
		current.FlowFailed != 1 || current.SubmitTimeout24h != 1 {
		t.Fatalf("current generation snapshot does not reflect request, result, video receipt and deadlines: %+v, %v", current, err)
	}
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
         UPDATE public.generation_jobs SET status='failed',error_code='DELIVERY_DEADLINE_EXCEEDED',completed_at=statement_timestamp() WHERE idempotency_key='14';
         UPDATE public.generation_jobs SET completed_at=statement_timestamp()-interval '6 seconds' WHERE idempotency_key='xx-expired'`)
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

	channel := s.WithLiveChannel("channel:xiaoxiao")
	before, err := channel.ReadQueue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,
	       request_fingerprint,validated_parameters,quoted_points,charged_points,created_at,updated_at,completed_at)
	     SELECT gen_random_uuid(),'00000000-0000-0000-0000-000000000001',o.id,p.id,'text',v.status,v.name,
	       repeat('c',64),'{}',0,0,now()-interval '3 days',now()-interval '2 days',now()-interval '2 days'
	     FROM public.model_offerings o JOIN public.price_versions p ON p.offering_id=o.id
	     CROSS JOIN (VALUES ('succeeded','xx-late-success'),('failed','xx-late-failure')) v(status,name)
	     WHERE o.id='10000000-0000-0000-0000-000000000001';
	     INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,
	       upstream_request_id,status,request_fingerprint,xiaoxiao_statement_quota_per_cny)
	     SELECT gen_random_uuid(),id,1,'xiaoxiao','channel:xiaoxiao','test',idempotency_key,
	       status,request_fingerprint,500000 FROM public.generation_jobs
	     WHERE idempotency_key IN ('xx-late-success','xx-late-failure')`)
	after, err := channel.ReadQueue(ctx)
	if err != nil || after.FlowSettling != before.FlowSettling+2 {
		t.Fatalf("old delivered and failed jobs must remain in the settlement backlog: before=%+v after=%+v err=%v", before, after, err)
	}
	exec(`UPDATE public.generation_jobs SET error_code='DELIVERY_TIMEOUT_SETTLEMENT_ABORTED' WHERE idempotency_key='xx-late-failure';
	      UPDATE public.generation_jobs SET due_points=2 WHERE idempotency_key='xx-late-success'`)
	after, err = channel.ReadQueue(ctx)
	if err != nil || after.FlowSettling != before.FlowSettling+1 {
		t.Fatalf("ended jobs must leave the backlog and verified dues must be pending: %+v, %v", after, err)
	}
	exec(`INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,
	       request_fingerprint,validated_parameters,quoted_points,charged_points,due_points,created_at,updated_at)
	     SELECT gen_random_uuid(),user_id,offering_id,price_version_id,capability,'succeeded','xx-late-due',
	       request_fingerprint,'{}',0,0,2,now()-interval '3 days',now()-interval '2 days'
	     FROM public.generation_jobs WHERE idempotency_key='xx-late-success'`)
	due, err := channel.ReadQueue(ctx)
	if err != nil || due.FlowSettling != after.FlowSettling+1 {
		t.Fatalf("a delivered job with a verified unposted amount must remain pending: %+v, %v", due, err)
	}
	exec(`INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,
	       request_fingerprint,validated_parameters,quoted_points,charged_points,error_code,created_at,updated_at)
	     SELECT gen_random_uuid(),user_id,offering_id,price_version_id,capability,'failed','xx-rejected',
	       request_fingerprint,'{}',0,0,'upstream_rejected',now()-interval '2 days',now()
	     FROM public.generation_jobs WHERE idempotency_key='xx-late-success';
	     INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,
	       status,request_fingerprint,xiaoxiao_statement_quota_per_cny)
	     SELECT gen_random_uuid(),id,1,'xiaoxiao','channel:xiaoxiao','test','failed',request_fingerprint,500000
	     FROM public.generation_jobs WHERE idempotency_key='xx-rejected'`)
	rejected, err := channel.ReadQueue(ctx)
	if err != nil || rejected.FlowSettling != due.FlowSettling {
		t.Fatalf("a rejected submission without a request or usage must not enter settlement: %+v, %v", rejected, err)
	}
	exec(`UPDATE public.upstream_calls SET upstream_request_id='xx-502-request',reconciliation_status='not_required'
	      WHERE job_id=(SELECT id FROM public.generation_jobs WHERE idempotency_key='xx-rejected');
	      UPDATE public.generation_jobs SET upstream_request_id='xx-502-request' WHERE idempotency_key='xx-rejected'`)
	closed, err := channel.ReadQueue(ctx)
	if err != nil || closed.FlowSettling != rejected.FlowSettling {
		t.Fatalf("a closed 502 must not reenter the settlement backlog: %+v, %v", closed, err)
	}

}

func TestPostgresXiaoxiaoFinance(t *testing.T) {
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
	execFile("testdata/seed.sql")
	execFile("testdata/late.sql")
	s := &Service{db: rollbackDB{tx}}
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
	read := func() Report {
		t.Helper()
		r, err := s.Read(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A statement-backed Xiaoxiao job has no AICost rate. It must contribute
	// only when every call has matching statement and usage evidence.
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,retired_at,created_by)
	      VALUES ('00000000-0000-0000-0000-000000000044','00000000-0000-0000-0000-000000000003',2,'request','{}','{}','CNY',now()-interval '1 second',now(),'00000000-0000-0000-0000-000000000002');
	      INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,
	        validated_parameters,quoted_points,charged_points,created_at,updated_at)
	      VALUES ('00000000-0000-0000-0000-000000000041','00000000-0000-0000-0000-000000000001',
	        '00000000-0000-0000-0000-000000000003','00000000-0000-0000-0000-000000000044','text','succeeded',
	        'stats-xiaoxiao',repeat('a',64),'{}',0,1.5,transaction_timestamp()-interval '1 second',now());
	      INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
	      VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000041',-1.5,0,0,0);
	      INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,upstream_request_id,
	        status,request_fingerprint,consume_raw,refund_raw,reconciliation_status,xiaoxiao_statement_quota_per_cny)
	      VALUES ('00000000-0000-0000-0000-000000000042','00000000-0000-0000-0000-000000000041',1,'xiaoxiao',
	        'channel:xiaoxiao','test-xiao','stats-xiao-request','succeeded',repeat('a',64),0.75,0,'matched',500000);
	      INSERT INTO public.xiaoxiao_statement_confirmations(call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points)
	      VALUES ('00000000-0000-0000-0000-000000000042','stats-xiao-request','test-xiao',987654321,375000,500000,100,1.5);
	      INSERT INTO public.usage_records(id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,usage_dimensions,reconciliation_status,occurred_at)
	      VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000041','00000000-0000-0000-0000-000000000042',1,
	        'upstream_log','stats-xiao-request','stats-xiao-request','{}','matched',now())`)
	refresh()
	if finance := read().Finance; deref(finance.MatchedUpstreamUSD) != "8.250000000000" || deref(finance.VerifiedDifferenceUSD) != "11.250000000000" {
		t.Fatalf("Xiaoxiao statement not included: %+v", finance)
	}
	exec(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,status,request_fingerprint,reconciliation_status)
	      VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000041',2,'xiaoxiao','channel:xiaoxiao',
	        'test-xiao','unknown',repeat('a',64),'pending')`)
	refresh()
	if finance := read().Finance; deref(finance.MatchedUpstreamUSD) != "7.500000000000" || deref(finance.VerifiedDifferenceUSD) != "10.500000000000" {
		t.Fatalf("partially matched job included: %+v", finance)
	}
	// A null-factor response order still needs explicit settlement authority;
	// immutable confirmation and matched usage alone cannot attest this job.
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,retired_at,created_by)
	      VALUES ('00000000-0000-0000-0000-000000000054','00000000-0000-0000-0000-000000000003',3,'request','{}','{"billing_mode":"response_usage"}','CNY',now()-interval '1 second',now(),'00000000-0000-0000-0000-000000000002');
	      INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,
	        validated_parameters,quoted_points,charged_points,created_at,updated_at,upstream_request_id)
	      VALUES ('00000000-0000-0000-0000-000000000051','00000000-0000-0000-0000-000000000001',
	        '00000000-0000-0000-0000-000000000003','00000000-0000-0000-0000-000000000054','text','succeeded',
	        'stats-xiaoxiao-legacy',repeat('a',64),'{}',0,1.5,transaction_timestamp()-interval '1 second',now(),'stats-legacy-request');
	      INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
	      VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000051',-1.5,0,0,0);
	      INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,upstream_request_id,
	        status,request_fingerprint,consume_raw,refund_raw,reconciliation_status)
	      VALUES ('00000000-0000-0000-0000-000000000052','00000000-0000-0000-0000-000000000051',1,'xiaoxiao',
	        'channel:xiaoxiao','test-legacy-requested-model','stats-legacy-request','succeeded',repeat('a',64),0.75,0,'matched');
	      INSERT INTO public.xiaoxiao_statement_confirmations(call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points)
	      VALUES ('00000000-0000-0000-0000-000000000052','stats-legacy-request','test-legacy-billed-model',987654322,375000,500000,100,1.5);
	      INSERT INTO public.usage_records(id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,usage_dimensions,reconciliation_status,occurred_at)
	      VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000051','00000000-0000-0000-0000-000000000052',1,
	        'upstream_log','stats-legacy-request','stats-legacy-request','{}','matched',now())`)
	refresh()
	if finance := read().Finance; deref(finance.MatchedUpstreamUSD) != "7.500000000000" {
		t.Fatalf("unauthorized legacy job included: %+v", finance)
	}
	exec(`INSERT INTO public.audit_events(id,actor_type,action,resource_type,resource_id,request_id,outcome,metadata)
	      VALUES (gen_random_uuid(),'system','xiaoxiao.legacy_statement_settlement_authorized','upstream_call',
	        '00000000-0000-0000-0000-000000000052','stats-legacy-request','succeeded',
	        '{"job_id":"00000000-0000-0000-0000-000000000051","quota_per_cny":500000,"log_id":987654322}')`)
	refresh()
	if finance := read().Finance; deref(finance.MatchedUpstreamUSD) != "8.250000000000" || deref(finance.VerifiedDifferenceUSD) != "11.250000000000" {
		t.Fatalf("authorized and posted legacy statement not included: %+v", finance)
	}
}

func deref(value *string) string {
	if value == nil {
		return "<null>"
	}
	return *value
}
