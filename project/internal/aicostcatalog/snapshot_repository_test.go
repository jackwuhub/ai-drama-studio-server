package aicostcatalog

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAICostCandidateSnapshotsPG(t *testing.T) {
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-upstream-catalog-cache.mjs")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected a private disposable socket directory")
	}
	ctx := t.Context()
	config, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Host = dir
	// The PGlite socket server shares a backend even across client restarts.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	openPool := func() *pgxpool.Pool {
		t.Helper()
		pool, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		var marker bool
		if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
			t.Fatalf("not the isolated database: %v", err)
		}
		return pool
	}
	pool := openPool()
	ref := strings.Repeat("a", 64)
	store := NewSnapshots(pool, ref)
	latest := func(s *Snapshots) Snapshot {
		t.Helper()
		got, err := s.Latest(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	assertPending := func(s Snapshot) {
		t.Helper()
		if !s.ObservedAt.IsZero() || s.Candidates == nil || len(s.Candidates) != 0 {
			t.Fatalf("expected an empty pending snapshot: %+v", s)
		}
	}
	assertPending(latest(store))
	input := snapshotTestSource{ids: []string{"gpt-image-2", "unknown-model"}, raw: snapshotFixtureCatalog}
	if err := refreshSnapshot(ctx, input, store); err != nil {
		t.Fatal(err)
	}
	first := latest(store)
	if first.ObservedAt.IsZero() || len(first.Candidates) != 2 || first.Candidates[0].Kind != KindImage {
		t.Fatalf("unexpected first snapshot: %+v", first)
	}
	var saved string
	if err := pool.QueryRow(ctx, `SELECT candidates::text FROM public.aicost_candidate_snapshots WHERE credential_ref=$1`, ref).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"private-description", "description", "model_price", "group_ratios", "secret-group", "distributor-only", ref} {
		if strings.Contains(saved, value) {
			t.Errorf("persisted a restricted value or field: %q", value)
		}
	}
	pool.Close()
	// Close every connection belonging to the original API process and start
	// a new store with only the same configured reference and database.
	pool = openPool()
	store = NewSnapshots(pool, ref)
	for _, failed := range []snapshotTestSource{
		{idsErr: errors.New("visibility unavailable")},
		{ids: []string{"partial"}, catalogErr: errors.New("distributor unavailable")},
		{ids: []string{"partial"}, raw: `{"success":false}`},
	} {
		if err := refreshSnapshot(ctx, failed, store); err == nil {
			t.Fatal("accepted an incomplete refresh")
		}
		if got := latest(store); !reflect.DeepEqual(got, first) {
			t.Fatalf("failure lost prior snapshot after restart: %+v", got)
		}
	}
	if err := store.save(ctx, Snapshot{ObservedAt: first.ObservedAt.Add(-time.Second), Candidates: []Candidate{}}); err != nil {
		t.Fatal(err)
	}
	if got := latest(store); !reflect.DeepEqual(got, first) {
		t.Fatalf("older overlapping update replaced newer observation: %+v", got)
	}
	rotated := NewSnapshots(pool, strings.Repeat("b", 64))
	assertPending(latest(rotated))
	if err := refreshSnapshot(ctx, snapshotTestSource{idsErr: errors.New("rotated credential unavailable")}, rotated); err == nil {
		t.Fatal("accepted failed rotation refresh")
	}
	assertPending(latest(rotated))
	input.ids = []string{}
	if err := refreshSnapshot(ctx, input, rotated); err != nil {
		t.Fatal(err)
	}
	if got := latest(rotated); got.ObservedAt.IsZero() || got.Candidates == nil || len(got.Candidates) != 0 {
		t.Fatalf("successful empty visibility did not establish a snapshot: %+v", got)
	}
	if got := latest(store); !reflect.DeepEqual(got, first) {
		t.Fatalf("rotated observation changed previous credential's row: %+v", got)
	}
}
