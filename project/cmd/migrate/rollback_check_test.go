package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// NEVER run this on shared production or shared test RDS: even rolled-back DDL
// acquires locks and generates WAL/audit traffic. Run only on an isolated RDS
// clone after explicit operator approval. The three environment gates below
// are declarations, not a technical proof of isolation. Ordinary go test skips
// this test. The transaction is always rolled back, never committed.
func TestIsolatedCloneMigrationRollbackCheck(t *testing.T) {
	if os.Getenv("ROLLBACK_CHECK_RUN") != "1" {
		t.Skip("disabled: isolated RDS clone and explicit approval required; NEVER run on shared production/test RDS")
	}
	if os.Getenv("ROLLBACK_CHECK_ISOLATED_CLONE_APPROVED") != "1" {
		t.Fatal("isolated RDS clone and explicit approval required: ROLLBACK_CHECK_ISOLATED_CLONE_APPROVED=1; NEVER use shared production/test RDS")
	}
	url := os.Getenv("ROLLBACK_CHECK_DATABASE_URL")
	if url == "" {
		t.Fatal("explicit ROLLBACK_CHECK_DATABASE_URL required (value never printed)")
	}
	items, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		rollbackCheckFail(t, "load local migration files", err)
	}
	// Pin the exact reviewed SQL: changes require a fresh human safety review.
	approved := map[int64]string{
		3: "d5fa84acda1b8b96e613bfa1173cb52230e62be09d04609d8624103243fa03f1",
		4: "f0905338c6049d4c70aa583d4bb4052b39ac8f6f2936d9e5434eb94fd6155d5a",
	}
	files := make(map[int64]migration, len(items))
	for _, item := range items {
		files[item.version] = item
	}
	for _, version := range []int64{1, 2, 3, 4} {
		if _, ok := files[version]; !ok {
			t.Fatalf("migration %d file absent", version)
		}
	}
	for version, digest := range approved {
		sum := sha256.Sum256([]byte(files[version].sql))
		if hex.EncodeToString(sum[:]) != digest {
			t.Fatalf("migration %d SQL differs from reviewed digest", version)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		rollbackCheckFail(t, "connect", err)
	}
	defer conn.Close(context.Background()) //nolint:errcheck

	// First pass is genuinely read-only and happens before any DDL or UPDATE.
	preflight, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		rollbackCheckFail(t, "begin read-only preflight", err)
	}
	if _, err := preflight.Exec(ctx, "SET LOCAL lock_timeout = '2s'; SET LOCAL statement_timeout = '15s'", pgx.QueryExecModeSimpleProtocol); err != nil {
		preflight.Rollback(context.Background()) //nolint:errcheck
		rollbackCheckFail(t, "set preflight timeouts", err)
	}
	if err := rollbackCheckPreconditions(ctx, preflight, files); err != nil {
		preflight.Rollback(context.Background()) //nolint:errcheck
		rollbackCheckFail(t, "read-only preflight", err)
	}
	if err := preflight.Rollback(ctx); err != nil {
		rollbackCheckFail(t, "end read-only preflight", err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		rollbackCheckFail(t, "begin rollback-only transaction", err)
	}
	defer func() {
		rollbackCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Errorf("rollback failed (%s); connection is closed without commit", rollbackCheckError(err))
		}
	}()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '2s'; SET LOCAL statement_timeout = '15s'", pgx.QueryExecModeSimpleProtocol); err != nil {
		rollbackCheckFail(t, "set transaction timeouts", err)
	}
	var acquired bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", advisoryLockID).Scan(&acquired); err != nil {
		rollbackCheckFail(t, "try migration advisory lock", err)
	}
	if !acquired {
		t.Fatal("migration advisory lock busy; no SQL migrations attempted")
	}
	// Block concurrent writers during the second preflight and DDL. The 2s
	// lock timeout fails closed rather than waiting behind production traffic.
	if _, err := tx.Exec(ctx, `LOCK TABLE public.schema_migrations, public.users, public.operators,
		public.generation_jobs, public.quotes, public.model_offerings
		IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		rollbackCheckFail(t, "lock preflight tables", err)
	}
	if err := rollbackCheckPreconditions(ctx, tx, files); err != nil {
		rollbackCheckFail(t, "locked preflight", err)
	}
	for _, version := range []int64{3, 4} {
		if _, err := tx.Exec(ctx, files[version].sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			rollbackCheckFail(t, fmt.Sprintf("execute migration %d", version), err)
		}
	}
	for _, table := range []string{
		"public.model_publication_reviews", "public.quote_usage_evidence_epoch", "public.quote_usage_evidence",
	} {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
			rollbackCheckFail(t, "inspect created table", err)
		}
		if !exists {
			t.Fatal("expected migration table absent inside transaction")
		}
	}
	var evidenceColumn bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid = 'public.quotes'::regclass AND attname = 'evidence_eligible' AND NOT attisdropped)`).Scan(&evidenceColumn); err != nil {
		rollbackCheckFail(t, "inspect evidence column", err)
	}
	if !evidenceColumn {
		t.Fatal("evidence column absent inside transaction")
	}
	for _, trigger := range []struct{ table, name string }{
		{"public.model_publication_reviews", "model_publication_reviews_server_time"},
		{"public.model_publication_reviews", "model_publication_reviews_immutable"},
		{"public.model_publication_reviews", "model_publication_reviews_no_truncate"},
		{"public.model_publication_reviews", "model_publication_reviews_rejection_withdraws"},
		{"public.model_offerings", "model_offerings_publication_review_gate"},
		{"public.model_tests", "model_tests_evidence_immutable"},
		{"public.model_tests", "model_tests_evidence_no_truncate"},
		{"public.model_capabilities", "model_capabilities_evidence_immutable"},
		{"public.model_capabilities", "model_capabilities_evidence_no_truncate"},
		{"public.upstream_catalog_snapshots", "upstream_catalog_snapshots_immutable"},
		{"public.upstream_catalog_snapshots", "upstream_catalog_snapshots_no_truncate"},
		{"public.price_versions", "price_versions_core_immutable"},
		{"public.price_versions", "price_versions_no_delete"},
		{"public.price_versions", "price_versions_no_truncate"},
		{"public.quote_usage_evidence", "quote_usage_evidence_verify"},
		{"public.quote_usage_evidence", "quote_usage_evidence_immutable"},
		{"public.quote_usage_evidence", "quote_usage_evidence_no_truncate"},
		{"public.quote_usage_evidence_epoch", "quote_usage_evidence_epoch_immutable"},
		{"public.quote_usage_evidence_epoch", "quote_usage_evidence_epoch_no_truncate"},
		{"public.quotes", "quotes_evidence_inputs_immutable"},
		{"public.quotes", "quotes_server_created_at"},
	} {
		var present bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger
			WHERE tgrelid = to_regclass($1) AND tgname = $2 AND NOT tgisinternal)`, trigger.table, trigger.name).Scan(&present); err != nil {
			rollbackCheckFail(t, "inspect migration trigger", err)
		}
		if !present {
			t.Fatalf("expected trigger %s absent inside transaction", trigger.name)
		}
	}
	rollbackCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := tx.Rollback(rollbackCtx); err != nil {
		rollbackCheckFail(t, "explicit dry-run rollback", err)
	}
	// Check externally visible state after rollback, not just inside the tx.
	verify, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		rollbackCheckFail(t, "begin post-rollback inspection", err)
	}
	defer verify.Rollback(context.Background()) //nolint:errcheck
	if err := rollbackCheckPreconditions(ctx, verify, files); err != nil {
		rollbackCheckFail(t, "post-rollback inspection", err)
	}
	t.Log("reviewed migrations 3/4 executed inside one transaction; tables, column, and 21 triggers verified; rollback restored version 2 and original empty state")
}

func rollbackCheckPreconditions(ctx context.Context, tx pgx.Tx, files map[int64]migration) error {
	rows, err := tx.Query(ctx, "SELECT version, checksum FROM public.schema_migrations ORDER BY version")
	if err != nil {
		return err
	}
	var versions []int64
	for rows.Next() {
		var version int64
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			rows.Close()
			return err
		}
		if version != 1 && version != 2 || checksum != files[version].sha256 {
			rows.Close()
			return errors.New("migration version or checksum differs from reviewed baseline")
		}
		versions = append(versions, version)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(versions) != 2 || versions[0] != 1 || versions[1] != 2 {
		return errors.New("migration history must contain exactly versions 1 and 2")
	}
	for _, table := range []string{"users", "operators", "generation_jobs", "quotes"} {
		var count int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public."+table).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("%s is not empty", table)
		}
	}
	var published int64
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.model_offerings WHERE status = 'published'").Scan(&published); err != nil {
		return err
	}
	if published != 0 {
		return errors.New("published models are not empty")
	}
	for _, table := range []string{
		"public.model_publication_reviews", "public.quote_usage_evidence_epoch", "public.quote_usage_evidence",
	} {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errors.New("review/evidence table already exists")
		}
	}
	var columnExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid = 'public.quotes'::regclass AND attname = 'evidence_eligible' AND NOT attisdropped)`).Scan(&columnExists); err != nil {
		return err
	}
	if columnExists {
		return errors.New("quote evidence column already exists")
	}
	return nil
}

// Never print driver errors: connection failures can echo hostnames/usernames,
// SQL, or credentials. PostgreSQL SQLSTATE codes are safe to disclose.
func rollbackCheckError(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "SQLSTATE " + pgErr.Code
	}
	return "redacted non-SQL error"
}

func rollbackCheckFail(t *testing.T, stage string, err error) {
	t.Helper()
	t.Fatalf("%s failed: %s", stage, rollbackCheckError(err))
}

func TestRollbackCheckErrorsRedacted(t *testing.T) {
	secret := "secret-database-password"
	for _, err := range []error{
		fmt.Errorf("connection failed with %s", secret),
		&pgconn.PgError{Code: "55P03", Message: secret, Detail: secret},
	} {
		if text := rollbackCheckError(err); text == "" || strings.Contains(text, secret) {
			t.Fatal("rollback checker exposed a database error detail")
		}
	}
}
