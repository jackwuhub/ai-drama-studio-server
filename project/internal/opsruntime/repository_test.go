package opsruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresRuntime(t *testing.T) {
	url := os.Getenv("OPS_RUNTIME_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set OPS_RUNTIME_TEST_DATABASE_URL to an empty local integration database")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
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
	var empty bool
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public')`).Scan(&empty); err != nil || !empty {
		t.Fatal("an empty disposable database is required", err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("migrations unavailable", err)
	}
	for _, path := range append(files, "../opsstats/testdata/seed.sql") {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(b))
	}
	exec(`UPDATE public.generation_jobs SET created_at=statement_timestamp()-interval '60 seconds',
	 submitted_at=statement_timestamp()-interval '50 seconds',completed_at=statement_timestamp()-interval '40 seconds'
	 WHERE id='00000000-0000-0000-0000-000000000011'`)
	r := New(tx)
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT GREATEST(clock_timestamp(), date_trunc('day', now(), 'Asia/Shanghai') + interval '1 minute')`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	stability, err := r.Stability(ctx, now)
	const offering = "00000000-0000-0000-0000-000000000003"
	if err != nil || stability.Finished != 3 || len(stability.Models) != 1 || stability.Models[0].OfferingID != offering || stability.Models[0].ModelName != "Test Model" || stability.Models[0].Failed != 1 || stability.Models[0].Finished != 3 || stability.To.Sub(stability.From) != 24*time.Hour {
		t.Fatalf("unexpected stability: %+v %v", stability, err)
	}
	timing, err := r.Timing(ctx)
	if err != nil || timing.SubmitSamples != 1 || timing.SubmitP95Seconds == nil || *timing.SubmitP95Seconds != 10 || timing.OldestWaitingAt == nil {
		t.Fatalf("unexpected queue timing: %+v %v", timing, err)
	}
	if timing.ReservedPoints != "0.000000" || timing.ReservedJobs != 0 || timing.ObservedPending != 0 {
		t.Fatalf("unexpected live wallet/reconciliation snapshot: %+v", timing)
	}
	failed, err := r.Recent(ctx, "failed")
	if err != nil || len(failed) != 1 || failed[0].OfferingID != offering || failed[0].Settlement != "not_charged" || failed[0].ChargedPoints != nil {
		t.Fatalf("unexpected failure filter: %+v %v", failed, err)
	}
	pending, err := r.Recent(ctx, "settlement_pending")
	if err != nil || len(pending) != 1 || pending[0].Settlement != "pending" {
		t.Fatalf("unexpected settlement filter: %+v %v", pending, err)
	}
	all, err := r.Recent(ctx, "all")
	if err != nil || len(all) < 3 {
		t.Fatalf("unexpected all: %+v %v", all, err)
	}
	for _, j := range all {
		if j.ID == "00000000-0000-0000-0000-000000000011" {
			if j.Settlement != "charged" || j.ChargedPoints == nil || *j.ChargedPoints != "10.000000" || j.ElapsedSeconds == nil || *j.ElapsedSeconds != 20 || j.ReservedPoints != "0.000000" || j.PrepaidPoints != "0.000000" {
				t.Fatalf("not ledger charge/end-to-end time: %+v", j)
			}
			return
		}
	}
	t.Fatal("charged task missing")
}
