package generation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type mediaFixtureDB struct{ tx pgx.Tx }

func (db mediaFixtureDB) Begin(ctx context.Context) (pgx.Tx, error) { return db.tx.Begin(ctx) }

// This test uses only a disposable loopback database and rolls back all fixtures.
func TestMediaTaskProjectionPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not configured")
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
	if err = testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	const owner = "00000000-0000-0000-0000-000000000101"
	const other = "00000000-0000-0000-0000-000000000102"
	const op = "00000000-0000-0000-0000-000000000103"
	const offering = "00000000-0000-0000-0000-000000000104"
	const price = "00000000-0000-0000-0000-000000000105"
	const key = "00000000-0000-0000-0000-000000000106"
	const job = "00000000-0000-0000-0000-000000000107"
	const call = "00000000-0000-0000-0000-000000000108"
	const running = "00000000-0000-0000-0000-000000000109"
	const hosted = "00000000-0000-0000-0000-000000000111"
	const hostedCall = "00000000-0000-0000-0000-000000000112"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql, args...); e != nil {
			t.Fatalf("fixture: %v", e)
		}
	}
	// Synthetic read fixtures bypass admission triggers only inside this rollback-only transaction.
	exec(`SET LOCAL session_replication_role=replica`)
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,'mediaop','mediaop','test')`, op)
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,'mediauser','mediauser','test'),($2,'mediaother','mediaother','test')`, owner, other)
	exec(`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,status,revoked_at) VALUES($1,$2,'test','test',$3,0,'revoked',clock_timestamp())`, key, owner, make([]byte, 32))
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,status,created_by,updated_by) VALUES($1,'media-test','Media test','image_generation','unpublished',$2,$2)`, offering, op)
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by) VALUES($1,$2,1,'request','{}','points',clock_timestamp(),$3)`, price, offering, op)
	exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,result_reference,result_expires_at,model_billing_snapshot)
 VALUES($1,$2,$3,$4,$5,'image_generation','succeeded','media-test-1',$6,'{}',0,'aicost-direct-image',clock_timestamp()+interval '1 hour','{}')`, job, owner, key, offering, price, strings.Repeat("a", 64))
	raw, _ := json.Marshal(map[string]any{"Reference": "aicost-direct-image", "Expires": time.Now().UTC().Add(time.Hour), "direct_urls": []string{"https://assets.example.com/a.png", "https://assets.example.com/b.png"}})
	exec(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,status,provider,credential_scope,upstream_model_id,dispatch_constraints,observed_result,request_fingerprint)
 VALUES($1,$2,1,'succeeded','aicost','channel:aicost','test','{}',$3::jsonb,repeat('a',64))`, call, job, raw)
	exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,progress)
 VALUES($1,$2,$3,$4,$5,'video_generation','running','media-test-2',$6,'{}',0,'{"stage":"generating","percent":68,"cache_required":true,"updated_at":"2026-12-28T00:00:00Z"}')`, running, owner, key, offering, price, strings.Repeat("b", 64))
	assets, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://static.example.com", Results: true, Secret: []byte(strings.Repeat("s", 32))})
	if err != nil {
		t.Fatal(err)
	}
	files, err := assets.PutBatch(ctx, owner, hosted, []tempassets.Upload{
		{Field: "images", MIME: "image/png", Data: []byte("first")},
		{Field: "images", MIME: "image/png", Data: []byte("second")},
	})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,result_reference,result_expires_at,model_billing_snapshot)
 VALUES($1,$2,$3,$4,$5,'image_edit','succeeded','media-test-3',repeat('c',64),'{}',0,$6,clock_timestamp()+interval '1 hour','{}')`, hosted, owner, key, offering, price, files[0].URL)
	hostedRaw, _ := json.Marshal(observedGeneration{Reference: files[0].URL, Expires: &files[0].ExpiresAt, HostedExpires: &files[0].ExpiresAt, HostedImages: []string{files[0].URL, files[1].URL}})
	exec(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,status,provider,credential_scope,upstream_model_id,dispatch_constraints,observed_result,request_fingerprint)
 VALUES($1,$2,1,'succeeded','xiaoxiao','channel:xiaoxiao','test','{}',$3::jsonb,repeat('c',64))`, hostedCall, hosted, hostedRaw)
	svc := &Service{DB: mediaFixtureDB{tx}, ResultAssets: assets}
	reads := jobs.NewWithQueryer(pool, tx).WithMediaResults(svc)
	page, err := reads.UserList(ctx, owner, jobs.UserFilter{Type: "media"}, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items: %+v", page.Items)
	}
	byID := map[string]jobs.Generation{}
	for _, j := range page.Items {
		byID[j.ID] = j
	}
	done := byID[job]
	active := byID[running]
	hostedResult := byID[hosted].Result
	if hostedResult == nil || len(hostedResult.Outputs) != 2 || hostedResult.Outputs[1].URL != files[1].URL || hostedResult.Outputs[0].MIMEType != "image/png" {
		t.Fatalf("hosted: %+v", hostedResult)
	}
	if _, _, err := assets.DescribeResultURL(ctx, other, hosted, files[0].URL); err == nil {
		t.Fatal("foreign owner accepted signed result")
	}
	if _, _, err := assets.DescribeResultURL(ctx, owner, job, files[0].URL); err == nil {
		t.Fatal("foreign job accepted signed result")
	}
	images, err := svc.RawMediaImages(ctx, owner, key, hosted, RawImageEdit)
	if err != nil || len(images) != 2 || string(images[1]) != "second" {
		t.Fatalf("hosted image bytes: %q %v", images, err)
	}
	filtered, err := reads.UserList(ctx, owner, jobs.UserFilter{Type: "media", Status: "completed"}, "", 20)
	if err != nil || len(filtered.Items) != 2 || filtered.StatusCounts["completed"] != 2 || filtered.StatusCounts["in_progress"] != 1 {
		t.Fatalf("status filter: %+v %v", filtered, err)
	}
	if done.Status != "completed" || done.Result == nil || len(done.Result.Outputs) != 2 || done.Progress == nil || *done.Progress.Percent != 100 {
		t.Fatalf("completed: %+v", done)
	}
	if active.Status != "in_progress" || active.Progress == nil || active.Progress.Percent == nil || *active.Progress.Percent != 34 || active.Result != nil {
		t.Fatalf("running: %+v", active)
	}
	detail, err := reads.KeyDetail(ctx, owner, key, job)
	if err != nil || detail.Result == nil || len(detail.Result.Outputs) != 2 {
		t.Fatalf("key detail: %+v %v", detail, err)
	}
	if _, err = reads.KeyDetail(ctx, other, key, job); err == nil {
		t.Fatal("foreign owner can read job")
	}
	if result, err := svc.ResolveMediaResults(ctx, other, key, []string{job}); err != nil || len(result) != 0 {
		t.Fatalf("foreign batch: %+v %v", result, err)
	}
	if result, err := svc.ResolveMediaResults(ctx, owner, "00000000-0000-0000-0000-000000000110", []string{job}); err != nil || len(result) != 0 {
		t.Fatalf("foreign key batch: %+v %v", result, err)
	}
}
