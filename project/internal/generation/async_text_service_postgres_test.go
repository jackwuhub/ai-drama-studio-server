package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/textstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type asyncServiceTransport func(*http.Request) (*http.Response, error)

func (f asyncServiceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func freshGenerationFixtureDB(t *testing.T, socket string) (context.Context, *pgxpool.Pool) {
	t.Helper()
	if !filepath.IsAbs(socket) {
		t.Fatal("requires an absolute PostgreSQL Unix-socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	cfg, err := pgxpool.ParseConfig("postgresql://isolated@localhost:59666/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = socket, nil
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND to_regclass('public.users') IS NULL`).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("requires a fresh socket-only test database: %v", err)
	}
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 102 {
		t.Fatalf("missing full migration set: %v", err)
	}
	slices.Sort(files)
	for _, name := range files {
		migration, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Base(name)
		version, err := strconv.ParseInt(strings.SplitN(base, "_", 2)[0], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(migration), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum) VALUES($1,$2,'test-only') ON CONFLICT (version) DO NOTHING`, version, base)
			return err
		}); err != nil {
			t.Fatalf("migration %s: %v", base, err)
		}
	}
	return ctx, pool
}

func TestAsyncTextServicePostgres(t *testing.T) {
	socket := os.Getenv("ASYNC_SERVICE_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("ASYNC_SERVICE_TEST_SOCKET_DIR not configured")
	}
	ctx, pool := freshGenerationFixtureDB(t, socket)
	const user = "b770ff00-0000-4000-8000-000000000001"
	const key = "b770ff00-0000-4000-8000-000000000002"
	const operator = "b770ff00-0000-4000-8000-000000000003"
	const offering = "b770ff00-0000-4000-8000-000000000004"
	const snapshot = "b770ff00-0000-4000-8000-000000000005"
	const model = "async-service-fixture"
	const callName = "async-service-public"
	const group = "fixture"
	const fixturePrice = `{"unit":"token","per_1000_uncached_input":"2","per_1000_output":"3","per_1000_cache_read":"0","per_1000_cache_write":"0"}`
	const spec = `{"model_name":"async-service-fixture","model_type":"language","quota_type":0,"model_ratio":1,"completion_ratio":1,"enable_groups":["fixture"],"group_ratios":{"fixture":1}}`
	const constraints = `{"activation_max_output_tokens":1024,"platform_text_config_version":1,"text_wire_protocols":["openai_chat"],"aicost_billing":{"group":"fixture","quota_per_usd":500000}}`
	prompt := "fixture-only-input"
	loadRun := os.Getenv("ASYNC_SERVICE_TEST_500") == "1"
	if loadRun {
		prompt = "你好"
	}
	const completed = "First line\n第二行 — complete response."
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	priceSource, err := json.Marshal(models.PriceSource{Provider: "aicost", ModelID: model, SnapshotID: snapshot,
		Specification: json.RawMessage(spec), Group: group, PriceMultiplier: "1", BillingMode: models.BillingResponseUsage,
		AICostBilling: &models.AICostBilling{Group: group, QuotaPerUSD: 500000, PointsPerUSD: "1", MarkupPercent: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,'asyncfixture','asyncfixture','fixture')`, user)
	exec(`INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)`, user)
	exec(`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,model_access_mode) VALUES ($1,$2,'fixture','p1',decode('01','hex'),'all')`, key, user)
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,'asyncops','asyncops','fixture')`, operator)
	exec(`INSERT INTO public.model_source_receipts(id,source_scope,fetch_status,fetched_at,catalog_version,manual_spec_digest)
		VALUES($1,'primary-token','succeeded',clock_timestamp(),'operator-manual-aicost-v1',sha256(convert_to($2::jsonb::text,'UTF8')))`, snapshot, spec)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,upstream_snapshot_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES($1,$2,$3,'Fixture text','text','primary-token',$4,$4)`, offering, model, snapshot, operator)
	exec(`INSERT INTO public.model_public_call_names(call_name,offering_id,is_primary) VALUES ($1,$2,true)`, callName, offering)
	exec(`INSERT INTO public.model_current_configurations(offering_id,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,
		endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points,updated_by)
		VALUES($1,'token',$2,$3,'primary-token','chat',$4,'{}','fixture',0,$5)`, offering, fixturePrice, priceSource, constraints, operator)
	exec(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, offering)
	envelope, err := NewAsyncTextEnvelope(bytes.Repeat([]byte{0x4f}, 32))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	var loadCalls atomic.Int64
	truncateResponse := false
	limitResponse := false
	var signalShutdown context.CancelFunc
	client, err := textstream.NewClient("test-only-credential", func(_ http.RoundTripper) http.RoundTripper {
		// This replaces the transport without retaining any path to a network.
		return asyncServiceTransport(func(r *http.Request) (*http.Response, error) {
			if loadRun {
				loadCalls.Add(1)
			} else {
				calls++
			}
			var request struct {
				Model    string                     `json:"model"`
				Stream   *bool                      `json:"stream"`
				Messages []struct{ Content string } `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
				request.Model != model || request.Stream == nil || *request.Stream || len(request.Messages) != 1 || request.Messages[0].Content != prompt {
				t.Fatalf("invalid mock upstream request: %+v, %v", request, err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.upstream_calls WHERE upstream_model_id=$1 AND status='submitting'`, model).Scan(&count); err != nil || count < 1 || (!loadRun && count != 1) {
				t.Fatalf("upstream called without committed first-call fence: count=%d err=%v", count, err)
			}
			if limitResponse {
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"60"}, "Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
			}
			content, _ := json.Marshal(completed)
			body := `{"id":"fixture-response","object":"chat.completion","model":"async-service-fixture","choices":[{"index":0,"message":{"role":"assistant","content":` + string(content) + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`
			if truncateResponse {
				body = body[:len(body)-1] // Incomplete wire JSON, not a valid length-limited completion.
			}
			if signalShutdown != nil {
				signalShutdown()
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	service := Service{DB: pool, Text: client, CredentialScope: PrimaryCredentialScope, AsyncText: &AsyncTextOptions{
		Accepting: true, Dispatching: true, Envelope: envelope, Capacity: AsyncQueueCapacity{Global: 202, PerUser: 201},
		Resolve: func(_ context.Context, name string) (models.AcceptedModel, error) {
			if name != callName {
				return models.AcceptedModel{}, ErrAdmission
			}
			return models.AcceptedModel{OfferingID: offering, CallName: callName, LegacyID: callName}, nil
		},
		Quota: func(scope, name string) (string, time.Duration) {
			if scope == PrimaryCredentialScope && name == model {
				return "async-service-fixture", time.Millisecond
			}
			return "", 0
		},
	}}
	request := SubmitRequest{UserID: user, KeyID: key, ModelID: callName, Capability: "text", TextProtocol: TextOpenAI,
		IdempotencyKey: "async-one", Body: []byte(`{"stream":false,"messages":[{"role":"user","content":"` + prompt + `"}]}`)}
	if loadRun {
		exec(`UPDATE public.wallets SET available_points=10000 WHERE user_id=$1`, user)
		service.AsyncText.Capacity = AsyncQueueCapacity{Global: 512, PerUser: 512}
		service.AsyncText.DispatchInterval = 5 * time.Millisecond
		service.AsyncText.DispatchWorkers = 8
		service.AsyncText.Quota = func(string, string) (string, time.Duration) { return "load-fixture", 5 * time.Millisecond }
		workerCtx, stop := context.WithCancel(ctx)
		workerDone := make(chan struct{})
		go func() { defer close(workerDone); service.RunAsyncTextDispatch(workerCtx) }()
		defer func() { stop(); <-workerDone }()
		started := time.Now()
		lastWave := started
		for i := 0; i < 500; i++ {
			if i > 0 && i%230 == 0 {
				time.Sleep(time.Until(lastWave.Add(time.Second)))
				lastWave = time.Now()
			}
			request.IdempotencyKey = fmt.Sprintf("load-fixture-%03d", i)
			if result, err := service.AdmitAsyncText(ctx, request); err != nil || result.TaskID == "" || result.Replayed {
				t.Fatalf("load fixture intake item %d: %+v %v", i, result, err)
			}
		}
		var delivered int
		for ctx.Err() == nil {
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.async_text_results`).Scan(&delivered); err != nil {
				t.Fatal(err)
			}
			if delivered == 500 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if delivered != 500 || loadCalls.Load() != 500 {
			t.Fatalf("load fixture delivered=%d mock calls=%d", delivered, loadCalls.Load())
		}
		var linked, peak int
		var spanSeconds float64
		if err := pool.QueryRow(ctx, `SELECT count(*), EXTRACT(epoch FROM max(r.delivered_at)-min(r.delivered_at))::float8,
			(SELECT max(n) FROM (SELECT count(*) OVER (ORDER BY delivered_at RANGE BETWEEN CURRENT ROW AND interval '999999 microseconds' FOLLOWING) AS n FROM public.async_text_results) windows)
			FROM public.async_text_results r
			JOIN public.async_text_queue q ON q.id=r.job_id AND q.handoff_job_id=r.job_id AND q.status='handed_off'
			JOIN public.upstream_calls c ON c.job_id=r.job_id AND c.sequence_no=1
			WHERE r.body_envelope IS NOT NULL`).Scan(&linked, &spanSeconds, &peak); err != nil || linked != 500 {
			t.Fatalf("missing persisted handoff or result evidence: linked=%d err=%v", linked, err)
		}
		t.Logf("500 queued jobs and 500 mock responses persisted in %v; database delivery span %.3fs, peak %d deliveries in one second", time.Since(started).Round(time.Millisecond), spanSeconds, peak)
		return
	}
	invalid := request
	invalid.Body = []byte(`{"stream":false,"messages":[{"role":"user","content":"fixture"}],"max_tokens":"bad"}`)
	if _, err := service.AdmitAsyncText(ctx, invalid); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("invalid model parameters must fail before taking capacity: %v", err)
	}
	first, err := service.AdmitAsyncText(ctx, request)
	if err != nil || first.TaskID == "" || first.Replayed || calls != 0 {
		t.Fatalf("first enqueue: %+v calls=%d err=%v", first, calls, err)
	}
	if replay, err := service.AdmitAsyncText(ctx, request); err != nil || !replay.Replayed || replay.TaskID != first.TaskID {
		t.Fatalf("pre-send replay: %+v %v", replay, err)
	}
	if statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{first.TaskID}); err != nil || len(statuses) != 1 || statuses[0].Delivered || statuses[0].Status != "platform_queued" || statuses[0].QueueExpiresAt.Sub(statuses[0].QueuedAt) != 30*time.Minute || statuses[0].ResultExpiresAt != nil {
		t.Fatalf("queued statuses: %+v %v", statuses, err)
	}
	if _, err := service.AsyncTextTaskResult(ctx, user, key, first.TaskID); !errors.Is(err, ErrAsyncResultPending) {
		t.Fatalf("result should not exist before dispatch: %v", err)
	}
	var uncharged bool
	if err := pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=$1)
		AND NOT EXISTS(SELECT 1 FROM public.upstream_calls WHERE job_id=$1)
		AND (SELECT available_points=10 AND reserved_points=0 FROM public.wallets WHERE user_id=$2)`, first.TaskID, user).Scan(&uncharged); err != nil || !uncharged {
		t.Fatalf("enqueue created a call or changed wallet funds: uncharged=%v err=%v", uncharged, err)
	}
	store, opts, _ := service.asyncQueue()
	workerCtx, cancelWorker := context.WithCancel(ctx)
	defer cancelWorker()
	signalShutdown = cancelWorker // AFTER handoff, BEFORE the text is delivered.
	service.dispatchAsyncText(workerCtx, store, opts)
	signalShutdown = nil
	if !errors.Is(workerCtx.Err(), context.Canceled) {
		t.Fatal("fixture did not simulate shutdown")
	}
	if result, err := service.AsyncTextTaskResult(ctx, user, key, first.TaskID); err != nil || result.Text != completed || result.ExpiresAt.Before(time.Now()) || calls != 1 {
		t.Fatalf("expected exactly one first dispatch and complete persistent result: %+v calls=%d err=%v", result, calls, err)
	}
	if statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{first.TaskID}); err != nil || len(statuses) != 1 || !statuses[0].Delivered || statuses[0].ResultState != "available" || statuses[0].DeliveredAt == nil || statuses[0].ResultExpiresAt == nil || statuses[0].ResultExpiresAt.Sub(*statuses[0].DeliveredAt) != 24*time.Hour {
		t.Fatalf("delivered statuses: %+v %v", statuses, err)
	}
	if _, err := service.refreshDispatch(ctx, user, "", dispatchRecord{JobID: first.TaskID}, "billing"); err != nil {
		t.Fatalf("settle complete response: %v", err)
	}
	var settled bool
	if err := pool.QueryRow(ctx, `SELECT j.status='succeeded' AND w.available_points=9.92 AND w.reserved_points=0
		AND (SELECT count(*)=1 FROM public.wallet_ledger WHERE entry_type='generation_charge' AND source_id=j.id)
		FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id WHERE j.id=$1`, first.TaskID).Scan(&settled); err != nil || !settled {
		t.Fatalf("expected one charge at frozen first price with result still available: settled=%v err=%v", settled, err)
	}
	if result, err := service.AsyncTextTaskResult(ctx, user, key, first.TaskID); err != nil || result.Text != completed {
		t.Fatalf("settlement must retain the complete result: %+v %v", result, err)
	}
	service.dispatchAsyncText(ctx, store, opts)
	if calls != 1 {
		t.Fatalf("handed-off task dispatched again: %d", calls)
	}
	request.IdempotencyKey = "async-stale-price"
	stale, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE public.model_current_configurations SET billing_unit='token',upstream_reference=$2,verified_channel_scope='primary-token',
		pricing_rule='{"unit":"token","per_1000_uncached_input":"4","per_1000_output":"6","per_1000_cache_read":"0","per_1000_cache_write":"0"}',
		config_token=gen_random_uuid(),revision=revision+1,updated_at=clock_timestamp() WHERE offering_id=$1`, offering, priceSource)
	service.dispatchAsyncText(ctx, store, opts)
	if statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{stale.TaskID}); err != nil || len(statuses) != 1 || statuses[0].Status != "failed" || statuses[0].FailureCode != "QUEUE_ADMISSION_CHANGED" || calls != 1 {
		t.Fatalf("stale price dispatched or not explained: %+v calls=%d err=%v", statuses, calls, err)
	}
	var admitted bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=$1)`, stale.TaskID).Scan(&admitted); err != nil || admitted {
		t.Fatalf("stale price must not leave a real job: admitted=%v err=%v", admitted, err)
	}
	assertUnavailable := func(id, resultState string) {
		t.Helper()
		statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{id})
		if err != nil || len(statuses) != 1 || statuses[0].Delivered || statuses[0].ResultState != resultState || statuses[0].Status == "platform_queued" {
			t.Fatalf("failed delivery must stay unavailable and leave the queue: %+v %v", statuses, err)
		}
		if _, err := service.AsyncTextTaskResult(ctx, user, key, id); !errors.Is(err, ErrAsyncResultPending) {
			t.Fatalf("failed delivery exposed a result: %v", err)
		}
	}
	request.IdempotencyKey = "async-truncated-response"
	truncated, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	truncateResponse = true
	service.dispatchAsyncText(ctx, store, opts)
	truncateResponse = false
	assertUnavailable(truncated.TaskID, "pending") // Submission remains unconfirmed.
	service.dispatchAsyncText(ctx, store, opts)
	if calls != 2 {
		t.Fatalf("truncated response retried upstream: %d total calls", calls)
	}
	request.IdempotencyKey = "async-result-write-fails"
	unpersisted, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		// Use only the private synthetic database. Install and remove the
		// fixture BEFORE INSERT trigger in this narrow lexical scope.
		exec(`CREATE FUNCTION public.fixture_reject_async_result() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'fixture result rejected'; END $$`)
		defer exec(`DROP FUNCTION public.fixture_reject_async_result()`)
		exec(`CREATE TRIGGER fixture_reject_async_result BEFORE INSERT ON public.async_text_results FOR EACH ROW EXECUTE FUNCTION public.fixture_reject_async_result()`)
		defer exec(`DROP TRIGGER fixture_reject_async_result ON public.async_text_results`)
		service.dispatchAsyncText(ctx, store, opts)
	}()
	assertUnavailable(unpersisted.TaskID, "pending")
	if _, err := service.refreshDispatch(ctx, user, "", dispatchRecord{JobID: unpersisted.TaskID}, "billing"); err != nil {
		t.Fatalf("settle verified usage independently of result storage: %v", err)
	}
	assertUnavailable(unpersisted.TaskID, "unavailable")
	var billOnly bool
	if err := pool.QueryRow(ctx, `SELECT status='succeeded' AND EXISTS(SELECT 1 FROM public.wallet_ledger
		WHERE entry_type='generation_charge' AND source_id=j.id) FROM public.generation_jobs j WHERE j.id=$1`, unpersisted.TaskID).Scan(&billOnly); err != nil || !billOnly {
		t.Fatalf("independent billing should succeed without claiming a delivered result: billOnly=%v err=%v", billOnly, err)
	}
	service.dispatchAsyncText(ctx, store, opts)
	if calls != 3 {
		t.Fatalf("result persistence failure retried upstream: %d total calls", calls)
	}
	request.IdempotencyKey = "async-wallet-drained-after-intake"
	drained, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE public.wallets SET available_points=0 WHERE user_id=$1`, user)
	service.dispatchAsyncText(ctx, store, opts)
	statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{drained.TaskID})
	if err != nil || len(statuses) != 1 || statuses[0].Status != "failed" || statuses[0].FailureCode != "QUEUE_INSUFFICIENT_QUOTA" || calls != 3 {
		t.Fatalf("depleted wallet must fail before generation: statuses=%+v calls=%d err=%v", statuses, calls, err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=$1) OR
		EXISTS(SELECT 1 FROM public.wallet_ledger WHERE source_id=$1)`, drained.TaskID).Scan(&admitted); err != nil || admitted {
		t.Fatalf("depleted wallet left a job or ledger entry: %v %v", admitted, err)
	}
	exec(`UPDATE public.wallets SET available_points=10 WHERE user_id=$1`, user)
	request.IdempotencyKey = "async-model-unpublished-after-intake"
	unpublished, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE public.model_offerings SET status='unpublished' WHERE id=$1`, offering)
	service.dispatchAsyncText(ctx, store, opts)
	statuses, err = service.AsyncTextTaskStatuses(ctx, user, key, []string{unpublished.TaskID})
	if err != nil || len(statuses) != 1 || statuses[0].Status != "failed" || statuses[0].FailureCode != "QUEUE_ADMISSION_CHANGED" || calls != 3 {
		t.Fatalf("unpublished model was not blocked before send: statuses=%+v calls=%d err=%v", statuses, calls, err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=$1) OR
		EXISTS(SELECT 1 FROM public.wallet_ledger WHERE source_id=$1)`, unpublished.TaskID).Scan(&admitted); err != nil || admitted {
		t.Fatalf("unpublished model left a job or ledger entry: %v %v", admitted, err)
	}
	exec(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, offering)
	request.IdempotencyKey = "async-provider-cooldown"
	limited, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	limitResponse = true
	service.dispatchAsyncText(ctx, store, opts)
	limitResponse = false
	if statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{limited.TaskID}); err != nil || len(statuses) != 1 || statuses[0].Status != "submit_unknown" || statuses[0].Delivered || calls != 4 {
		t.Fatalf("provider 429 alone must not assert delivery or non-submission: %+v calls=%d err=%v", statuses, calls, err)
	}
	request.IdempotencyKey = "async-waits-after-provider-cooldown"
	waiting, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	otherProcess := Service{DB: pool, AsyncText: opts, Text: client, CredentialScope: PrimaryCredentialScope}
	otherProcess.dispatchAsyncText(ctx, store, opts)
	if statuses, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{waiting.TaskID}); err != nil || len(statuses) != 1 || statuses[0].Status != "platform_queued" || calls != 4 {
		t.Fatalf("second worker bypassed durable provider cooldown: %+v calls=%d err=%v", statuses, calls, err)
	}
	if delay, err := store.TryTextQuota(ctx, "async-service-fixture", time.Millisecond, TextQuotaRealtime); err != nil || delay < 50*time.Second {
		t.Fatalf("real-time lane bypassed provider Retry-After: %v %v", delay, err)
	}
	// Advance the fixture past both the provider cooldown and the preceding
	// realtime caller's fairness window; the real clock has not advanced.
	exec(`UPDATE public.text_dispatch_quota SET blocked_until=statement_timestamp(),realtime_waiter_at=statement_timestamp()-interval '1 second'
		WHERE quota_scope='async-service-fixture'`)
	otherProcess.dispatchAsyncText(ctx, store, opts)
	if result, err := service.AsyncTextTaskResult(ctx, user, key, waiting.TaskID); err != nil || result.Text != completed || calls != 5 {
		t.Fatalf("queue did not resume after cooldown, or replayed original: calls=%d err=%v", calls, err)
	}
	request.IdempotencyKey = "async-key-revoked-after-intake"
	revoked, err := service.AdmitAsyncText(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE public.api_keys SET status='revoked',revoked_at=clock_timestamp() WHERE id=$1`, key)
	service.dispatchAsyncText(ctx, store, opts)
	statuses, err = service.AsyncTextTaskStatuses(ctx, user, "", []string{revoked.TaskID})
	if err != nil || len(statuses) != 1 || statuses[0].Status != "failed" || statuses[0].FailureCode != "QUEUE_ADMISSION_CHANGED" || calls != 5 {
		t.Fatalf("owner should see a failed, unsent task after key revocation: statuses=%+v calls=%d err=%v", statuses, calls, err)
	}
	if rows, err := service.AsyncTextTaskStatuses(ctx, user, key, []string{revoked.TaskID, first.TaskID}); err != nil || len(rows) != 0 {
		t.Fatalf("revoked key can see task status: %+v %v", rows, err)
	}
	if _, err := service.AsyncTextTaskResult(ctx, user, key, first.TaskID); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatalf("revoked key can still read result: %v", err)
	}
	if result, err := service.AsyncTextTaskResult(ctx, user, "", first.TaskID); err != nil || result.Text != completed {
		t.Fatalf("owner cannot read historical result after key revocation: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=$1) OR
		EXISTS(SELECT 1 FROM public.wallet_ledger WHERE source_id=$1)`, revoked.TaskID).Scan(&admitted); err != nil || admitted {
		t.Fatalf("revoked key left a job or ledger entry: %v %v", admitted, err)
	}
}
