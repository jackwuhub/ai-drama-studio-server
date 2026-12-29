package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type xiaoxiaoE2ETrace struct{ t *testing.T }

func (l xiaoxiaoE2ETrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, l, data.SQL)
}

func (l xiaoxiaoE2ETrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err != nil {
		q, _ := ctx.Value(l).(string)
		l.t.Logf("fixture SQL error: %v [%s]", data.Err, strings.Join(strings.Fields(q), " "))
	}
}

type exactVideoFixture struct {
	MediaUpstream // No generic or fallback operation is allowed.
	t             *testing.T
	posts         []string
	polls         []string
	contents      []string
	statements    int
}

func (f *exactVideoFixture) CreateConfiguredVideo(ctx context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	return f.SubmitNativeVideo(ctx, raw)
}

func (f *exactVideoFixture) GetConfiguredVideoStatus(ctx context.Context, hosts []string, id string) (upstreammedia.VideoStatus, error) {
	return f.GetVideoStatusWithContract(ctx, omniVideoContract(), hosts, id)
}

func (f *exactVideoFixture) GetConfiguredVideoContent(ctx context.Context, hosts []string, id string) ([]byte, error) {
	return f.GetVideoContentWithContract(ctx, omniVideoContract(), hosts, id)
}

func (f *exactVideoFixture) BillingStatus(context.Context) (xiaoxiao.BillingStatus, error) {
	return xiaoxiao.BillingStatus{QuotaPerUnit: 500000}, nil
}

func (f *exactVideoFixture) BillingConsumption(_ context.Context, requestID, model string) (xiaoxiao.BillingEvidence, error) {
	f.t.Helper()
	if requestID == "task-failure-request" && model == omniVideoContract().Model {
		return xiaoxiao.BillingEvidence{}, xiaoxiao.ErrBillingEvidenceNotFound
	}
	if requestID != "task-good-request" || model != omniVideoContract().Model || f.statements != 0 {
		f.t.Fatalf("not a unique exact request lookup: %s %s", requestID, model)
	}
	f.statements++
	return xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, LogType: 2, LogID: 1, Quota: 300000, ConsumeQuota: 300000,
		BillingSource: "wallet", RequestID: requestID, ModelName: model, TaskID: "task-good"}, nil
}

func (f *exactVideoFixture) CreateVideoWithContract(_ context.Context, c xiao.VideoContract, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	f.t.Helper()
	fields := rawMediaObject(f.t, string(raw))
	if !c.Equal(omniVideoContract()) || !rawStringIn(fields["model"], c.Model) || fields["duration"] != nil || fields["aspect_ratio"] != nil {
		f.t.Fatalf("noncanonical request: %s", raw)
	}
	wantSecs, wantRes, wantPrompt, id := "5", "720p", "success", "task-good"
	if len(f.posts) == 1 {
		wantSecs, wantRes, wantPrompt, id = "11", "1080p", "failure", "task-failure"
	}
	if !rawStringIn(fields["resolution"], wantRes) || string(fields["seconds"]) != wantSecs || !rawStringIn(fields["prompt"], wantPrompt) || len(f.posts) > 1 {
		f.t.Fatalf("wrong or repeated POST payload: %s", raw)
	}
	f.posts = append(f.posts, id)
	return upstreammedia.VideoResult{TaskID: id, RequestID: id + "-request", Status: "queued"}, nil
}

func (f *exactVideoFixture) SubmitNativeVideo(_ context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	f.t.Helper()
	fields := rawMediaObject(f.t, string(raw))
	if !rawStringIn(fields["model"], omniVideoContract().Model) || len(f.posts) > 1 {
		f.t.Fatalf("unexpected native request: %s", raw)
	}
	id := "task-good"
	if rawStringIn(fields["prompt"], "failure") {
		id = "task-failure"
	} else if !rawStringIn(fields["prompt"], "success") {
		f.t.Fatalf("unexpected prompt: %s", raw)
	}
	f.posts = append(f.posts, id)
	return upstreammedia.VideoResult{TaskID: id, RequestID: id + "-request", Status: "queued"}, nil
}

func (f *exactVideoFixture) SubmitNativeImage(context.Context, json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	f.t.Fatal("unexpected image submission")
	return upstreammedia.ImageResult{}, nil
}

func (f *exactVideoFixture) GetVideoStatusWithContract(_ context.Context, c xiao.VideoContract, hosts []string, id string) (upstreammedia.VideoStatus, error) {
	f.t.Helper()
	if !c.Equal(omniVideoContract()) || !validXiaoxiaoProbeHosts(hosts) || id != "task-good" && id != "task-failure" {
		f.t.Fatalf("wrong frozen task or contract: %s", id)
	}
	f.polls = append(f.polls, id)
	if id == "task-failure" {
		return upstreammedia.VideoStatus{TaskID: id, Status: "failed"}, nil
	}
	return upstreammedia.VideoStatus{TaskID: id, Status: "succeeded", DurationSeconds: 4}, nil
}

func (f *exactVideoFixture) GetVideoContentWithContract(_ context.Context, c xiao.VideoContract, hosts []string, id string) ([]byte, error) {
	f.t.Helper()
	if !c.Equal(omniVideoContract()) || !validXiaoxiaoProbeHosts(hosts) || id != "task-good" {
		f.t.Fatalf("unexpected download: %s", id)
	}
	f.contents = append(f.contents, id)
	return testProbeMP4(), nil
}

func TestXiaoxiaoPublishedVideoEndToEndPostgres(t *testing.T) {
	socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if socket == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("isolated migration harness not configured")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 || socket[0] != '/' {
		t.Fatal("requires isolated Unix socket")
	}
	cfg.MaxConns = 1
	// The PGlite socket uses one backend session across fixture binaries.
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
	var offering, buyer string
	if err := pool.QueryRow(ctx, `SELECT offering_id::text,user_id::text FROM public.xiaoxiao_video_e2e_marker`).Scan(&offering, &buyer); err != nil {
		t.Fatal(err)
	}
	const key = "95000000-0000-4000-8000-000000000077"
	if _, err := pool.Exec(ctx, `INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)
		ON CONFLICT(user_id) DO UPDATE SET available_points=10`, buyer); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode)
		VALUES ($1,$2,'fixture','fixture', '\x0102',5,'all')`, key, buyer); err != nil {
		t.Fatal(err)
	}
	up := &exactVideoFixture{t: t}
	s := &Service{DB: pool, XiaoxiaoOnly: true, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: up, XiaoxiaoStatement: up, XiaoxiaoQuotaPerCNY: 500000}}}
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	s.ResultAssets, err = inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	in := RawMediaRequest{UserID: buyer, KeyID: key, Protocol: RawVideo, IdempotencyKey: "video-success", AcceptedModel: models.AcceptedModel{OfferingID: offering, LegacyID: offering}}
	in.Body = json.RawMessage(`{"model":"` + offering + `","prompt":"success"}`)
	one, err := s.SubmitRawMedia(ctx, in)
	if err != nil || one.JobID == "" || one.Status != "running" || one.Replayed || len(up.posts) != 1 {
		t.Fatalf("default request failed to admit and dispatch: %+v %v", one, err)
	}
	if err := scheduledDelivery(ctx, s, buyer, key, one.JobID); err != nil {
		t.Fatalf("refresh successful task: %v", err)
	}
	var pending bool
	if err := pool.QueryRow(ctx, `SELECT status='succeeded' AND charged_points=0 AND quoted_points=0.44 AND reserved_points=0.44
		AND result_reference IS NOT NULL FROM public.generation_jobs WHERE id=$1`, one.JobID).Scan(&pending); err != nil || !pending || up.statements != 0 {
		var status, charged, quoted, reserved string
		_ = pool.QueryRow(ctx, `SELECT status,charged_points::text,quoted_points::text,reserved_points::text FROM public.generation_jobs WHERE id=$1`, one.JobID).Scan(&status, &charged, &quoted, &reserved)
		t.Fatalf("delivery state %s charged %s quoted %s reserved %s: %v", status, charged, quoted, reserved, err)
	}
	items, err := s.pendingReconciliation(ctx, "", "billing")
	if err != nil || len(items) != 1 || items[0].JobID != one.JobID {
		t.Fatalf("the production billing scope must pick up the observed task: %+v, %v", items, err)
	}
	for range 2 {
		if _, err := scheduledDispatch(ctx, s, buyer, key, dispatchRecord{JobID: one.JobID}, "billing"); err != nil {
			t.Fatalf("settle successful task: %v", err)
		}
	}
	items, err = s.pendingReconciliation(ctx, "", "billing")
	if err != nil || len(items) != 0 {
		t.Fatalf("confirmed and posted task must leave the billing queue: %+v, %v", items, err)
	}
	replayed, err := s.SubmitRawMedia(ctx, in)
	if err != nil || replayed.JobID != one.JobID || replayed.Status != "succeeded" || !replayed.Replayed || len(up.posts) != 1 || len(up.polls) != 1 || len(up.contents) != 1 || up.statements != 1 {
		t.Fatalf("result or replay mismatch: %+v %v", replayed, err)
	}
	if replayed.VideoURL == "" {
		t.Fatal("hosted video URL missing")
	}
	link, err := s.MediaURL(ctx, buyer, key, one.JobID)
	if err != nil || link != replayed.VideoURL {
		t.Fatalf("owned video URL unavailable: %v", err)
	}
	if _, err := s.MediaURL(ctx, buyer, "95000000-0000-4000-8000-000000000099", one.JobID); err == nil {
		t.Fatal("cross-Key video URL was returned")
	}
	if b, mime, err := s.Content(ctx, buyer, key, one.JobID); err != nil || len(b) == 0 || mime != "video/mp4" || len(up.contents) != 1 {
		t.Fatalf("authorized original video not downloadable: %s %v", mime, err)
	}
	in.IdempotencyKey = "video-failure"
	in.Body = json.RawMessage(`{"model":"` + offering + `","prompt":"failure","duration":11,"resolution":"1080p"}`)
	two, err := s.SubmitRawMedia(ctx, in)
	if err != nil || two.JobID == "" || two.JobID == one.JobID || len(up.posts) != 2 {
		t.Fatalf("custom request failed to dispatch: %+v %v", two, err)
	}
	if err := scheduledDelivery(ctx, s, buyer, key, two.JobID); err != nil {
		t.Fatalf("refresh failed task: %v", err)
	}
	if _, err := scheduledDispatch(ctx, s, buyer, key, dispatchRecord{JobID: two.JobID}, "billing"); err != nil && !errors.Is(err, ErrEvidence) {
		t.Fatal(err)
	}
	var ok bool
	err = pool.QueryRow(ctx, `SELECT one.status='succeeded' AND one.charged_points=0.66 AND one.quoted_points=0.44
		AND two.status='failed' AND two.charged_points=0 AND two.quoted_points=0.44 AND two.reserved_points=0
		AND w.available_points=9.34 AND w.reserved_points=0 AND k.consumed_points=0.66 AND k.reserved_points=0
		AND (SELECT count(*) FROM public.wallet_ledger WHERE source_id IN (one.id,two.id) AND entry_type='generation_charge')=1
		AND (SELECT count(*) FROM public.wallet_ledger WHERE source_id=two.id AND entry_type='generation_release'
		     AND delta_available=0.44 AND delta_reserved=-0.44)=1
		AND (SELECT count(*) FROM public.usage_records WHERE job_id=one.id AND user_charged_points=0.66 AND source='upstream_log')=1
		FROM public.generation_jobs one JOIN public.generation_jobs two ON two.user_id=one.user_id
		JOIN public.wallets w ON w.user_id=one.user_id JOIN public.api_keys k ON k.id=one.api_key_id
		WHERE one.id=$1 AND two.id=$2`, one.JobID, two.JobID).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("wrong final job, Key, wallet, or settlement ledger state: %v", err)
	}
}
