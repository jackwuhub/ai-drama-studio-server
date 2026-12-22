package models

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run via scripts/check-aicost-catalog-sync.mjs against its private fixture.
func TestCatalogPriceNoticesPG(t *testing.T) {
	dir := os.Getenv("CATALOG_SYNC_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires disposable socket harness")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "catalog-sync-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected private disposable socket directory")
	}
	cfg, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1&default_query_exec_mode=exec")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = dir, nil
	ctx := t.Context()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM catalog_sync_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the disposable fixture: %v", err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const noOperator = "95000000-0000-4000-8000-000000000011"
	const offering = "95000000-0000-4000-8000-000000000012"
	const oldID = "95000000-0000-4000-8000-000000000013"
	const newID = "95000000-0000-4000-8000-000000000014"
	const noChangeID = "95000000-0000-4000-8000-000000000015"
	const futureID = "95000000-0000-4000-8000-000000000016"
	exec(`INSERT INTO public.model_offerings (id,upstream_model_id,display_name,capability,created_by,updated_by)
		VALUES ($1,'upstream-fixture','Fixture Model','video_generation',$2,$2)`, offering, operator)
	stamp := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	insert := func(id string, version int, unit, rule string, effective time.Time, retired *time.Time) {
		t.Helper()
		exec(`INSERT INTO public.price_versions (id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,retired_at,created_by)
			VALUES ($1,$2,$3,$4,$5,'points',$6,$7,$8)`, id, offering, version, unit, rule, effective, retired, operator)
	}
	audit := func(oldID, newID string, effective time.Time) {
		t.Helper()
		exec(`INSERT INTO public.aicost_catalog_price_changes(offering_id,price_version_id,previous_price_version_id,effective_at) VALUES($1,$2,$3,$4)`, offering, newID, oldID, effective)
	}
	noChangeAt, futureAt := stamp.Add(time.Second), stamp.Add(time.Hour)
	insert(oldID, 1, "request", `{"unit":"request","per_request":"30.000001"}`, stamp.Add(-time.Hour), &stamp)
	insert(newID, 2, "second", `{"unit":"second","per_second":"1.000002"}`, stamp, &noChangeAt)
	insert(noChangeID, 3, "second", `{"unit":"second","per_second":"1.000002"}`, noChangeAt, &futureAt)
	insert(futureID, 4, "second", `{"unit":"second","per_second":"2"}`, futureAt, nil)
	audit(oldID, newID, stamp)
	audit(newID, noChangeID, stamp.Add(time.Second))
	audit(noChangeID, futureID, stamp.Add(time.Hour))
	store := NewCatalogStore(pool)
	if _, err := store.OperatorCatalogChanges(ctx, noOperator); !errors.Is(err, ErrCatalogForbidden) {
		t.Fatalf("unauthorized read: %v", err)
	}
	if err := store.AcknowledgeOperatorCatalogChange(ctx, noOperator, newID); !errors.Is(err, ErrCatalogForbidden) {
		t.Fatalf("unauthorized ack: %v", err)
	}
	changes, err := store.OperatorCatalogChanges(ctx, operator)
	if err != nil || len(changes.PriceNotices) != 1 {
		t.Fatalf("price notices: %+v %v", changes.PriceNotices, err)
	}
	n := changes.PriceNotices[0]
	if n.ID != newID || n.ModelID != "upstream-fixture" || n.DisplayName != "Fixture Model" || !n.EffectiveAt.Equal(stamp) ||
		n.Before.Unit != "request" || n.Before.PerRequest != "30.000001" || n.After.Unit != "second" || n.After.PerSecond != "1.000002" {
		t.Fatalf("incorrect immutable terms: %+v", n)
	}
	for _, id := range []string{futureID, noChangeID} {
		if err := store.AcknowledgeOperatorCatalogChange(ctx, operator, id); !errors.Is(err, ErrCatalogNotFound) {
			t.Fatalf("non-notice %s was acknowledgeable: %v", id, err)
		}
	}
	for range 2 {
		if err := store.AcknowledgeOperatorCatalogChange(ctx, operator, newID); err != nil {
			t.Fatal(err)
		}
	}
	changes, err = store.OperatorCatalogChanges(ctx, operator)
	if err != nil || len(changes.PriceNotices) != 0 {
		t.Fatalf("ack did not hide notice: %+v %v", changes.PriceNotices, err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.audit_events WHERE action='model.catalog_price_notice_acknowledged' AND resource_id=$1 AND actor_id=$2`, newID, operator).Scan(&count); err != nil || count != 1 {
		t.Fatalf("ack audit not idempotent: %d %v", count, err)
	}
}
