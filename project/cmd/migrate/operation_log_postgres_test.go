package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Uses a fresh, dedicated Unix-socket database; never reads DATABASE_URL.
func TestRetireOperationLogPostgres(t *testing.T) {
	socket := os.Getenv("OPERATION_LOG_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("OPERATION_LOG_TEST_SOCKET_DIR not configured")
	}
	if !filepath.IsAbs(socket) {
		t.Fatal("test requires an absolute Unix socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig("postgresql://isolated@localhost:59665/operation_log_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host, cfg.Fallbacks = socket, nil
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var empty bool
	if err := conn.QueryRow(ctx, `SELECT inet_server_addr() IS NULL
		AND to_regclass('public.schema_migrations') IS NULL
		AND to_regclass('public.audit_events') IS NULL`).Scan(&empty); err != nil || !empty {
		t.Fatalf("test requires a fresh Unix-socket database: %v", err)
	}
	migrations, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	apply := func(item migration) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, item.sql, pgx.QueryExecModeSimpleProtocol)
			return err
		}); err != nil {
			t.Fatalf("migration %d: %v", item.version, err)
		}
	}
	cutover := slices.IndexFunc(migrations, func(item migration) bool { return item.version == 91 })
	if cutover == -1 {
		t.Fatal("migration 91 is missing")
	}
	for _, item := range migrations[:cutover] {
		apply(item)
	}

	// All distinct historical HTTP signatures, with a separate API-key submit.
	legacy := [][3]string{
		{"auth.registered", "user", "user"},
		{"auth.login", "user", "user"}, {"auth.login", "operator", "operator"},
		{"auth.logout", "user", "user"}, {"auth.logout", "operator", "operator"},
		{"auth.password_changed", "user", "user"}, {"auth.password_changed", "operator", "operator"},
		{"operator.renamed", "operator", "operator"}, {"invite_code.created", "invite_code", "user"},
		{"activation.redeemed", "activation_code", "user"}, {"activation.created", "activation_code", "operator"},
		{"activation.exported", "activation_code", "operator"}, {"activation.bound", "activation_code", "operator"},
		{"wallet.recharged", "recharge", "operator"}, {"wallet.reversed", "recharge", "operator"},
		{"api_key.created", "api_key", "user"}, {"api_key.models_updated", "api_key", "user"},
		{"api_key.paused", "api_key", "user"}, {"api_key.resumed", "api_key", "user"}, {"api_key.deleted", "api_key", "user"},
		{"generation.submitted", "generation_job", "user"}, {"generation.submitted", "generation_job", "user"},
		{"generation.validated", "generation_job", "operator"},
		{"model.markup_updated", "model_catalog", "operator"}, {"model.price_draft_saved", "model_offering", "operator"},
		{"model.offering_updated", "model_offering", "operator"}, {"model.public_description_updated", "model_offering", "operator"},
		{"model.draft_removed", "model_offering", "operator"}, {"model.catalog_synced", "model_catalog", "operator"},
		{"model.catalog_offering_added", "model_offering", "operator"}, {"model.configuration_created", "model_offering", "operator"},
		{"model.configuration_saved", "model_offering", "operator"}, {"model.test_imported", "model_offering", "operator"},
		{"worker.reconciliation_triggered", "reconciliation_worker", "operator"}, {"worker.reconciliation_restarted", "reconciliation_worker", "operator"},
	}
	const actorID = "00000000-0000-4000-8000-000000000001"
	const resourceID = "00000000-0000-4000-8000-000000000002"
	insert := func(action, resource, actor, outcome string, principal, requestID any, metadata string) string {
		t.Helper()
		var id string
		if err := conn.QueryRow(ctx, `INSERT INTO public.audit_events
			(id, action, resource_type, actor_type, outcome, actor_id, resource_id, request_id, metadata)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8::jsonb) RETURNING id::text`,
			action, resource, actor, outcome, principal, resourceID, requestID, metadata).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, event := range legacy {
		insert(event[0], event[1], event[2], "succeeded", actorID, nil, "{}")
	}
	want := []string{
		insert("generation.refunded", "generation_job", "operator", "succeeded", actorID, nil, `{"points":"10"}`),
		insert("generation.closed", "generation_job", "system", "succeeded", nil, nil, `{"reason":"timeout"}`),
		insert("model.catalog_change_acknowledged", "model_catalog_change", "operator", "succeeded", actorID, nil, "{}"),
		insert("skill_manual.document_updated", "skill_manual", "operator", "succeeded", actorID, nil, `{"revision":1}`),
		insert("skill_upload.created", "skill_upload", "operator", "succeeded", actorID, nil, "{}"),
		insert("operator.disabled", "operator", "operator", "succeeded", actorID, nil, "{}"),
		insert("api_key.admin_revealed", "api_key", "operator", "succeeded", actorID, nil, "{}"),
		insert("auth.login", "operator", "operator", "denied", actorID, nil, "{}"),
		insert("auth.login", "user", "user", "failed", actorID, nil, "{}"),
		insert("auth.login", "operator", "user", "succeeded", actorID, nil, "{}"),
		insert("auth.login", "user", "system", "succeeded", nil, nil, "{}"),
		insert("auth.login", "user", "user", "succeeded", nil, nil, "{}"),
		insert("auth.login", "user", "user", "succeeded", actorID, "auth-req", "{}"),
		insert("auth.login", "user", "user", "succeeded", actorID, nil, `{"auth_method":"sso"}`),
		insert("generation.submitted", "generation_job", "operator", "succeeded", actorID, nil, "{}"),
		insert("generation.submitted", "generation_job", "system", "succeeded", actorID, nil, "{}"),
		insert("generation.submitted", "other_job", "user", "succeeded", actorID, nil, "{}"),
	}
	apply(migrations[cutover])
	var survivors []string
	if err := conn.QueryRow(ctx, `SELECT array_agg(id::text) FROM public.audit_events`).Scan(&survivors); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Sort(survivors)
	if !slices.Equal(survivors, want) {
		t.Fatalf("surviving audit event IDs = %v, want %v", survivors, want)
	}
	var indexes []string
	if err := conn.QueryRow(ctx, `SELECT array_agg(indexname ORDER BY indexname) FROM pg_indexes
		WHERE schemaname='public' AND tablename='audit_events'`).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	wantIndexes := []string{"audit_events_actor_idx", "audit_events_ops_refunds_idx", "audit_events_pkey", "audit_events_resource_idx"}
	if !slices.Equal(indexes, wantIndexes) {
		t.Fatalf("audit indexes = %v, want %v", indexes, wantIndexes)
	}
}
