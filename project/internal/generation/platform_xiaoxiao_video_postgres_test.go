package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type platformVideoFixture struct {
	MediaUpstream                       // Only the explicitly configured operations are valid.
	model                               string
	duration                            uint64
	posts, polls, downloads, statements int
	receiptReady                        bool
	finalBill                           bool
	getContent                          func() ([]byte, error)
}

func (f *platformVideoFixture) SubmitNativeVideo(context.Context, json.RawMessage) (upstreammedia.VideoResult, error) {
	f.posts++
	return upstreammedia.VideoResult{TaskID: f.model + "-task", RequestID: f.model + "-request", Status: "queued"}, nil
}

func (f *platformVideoFixture) SubmitNativeImage(context.Context, json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	panic("unexpected image submission")
}

func (f *platformVideoFixture) CreateConfiguredVideo(ctx context.Context, body json.RawMessage) (upstreammedia.VideoResult, error) {
	return f.SubmitNativeVideo(ctx, body)
}

func (f *platformVideoFixture) GetConfiguredVideoStatus(_ context.Context, _ []string, id string) (upstreammedia.VideoStatus, error) {
	f.polls++
	if !f.receiptReady {
		return upstreammedia.VideoStatus{TaskID: id, Status: "queued"}, nil
	}
	return upstreammedia.VideoStatus{TaskID: id, Status: "succeeded", DurationSeconds: f.duration}, nil
}

func (f *platformVideoFixture) GetConfiguredVideoContent(context.Context, []string, string) ([]byte, error) {
	f.downloads++
	return f.getContent()
}

func (f *platformVideoFixture) BillingStatus(context.Context) (xiaoxiao.BillingStatus, error) {
	return xiaoxiao.BillingStatus{QuotaPerUnit: 500000, QuotaDisplayType: "CNY", DisplayInCurrency: true, USDExchangeRate: "1", CustomCurrencyExchangeRate: "1"}, nil
}

func (f *platformVideoFixture) BillingConsumption(_ context.Context, id, model string) (xiaoxiao.BillingEvidence, error) {
	f.statements++
	if !f.finalBill || id != f.model+"-request" || model != f.model {
		return xiaoxiao.BillingEvidence{}, xiaoxiao.ErrBillingEvidenceNotFound
	}
	return xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, LogType: 2, LogID: 20,
		RequestID: id, ModelName: model, TaskID: f.model + "-task", ConsumeQuota: 300000, Quota: 300000}, nil
}

func TestPlatformXiaoxiaoVideoCompletionBeforeCachePostgres(t *testing.T) {
	socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if socket == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("isolated migration harness not configured")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 || socket[0] != '/' {
		t.Fatal("requires isolated Unix socket")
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
		t.Fatal("requires isolated Xiaoxiao video test marker")
	}
	const owner = "95000000-0000-4000-8000-000000000080"
	const operator = "95000000-0000-4000-8000-000000000001"
	const key = "95000000-0000-4000-8000-000000000081"
	if _, err := pool.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'videotest','videotest','test')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.wallets(user_id,available_points) VALUES ($1,1000)`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode)
		VALUES ($1,$2,'fixture','fixture','\x0102',100,'all')`, key, owner); err != nil {
		t.Fatal(err)
	}
	store := models.NewCatalogStore(pool)
	for _, tc := range []struct {
		name        string
		rule        pricing.Rule
		duration    uint64
		provisional string
		expired     bool
	}{
		{"request", pricing.Rule{Unit: pricing.Request, PerRequest: "0.4"}, 0, "0.440000", false},
		{"second", pricing.Rule{Unit: pricing.Second, PerSecond: "0.2"}, 4, "0.880000", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			markup := "10"
			up := &platformVideoFixture{model: "isolated-platform-video-" + tc.name, duration: tc.duration}
			created, err := modeltemplate.New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, modeltemplate.CreateOperatorModelInput{
				ModelID: up.model, RequestProtocol: "openai_videos", PriceMode: "follow", MarkupPercent: &markup, PricingRule: &tc.rule,
				Template: modeltemplate.Template{SchemaVersion: 1, PlatformOwned: true, Capabilities: []modeltemplate.Capability{{
					ID: "video_generation", Label: "video", Adapter: "aicost_video",
					Parameters: []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "prompt", Required: true}},
				}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			offering := created.View.OfferingID
			if err := store.SetOperatorOfferingEnabled(ctx, operator, offering, true); err != nil {
				t.Fatal(err)
			}
			s := &Service{DB: pool, XiaoxiaoOnly: true, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {
				Media: up, XiaoxiaoStatement: up, XiaoxiaoQuotaPerCNY: 500000,
			}}}
			assets, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
			if err != nil {
				t.Fatal(err)
			}
			s.ResultAssets, err = assets.NewResultStore()
			if err != nil {
				t.Fatal(err)
			}
			in := RawMediaRequest{UserID: owner, KeyID: key, Protocol: RawVideo, IdempotencyKey: "platform-video-" + tc.name,
				AcceptedModel: models.AcceptedModel{OfferingID: offering, LegacyID: offering},
				Body:          json.RawMessage(`{"model":"` + offering + `","prompt":"test"}`)}
			out, err := s.SubmitRawMedia(ctx, in)
			if err != nil || out.JobID == "" || up.posts != 1 {
				t.Fatalf("submit=%+v POSTs=%d err=%v", out, up.posts, err)
			}
			billing := func() {
				t.Helper()
				if _, err := pool.Exec(ctx, `UPDATE public.upstream_calls SET xiaoxiao_statement_checked_at=NULL WHERE job_id=$1`, out.JobID); err != nil {
					t.Fatal(err)
				}
				if _, err := s.refreshDispatch(ctx, owner, "", dispatchRecord{JobID: out.JobID}, "billing"); err != nil && !errors.Is(err, ErrEvidence) {
					t.Fatal(err)
				}
			}
			assertCharge := func(want string) {
				t.Helper()
				var charged string
				if err := pool.QueryRow(ctx, `SELECT charged_points::text FROM public.generation_jobs WHERE id=$1`, out.JobID).Scan(&charged); err != nil || charged != want {
					t.Fatalf("charge=%q want=%q err=%v", charged, want, err)
				}
			}
			billing()
			assertCharge("0.000000")
			if up.polls != 0 || up.downloads != 0 || up.statements != 1 {
				t.Fatalf("billing should only query original statement: %+v", up)
			}
			up.receiptReady = true
			up.getContent = func() ([]byte, error) {
				if up.downloads == 1 {
					var pending bool
					if err := pool.QueryRow(ctx, `SELECT j.result_reference IS NULL AND j.task_completed_at IS NULL AND j.status='running'
                       AND c.observed_result->>'video_completion_verified'='true' AND c.observed_result->>'video_cache_pending'='true'
                       FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, out.JobID).Scan(&pending); err != nil || !pending {
						t.Fatalf("receipt not durable before content download: pending=%t err=%v", pending, err)
					}
					billing()
					assertCharge(tc.provisional)
					if _, err := s.MediaURL(ctx, owner, "", out.JobID); !errors.Is(err, jobs.ErrNotFound) {
						t.Fatalf("pending MediaURL should be hidden: %v", err)
					}
					if _, _, err := s.Content(ctx, owner, "", out.JobID); !errors.Is(err, jobs.ErrNotFound) {
						t.Fatalf("pending Content should be hidden: %v", err)
					}
				}
				return nil, tempassets.ErrUnavailable
			}
			if err := s.Refresh(ctx, owner, "", out.JobID); !errors.Is(err, tempassets.ErrUnavailable) {
				t.Fatalf("initial cache failure: %v", err)
			}
			items, err := s.pendingReconciliation(ctx, "", "delivery")
			if err != nil || len(items) != 1 || items[0].JobID != out.JobID {
				t.Fatalf("pending observation left delivery queue: %+v %v", items, err)
			}
			up.getContent = func() ([]byte, error) {
				if tc.expired {
					return nil, upstreammedia.ErrVideoResultExpired
				}
				return testProbeMP4(), nil
			}
			if err := s.Refresh(ctx, owner, "", out.JobID); err != nil {
				t.Fatal(err)
			}
			up.finalBill = true
			billing()
			if !tc.expired {
				assertCharge("0.660000")
			} else {
				assertCharge(tc.provisional) // Gross provisional; the statement refunds the difference.
			}
			replayed, err := s.SubmitRawMedia(ctx, in)
			if err != nil || !replayed.Replayed || up.posts != 1 || up.polls != 1 || up.downloads != 4 {
				t.Fatalf("unexpected replay or delivery operations: output=%+v provider=%+v err=%v", replayed, up, err)
			}
			if tc.expired && (replayed.Status != "failed" || replayed.VideoURL != "") || !tc.expired && (replayed.Status != "succeeded" || replayed.VideoURL == "") {
				t.Fatalf("invalid output after caching: %+v", replayed)
			}
		})
	}
}
