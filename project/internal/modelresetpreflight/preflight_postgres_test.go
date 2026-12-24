package modelresetpreflight

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Applies real migration SQL to a fresh local Unix socket cluster, then reads
// it via a SELECT-only login. Never use an application/production DSN here.
func TestPreflightPostgres(t *testing.T) {
	dir := os.Getenv("MODEL_RESET_PREFLIGHT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires freshly initialized socket-only PostgreSQL")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-reset-pg.") ||
		!info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected private disposable socket directory")
	}
	ctx := t.Context()
	open := func(role string) *pgx.Conn {
		t.Helper()
		cfg, err := pgx.ParseConfig("postgresql://" + role + "@localhost:59744/postgres?sslmode=disable&passfile=/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Host, cfg.Fallbacks = dir, nil
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	admin := open("isolated")
	var fresh bool
	if err := admin.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND current_setting('listen_addresses')=''
		AND to_regclass('public.schema_migrations') IS NULL AND NOT EXISTS (SELECT FROM pg_database
		WHERE datname NOT IN ('postgres','template1','template0')) AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname='reset_reader')`).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("requires a fresh socket-only cluster: %v", err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE ROLE reset_reader LOGIN; ALTER ROLE reset_reader SET default_transaction_read_only=on;
		ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO reset_reader;`)
	reader := open("reset_reader")
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 100 {
		t.Fatal("migration files unavailable")
	}
	for _, file := range files {
		base := filepath.Base(file)
		version, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		if version > latestRecognizedMigration {
			t.Fatalf("migration %d is not recognized by the preflight", version)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(data), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum) VALUES($1,$2,'synthetic') ON CONFLICT DO NOTHING`, version, base)
			return err
		}); err != nil {
			t.Fatalf("apply migration %s: %v", base, err)
		}
		if version != 100 {
			continue
		}
		exec(fixture)
		r, err := Run(ctx, reader, "postgres", "reset_reader")
		if err != nil || r.Migration != 100 || r.ResetTableRows["model_offerings"] != 2 || r.JobsByScope["aicost_legacy"] != 1 ||
			r.JobsByScope["xiaoxiao"] != 1 || r.Blockers["jobs_with_charge_or_refund"] != 1 || r.Blockers["active_or_unsettled_jobs"] != 1 ||
			r.Blockers["generation_wallet_postings"] != 1 || r.PreservedTableRows["wallet_ledger"] != 2 {
			t.Fatalf("migration 100 report: %+v; %v", r, err)
		}
		if _, ok := r.ResetTableRows["xiaoxiao_statement_confirmations"]; ok {
			t.Fatal("pre-113 confirmation table unexpectedly reported")
		}
	}
	exec(latestFixture)
	r, err := Run(ctx, reader, "postgres", "reset_reader")
	if err != nil || r.Migration != latestRecognizedMigration || r.ResetTableRows["xiaoxiao_statement_confirmations"] != 1 ||
		r.ResetTableRows["aicost_settlement_adjustments"] != 1 || r.CallsByProvider["xiaoxiao"] != 1 ||
		r.Blockers["wallet_postings_with_job_fk"] != 1 || r.Blockers["generation_wallet_postings"] != 2 ||
		r.PreservedTableRows["wallet_ledger"] != 3 || r.PreservedTableRows["users"] != 1 || r.PreservedTableRows["recharges"] != 1 {
		t.Fatalf("latest migration report: %+v; %v", r, err)
	}
	for _, edge := range [][2]string{{"xiaoxiao_statement_confirmations", "upstream_calls"},
		{"aicost_settlement_adjustments", "generation_jobs"}, {"xiaoxiao_catalog_price_observation", "model_source_receipts"}} {
		child, parent := slices.Index(r.DeleteOrder, edge[0]), slices.Index(r.DeleteOrder, edge[1])
		if child < 0 || parent < 0 || child >= parent {
			t.Fatalf("bad deletion order for %v", edge)
		}
	}
	if !slices.ContainsFunc(r.ForeignKeys, func(e ForeignKey) bool {
		return e.External && e.Child == "public.wallet_ledger" && e.Parent == "generation_jobs" && e.OnDelete == "RESTRICT"
	}) || !slices.ContainsFunc(r.DeleteGuards, func(g DeleteGuard) bool {
		return g.Trigger == "xiaoxiao_statement_confirmation_immutable" && g.Enabled == "O"
	}) {
		t.Fatal("missed accounting FK or immutable statement confirmation guard")
	}
	if _, err := Run(ctx, reader, "wrong", "reset_reader"); err == nil {
		t.Fatal("mismatched DB identity accepted")
	}
	if _, err := Run(ctx, admin, "postgres", "isolated"); err == nil || !strings.Contains(err.Error(), "write privileges") {
		t.Fatalf("writer role accepted: %v", err)
	}
	var unchanged bool
	if err := admin.QueryRow(ctx, `SELECT (SELECT available_points=6 FROM public.wallets)
		AND (SELECT sum(points)=10 FROM public.recharges) AND (SELECT count(*)=3 FROM public.wallet_ledger)
		AND (SELECT count(*)=2 FROM public.generation_jobs)`).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("preflight modified fixture: %v", err)
	}
}

const fixture = `
INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES
 ('aa000000-0000-4000-8000-000000000001','resetfixture','resetfixture','fixture');
INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES
 ('aa000000-0000-4000-8000-000000000002','resetoperator','resetoperator','fixture');
INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by) VALUES
 ('aa000000-0000-4000-8000-000000000004','one','one','text','primary-token','aa000000-0000-4000-8000-000000000002','aa000000-0000-4000-8000-000000000002'),
 ('aa000000-0000-4000-8000-000000000005','two','two','text','channel:xiaoxiao','aa000000-0000-4000-8000-000000000002','aa000000-0000-4000-8000-000000000002');
INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by) VALUES
 ('aa000000-0000-4000-8000-000000000006','aa000000-0000-4000-8000-000000000004',1,'request','{"unit":"request","per_request":"1"}','points',now(),'aa000000-0000-4000-8000-000000000002'),
 ('aa000000-0000-4000-8000-000000000007','aa000000-0000-4000-8000-000000000005',1,'request','{"unit":"request","per_request":"1"}','points',now(),'aa000000-0000-4000-8000-000000000002');
INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,charged_points) VALUES
 ('aa000000-0000-4000-8000-000000000008','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000004','aa000000-0000-4000-8000-000000000006','text','succeeded','one',repeat('a',64),'{}',0,3),
 ('aa000000-0000-4000-8000-000000000009','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000005','aa000000-0000-4000-8000-000000000007','text','settlement_pending','two',repeat('a',64),'{}',0,0);
INSERT INTO public.upstream_calls(id,job_id,sequence_no,provider,credential_scope,upstream_model_id,status,request_fingerprint,reconciliation_status) VALUES
 ('aa000000-0000-4000-8000-00000000000c','aa000000-0000-4000-8000-000000000008',1,'aicost','primary-token','one','succeeded',repeat('a',64),'matched'),
 ('aa000000-0000-4000-8000-00000000000d','aa000000-0000-4000-8000-000000000009',1,'xiaoxiao','channel:xiaoxiao','two','succeeded',repeat('a',64),'pending');
INSERT INTO public.wallets(user_id,available_points) VALUES ('aa000000-0000-4000-8000-000000000001',7);
INSERT INTO public.recharges(id,user_id,operator_id,points,reference_amount,reason,idempotency_key) VALUES
 ('aa000000-0000-4000-8000-000000000011','aa000000-0000-4000-8000-000000000001','aa000000-0000-4000-8000-000000000002',10,10,'fixture','recharge');
INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after) VALUES
 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','manual_recharge','aa000000-0000-4000-8000-000000000011',10,0,10,0),
 ('aa000000-0000-4000-8000-00000000000e','aa000000-0000-4000-8000-000000000001','generation_charge','aa000000-0000-4000-8000-000000000008',-3,0,7,0);`

const latestFixture = `
INSERT INTO public.aicost_settlement_adjustments(id,job_id,call_id,request_id,upstream_model_id,credential_scope,execution_group,
 original_charge_id,quota_per_unit,min_log_id,max_log_id,log_count,ledger_prefix_digest,consume_raw,refund_raw,effective_points,delta_points) VALUES
 ('aa000000-0000-4000-8000-00000000000f','aa000000-0000-4000-8000-000000000008','aa000000-0000-4000-8000-00000000000c','fixture-one','one',
 'primary-token','fixture','aa000000-0000-4000-8000-00000000000e',1000,1,1,1,repeat('c',64),4,0,4,1);
INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after) VALUES
 (gen_random_uuid(),'aa000000-0000-4000-8000-000000000001','generation_ledger_adjustment','aa000000-0000-4000-8000-00000000000f',-1,0,6,0);
UPDATE public.wallets SET available_points=6;
INSERT INTO public.xiaoxiao_statement_confirmations(call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points) VALUES
 ('aa000000-0000-4000-8000-00000000000d','fixture-two','two',2,0,1000,0,0);`
