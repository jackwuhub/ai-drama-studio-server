package generation

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type nativeVideoFixture struct {
	exactVideoFixture
	received []json.RawMessage
}

func (f *nativeVideoFixture) SubmitNativeVideo(_ context.Context, body json.RawMessage) (upstreammedia.VideoResult, error) {
	f.received = append(f.received, append(json.RawMessage(nil), body...))
	return upstreammedia.VideoResult{TaskID: "native-fixture-task", RequestID: "native-fixture-request", Status: "queued"}, nil
}

func (f *nativeVideoFixture) SubmitNativeImage(context.Context, json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	f.t.Fatal("unexpected image request")
	return upstreammedia.ImageResult{}, nil
}

// Runs only against the private PGlite fixture seeded by the video test runner.
func TestXiaoxiaoNativeVideoPassthroughPostgres(t *testing.T) {
	dir := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if dir == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("requires isolated video fixture")
	}
	cfg, err := pgxpool.ParseConfig("host=" + dir + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != dir || len(cfg.ConnConfig.Fallbacks) != 0 || dir[0] != '/' {
		t.Fatal("requires isolated Unix socket")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var isolated bool
	if err := pool.QueryRow(ctx, "SELECT isolated FROM public.xiaoxiao_video_test_marker").Scan(&isolated); err != nil || !isolated {
		t.Fatal("requires isolated fixture marker")
	}
	var offering, buyer string
	if err := pool.QueryRow(ctx, "SELECT offering_id::text,user_id::text FROM public.xiaoxiao_video_e2e_marker").Scan(&offering, &buyer); err != nil {
		t.Fatal(err)
	}
	const key = "95000000-0000-4000-8000-000000000078"
	if _, err := pool.Exec(ctx, "INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10) ON CONFLICT(user_id) DO UPDATE SET available_points=10", buyer); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode) VALUES ($1,$2,'fixture','fixture','\\x0102',5,'all')", key, buyer); err != nil {
		t.Fatal(err)
	}
	upstream := &nativeVideoFixture{exactVideoFixture: exactVideoFixture{t: t}}
	service := &Service{rawSourceResolver: func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}, DB: pool, XiaoxiaoOnly: true, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: upstream, XiaoxiaoStatement: upstream, XiaoxiaoQuotaPerCNY: 500000}}}
	in := RawMediaRequest{UserID: buyer, KeyID: key, Protocol: RawVideo, IdempotencyKey: "native-video-test", AcceptedModel: models.AcceptedModel{OfferingID: offering, LegacyID: offering}}
	in.Body = json.RawMessage(`{"model":"` + offering + `","prompt":"move","seconds":4,"aspect_ratio":"16:9","reference_images":["https://example.com/scene.png"],"vendor_option":{"enabled":true}}`)
	result, err := service.SubmitRawMedia(ctx, in)
	if err != nil || result.JobID == "" || len(upstream.received) != 1 {
		t.Fatalf("submit=%+v calls=%d err=%v", result, len(upstream.received), err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(upstream.received[0], &fields); err != nil || string(fields["seconds"]) != "4" ||
		string(fields["aspect_ratio"]) != `"16:9"` || fields["reference_images"] == nil || fields["resolution"] != nil || fields["vendor_option"] == nil {
		t.Fatalf("native fields changed: %s (%v)", upstream.received[0], err)
	}
}
