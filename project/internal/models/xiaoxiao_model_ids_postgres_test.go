package models

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestXiaoxiaoModelIDCachePG(t *testing.T) {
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
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the isolated database: %v", err)
	}
	store := NewCatalogStore(pool)
	if _, err := store.ObserveXiaoxiaoModelIDs(ctx, []string{"keep", "removed"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := store.ObserveXiaoxiaoModelIDs(ctx, []string{"keep", "added"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ReadXiaoxiaoModelIDs(ctx)
	if err != nil || !slices.Equal(got.IDs, []string{"added", "keep"}) ||
		!slices.Equal(got.Added, []string{"added"}) || !slices.Equal(got.Removed, []string{"removed"}) {
		t.Fatalf("unexpected latest cache: %+v (%v)", got, err)
	}

	// The pre-migration ID cache is deliberately different. It is not a
	// baseline for either the first sync response or unread notices.
	start := time.Now().Truncate(time.Microsecond)
	baseline := []byte(`{"currency":"CNY","count":3,"data":[{"id":"keep","category":"chat","endpoint":"/v1/chat/completions","description":"原说明","parameters":{"a":1,"b":2},"pricing_cny":0.25},{"id":"gone","category":"video","endpoint":"/v1/videos"},{"id":"outside-scope","category":"video","endpoint":"/v1/videos"}]}`)
	updated := []byte(`{"currency":"CNY","count":2,"data":[{"id":"new","category":"video","endpoint":"/v1/videos"},{"id":"keep","category":"chat","endpoint":"/v1/chat/completions","description":"新说明","pricing_cny":0.35,"parameters":{"b":2,"a":1.0}}]}`)
	readNotices := func() []CatalogModelChange {
		t.Helper()
		var result []CatalogModelChange
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			result, err = readXiaoxiaoUpstreamNotices(ctx, tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first, err := store.ObserveXiaoxiaoUpstreamCatalog(ctx, []string{"keep", "gone"}, baseline, start)
	if err != nil || len(first.Added)+len(first.Removed) != 0 || len(readNotices()) != 0 {
		t.Fatalf("first full observation should only establish baseline: %+v (%v)", first, err)
	}
	second, err := store.ObserveXiaoxiaoUpstreamCatalog(ctx, []string{"new", "keep"}, updated, start.Add(2*time.Second))
	if err != nil || !slices.Equal(second.Added, []string{"new"}) || !slices.Equal(second.Removed, []string{"gone"}) {
		t.Fatalf("unexpected upstream diff: %+v (%v)", second, err)
	}
	if _, err := store.ObserveXiaoxiaoUpstreamCatalog(ctx, []string{"keep", "gone"}, baseline, start.Add(time.Second)); !errors.Is(err, ErrCatalogSnapshotStale) {
		t.Fatalf("stale catalog accepted: %v", err)
	}
	if _, err := store.ObserveXiaoxiaoUpstreamCatalog(ctx, []string{"keep", "new"}, updated, start.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	notices := readNotices()
	if len(notices) != 3 || notices[0].ModelID != "gone" || notices[0].Kind != "removed" || notices[1].ModelID != "keep" || notices[1].Kind != "changed" || notices[2].ModelID != "new" || notices[2].Kind != "added" {
		t.Fatalf("unexpected notices: %+v", notices)
	}
	fields := notices[1].Fields
	if len(fields) != 2 || fields[0].Field != "description" || string(fields[0].Before) != `"原说明"` || string(fields[0].After) != `"新说明"` ||
		fields[1].Field != "pricing_cny" || string(fields[1].Before) != "0.25" || string(fields[1].After) != "0.35" {
		t.Fatalf("unexpected field changes: %+v", fields)
	}
	got, err = store.ReadXiaoxiaoModelIDs(ctx)
	if err != nil || !slices.Equal(got.IDs, []string{"keep", "new"}) || len(got.Added)+len(got.Removed) != 0 {
		t.Fatalf("unexpected current upstream cache: %+v (%v)", got, err)
	}
	if len(got.Categories) != 2 || got.Categories["keep"] != "text" || got.Categories["new"] != "video" {
		t.Fatalf("snapshot picker categories: %+v", got.Categories)
	}
	const operator = "95000000-0000-4000-8000-000000000083"
	if _, err := pool.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'upstream_test','upstream_test','fixture')`, operator); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.AcknowledgeOperatorXiaoxiaoCatalogNotice(ctx, operator, notices[1].ID); err != nil {
			t.Fatal(err)
		}
	}
	remaining, err := store.OperatorXiaoxiaoCatalogChanges(ctx, operator)
	if err != nil || len(remaining.Changes) != 2 {
		t.Fatalf("acknowledgment did not remove the unread change: %+v (%v)", remaining, err)
	}
	partial := []byte(`{"currency":"CNY","count":1,"data":[{"id":"keep","category":"chat","endpoint":"/v1/chat/completions","description":"新说明","pricing_cny":0.35,"parameters":{"a":1,"b":2}}]}`)
	if _, err := store.ObserveXiaoxiaoUpstreamCatalog(ctx, []string{"keep", "new", "visible-only"}, partial, start.Add(4*time.Second)); err != nil {
		t.Fatalf("valid metadata with fewer models must not block sync: %v", err)
	}
	got, err = store.ReadXiaoxiaoModelIDs(ctx)
	if err != nil || !slices.Equal(got.IDs, []string{"keep", "new", "visible-only"}) || len(got.Categories) != 1 || got.Categories["keep"] != "text" {
		t.Fatalf("official visibility or metadata did not replace old snapshot: %+v (%v)", got, err)
	}
	notices = readNotices()
	if len(notices) != 3 || notices[0].ModelID != "new" || notices[0].Kind != "removed" {
		t.Fatalf("missing official metadata change did not reach notices: %+v", notices)
	}
	var snapshots, policies, configurations, prices, cache int
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.upstream_catalog_snapshots),
		(SELECT count(*) FROM public.xiaoxiao_offering_price_policies),
		(SELECT count(*) FROM public.model_current_configurations),
		(SELECT count(*) FROM public.price_versions),
		(SELECT count(*) FROM public.xiaoxiao_model_id_observations)`).Scan(&snapshots, &policies, &configurations, &prices, &cache)
	if err != nil || snapshots != 0 || policies != 0 || configurations != 0 || prices != 0 || cache != 1 {
		t.Fatalf("ID refresh wrote outside its cache: snapshots=%d policies=%d configurations=%d prices=%d cache=%d (%v)",
			snapshots, policies, configurations, prices, cache, err)
	}
}
