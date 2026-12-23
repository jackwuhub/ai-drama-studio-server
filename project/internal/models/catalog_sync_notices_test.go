package models

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAICostCatalogExplicitlyPartial(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		partial     bool
	}{
		{"ordinary distributor response", ``, false},
		{"matching total is not negative evidence", `,"total":1,"next_cursor":null`, false},
		{"nonterminal page", `,"has_more":true`, true},
		{"opaque continuation", `,"next_cursor":"next"`, true},
		{"too few items", `,"total_count":2`, true},
		{"invalid explicit count", `,"total":"1"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := json.RawMessage(`{"success":true,"data":{"catalog_version":"v1","models":[{"model_name":"alpha"}]` + tc.extra + `}}`)
			if got := aicostCatalogExplicitlyPartial(payload); got != tc.partial {
				t.Fatalf("aicostCatalogExplicitlyPartial = %t, want %t", got, tc.partial)
			}
		})
	}
}

func TestAICostCatalogRejectsConflictingEnvelopeCount(t *testing.T) {
	for _, tc := range []struct {
		extra   string
		partial bool
	}{
		{`,"total_count":2`, true},
		{`,"total":0`, true},
		{`,"total":1,"total_count":2`, true},
		{`,"total":1`, false},
	} {
		payload := json.RawMessage(`{"success":true,"data":{"catalog_version":"v1","models":[{"model_name":"alpha"}],"total":1}` + tc.extra + `}`)
		if got := aicostCatalogExplicitlyPartial(payload); got != tc.partial {
			t.Fatalf("root metadata %s: partial=%t, want %t", tc.extra, got, tc.partial)
		}
	}
}

func TestCatalogSyncNoticeEpisodeAndRecovery(t *testing.T) {
	const accepted = catalogSyncAccepted
	const failed = catalogSyncFailed
	const coverage = catalogSyncCoverageUnverified
	for _, tc := range []struct{ previous, next, want string }{
		{"", accepted, ""}, {accepted, accepted, ""},
		{"", failed, failed}, {accepted, failed, failed}, {failed, failed, ""},
		{accepted, coverage, coverage}, {coverage, coverage, ""}, {failed, coverage, coverage},
		{coverage, accepted, "sync_recovered"}, {failed, accepted, "sync_recovered"},
	} {
		if got := catalogSyncNoticeKind(tc.previous, tc.next); got != tc.want {
			t.Errorf("%q → %q = %q, want %q", tc.previous, tc.next, got, tc.want)
		}
	}
}

// Run via scripts/check-aicost-catalog-sync.mjs. No shared/test DATABASE_URL is read.
func TestCatalogSyncNoticesPG(t *testing.T) {
	dir := os.Getenv("CATALOG_SYNC_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires disposable socket harness")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "catalog-sync-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected private disposable socket directory")
	}
	cfg, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = dir
	ctx := t.Context()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM catalog_sync_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("database is not the disposable fixture: %v", err)
	}
	store := NewCatalogStore(pool)
	const operator = "95000000-0000-4000-8000-000000000001"
	start := time.Now().UTC().Truncate(time.Millisecond)
	stamp := func(step int) time.Time { return start.Add(time.Duration(step) * time.Second) }
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	save := func(scope, items, metadata string, step int, want error) string {
		t.Helper()
		raw := []byte(`{"success":true,"data":{"catalog_version":"test","models":` + items + metadata + `}}`)
		snapshot, err := ImportAICostSnapshot(raw, scope, stamp(step))
		check(err)
		id, err := store.SaveSnapshot(ctx, snapshot)
		if !errors.Is(err, want) {
			t.Fatalf("save %v, want %v", err, want)
		}
		return id
	}
	const stable = `[{"model_name":"alpha"},{"model_name":"beta"}]`
	const omission = `[{"model_name":"alpha"},{"model_name":"gamma"}]`
	const alternate = "channel:fixture"
	check(store.RecordCatalogSyncFailure(ctx, alternate, stamp(0))) // failure before any snapshot
	initial := save(AICostPrimaryScope, stable, "", 1, nil)
	save(AICostPrimaryScope, omission, "", 2, ErrCatalogCoverageUnverified) // count did not shrink
	save(AICostPrimaryScope, omission, "", 3, ErrCatalogCoverageUnverified)
	save(AICostPrimaryScope, stable, `,"has_more":true`, 4, ErrCatalogCoverageUnverified)
	check(store.RecordCatalogSyncFailure(ctx, AICostPrimaryScope, stamp(2))) // stale report ignored
	save(AICostPrimaryScope, stable, "", 3, ErrCatalogSnapshotStale)
	read := func() CatalogChanges {
		t.Helper()
		changes, err := store.OperatorCatalogChanges(ctx, operator)
		check(err)
		return changes
	}
	changes := read()
	if changes.CurrentSnapshotID == nil || *changes.CurrentSnapshotID != initial || len(changes.Changes) != 0 || len(changes.SyncNotices) != 2 || changes.SyncNotices[0].Kind != catalogSyncCoverageUnverified {
		t.Fatalf("omissions/partial responses must preserve last catalog and warn only once: %+v", changes)
	}
	if id := save(AICostPrimaryScope, stable, "", 5, nil); id != initial {
		t.Fatal("recovery from an identical valid body must reuse snapshot")
	}
	check(store.RecordCatalogSyncFailure(ctx, AICostPrimaryScope, stamp(4))) // already recovered
	save(AICostPrimaryScope, stable, "", 6, nil)
	changes = read()
	if len(changes.SyncNotices) != 3 || changes.SyncNotices[0].Kind != "sync_recovered" {
		t.Fatalf("expected one scope recovery: %+v", changes.SyncNotices)
	}
	check(store.AcknowledgeOperatorCatalogChange(ctx, operator, changes.SyncNotices[0].ID))
	if len(read().SyncNotices) != 2 {
		t.Fatal("acknowledged scope notice remained in the bell")
	}
}
