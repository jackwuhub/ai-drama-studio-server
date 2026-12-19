// db-audit reports bounded, read-only PostgreSQL schema metadata. Review the
// selected DATABASE_URL and this source before explicitly running the command.
// It neither executes migrations nor reads business rows.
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
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	connectLimit = 5 * time.Second
	auditLimit   = 12 * time.Second
)

func main() {
	if err := run(); err != nil {
		// Never print pgx/SQL errors: they can include connection details or SQL.
		fmt.Fprintln(os.Stderr, "db-audit failed; check local migration files, database availability and metadata permissions")
		os.Exit(1)
	}
}

func run() error {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("missing database URL")
	}
	// Fail before connecting if either local baseline is unavailable. Migration
	// 1 embeds its own checksum, which cmd/migrate canonicalizes to 64 zeroes.
	local := make(map[int64]string, 2)
	for version, name := range map[int64]string{
		1: "000001_initial_schema.sql",
		2: "000002_remove_legacy_admin_tables.sql",
	} {
		data, err := os.ReadFile(filepath.Join("migrations", name))
		if err != nil {
			return err
		}
		if version == 1 {
			const marker = "VALUES (1, 'initial_schema', '"
			start := strings.Index(string(data), marker)
			if start < 0 || start+len(marker)+64 > len(data) {
				return errors.New("unexpected migration 1 format")
			}
			begin := start + len(marker)
			data = []byte(string(data[:begin]) + strings.Repeat("0", 64) + string(data[begin+64:]))
		}
		sum := sha256.Sum256(data)
		local[version] = hex.EncodeToString(sum[:])
	}

	ctx, cancel := context.WithTimeout(context.Background(), auditLimit)
	defer cancel()
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return err
	}
	cfg.ConnectTimeout = connectLimit
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = make(map[string]string)
	}
	// Override any URL-provided startup parameters, rather than trusting them.
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = "3000"
	cfg.RuntimeParams["lock_timeout"] = "1000"
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = "7000"
	conn, err := pgx.ConnectConfig(ctx, cfg) // Exactly one physical connection.
	if err != nil {
		return err
	}
	defer conn.Close(context.Background()) //nolint:errcheck
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck

	var hasMigrationTable bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&hasMigrationTable); err != nil {
		return err
	}
	versionLabel := "absent"
	checksumStatus := map[int64]string{1: "not_applied", 2: "not_applied"}
	if hasMigrationTable {
		rows, err := tx.Query(ctx, "SELECT version, checksum FROM public.schema_migrations WHERE version IN (1, 2)")
		if err != nil {
			return err
		}
		for rows.Next() {
			var version int64
			var checksum string
			if err := rows.Scan(&version, &checksum); err != nil {
				rows.Close()
				return err
			}
			if checksum == local[version] {
				checksumStatus[version] = "match"
			} else {
				checksumStatus[version] = "mismatch"
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		var maxVersion *int64
		if err := tx.QueryRow(ctx, "SELECT max(version) FROM public.schema_migrations").Scan(&maxVersion); err != nil {
			return err
		}
		if maxVersion != nil {
			versionLabel = fmt.Sprint(*maxVersion)
		}
	}

	var triggerCounts [5]int64
	if err := tx.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE c.relname = 'users'),
		count(*) FILTER (WHERE c.relname = 'operators'),
		count(*) FILTER (WHERE c.relname = 'quotes'),
		count(*) FILTER (WHERE c.relname = 'model_offerings'),
		count(*) FILTER (WHERE c.relname = 'skills')
		FROM pg_catalog.pg_trigger t
		JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND NOT t.tgisinternal`).Scan(
		&triggerCounts[0], &triggerCounts[1], &triggerCounts[2], &triggerCounts[3], &triggerCounts[4]); err != nil {
		return err
	}
	var createPublic bool
	if err := tx.QueryRow(ctx, "SELECT has_schema_privilege(current_user, 'public', 'CREATE')").Scan(&createPublic); err != nil {
		return err
	}
	type tablePermissions struct {
		exists, insert, update, delete bool
	}
	var quotes, evidence tablePermissions
	for _, item := range []struct {
		name string
		out  *tablePermissions
	}{
		{"quotes", &quotes},
		{"quote_usage_evidence", &evidence},
	} {
		// regclass NULL safely skips privileges for tables not yet migrated.
		if err := tx.QueryRow(ctx, `SELECT r IS NOT NULL,
			COALESCE(has_table_privilege(current_user, r, 'INSERT'), false),
			COALESCE(has_table_privilege(current_user, r, 'UPDATE'), false),
			COALESCE(has_table_privilege(current_user, r, 'DELETE'), false)
			FROM (SELECT to_regclass('public.' || $1) AS r) existing`, item.name).
			Scan(&item.out.exists, &item.out.insert, &item.out.update, &item.out.delete); err != nil {
			return err
		}
	}
	var triggers, constraints int64
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_catalog.pg_trigger t
		 JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
		 JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'public' AND NOT t.tgisinternal),
		(SELECT count(*) FROM pg_catalog.pg_constraint c
		 JOIN pg_catalog.pg_namespace n ON n.oid = c.connamespace
		 WHERE n.nspname = 'public')`).Scan(&triggers, &constraints); err != nil {
		return err
	}
	if err := tx.Rollback(ctx); err != nil {
		return err
	}
	// Only emit a complete report after all queries and rollback succeed.
	fmt.Printf("migration_current=%s migration_1_checksum=%s migration_2_checksum=%s\n", versionLabel, checksumStatus[1], checksumStatus[2])
	fmt.Printf("non_internal_triggers users=%d operators=%d quotes=%d model_offerings=%d skills=%d\n",
		triggerCounts[0], triggerCounts[1], triggerCounts[2], triggerCounts[3], triggerCounts[4])
	fmt.Printf("public_create=%t\n", createPublic)
	for _, item := range []struct {
		name string
		p    tablePermissions
	}{{"quotes", quotes}, {"quote_usage_evidence", evidence}} {
		if !item.p.exists {
			fmt.Printf("%s=absent\n", item.name)
			continue
		}
		fmt.Printf("%s insert=%t update=%t delete=%t\n", item.name, item.p.insert, item.p.update, item.p.delete)
	}
	fmt.Printf("public_triggers_non_internal=%d public_constraints=%d\n", triggers, constraints)
	return nil
}
