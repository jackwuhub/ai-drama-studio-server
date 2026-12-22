package jobs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAsyncJobsProjectionPostgres(t *testing.T) {
	socket := os.Getenv("ASYNC_JOBS_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("ASYNC_JOBS_TEST_SOCKET_DIR not configured")
	}
	if !filepath.IsAbs(socket) {
		t.Fatal("expected absolute Unix socket directory")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig("postgresql://postgres@localhost:6449/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = socket, nil
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var disposable bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND to_regclass('public.users') IS NULL`).Scan(&disposable); err != nil || !disposable {
		t.Fatal("test requires a fresh socket-only PostgreSQL instance")
	}
	// All writes are rolled back even if one of the assertions fails.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 102 {
		t.Fatal("missing migrations")
	}
	slices.Sort(files)
	s := NewWithQueryer(pool, tx)
	id := func(n int) string { return fmt.Sprintf("ff08cafe-0000-4000-8000-%012d", n) }
	u, foreign, k, otherKey, operator, offering, price := id(1), id(2), id(3), id(4), id(5), id(6), id(7)
	for _, file := range files {
		if strings.HasPrefix(filepath.Base(file), "000102_") {
			// Reader starts before migration, then sees the additive schema without restart.
			legacy, err := s.UserList(ctx, u, UserFilter{Type: MediaOrAsyncText, IncludeSummary: true}, "", 10)
			if err != nil || legacy.Summary == nil || legacy.Summary.PlatformQueued != nil || len(legacy.Items) != 0 {
				t.Fatalf("legacy projection: %+v %v", legacy, err)
			}
		}
		migration, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, string(migration), pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(file), err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES
	 ($1,'jobsreader','jobsreader','fixture'),($2,'jobsforeign','jobsforeign','fixture')`, u, foreign)
	exec(`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,model_access_mode) VALUES
	 ($1,$2,'jobs','job1',decode('01','hex'),'all'),($3,$4,'foreign','job2',decode('02','hex'),'all')`, k, u, otherKey, foreign)
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'jobsops','jobsops','fixture')`, operator)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
	 VALUES($1,'fixture-model','Fixture model','text','channel:jobs-fixture',$2,$2)`, offering, operator)
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by)
	 VALUES($1,$2,1,'request','{"unit":"request","per_request":"1"}','points',clock_timestamp(),$3)`, price, offering, operator)
	failed, queued, handed, expired, legacy, stranger := id(10), id(11), id(12), id(13), id(14), id(15)
	now := time.Now().UTC().Truncate(time.Microsecond)
	gen := func(gid, status string) {
		exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
		 VALUES($1,$2,$3,$4,$5,'text',$6,$7,repeat('a',64),'{}',0)`, gid, u, k, offering, price, status, gid)
	}
	gen(handed, "succeeded") // Without a body, legacy projection wrongly infers delivery.
	gen(expired, "running")
	gen(legacy, "queued")
	insert := func(qid, user, key, status string, at time.Time) {
		var handoff, reason *string
		var failedAt *time.Time
		var envelope []byte
		switch status {
		case "handed_off":
			handoff = &qid
		case "failed":
			v := "ASYNC_QUEUE_TIMEOUT"
			reason, failedAt = &v, &now
		default:
			envelope = []byte("protected intake")
		}
		exec(`INSERT INTO public.async_text_queue(id,user_id,api_key_id,offering_id,item_key,request_fingerprint,protocol,quota_scope,
		 acceptance_snapshot,queued_at,queue_expires_at,idempotency_until,status,handoff_job_id,failure_code,failed_at,payload_envelope)
		 VALUES($1,$2,$3,$4,$5,repeat('a',64),'openai','fixture','{"fixture":true}',$6,$7,$8,$9,$10,$11,$12,$13)`,
			qid, user, key, offering, qid, at, at.Add(time.Hour), at.Add(2*time.Hour), status, handoff, reason, failedAt, envelope)
	}
	insert(queued, u, k, "pending", now.Add(-time.Minute))
	insert(failed, u, k, "failed", now.Add(-2*time.Minute))
	insert(handed, u, k, "handed_off", now.Add(-3*time.Minute))
	insert(expired, u, k, "handed_off", now.Add(-4*time.Minute))
	insert(stranger, foreign, otherKey, "pending", now)
	exec(`INSERT INTO public.async_text_results VALUES($1,decode('aa','hex'),$2,$3)`, expired, now.Add(-time.Minute), now.Add(-time.Second))
	exec(`UPDATE public.async_text_results SET body_envelope=NULL WHERE job_id=$1`, expired)

	f := UserFilter{Type: MediaOrAsyncText, IncludeSummary: true, APIKeyID: k}
	a, err := s.UserList(ctx, u, f, "", 2)
	if err != nil || len(a.Items) != 2 || a.Items[0].ID != queued || a.Items[0].Status != PlatformQueued || a.Items[0].ActualChargedPoints != nil || a.Items[0].SettlementStatus != "not_applicable" || a.Items[1].StatusReason != "ASYNC_QUEUE_TIMEOUT" || a.NextCursor == "" || a.Summary == nil || a.Summary.All != 4 || a.Summary.PlatformQueued == nil || *a.Summary.PlatformQueued != 1 || a.StatusCounts[PlatformQueued] != 1 {
		t.Fatalf("first scoped page: %+v %v", a, err)
	}
	b, err := s.UserList(ctx, u, f, a.NextCursor, 2)
	if err != nil || len(b.Items) != 2 || b.Items[0].ID != handed || b.Items[0].Status != "succeeded" || b.Items[0].DeliveryStatus != "unconfirmed" || b.Items[0].ResultState != "unavailable" || b.Items[1].ID != expired || b.Items[1].DeliveryStatus != "delivered" || b.Items[1].ResultState != "expired" || b.NextCursor != "" {
		t.Fatalf("second scoped page (dedup and delivery): %+v %v", b, err)
	}
	media, err := s.UserList(ctx, u, UserFilter{Type: "media", IncludeSummary: true}, "", 20)
	if err != nil || len(media.Items) != 0 || media.Summary.PlatformQueued == nil || *media.Summary.PlatformQueued != 0 {
		t.Fatalf("strict media / capability marker: %+v %v", media, err)
	}
	if job, err := s.UserDetail(ctx, u, legacy); err != nil || job.Status != "queued" || job.AsyncText {
		t.Fatalf("legacy queue changed: %+v %v", job, err)
	}
	if job, err := s.KeyDetail(ctx, u, k, queued); err != nil || job.Status != PlatformQueued || job.QueuedAt == nil || job.QueueExpiresAt == nil {
		t.Fatalf("key detail: %+v %v", job, err)
	}
	if _, err := s.UserDetail(ctx, foreign, queued); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner can see queue: %v", err)
	}
	if _, err := s.KeyDetail(ctx, u, otherKey, queued); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign key can see queue: %v", err)
	}
	failures, err := s.UserList(ctx, u, UserFilter{Type: "text", Status: PlatformQueueFailed}, "", 10)
	if err != nil || len(failures.Items) != 1 || failures.Items[0].ID != failed || failures.Items[0].Status != "failed" {
		t.Fatalf("queue failure filter included a different status: %+v %v", failures, err)
	}
	for _, tc := range []struct{ id, filter, status, delivery string }{
		{queued, PlatformQueued, PlatformQueued, "pending"}, {failed, PlatformQueueFailed, "failed", "failed"},
	} {
		p, err := s.AdminList(ctx, AdminFilter{Username: "jobsreader", Status: tc.filter}, "", 10)
		if err != nil || len(p.Items) != 1 || p.Items[0].ID != tc.id || p.Items[0].Status != tc.status || p.Items[0].DeliveryStatus != tc.delivery || p.Items[0].Refundable || p.Items[0].UpstreamConsumeRaw != nil {
			t.Fatalf("admin filter %s: %+v %v", tc.filter, p, err)
		}
		job, err := s.AdminGenerationDetail(ctx, tc.id)
		if err != nil || job.Status != tc.status || job.DeliveryStatus != tc.delivery || job.UpstreamRequestID != "" || job.CanClose || job.CanManuallySettle {
			t.Fatalf("admin detail: %+v %v", job, err)
		}
	}
	adminHanded, err := s.AdminGenerationDetail(ctx, handed)
	if err != nil || adminHanded.DeliveryStatus != "unconfirmed" || adminHanded.ResultState != "unavailable" || adminHanded.CanManuallySettle {
		t.Fatalf("billing-only admin state misrepresented delivery: %+v %v", adminHanded, err)
	}
	adminExpired, err := s.AdminGenerationDetail(ctx, expired)
	if err != nil || adminExpired.DeliveryStatus != "delivered" || adminExpired.ResultState != "expired" || adminExpired.DeliveredAt == nil || adminExpired.ResultExpiresAt == nil {
		t.Fatalf("retention reset admin delivery metadata: %+v %v", adminExpired, err)
	}
	exec(`UPDATE public.api_keys SET status='revoked',revoked_at=clock_timestamp() WHERE id=$1`, k)
	if _, err := s.KeyDetail(ctx, u, k, queued); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked key can see queue: %v", err)
	}
	if _, err := s.KeyDetail(ctx, u, k, handed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked key can see handed-off task: %v", err)
	}
	if item, err := s.UserDetail(ctx, u, queued); err != nil || item.Status != PlatformQueued {
		t.Fatalf("owner cannot see queued task after Key revoked: %+v %v", item, err)
	}
}
