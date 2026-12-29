package generation

import (
	"ai-drama-studio-server/internal/upstream"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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

type modalityWire struct {
	base                http.RoundTripper
	journal, kind, path string
	posts               int
}

func (w *modalityWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost {
		if r.URL.Scheme != "https" || r.URL.Host != "xiaoxiao.lat" || r.URL.Path != w.path || w.posts != 0 || aicostAcceptanceClaim(w.journal, w.kind+".post-attempted") != nil {
			return nil, errors.New("paid request denied")
		}
		w.posts++
		r.GetBody = nil
	}
	resp, err := w.base.RoundTrip(r)
	if r.Method == http.MethodPost && resp != nil {
		// Preserve the upstream receipt before the isolated database is discarded.
		// A missing or ambiguous header is never treated as exact billing evidence.
		id := upstream.CaptureLedgerRequestID(context.Background(), resp.Header.Values(upstream.LedgerRequestIDHeader))
		if id == "" {
			id = upstream.CaptureLedgerRequestID(context.Background(), resp.Header.Values("X-New-Api-Request-Id"))
		}
		if id != "" && !regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`).MatchString(id) {
			id = ""
		}
		f, openErr := os.OpenFile(filepath.Join(w.journal, w.kind+".response.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return nil, errors.New("receipt journal unavailable; do not resubmit")
		}
		writeErr := json.NewEncoder(f).Encode(map[string]any{"http_status": resp.StatusCode, "dedicated_request_id": id})
		syncErr := f.Sync()
		closeErr := f.Close()
		if errors.Join(writeErr, syncErr, closeErr) != nil {
			return nil, errors.New("receipt journal write failed; do not resubmit")
		}
	}
	return resp, err
}

// Each invocation admits one explicitly selected paid modality in an isolated DB.
func TestXiaoxiaoLiveWorkerModality(t *testing.T) {
	kind := os.Getenv("XIAOXIAO_LIVE_MODALITY")
	if os.Getenv("XIAOXIAO_LIVE_WORKER") != "1" || (kind != "text" && kind != "image") {
		t.Skip("explicit paid modality opt-in required")
	}
	socket, nonce, journal := os.Getenv("XIAOXIAO_LIVE_SOCKET"), os.Getenv("XIAOXIAO_LIVE_NONCE"), os.Getenv("XIAOXIAO_LIVE_JOURNAL")
	for _, dir := range []string{socket, journal} {
		info, err := os.Lstat(dir)
		real, re := filepath.EvalSymlinks(dir)
		if err != nil || re != nil || real != dir || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("private directories required")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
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
	model, path, protocol, capID, adapter := "glm-5.3-flash", "/v1/chat/completions", "openai_chat", "text_chat", "openai_chat"
	if kind == "image" {
		model, path, protocol, capID, adapter = "gpt-image-2", "/v1/images/generations", "openai_images", "image_generation", "openai_image"
	}
	wire := &modalityWire{journal: journal, kind: kind, path: path}
	client, err := xiaoxiao.NewClient(os.Getenv("XIAOXIAO_API_KEY"), func(rt http.RoundTripper) http.RoundTripper { wire.base = rt; return wire })
	if err != nil {
		t.Fatal("provider unavailable")
	}
	panel, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		t.Fatal("panel unavailable")
	}
	status, err := panel.BillingStatus(ctx)
	if err != nil || panel.VerifyBillingAccess(ctx) != nil {
		t.Fatal("billing access unavailable")
	}
	quota, ok := status.CNYQuotaFactor()
	if !ok {
		t.Fatal("invalid quota")
	}
	raw, err := client.FetchCatalog(ctx)
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal("catalog invalid")
	}
	if _, ok = snapshot.Models[model]; !ok {
		t.Fatal("reviewed model unavailable")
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
		t.Fatal("snapshot save failed")
	}
	markup := "10"
	rule := pricing.Rule{Unit: pricing.Token, Per1000000Input: "1", Per1000000Output: "2"}
	if kind == "image" {
		rule = pricing.Rule{Unit: pricing.Request, PerRequest: "0.10"}
	}
	cap := modeltemplate.Capability{ID: capID, Label: kind, Adapter: adapter}
	if kind == "image" {
		cap.Parameters = []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "prompt"}, {Name: "size", Type: "enum", Label: "size", Options: []string{"1024x1024"}}, {Name: "quality", Type: "enum", Label: "quality", Options: []string{"standard"}}}
	}
	created, err := modeltemplate.New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, modeltemplate.CreateOperatorModelInput{
		ModelID: model, RequestProtocol: protocol, SnapshotID: snapID, PriceMode: "follow", PricingRule: &rule, MarkupPercent: &markup,
		Template: modeltemplate.Template{SchemaVersion: 1, PlatformOwned: kind == "image", Capabilities: []modeltemplate.Capability{cap}},
	})
	if err != nil {
		t.Fatal("model configuration failed")
	}
	offering := created.View.OfferingID
	if err = store.SetOperatorOfferingEnabled(ctx, operator, offering, true); err != nil {
		t.Fatal("listing failed")
	}
	if os.Getenv("XIAOXIAO_LIVE_PREFLIGHT") == "1" {
		t.Log("preflight passed; no paid request")
		return
	}
	assets, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal("assets unavailable")
	}
	results, err := assets.NewResultStore()
	if err != nil {
		t.Fatal("result store unavailable")
	}
	s := &Service{DB: pool, XiaoxiaoOnly: true, ResultAssets: results, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client, Text: client, XiaoxiaoStatement: panel, XiaoxiaoQuotaPerCNY: quota}}}
	accepted := models.AcceptedModel{OfferingID: offering, LegacyID: offering}
	var out SubmitResult
	if kind == "text" {
		out, err = s.Submit(ctx, SubmitRequest{UserID: buyer, KeyID: key, ModelID: offering, AcceptedModel: accepted, IdempotencyKey: "xiaoxiao-live-text-once", Capability: "text", TextProtocol: TextOpenAI, Body: json.RawMessage(`{"stream":false,"messages":[{"role":"user","content":"Reply OK."}]}`)}, func([]byte) error { return nil })
	} else {
		body, _ := json.Marshal(map[string]any{"model": offering, "prompt": "A blue circle on a white background.", "n": 1, "size": "1024x1024", "quality": "standard"})
		out, err = s.SubmitRawMedia(ctx, RawMediaRequest{UserID: buyer, KeyID: key, AcceptedModel: accepted, IdempotencyKey: "xiaoxiao-live-image-once", Protocol: RawImageGeneration, Body: body})
	}
	if err != nil || out.JobID == "" || wire.posts != 1 {
		t.Fatal("submission failed or unknown; never resubmit")
	}
	t.Log("single paid submission accepted")
	for {
		_, _ = scheduledDispatch(ctx, s, buyer, key, dispatchRecord{JobID: out.JobID}, "billing")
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
			_, err = scheduledDispatch(ctx, s, buyer, key, dispatchRecord{JobID: out.JobID}, "billing")
			if err != nil || wire.posts != 1 {
				t.Fatal("replay failed")
			}
			t.Log("exact statement, wallet, key and unique charge verified; replay passed")
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("deadline reached; do not resubmit")
		case <-time.After(16 * time.Second):
		}
	}
}
