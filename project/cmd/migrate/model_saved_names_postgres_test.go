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

// Requires a fresh Unix-socket-only local database. Never reads DATABASE_URL.
func TestSavedModelNamesConcurrentPostgres(t *testing.T) {
	socket := os.Getenv("MODEL_SAVED_NAMES_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("MODEL_SAVED_NAMES_TEST_SOCKET_DIR not configured")
	}
	if !filepath.IsAbs(socket) {
		t.Fatal("test requires an absolute Unix socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("postgresql://isolated@localhost:59664/postgres?sslmode=disable")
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.model_offerings') IS NULL AND inet_server_addr() IS NULL`).Scan(&empty); err != nil || !empty {
		t.Fatalf("test requires an empty Unix-socket database: %v", err)
	}
	migrations, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	const actor = "fb6d010a-0000-4000-8000-000000000001"
	const historical = "fb6d010a-0000-4000-8000-000000000096"
	const historicalKey = "mdl-99999999999999999999999999999999"
	for _, item := range migrations {
		if item.version == 89 {
			if _, err := pool.Exec(ctx, `INSERT INTO operators(id,account,account_normalized,password_hash)
				VALUES ('`+actor+`','isolated','isolated','offline');
				INSERT INTO model_offerings(id,public_model_id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
				VALUES ('`+historical+`','`+historicalKey+`','original-raw','Historical','text','channel:original','`+actor+`','`+actor+`');
				INSERT INTO model_public_call_names(call_name,offering_id,is_primary) VALUES
				('original-01','`+historical+`',true),('original','`+historical+`',false);`); err != nil {
				t.Fatalf("seed before legacy identity cutover: %v", err)
			}
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, item.sql, pgx.QueryExecModeSimpleProtocol)
			return err
		}); err != nil {
			t.Fatalf("migration %d: %v", item.version, err)
		}
	}
	id := func(i int) string { return fmt.Sprintf("fb6d010a-0000-4000-8000-%012d", i+1) }
	var legacyID, canonical, alias string
	var oldColumn bool
	if err := pool.QueryRow(ctx, `SELECT public.offering_id_for_legacy_model_key($1)::text,public.model_public_call_name($1),
		(SELECT offering_id::text FROM model_public_call_names WHERE call_name='original'),
		EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='model_offerings' AND column_name='public_model_id')`, historicalKey).
		Scan(&legacyID, &canonical, &alias, &oldColumn); err != nil || legacyID != historical || canonical != "original-01" || alias != historical || oldColumn {
		t.Fatalf("cutover changed historical ownership or canonical name: %q %q %q (old column: %v): %v", legacyID, canonical, alias, oldColumn, err)
	}
	const concurrency = 6
	for i := range concurrency {
		if _, err := pool.Exec(ctx, `INSERT INTO model_offerings
		  (id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
		  VALUES ($1::uuid,'contended-2','Isolated','text',$2,$3,$3)`, id(i+1), fmt.Sprintf("channel:isolate-%d", i), actor); err != nil {
			t.Fatal(err)
		}
	}
	var reserved int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM model_public_call_names WHERE call_name LIKE 'contended-2%'`).Scan(&reserved); err != nil || reserved != 0 {
		t.Fatalf("unsaved candidates reserve names = %d, err = %v", reserved, err)
	}
	start := make(chan struct{})
	results := make(chan error, concurrency)
	for i := range concurrency {
		go func() {
			<-start
			_, err := pool.Exec(ctx, `INSERT INTO model_current_configurations(offering_id,updated_by) VALUES ($1,$2)`, id(i+1), actor)
			results <- err
		}()
	}
	close(start)
	for range concurrency {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	var distinct int
	if err := pool.QueryRow(ctx, `SELECT array_agg(call_name ORDER BY call_name),count(DISTINCT offering_id) FROM model_public_call_names WHERE call_name LIKE 'contended-2%'`).Scan(&names, &distinct); err != nil || distinct != concurrency {
		t.Fatalf("saved names = %v, distinct offerings = %d, err = %v", names, distinct, err)
	}
	wantNames := map[string]bool{"contended-2": true}
	for _, suffix := range []string{"z", "x", "w", "v", "u"} {
		wantNames["contended-2-"+suffix] = true
	}
	for _, name := range names {
		if !wantNames[name] {
			t.Fatalf("unexpected name %q in %v", name, names)
		}
		delete(wantNames, name)
	}
	if len(wantNames) != 0 {
		t.Fatalf("missing names: %v", wantNames)
	}

	// A legacy generated primary is refreshed while its old name stays routable.
	if _, err := pool.Exec(ctx, `UPDATE model_public_call_names SET is_primary=false
		WHERE offering_id=$1 AND is_primary;
		INSERT INTO model_public_call_names(call_name,offering_id,is_primary)
		VALUES ('contended-2-backup-01',$1,true)`, pgx.QueryExecModeSimpleProtocol, id(1)); err != nil {
		t.Fatal(err)
	}
	refresh, err := os.ReadFile(filepath.Join("..", "..", "scripts", "refresh-model-call-names.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, string(refresh), pgx.QueryExecModeSimpleProtocol)
		return err
	}); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	var oldOwner, newName string
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT offering_id::text FROM model_public_call_names WHERE call_name='contended-2-backup-01'),
		(SELECT call_name FROM model_public_call_names WHERE offering_id=$1 AND is_primary)`, id(1)).
		Scan(&oldOwner, &newName); err != nil || oldOwner != id(1) || newName != "contended-2-t" {
		t.Fatalf("refresh ownership: %q %q %v", oldOwner, newName, err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO model_offerings
		  (id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
		  VALUES ($1::uuid,'contended-2','Isolated','text','channel:rolled-back',$2,$2)`, id(20), actor); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO model_current_configurations(offering_id,updated_by) VALUES ($1,$2)`, id(20), actor); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM model_public_call_names WHERE call_name LIKE 'contended-2%'`).Scan(&reserved); err != nil || reserved != concurrency+2 {
		t.Fatalf("rolled back save committed a call name: %d, %v", reserved, err)
	}
}
