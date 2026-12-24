package aicostcleanup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Use a newly created empty database in a disposable socket-only PostgreSQL
// cluster. Never pass an application DSN or an existing database here.
func TestCleanupPostgres(t *testing.T) {
	socket := os.Getenv("AICOST_CLEANUP_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("requires a fresh synthetic PostgreSQL cluster")
	}
	r := validRequest()
	r.SocketDir = socket
	if err := r.validate(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cfg, err := pgx.ParseConfig("postgresql://isolated@localhost:59742/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host, cfg.Fallbacks = socket, nil
	admin, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var fresh bool
	if err = admin.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND to_regclass('public.schema_migrations') IS NULL
		AND NOT EXISTS (SELECT 1 FROM pg_database WHERE datname NOT IN ('postgres','template0','template1'))`).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("requires a fresh socket-only cluster: %v", err)
	}
	if _, err = admin.Exec(ctx, `CREATE DATABASE aicost_cleanup_test_fixture`); err != nil {
		t.Fatal(err)
	}
	cfg.Database = r.Database
	t.Cleanup(func() {
		// Leave only the previously empty synthetic cluster; the guard above
		// proves this test created the database itself.
		cfg.Database = "postgres"
		cleanup, err := pgx.ConnectConfig(context.Background(), cfg)
		if err == nil {
			defer cleanup.Close(context.Background())
			_, err = cleanup.Exec(context.Background(), `DROP DATABASE aicost_cleanup_test_fixture`)
		}
		if err != nil {
			t.Errorf("drop synthetic fixture database: %v", err)
		}
	})
	open := func() *pgx.Conn {
		t.Helper()
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	c := open()
	assert := func(sql string) {
		t.Helper()
		var ok bool
		if err := c.QueryRow(ctx, sql).Scan(&ok); err != nil || !ok {
			t.Fatalf("assertion failed: %s, %v", sql, err)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT inet_server_addr() IS NULL AND current_database()='aicost_cleanup_test_fixture' AND to_regclass('public.schema_migrations') IS NULL
		AND shobj_description((SELECT oid FROM pg_database WHERE datname=current_database()),'pg_database') IS NULL`)
	if _, err := Run(ctx, r); !errors.Is(err, ErrNotTestDatabase) {
		t.Fatalf("unmarked db: %v", err)
	}
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 100 {
		t.Fatalf("missing migration set: %v", err)
	}
	for _, f := range files {
		base := filepath.Base(f)
		version, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		sql, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum) VALUES($1,$2,'synthetic') ON CONFLICT (version) DO NOTHING`, version, base)
			return err
		}); err != nil {
			t.Fatalf("migration %s: %v", base, err)
		}
	}
	exec(`COMMENT ON DATABASE aicost_cleanup_test_fixture IS 'isolated test database: AICost cleanup allowed';
		INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES
		 ('aa000000-0000-4000-8000-000000000001','cleanupfixture','cleanupfixture','fixture');
		INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES
		 ('aa000000-0000-4000-8000-000000000002','cleanupoperator','cleanupoperator','fixture');
		INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,consumed_points,model_access_mode) VALUES
		 ('aa000000-0000-4000-8000-000000000003','aa000000-0000-4000-8000-000000000001','fixture','test',decode('01','hex'),5,'all');
		INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by) VALUES
		 ('aa000000-0000-4000-8000-000000000004','target','target','text','primary-token','aa000000-0000-4000-8000-000000000002','aa000000-0000-4000-8000-000000000002'),
		 ('aa000000-0000-4000-8000-000000000005','other','other','text','channel:xiaoxiao','aa000000-0000-4000-8000-000000000002','aa000000-0000-4000-8000-000000000002'),
		 ('aa000000-0000-4000-8000-00000000000a','unproven','unproven','text','channel:unproven','aa000000-0000-4000-8000-000000000002','aa000000-0000-4000-8000-000000000002');
		INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by) VALUES
		 ('aa000000-0000-4000-8000-000000000006','aa000000-0000-4000-8000-000000000004',1,'request','{"unit":"request","per_request":"1"}','points',now(),'aa000000-0000-4000-8000-000000000002'),
		 ('aa000000-0000-4000-8000-000000000007','aa000000-0000-4000-8000-000000000005',1,'request','{"unit":"request","per_request":"1"}','points',now(),'aa000000-0000-4000-8000-000000000002');
		INSERT INTO public.generation_jobs(id,user_id,api_key_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,charged_points,refunded_points) VALUES
		 ('aa000000-0000-4000-8000-000000000008','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000003','aa000000-0000-4000-8000-000000000004','aa000000-0000-4000-8000-000000000006','text','succeeded','target',repeat('a',64),'{}',0,4,1),
		 ('aa000000-0000-4000-8000-000000000009','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000003','aa000000-0000-4000-8000-000000000005','aa000000-0000-4000-8000-000000000007','text','succeeded','other',repeat('a',64),'{}',0,2,0);
		INSERT INTO public.audit_events(id,actor_type,action,resource_type,resource_id,outcome) VALUES
		 ('aa000000-0000-4000-8000-000000000010','operator','generation.refunded','generation_job','aa000000-0000-4000-8000-000000000008','succeeded');
		INSERT INTO public.wallets(user_id,available_points) VALUES ('aa000000-0000-4000-8000-000000000001',8);
		INSERT INTO public.recharges(id,user_id,operator_id,points,reference_amount,reason,idempotency_key) VALUES
		 ('aa000000-0000-4000-8000-000000000011','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000002',13,13,'fixture','recharge');
		INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,occurred_at) VALUES
		 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','manual_recharge','aa000000-0000-4000-8000-000000000011',13,0,13,0,'2026-01-01Z'),
		 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','generation_charge','aa000000-0000-4000-8000-000000000008',-4,0,9,0,'2026-01-02Z'),
		 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','generation_charge','aa000000-0000-4000-8000-000000000009',-2,0,7,0,'2026-01-03Z'),
		 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','generation_refund','aa000000-0000-4000-8000-000000000010',1,0,8,0,'2026-01-04Z');`)
	if _, err := Run(ctx, r); !errors.Is(err, ErrConcurrent) {
		t.Fatalf("other connection: %v", err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	unknown := r
	unknown.Channels = []string{"channel:unproven"}
	if _, err := Run(ctx, unknown); !errors.Is(err, ErrScope) {
		t.Fatalf("unproven scope: %v", err)
	}
	got, err := Run(ctx, r)
	if err != nil || got != (Report{Offerings: 1, Jobs: 1, LedgerRows: 2, Wallets: 1, Keys: 1}) {
		t.Fatalf("dry run: %+v, %v", got, err)
	}
	c = open()
	assert(`SELECT (SELECT count(*)=3 FROM public.model_offerings) AND (SELECT available_points=8 FROM public.wallets) AND (SELECT consumed_points=5 FROM public.api_keys)`)
	exec(`UPDATE public.wallets SET available_points=9`)
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	r.Apply = true
	if _, err := Run(ctx, r); !errors.Is(err, ErrWalletInvariant) {
		t.Fatalf("out-of-balance db: %v", err)
	}
	c = open()
	assert(`SELECT (SELECT count(*)=3 FROM public.model_offerings) AND (SELECT count(*)=4 FROM public.wallet_ledger)`)
	exec(`UPDATE public.wallets SET available_points=8`)
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = Run(ctx, r)
	if err != nil || got != (Report{Offerings: 1, Jobs: 1, LedgerRows: 2, Wallets: 1, Keys: 1, Applied: true}) {
		t.Fatalf("apply: %+v, %v", got, err)
	}
	c = open()
	assert(`SELECT (SELECT count(*)=2 AND bool_and(channel_scope<>'primary-token') FROM public.model_offerings)
		AND (SELECT count(*)=1 FROM public.generation_jobs) AND (SELECT count(*)=1 FROM public.users)
		AND (SELECT count(*)=1 AND sum(points)=13 FROM public.recharges) AND (SELECT available_points=11 FROM public.wallets)
		AND (SELECT consumed_points=2 FROM public.api_keys) AND (SELECT count(*)=2 FROM public.wallet_ledger)
		AND (SELECT available_after=11 AND delta_available=-2 FROM public.wallet_ledger WHERE entry_type='generation_charge')
		AND (SELECT available_after=13 AND delta_available=13 FROM public.wallet_ledger WHERE entry_type='manual_recharge')
		AND (SELECT tgenabled='O' FROM pg_trigger WHERE tgrelid='public.price_versions'::regclass AND tgname='price_versions_no_delete')`)
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err = Run(ctx, r); err != nil || got != (Report{Applied: true}) {
		t.Fatalf("repeat: %+v, %v", got, err)
	}
}
