package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use only a fresh, disposable PostgreSQL instance. No production configuration
// or generic DATABASE_URL is consulted, and an existing app schema is rejected.
func TestModelPublicCallNamesPostgres(t *testing.T) {
	dsn := os.Getenv("MODEL_PUBLIC_CALL_NAMES_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("MODEL_PUBLIC_CALL_NAMES_TEST_DATABASE_URL not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var empty bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('public.model_offerings') IS NULL
		AND to_regclass('public.schema_migrations') IS NULL`).Scan(&empty); err != nil || !empty {
		t.Fatalf("test requires an empty database: empty=%v err=%v", empty, err)
	}
	migrations, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range migrations {
		if item.version > 60 {
			break
		}
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, item.sql, pgx.QueryExecModeSimpleProtocol)
			return err
		}); err != nil {
			t.Fatalf("migration %d: %v", item.version, err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash)
		VALUES('00000000-0000-4000-8000-000000000001','migration_test','migration_test','not-a-password')`)
	// Drop the v60 syntax check only in this fixture to exercise reserved legacy
	// IDs as well as mdl IDs. Disable existing eligibility triggers only after
	// separately confirming a real rejected publication cannot reserve a name.
	exec(`ALTER TABLE public.model_offerings DROP CONSTRAINT platform_model_id_format`)
	id := func(n int) string { return fmt.Sprintf("mdl-%032x", n) }
	offering := func(n int, modelID, upstreamID, status string, publishedAt *time.Time) {
		t.Helper()
		exec(`INSERT INTO public.model_offerings(id, public_model_id, upstream_model_id, display_name, capability, status,
			published_at, created_by, updated_by, channel_scope)
			VALUES ($1,$2,$3,'Fixture','text',$4,$5,'00000000-0000-4000-8000-000000000001',
			'00000000-0000-4000-8000-000000000001',$6)`, fmt.Sprintf("00000000-0000-4000-8001-%012d", n),
			modelID, upstreamID, status, publishedAt, fmt.Sprintf("channel:private-%d", n))
	}
	then := time.Date(2025, 1, 1, 1, 0, 0, 0, time.UTC)
	offering(1, id(1), "PrivateRoute/Seedance2.6-480p", "unpublished", &then)
	offering(2, id(2), "seedance2.6-480p", "retired", &then)
	offering(3, id(3), "seedance2.6-480p", "draft", nil)
	offering(4, "old-01", "different", "draft", nil)
	offering(5, id(5), "old", "unpublished", &then)
	offering(6, id(6), "火山-超分-720p", "draft", nil)
	migrationExec := false
	for _, item := range migrations {
		if item.version == 61 {
			if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, item.sql, pgx.QueryExecModeSimpleProtocol)
				return err
			}); err != nil {
				t.Fatalf("migration 61: %v", err)
			}
			migrationExec = true
			break
		}
	}
	if !migrationExec {
		t.Fatal("migration 61 not found")
	}
	name := func(input, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(ctx, `SELECT public.model_public_call_name($1)`, input).Scan(&got); err != nil || got != want {
			t.Fatalf("name(%q) = %q, want %q; err=%v", input, got, want, err)
		}
	}
	resolve := func(input, want string) {
		t.Helper()
		var got string
		if err := db.QueryRow(ctx, `SELECT public.resolve_model_public_call_name($1)`, input).Scan(&got); err != nil || got != want {
			t.Fatalf("resolve(%q) = %q, want %q; err=%v", input, got, want, err)
		}
	}
	name(id(1), "seedance2.6-480p-01")
	name(id(2), "seedance2.6-480p-02")
	name(id(3), id(3))
	resolve("seedance2.6-480p", id(1))
	resolve("seedance2.6-480p-02", id(2))
	resolve(id(1), id(1))
	resolve("unknown", "unknown")
	resolve("old-01", "old-01")
	name(id(5), "old-m1")
	const publish = `UPDATE public.model_offerings SET status='published', published_at=clock_timestamp() WHERE public_model_id=$1`
	if _, err := db.Exec(ctx, publish, id(6)); err == nil {
		t.Fatal("migration bypassed publication gates")
	}
	name(id(6), id(6))
	exec(`ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_connectivity_gate,
		DISABLE TRIGGER model_offerings_publication_review_gate`)
	exec(publish, id(6))
	name(id(6), "火山-超分-720p")
	exec(publish, id(3))
	name(id(3), "seedance2.6-480p-03")
	resolve("seedance2.6-480p", id(1))
	exec(publish, id(1))
	name(id(1), "seedance2.6-480p-01")

	// Reserved numbered aliases and the mdl wire namespace cannot be shadowed.
	offering(7, id(7), "seedance2.6-480p-01", "published", &then)
	offering(8, id(8), id(1), "published", &then)
	offering(9, id(9), "old-01", "published", &then)
	name(id(7), "seedance2.6-480p-01-model")
	name(id(8), id(1)+"-model")
	name(id(9), "old-01-model")
	resolve(id(1), id(1))

	// Two transactions publish different offerings of the same previously
	// unseen base. Neither a concurrent read nor a rolled back publish can see
	// or permanently consume the in-flight name.
	offering(10, id(10), "Concurrent", "draft", nil)
	offering(11, id(11), "concurrent", "draft", nil)
	first, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(ctx) //nolint:errcheck
	if _, err := first.Exec(ctx, publish, id(10)); err != nil {
		t.Fatal(err)
	}
	name(id(10), id(10))
	second, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Rollback(ctx) //nolint:errcheck
	var secondPID int32
	if err := second.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&secondPID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := second.Exec(ctx, publish, id(11))
		result <- err
	}()
	for {
		var blocked bool
		if err := db.QueryRow(ctx, `SELECT cardinality(pg_blocking_pids($1)) > 0`, secondPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("second publication completed before previous allocation committed: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := second.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	name(id(10), "concurrent-01")
	name(id(11), "concurrent-02")
	resolve("concurrent", id(10))
	offering(12, id(12), "concurrent", "draft", nil)
	rollback, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback.Rollback(ctx) //nolint:errcheck
	if _, err := rollback.Exec(ctx, publish, id(12)); err != nil {
		t.Fatal(err)
	}
	if err := rollback.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	resolve("concurrent-03", "concurrent-03")
	name(id(12), id(12))
	exec(publish, id(12))
	name(id(12), "concurrent-03")

	// A real model named with a three-digit suffix can occupy a later slot.
	// Keep its name and advance rather than reassigning the literal.
	offering(13, id(13), "concurrent-100", "published", &then)
	for ordinal := 4; ordinal < 100; ordinal++ {
		n := ordinal + 100
		offering(n, id(n), "concurrent", "published", &then)
		name(id(n), fmt.Sprintf("concurrent-%02d", ordinal))
	}
	offering(14, id(14), "concurrent", "published", &then)
	name(id(14), "concurrent-101")
	resolve("concurrent-100", id(13))
}
