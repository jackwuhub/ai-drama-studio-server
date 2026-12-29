package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type xiaoxiaoOnePost struct {
	transport http.RoundTripper
	journal   string
	posts     atomic.Int32
}

func (w *xiaoxiaoOnePost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost {
		if w.posts.Add(1) != 1 || aicostAcceptanceClaim(w.journal, "xiaoxiao-video-post-attempted") != nil {
			return nil, errors.New("paid submission already attempted")
		}
		r.GetBody = nil
	}
	return w.transport.RoundTrip(r)
}

// Explicit live acceptance. The launcher supplies a fresh migrated isolated
// database and a private durable journal. No paid request is retried.
func TestXiaoxiaoLiveWorkerVideo(t *testing.T) {
	if os.Getenv("XIAOXIAO_LIVE_WORKER") != "1" {
		t.Skip("explicit paid opt-in required")
	}
	socket, nonce, journal := os.Getenv("XIAOXIAO_LIVE_SOCKET"), os.Getenv("XIAOXIAO_LIVE_NONCE"), os.Getenv("XIAOXIAO_LIVE_JOURNAL")
	for _, dir := range []string{socket, journal} {
		info, err := os.Lstat(dir)
		real, re := filepath.EvalSymlinks(dir)
		if err != nil || re != nil || real != dir || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("private canonical directories required")
		}
	}
	if !strings.HasPrefix(filepath.Base(socket), "xiaoxiao-live-") || len(nonce) != 64 {
		t.Fatal("invalid isolated fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("private socket required")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("fixture unavailable")
	}
	defer pool.Close()
	var isolated bool
	if err = pool.QueryRow(ctx, "SELECT marker=$1 FROM public.xiaoxiao_live_marker", nonce).Scan(&isolated); err != nil || !isolated {
		t.Fatal("isolated marker required")
	}
	wire := &xiaoxiaoOnePost{journal: journal}
	provider, err := xiaoxiao.NewClient(os.Getenv("XIAOXIAO_API_KEY"), func(rt http.RoundTripper) http.RoundTripper { wire.transport = rt; return wire })
	if err != nil {
		t.Fatal("provider unavailable")
	}
	panel, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		t.Fatal("panel unavailable")
	}
	status, err := panel.BillingStatus(ctx)
	if err != nil {
		t.Fatalf("billing status unavailable: %v", err)
	}
	if err := panel.VerifyBillingAccess(ctx); err != nil {
		t.Fatalf("private billing access unavailable: %v", err)
	}
	quota, ok := status.CNYQuotaFactor()
	if !ok {
		t.Fatal("invalid billing quota factor")
	}
	if os.Getenv("XIAOXIAO_LIVE_PREFLIGHT") == "1" {
		t.Log("billing preflight passed; no paid request")
		return
	}
	raw, err := provider.FetchCatalog(ctx)
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal("catalog invalid")
	}
	if os.Getenv("XIAOXIAO_LIVE_PREFLIGHT") == "catalog" {
		for id := range snapshot.Models {
			if strings.Contains(strings.ToLower(id), "omni") || strings.Contains(strings.ToLower(id), "seedance") {
				t.Logf("candidate model %q", id)
			}
		}
		return
	}
	const model = "seedance-2.0-mini"
	if _, ok := snapshot.Models[model]; !ok {
		t.Fatal("reviewed model not in catalog")
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const buyer = "95000000-0000-4000-8000-000000000076"
	const key = "95000000-0000-4000-8000-000000000077"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'liveoperator','liveoperator','test')", []any{operator}},
		{"INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'livebuyer','livebuyer','test')", []any{buyer}},
		{"INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)", []any{buyer}},
		{"INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode) VALUES ($1,$2,'fixture','fixture','\\x0102',10,'all')", []any{key, buyer}},
	} {
		if _, err = pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal("fixture principal failed")
		}
	}
	store := models.NewCatalogStore(pool)
	snapID, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal("catalog save failed")
	}
	markup := "10"
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.4"}
	created, err := modeltemplate.New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, modeltemplate.CreateOperatorModelInput{
		ModelID: model, RequestProtocol: "openai_videos", SnapshotID: snapID, PriceMode: "follow", PricingRule: &rule, MarkupPercent: &markup,
		Template: modeltemplate.Template{SchemaVersion: 1, Capabilities: []modeltemplate.Capability{{ID: "video_generation", Label: "视频生成", Adapter: "aicost_video", Parameters: []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "提示词", Required: true}}}}},
	})
	if err != nil {
		t.Fatal("model configuration failed")
	}
	offering := created.View.OfferingID
	if err = store.SetOperatorOfferingEnabled(ctx, operator, offering, true); err != nil {
		t.Fatal("model listing failed")
	}
	assets, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal("assets unavailable")
	}
	resultStore, err := assets.NewResultStore()
	if err != nil {
		t.Fatal("result store unavailable")
	}
	service := &Service{DB: pool, XiaoxiaoOnly: true, ResultAssets: resultStore, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: provider, XiaoxiaoStatement: panel, XiaoxiaoQuotaPerCNY: quota}}}
	req := RawMediaRequest{UserID: buyer, KeyID: key, Protocol: RawVideo, IdempotencyKey: "xiaoxiao-live-worker-once", AcceptedModel: models.AcceptedModel{OfferingID: offering, LegacyID: offering},
		Body: json.RawMessage(`{"model":"` + offering + `","prompt":"A blue ceramic cup on a plain white table.","seconds":4,"resolution":"480p","aspect_ratio":"16:9"}`)}
	out, err := service.SubmitRawMedia(ctx, req)
	if err != nil || out.JobID == "" || wire.posts.Load() != 1 {
		t.Fatal("submission failed or unknown; never resubmit")
	}
	t.Log("live video submitted once; polling original task")
	for {
		if err = scheduledDelivery(ctx, service, buyer, key, out.JobID); err != nil {
			t.Log("delivery poll pending")
		}
		var status string
		if err = pool.QueryRow(ctx, "SELECT status FROM public.generation_jobs WHERE id=$1", out.JobID).Scan(&status); err != nil {
			t.Fatal("status unavailable")
		}
		if status == "failed" {
			t.Fatal("upstream video failed; no resubmission")
		}
		if status == "succeeded" || status == "settlement_pending" {
			_, err = scheduledDispatch(ctx, service, buyer, key, dispatchRecord{JobID: out.JobID}, "billing")
			if err != nil {
				t.Log("statement pending")
			}
			var settled bool
			err = pool.QueryRow(ctx, `SELECT j.reserved_points=0 AND j.due_points IS NOT NULL AND j.charged_points-j.refunded_points=j.due_points
    AND w.reserved_points=0 AND w.available_points=10-j.due_points AND k.consumed_points=j.due_points
    AND (SELECT count(*) FROM public.wallet_ledger l WHERE l.source_id=j.id AND l.entry_type='generation_charge')=1
    AND EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
    FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id JOIN public.api_keys k ON k.id=j.api_key_id
    JOIN public.upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, out.JobID).Scan(&settled)
			if err != nil {
				t.Fatal("ledger verification failed")
			}
			if settled {
				_, err = scheduledDispatch(ctx, service, buyer, key, dispatchRecord{JobID: out.JobID}, "billing")
				if err != nil || wire.posts.Load() != 1 {
					t.Fatal("replay failed")
				}
				t.Log("live video delivered, exact statement confirmed, wallet/key and unique charge verified; replay passed")
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("deadline reached; do not resubmit")
		case <-time.After(10 * time.Second):
		}
	}
}
