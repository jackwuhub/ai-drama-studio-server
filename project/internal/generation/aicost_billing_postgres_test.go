package generation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type aicostBillingVideoFixture struct {
	MediaUpstream
	posts, polls  int
	request, task string
}

func (u *aicostBillingVideoFixture) CreateVideoTracked(ctx context.Context, _ json.RawMessage) (upstreammedia.VideoResult, error) {
	u.posts++
	return upstreammedia.VideoResult{RequestID: u.request, TaskID: u.task, Status: "queued"}, nil
}

func (u *aicostBillingVideoFixture) GetVideoStatus(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
	u.polls++
	if id != u.task {
		return upstreammedia.VideoStatus{}, errors.New("unexpected task")
	}
	return upstreammedia.VideoStatus{TaskID: id, Status: "completed", ResultURL: "https://cdn.example.org/generated.mp4"}, nil
}

func TestAICostOriginalBillingPostgres(t *testing.T) {
	socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if socket == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("requires disposable PGlite migration fixture")
	}
	info, err := os.Stat(socket)
	if err != nil || !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "model-current-xiaoxiao-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("requires private disposable Unix socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires private disposable Unix socket")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	cfg.ConnConfig.Tracer = xiaoxiaoE2ETrace{t}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT isolated FROM public.xiaoxiao_video_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatal("not the disposable fixture")
	}
	if err := RequireAICostBillingSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const owner = "95000000-0000-4000-8000-000000000080"
	const operator = "95000000-0000-4000-8000-000000000001"
	const key = "95000000-0000-4000-8000-000000000081"
	for _, seed := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'billingtest','billingtest','test')`, []any{owner}},
		{`INSERT INTO public.wallets(user_id,available_points) VALUES ($1,1000)`, []any{owner}},
		{`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode)
		 VALUES ($1,$2,'fixture','fixture','\x0102',100,'all')`, []any{key, owner}},
	} {
		if _, err := pool.Exec(ctx, seed.sql, seed.args...); err != nil {
			t.Fatal(err)
		}
	}
	store := models.NewCatalogStore(pool)
	const upstreamModel = "isolated-aicost-original-video"
	percent, rule := "25", pricing.Rule{Unit: pricing.Request, PerRequest: "2"}
	created, err := modeltemplate.New(pool).CreateOperatorModel(ctx, store, operator, models.AICostCatalogScope, modeltemplate.CreateOperatorModelInput{
		ModelID: upstreamModel, RequestProtocol: "openai_videos", PriceMode: models.AICostPlatformManualPrice, MarkupPercent: &percent, PricingRule: &rule,
		Template: modeltemplate.Template{SchemaVersion: 1, PlatformOwned: true,
			ChannelMapping: &channelmap.Config{Version: 1, Request: map[string]string{"prompt": "text"}},
			Capabilities: []modeltemplate.Capability{{ID: "video_generation", Label: "video", Adapter: "aicost_video",
				Parameters: []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "prompt", Required: true}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	offering := created.View.OfferingID
	if err := store.SetOperatorAICostOfferingEnabled(ctx, operator, offering, true); err != nil {
		t.Fatal(err)
	}
	const token = "fixture-accounting-token"
	ref := AICostCredentialReference(token)
	for _, tc := range []struct {
		name, logs, charge, refund, ledgerDelta string
		billFirst                               bool
		failProvisional                         bool
		retryLedger                             bool
	}{
		{"provisional-refund", `{"id":2,"type":"refund","quota":100,"amount":1},{"id":1,"type":"consume","quota":200,"amount":2}`, "2.500000", "1.250000", "1.250000", false, false, false},
		{"original-first", `{"id":4,"type":"consume","quota":100,"amount":1}`, "1.250000", "0.000000", "", true, false, false},
		{"failed-provisional-then-original", `{"id":5,"type":"consume","quota":100,"amount":1}`, "1.250000", "0.000000", "", false, true, false},
		{"timeout-rate-limit-then-refund", `{"id":7,"type":"refund","quota":100,"amount":1},{"id":6,"type":"consume","quota":200,"amount":2}`, "2.500000", "1.250000", "1.250000", false, false, true},
		{"provisional-debit-after-removal", `{"id":3,"type":"consume","quota":300,"amount":3}`, "3.750000", "0.000000", "-1.250000", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &aicostBillingVideoFixture{request: "request-" + tc.name, task: "task-" + tc.name}
			ledgerCalls := 0
			client, err := aicosttest.NewClient(token, func(http.RoundTripper) http.RoundTripper {
				return aicostBillingRoundTrip(func(req *http.Request) (*http.Response, error) {
					ledgerCalls++
					if req.Method != "GET" || req.URL.Path != "/api/usage/token/logs" || req.URL.Query().Get("request_id") != up.request || req.Header.Get("Authorization") != "Bearer "+token {
						t.Fatal("not exact with the frozen token")
					}
					if tc.retryLedger && ledgerCalls == 1 {
						return nil, context.DeadlineExceeded
					}
					if tc.retryLedger && ledgerCalls == 2 {
						return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"error":"rate limited"}`)), Header: make(http.Header)}, nil
					}
					logs := strings.ReplaceAll(tc.logs, `"type":`, `"request_id":"`+up.request+`","model":"`+upstreamModel+`","type":`)
					if tc.retryLedger && ledgerCalls == 3 {
						// A duplicated provider log cannot be treated as a valid bill.
						logs = strings.Replace(logs, `"id":6`, `"id":7`, 1)
					}
					body := `{"success":true,"data":{"items":[` + logs + `],"currency":"CNY","quota_per_unit":100,"has_more":false}}`
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{DB: pool, XiaoxiaoOnly: true, AICostEnabled: true, Exits: map[string]UpstreamClients{models.AICostCatalogScope: {
				Media: up, AICostCredentialRef: ref, AICostBillingLedger: client,
			}}}
			out, err := s.SubmitRawMedia(models.WithAICostRuntime(ctx), RawMediaRequest{UserID: owner, KeyID: key, Protocol: RawVideo, IdempotencyKey: tc.name,
				AcceptedModel: models.AcceptedModel{OfferingID: offering, LegacyID: offering},
				Body:          json.RawMessage(`{"model":"` + offering + `","prompt":"test"}`)})
			if err != nil || out.JobID == "" || up.posts != 1 {
				t.Fatalf("submission=%+v POSTs=%d err=%v", out, up.posts, err)
			}
			var frozen string
			if err := pool.QueryRow(ctx, `SELECT aicost_credential_ref FROM public.upstream_calls WHERE job_id=$1`, out.JobID).Scan(&frozen); err != nil || frozen != ref {
				t.Fatalf("credential was not frozen: %v", err)
			}
			if _, err := pool.Exec(ctx, `UPDATE public.upstream_calls SET aicost_credential_ref=$2 WHERE job_id=$1`, out.JobID, AICostCredentialReference("different")); err == nil {
				t.Fatal("frozen credential can be mutated")
			}
			item := pendingDispatch{JobID: out.JobID, UserID: owner}
			jobs, err := s.pendingReconciliation(ctx, "", "delivery")
			if err != nil || len(jobs) != 1 || jobs[0] != item {
				t.Fatalf("AICost delivery scan failed: %v, %v", jobs, err)
			}
			if err := s.updateDispatch(ctx, func(r repository) error {
				jobs, err := r.pendingAICostBills(ctx, "", ref, true)
				if err != nil || len(jobs) != 1 || jobs[0] != item {
					t.Fatalf("original billing not independently scheduled: %v, %v", jobs, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if tc.billFirst {
				if err := scheduledAICostBilling(ctx, s, item, true); err != nil {
					t.Fatal(err)
				}
				var untouched bool
				if err := pool.QueryRow(ctx, `SELECT status='running' AND result_reference IS NULL AND due_points=1.25 FROM public.generation_jobs WHERE id=$1`, out.JobID).Scan(&untouched); err != nil || !untouched || up.polls != 0 {
					t.Fatalf("original billing terminalized delivery: %v", err)
				}
			}
			// Run the real archive action after admission but before receipt
			// billing, in the final subtest that uses this offering.
			if tc.name == "provisional-debit-after-removal" {
				if err := store.SetOperatorAICostOfferingEnabled(ctx, operator, offering, false); err != nil {
					t.Fatal(err)
				}
				if err := store.RemoveOperatorAICostDraft(ctx, operator, offering); err != nil {
					t.Fatal(err)
				}
				var removed bool
				if err := pool.QueryRow(ctx, `SELECT o.status='retired' AND NOT EXISTS (
					SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=o.id)
					FROM public.model_offerings o WHERE o.id=$1`, offering).Scan(&removed); err != nil || !removed {
					t.Fatalf("archive did not delete the editable configuration: %v", err)
				}
			}
			if err := scheduledDelivery(ctx, s, owner, key, out.JobID); err != nil || up.polls != 1 {
				t.Fatalf("direct delivery err=%v polls=%d", err, up.polls)
			}
			if tc.failProvisional {
				if _, err := pool.Exec(ctx, `ALTER TABLE public.wallet_ledger ADD CONSTRAINT fixture_reject_charge
				 CHECK (entry_type <> 'generation_charge') NOT VALID`); err != nil {
					t.Fatal(err)
				}
				err := scheduledAICostBilling(ctx, s, item, false)
				if _, dropErr := pool.Exec(ctx, `ALTER TABLE public.wallet_ledger DROP CONSTRAINT fixture_reject_charge`); dropErr != nil {
					t.Fatal(dropErr)
				}
				if err == nil {
					t.Fatal("expected provisional ledger failure")
				}
				var held bool
				if err := pool.QueryRow(ctx, `SELECT j.reserved_points>0 AND j.charged_points=0
				 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.source_id=j.id AND l.entry_type='generation_charge')
				 FROM public.generation_jobs j WHERE j.id=$1`, out.JobID).Scan(&held); err != nil || !held {
					t.Fatalf("failed provisional changed hold or charge: %v", err)
				}
				if err := scheduledAICostBilling(ctx, s, item, true); err != nil {
					t.Fatal(err)
				}
			}
			if err := scheduledAICostBilling(ctx, s, item, false); err != nil {
				t.Fatal(err)
			}
			if !tc.billFirst && !tc.failProvisional {
				var settlement string
				if err := pool.QueryRow(ctx, `SELECT job_state.settlement_status FROM public.generation_jobs j `+jobstate.Join+` WHERE j.id=$1`, out.JobID).
					Scan(&settlement); err != nil || settlement != "awaiting_bill" {
					t.Fatalf("provisional posting appeared final: %q, %v", settlement, err)
				}
				if tc.retryLedger {
					for attempt := 1; attempt <= 3; attempt++ {
						if err := scheduledAICostBilling(ctx, s, item, true); err == nil {
							t.Fatalf("expected transient ledger error %d", attempt)
						}
						if attempt == 2 {
							// The provider's 429 opens a process-wide cooldown.
							// An immediate retry must not send another HTTP request.
							if _, err := pool.Exec(ctx, `UPDATE public.upstream_calls SET aicost_billing_checked_at=clock_timestamp()-interval '20 seconds' WHERE job_id=$1`, out.JobID); err != nil {
								t.Fatal(err)
							}
							if err := scheduledAICostBilling(ctx, s, item, true); err == nil || ledgerCalls != 2 {
								t.Fatalf("rate limit was not respected: %v calls=%d", err, ledgerCalls)
							}
						}
						var unchanged bool
						if err := pool.QueryRow(ctx, `SELECT j.charged_points=2.5 AND j.reserved_points=0
						 AND NOT EXISTS (SELECT 1 FROM public.aicost_original_bills b WHERE b.job_id=j.id)
						 FROM public.generation_jobs j WHERE j.id=$1`, out.JobID).Scan(&unchanged); err != nil || !unchanged {
							t.Fatalf("transient error changed the charge: %v", err)
						}
						if _, err := pool.Exec(ctx, `UPDATE public.upstream_calls SET aicost_billing_checked_at=clock_timestamp()-interval '20 seconds' WHERE job_id=$1`, out.JobID); err != nil {
							t.Fatal(err)
						}
						if attempt == 2 {
							select {
							case <-time.After(31 * time.Second):
							case <-ctx.Done():
								t.Fatal(ctx.Err())
							}
						}
					}
				}
				if err := scheduledAICostBilling(ctx, s, item, true); err != nil {
					t.Fatal(err)
				}
			}
			expectedCalls := 1
			if tc.retryLedger {
				expectedCalls = 4
			}
			if err := scheduledAICostBilling(ctx, s, item, true); err != nil || ledgerCalls != expectedCalls || up.posts != 1 {
				t.Fatalf("replay must not check or post again: %v / %d", err, ledgerCalls)
			}
			var delivery, settlement string
			if err := pool.QueryRow(ctx, `SELECT job_state.delivery_status,job_state.settlement_status FROM public.generation_jobs j `+jobstate.Join+` WHERE j.id=$1`, out.JobID).
				Scan(&delivery, &settlement); err != nil || delivery != "delivered" || settlement != "settled" {
				t.Fatalf("wrong final task projection: %q %q, %v", delivery, settlement, err)
			}
			var charge, refund, delta string
			var final bool
			if err := pool.QueryRow(ctx, `SELECT j.charged_points::text,j.refunded_points::text,
			 COALESCE(a.delta_available::text,''), j.status='succeeded' AND j.result_expires_at IS NOT NULL AND
			 j.reserved_points=0 AND c.reconciliation_status='matched' AND b.final_points=j.charged_points-j.refunded_points AND
			 (SELECT count(*) FROM public.wallet_ledger l WHERE l.source_id=j.id AND l.entry_type='generation_charge')=1
			 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
			 JOIN public.aicost_original_bills b ON b.job_id=j.id LEFT JOIN public.wallet_ledger a
			 ON a.settled_ledger_job_id=j.id AND a.entry_type='generation_aicost_adjustment' WHERE j.id=$1`, out.JobID).
				Scan(&charge, &refund, &delta, &final); err != nil || !final || charge != tc.charge || refund != tc.refund || delta != tc.ledgerDelta {
				t.Fatalf("wrong final posting: charge=%s refund=%s delta=%s final=%v err=%v", charge, refund, delta, final, err)
			}
		})
	}
	var balances bool
	if err := pool.QueryRow(ctx, `SELECT w.available_points=991.25 AND w.reserved_points=0 AND k.consumed_points=8.75
	 FROM public.wallets w JOIN public.api_keys k ON k.user_id=w.user_id WHERE w.user_id=$1 AND k.id=$2`, owner, key).Scan(&balances); err != nil || !balances {
		t.Fatalf("wallet and key did not reconcile: %v", err)
	}
}
