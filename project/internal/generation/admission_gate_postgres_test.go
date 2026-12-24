package generation

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdmissionGateKeepsPoolAvailablePostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not set")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	const lockID = 761923045
	if _, err := blocker.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(lockID)); err != nil {
		t.Fatal(err)
	}
	work, stop := context.WithCancel(ctx)
	var gate admissionGate
	var workers sync.WaitGroup
	entered := make(chan struct{}, 1)
	for range 30 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			release, _, err := gate.acquire(work, "same-user")
			if err != nil {
				return
			}
			defer release()
			tx, err := pool.Begin(work)
			if err != nil {
				return
			}
			defer tx.Rollback(context.Background())
			select {
			case entered <- struct{}{}:
			default:
			}
			_, _ = tx.Exec(work, "SELECT pg_advisory_xact_lock($1)", int64(lockID))
		}()
	}
	defer func() {
		stop()
		workers.Wait()
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("admission did not acquire a connection")
	}
	// Another user's work can still obtain a connection while the first
	// user's admission is blocked on its database lock.
	release, _, err := gate.acquire(ctx, "other-user")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ping, stopPing := context.WithTimeout(ctx, time.Second)
	defer stopPing()
	if err := pool.Ping(ping); err != nil {
		t.Fatalf("unrelated request could not use pool: %v", err)
	}
	if got := pool.Stat().AcquiredConns(); got > 2 {
		t.Fatalf("same user occupied %d connections", got)
	}
}
