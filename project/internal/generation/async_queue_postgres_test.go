package generation

import (
	"context"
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

// Uses only a fresh, dedicated socket-only PostgreSQL instance. Never reads
// the project DATABASE_URL or production application configuration.
func TestAsyncQueueStorePostgres(t *testing.T) {
	socket := os.Getenv("ASYNC_QUEUE_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("ASYNC_QUEUE_TEST_SOCKET_DIR not configured")
	}
	if !filepath.IsAbs(socket) {
		t.Fatal("requires an absolute PostgreSQL Unix-socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("postgresql://isolated@localhost:59666/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = socket, nil
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var empty bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND to_regclass('public.users') IS NULL`).Scan(&empty); err != nil || !empty {
		t.Fatalf("test requires a fresh socket-only database: %v", err)
	}
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 102 {
		t.Fatalf("missing full migration set: %v", err)
	}
	slices.Sort(files)
	for _, path := range files {
		sql, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol)
			return err
		}); err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(path), err)
		}
	}
	uid := func(i int) string { return fmt.Sprintf("a770ff00-0000-4000-8000-%012d", i) }
	user, key, otherUser, otherKey, operator, offering, price := uid(1), uid(2), uid(3), uid(4), uid(5), uid(6), uid(7)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES
		($1,'queueuser','queueuser','fixture'),($2,'queueother','queueother','fixture')`, user, otherUser)
	exec(`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,model_access_mode) VALUES
		($1,$2,'queue','p1',decode('01','hex'),'all'),($3,$4,'other','p2',decode('02','hex'),'all')`, key, user, otherKey, otherUser)
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,'queueops','queueops','fixture')`, operator)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES($1,'fixture-model','Fixture model','text','channel:queue-fixture',$2,$2)`, offering, operator)
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by)
		VALUES($1,$2,1,'request','{"unit":"request","per_request":"1"}','points',clock_timestamp(),$3)`, price, offering, operator)
	store := AsyncQueueStore{DB: pool, Capacity: AsyncQueueCapacity{Global: 202, PerUser: 201}}
	makeItem := func(i int, owner, keyID string) AsyncQueueIntake {
		return AsyncQueueIntake{ID: uid(1000 + i), UserID: owner, KeyID: keyID, OfferingID: offering,
			ItemKey: fmt.Sprintf("item-%d", i), Fingerprint: strings.Repeat("a", 64), Protocol: string(TextOpenAI), QuotaScope: "queue-fixture",
			AcceptanceSnapshot: []byte(`{"fixture":true}`), PayloadEnvelope: []byte("opaque"), MaxWait: time.Hour, IdempotencyTTL: 2 * time.Hour}
	}

	// 201 real inserts; caller timeout/retry needs no duplicate queue slot.
	ids := make([]string, 0, 201)
	for i := 0; i < 201; i++ {
		in := makeItem(i, user, key)
		got, err := store.Enqueue(ctx, in)
		if err != nil || got.ID != in.ID || got.Replayed {
			t.Fatalf("enqueue %d: %+v %v", i, got, err)
		}
		ids = append(ids, in.ID)
	}
	first := makeItem(0, user, key)
	if replay, err := store.FindReplay(ctx, user, key, first.ItemKey, first.Fingerprint); err != nil || !replay.Replayed || replay.ID != first.ID {
		t.Fatalf("find replay: %+v %v", replay, err)
	}
	if replay, err := store.Enqueue(ctx, first); err != nil || !replay.Replayed || replay.ID != first.ID {
		t.Fatalf("full queue replay: %+v %v", replay, err)
	}
	rebound := first
	rebound.ID, rebound.OfferingID = uid(9997), uid(9998)
	if replay, err := store.Enqueue(ctx, rebound); err != nil || !replay.Replayed || replay.ID != first.ID {
		t.Fatalf("identical retry after model alias rebound: %+v %v", replay, err)
	}
	var pinned string
	if err := pool.QueryRow(ctx, `SELECT offering_id::text FROM public.async_text_queue WHERE id=$1`, first.ID).Scan(&pinned); err != nil || pinned != offering {
		t.Fatalf("replay changed original offering: %s %v", pinned, err)
	}
	first.Fingerprint = strings.Repeat("b", 64)
	if _, err := store.Enqueue(ctx, first); !errors.Is(err, ErrAsyncQueueConflict) {
		t.Fatalf("conflicting item: %v", err)
	}
	if _, err := store.Enqueue(ctx, makeItem(201, user, key)); !errors.Is(err, ErrAsyncQueueFull) {
		t.Fatalf("per-user cap: %v", err)
	}
	if _, err := store.Enqueue(ctx, makeItem(201, otherUser, otherKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enqueue(ctx, makeItem(202, otherUser, otherKey)); !errors.Is(err, ErrAsyncQueueFull) {
		t.Fatalf("global cap: %v", err)
	}
	if statuses, err := store.BatchStatus(ctx, user, key, ids); err != nil || len(statuses) != 201 || statuses[0].Status != "platform_queued" {
		t.Fatalf("batch statuses: %d %v", len(statuses), err)
	}

	firstClaim, err := store.Claim(ctx, time.Minute)
	if err != nil || firstClaim.ID != ids[0] {
		t.Fatalf("first claim: %+v %v", firstClaim, err)
	}
	secondClaim, err := store.Claim(ctx, time.Minute)
	if err != nil || secondClaim.UserID != otherUser {
		t.Fatalf("other user should get a turn: %+v %v", secondClaim, err)
	}
	if err := store.ReleaseClaim(ctx, firstClaim); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.Claim(ctx, time.Minute)
	if err != nil || replacement.ID != firstClaim.ID || replacement.Token == firstClaim.Token {
		t.Fatalf("reclaimed: %+v %v", replacement, err)
	}
	if err := store.FailClaim(ctx, firstClaim, "MUST_NOT_WIN"); !errors.Is(err, ErrAsyncClaimLost) {
		t.Fatalf("stale worker override: %v", err)
	}

	// Before any normal job/call exists, no result or handoff is possible.
	if _, err := store.ReadResult(ctx, user, key, replacement.ID); !errors.Is(err, ErrAsyncResultPending) {
		t.Fatalf("queue not yet delivered: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return HandoffAsyncClaimTx(ctx, tx, replacement)
	}); !errors.Is(err, ErrAsyncClaimLost) {
		t.Fatalf("handoff without generation intent: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := LockAsyncClaimTx(ctx, tx, replacement); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
			VALUES($1,$2,$3,$4,$5,'text','submitting','fixture-generated',$6,'{}',0)`, replacement.ID, user, key, offering, price, replacement.Fingerprint); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint)
			VALUES($1,$2,1,'channel:queue-fixture','fixture-model','submitting',$3)`, uid(8), replacement.ID, replacement.Fingerprint); err != nil {
			return err
		}
		if err := HandoffAsyncClaimTx(ctx, tx, replacement); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE public.generation_jobs SET status='succeeded' WHERE id=$1`, replacement.ID)
	if statuses, err := store.BatchStatus(ctx, user, key, []string{replacement.ID}); err != nil || len(statuses) != 1 || statuses[0].DeliveredAt != nil || statuses[0].ResultState != "unavailable" {
		t.Fatalf("billing success must not manufacture text delivery: %+v %v", statuses, err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return SaveAsyncTextResultTx(ctx, tx, replacement.ID, []byte("complete-opaque"), time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return SaveAsyncTextResultTx(ctx, tx, replacement.ID, []byte("must-not-replace"), time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ReadResult(ctx, user, key, replacement.ID); err != nil || string(result.Envelope) != "complete-opaque" {
		t.Fatalf("committed complete result: %+v %v", result, err)
	}
	if _, err := store.ReadResult(ctx, otherUser, otherKey, replacement.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("foreign result leaked: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.async_text_results SET body_envelope=NULL WHERE job_id=$1`, replacement.ID); err == nil {
		t.Fatal("premature result purge accepted")
	}
	exec(`UPDATE public.api_keys SET status='revoked',revoked_at=clock_timestamp() WHERE id=$1`, key)
	if _, err := store.Enqueue(ctx, makeItem(202, user, key)); !errors.Is(err, ErrAdmission) {
		t.Fatalf("revoked Key could insert: %v", err)
	}
	if _, err := store.ReadResult(ctx, user, key, replacement.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revoked Key result leaked: %v", err)
	}
	if _, err := store.ReadResult(ctx, user, "", replacement.ID); err != nil {
		t.Fatalf("session owner lost history: %v", err)
	}
	// Replace the disposable result fixture with an already-aged row. The
	// normal writer and retention trigger never backdate live deliveries.
	exec(`DELETE FROM public.async_text_results WHERE job_id=$1`, replacement.ID)
	exec(`INSERT INTO public.async_text_results(job_id,body_envelope,delivered_at,expires_at)
		VALUES($1,decode('aa','hex'),statement_timestamp()-interval '2 minutes',statement_timestamp()-interval '1 minute')`, replacement.ID)
	if _, err := store.ReadResult(ctx, user, "", replacement.ID); !errors.Is(err, ErrAsyncResultExpired) {
		t.Fatalf("expired bytes readable before cleanup: %v", err)
	}
	if n, err := store.ExpireResults(ctx, 1); err != nil || n != 1 {
		t.Fatalf("retention did not purge expired body: %d %v", n, err)
	}
	if n, err := store.ExpireResults(ctx, 1); err != nil || n != 0 {
		t.Fatalf("retention is not idempotent: %d %v", n, err)
	}
	if statuses, err := store.BatchStatus(ctx, user, "", []string{replacement.ID}); err != nil || len(statuses) != 1 || statuses[0].Status != "succeeded" || statuses[0].DeliveredAt == nil || statuses[0].ResultState != "expired" {
		t.Fatalf("purging bytes must retain delivery and settlement history: %+v %v", statuses, err)
	}

	// Two processes competing for a single real capacity slot cannot overfill.
	start := make(chan struct{})
	finished := make(chan error, 2)
	for i := range 2 {
		go func(i int) {
			<-start
			_, err := store.Enqueue(ctx, makeItem(203+i, otherUser, otherKey))
			finished <- err
		}(i)
	}
	close(start)
	var accepted, refused int
	for range 2 {
		switch err := <-finished; {
		case err == nil:
			accepted++
		case errors.Is(err, ErrAsyncQueueFull):
			refused++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || refused != 1 {
		t.Fatalf("capacity race: accepted=%d rejected=%d", accepted, refused)
	}

	quota, err := store.TryTextQuota(ctx, "test-quota", 10*time.Second, TextQuotaRealtime)
	if err != nil || quota != 0 {
		t.Fatalf("first quota permit: %v %v", quota, err)
	}
	if err := store.DeferTextQuota(ctx, "test-quota", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.DeferTextQuota(ctx, "test-quota", time.Second); err != nil {
		t.Fatal(err)
	}
	otherInstance := AsyncQueueStore{DB: pool}
	const realtimeScope = "realtime-200rps"
	for i, instance := range []AsyncQueueStore{store, otherInstance} {
		queue := newRealtimeTextQueue(2)
		if err := queue.wait(ctx, ctx, realtimeTextWait, func(ctx context.Context) (time.Duration, error) {
			return instance.TryTextQuota(ctx, realtimeScope, 5*time.Millisecond, TextQuotaRealtime)
		}); err != nil {
			t.Fatalf("realtime instance %d did not obtain a permit: %v", i, err)
		}
	}
	var exactSpacing bool
	if err := pool.QueryRow(ctx, `SELECT next_start_at-updated_at=interval '5 milliseconds' FROM public.text_dispatch_quota WHERE quota_scope=$1`, realtimeScope).Scan(&exactSpacing); err != nil || !exactSpacing {
		t.Fatalf("200 rps spacing was not stored in the shared bucket: %v, %v", exactSpacing, err)
	}
	quota, err = otherInstance.TryTextQuota(ctx, "test-quota", 10*time.Second, TextQuotaAsync)
	if err != nil || quota < 50*time.Second {
		t.Fatalf("persisted provider cooldown shortened: %v %v", quota, err)
	}
	const rollbackScope = "handoff-quota"
	if err := store.MarkTextQuotaDemand(ctx, rollbackScope, TextQuotaAsync); err != nil {
		t.Fatal(err)
	}
	stopHandoff := errors.New("rollback queued admission")
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if delay, err := TryTextQuotaTx(ctx, tx, rollbackScope, 10*time.Second, TextQuotaAsync); err != nil || delay != 0 {
			return fmt.Errorf("quota should be granted within the admission transaction: %v %w", delay, err)
		}
		return stopHandoff
	}); !errors.Is(err, stopHandoff) {
		t.Fatal(err)
	}
	var retainedDemand bool
	if err := pool.QueryRow(ctx, `SELECT async_waiter_at>'-infinity' FROM public.text_dispatch_quota WHERE quota_scope=$1`, rollbackScope).Scan(&retainedDemand); err != nil || !retainedDemand {
		t.Fatalf("handoff rollback erased the separately committed demand: %t %v", retainedDemand, err)
	}
	if delay, err := otherInstance.TryTextQuota(ctx, rollbackScope, 10*time.Second, TextQuotaAsync); err != nil || delay != 0 {
		t.Fatalf("rolled-back permit leaked: %v %v", delay, err)
	}

	// Advance only the timing boundary in this isolated fixture, not the
	// committed streak or recent demand. Alternate DB callers to model nodes.
	const fairScope = "queue-fixture"
	for i := 0; i < 3; i++ {
		if err := otherInstance.MarkTextQuotaDemand(ctx, fairScope, TextQuotaAsync); err != nil {
			t.Fatal(err)
		}
		if delay, err := store.TryTextQuota(ctx, fairScope, time.Second, TextQuotaRealtime); err != nil || delay != 0 {
			t.Fatalf("realtime permit %d: %s %v", i, delay, err)
		}
		exec(`UPDATE public.text_dispatch_quota SET next_start_at=clock_timestamp() WHERE quota_scope=$1`, fairScope)
	}
	if delay, err := store.TryTextQuota(ctx, fairScope, time.Second, TextQuotaRealtime); err != nil || delay <= 0 {
		t.Fatalf("continuous realtime traffic bypassed async fairness: %s %v", delay, err)
	}
	if delay, err := otherInstance.TryTextQuota(ctx, fairScope, time.Second, TextQuotaAsync); err != nil || delay != 0 {
		t.Fatalf("async turn not granted: %s %v", delay, err)
	}
	exec(`UPDATE public.text_dispatch_quota SET next_start_at=clock_timestamp() WHERE quota_scope=$1`, fairScope)
	if delay, err := otherInstance.TryTextQuota(ctx, fairScope, time.Second, TextQuotaAsync); err != nil || delay <= 0 {
		t.Fatalf("async traffic bypassed the realtime turn: %s %v", delay, err)
	}
	if delay, err := store.TryTextQuota(ctx, fairScope, time.Second, TextQuotaRealtime); err != nil || delay != 0 {
		t.Fatalf("realtime turn not granted: %s %v", delay, err)
	}
	if err := store.DeferTextQuota(ctx, fairScope, time.Minute); err != nil {
		t.Fatal(err)
	}
	if claim, err := store.Claim(ctx, time.Second); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("blocked scope was still claimed: %s %v", claim.ID, err)
	}
	// Give this assertion its own capacity configuration rather than mutate
	// unrelated queue rows: quota cooldown isn't a reason to reject intake.
	room := AsyncQueueStore{DB: pool, Capacity: AsyncQueueCapacity{Global: 500, PerUser: 500}}
	independent := makeItem(210, otherUser, otherKey)
	independent.QuotaScope = "independent-quota"
	if _, err := room.Enqueue(ctx, independent); err != nil {
		t.Fatal(err)
	}
	independentClaim, err := store.Claim(ctx, time.Second)
	if claim := independentClaim; err != nil || claim.ID != independent.ID {
		t.Fatalf("cooldown affected another scope: %s %v", claim.ID, err)
	}
	// Backdate only this private fixture, so expiry races against a claimed
	// row without a sleep or changing the database clock.
	exec(`UPDATE public.async_text_queue SET queued_at=statement_timestamp()-interval '2 minutes',
		queue_expires_at=statement_timestamp()-interval '1 second',claim_until=statement_timestamp()-interval '1 second' WHERE id=$1`, independent.ID)
	if n, err := store.Expire(ctx, 1); err != nil || n != 1 {
		t.Fatalf("expiry sweep: %d %v", n, err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return LockAsyncClaimTx(ctx, tx, independentClaim) }); !errors.Is(err, ErrAsyncClaimLost) {
		t.Fatalf("expired worker can still hand off: %v", err)
	}
	if statuses, err := store.BatchStatus(ctx, otherUser, otherKey, []string{independent.ID}); err != nil || len(statuses) != 1 || statuses[0].Status != "failed" || statuses[0].FailureCode != "ASYNC_QUEUE_TIMEOUT" || statuses[0].FailedAt == nil || statuses[0].DeliveredAt != nil {
		t.Fatalf("expired queue outcome: %+v %v", statuses, err)
	}
	var safeExpiry bool
	if err := pool.QueryRow(ctx, `SELECT q.payload_envelope IS NULL AND NOT EXISTS(SELECT 1 FROM public.generation_jobs WHERE id=q.id)
		AND NOT EXISTS(SELECT 1 FROM public.wallet_ledger WHERE source_id=q.id) FROM public.async_text_queue q WHERE q.id=$1`, independent.ID).Scan(&safeExpiry); err != nil || !safeExpiry {
		t.Fatalf("expiry retained request payload or created generation/ledger records: %t %v", safeExpiry, err)
	}
	if replay, err := room.Enqueue(ctx, independent); err != nil || !replay.Replayed || replay.ID != independent.ID {
		t.Fatalf("expiry must not permit resubmission under the same key: %+v %v", replay, err)
	}
	exec(`UPDATE public.text_dispatch_quota SET blocked_until=clock_timestamp() WHERE quota_scope=$1`, fairScope)
	if claim, err := store.Claim(ctx, time.Second); err != nil || claim.QuotaScope != fairScope {
		t.Fatalf("original scope did not resume: %s %v", claim.QuotaScope, err)
	}
}
