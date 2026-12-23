package generation

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ledgerFixtureTransport func(*http.Request) (*http.Response, error)

func (f ledgerFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestSettledLedgerDispatchAcceptsResponseAndRejectsWrongScope(t *testing.T) {
	claim := settledLedgerClaim{call: "call", request: "request", model: "model", scope: "scope"}
	d := dispatchRecord{CallID: "call", RequestID: "request", Model: "model", Scope: "scope", Status: string(Succeeded),
		BillPosted: true, BillingMode: models.BillingResponseUsage}
	if !matchesSettledLedgerDispatch(claim, d) {
		t.Fatal("posted response-priced job was not eligible for review")
	}
	d.Scope = "other"
	if matchesSettledLedgerDispatch(claim, d) {
		t.Fatal("recheck used a different credential scope")
	}
}

func TestSettledLedgerAdjustmentsPostgres(t *testing.T) {
	url := os.Getenv("SETTLED_LEDGER_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("SETTLED_LEDGER_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{
		`CREATE TABLE public.users (id uuid PRIMARY KEY,status text DEFAULT 'active')`,
		`CREATE TABLE public.api_keys (id uuid PRIMARY KEY,user_id uuid,status text DEFAULT 'active',points_limit numeric(20,6), reserved_points numeric(20,6) DEFAULT 0,
		 consumed_points numeric(20,6) NOT NULL CHECK(consumed_points>=0), CONSTRAINT api_keys_check CHECK(consumed_points+reserved_points<=points_limit))`,
		`CREATE TABLE public.wallets (user_id uuid PRIMARY KEY,available_points numeric(20,6),reserved_points numeric(20,6) DEFAULT 0,version bigint DEFAULT 0,updated_at timestamptz)`,
		`CREATE TABLE public.wallet_ledger (id uuid PRIMARY KEY,user_id uuid,entry_type text CONSTRAINT wallet_ledger_entry_type_check CHECK(entry_type='generation_charge'),source_id uuid,
		 delta_available numeric(20,6),delta_reserved numeric(20,6),available_after numeric(20,6),reserved_after numeric(20,6),description text,occurred_at timestamptz DEFAULT now(),UNIQUE(entry_type,source_id))`,
		`CREATE TABLE public.generation_jobs (id uuid PRIMARY KEY,user_id uuid,api_key_id uuid,offering_id uuid,price_version_id uuid,reservation_id uuid,
		 model_billing_snapshot jsonb,request_fingerprint text,status text,upstream_request_id text,upstream_task_id text,created_at timestamptz DEFAULT now(),
		 result_reference text, result_expires_at timestamptz, due_points numeric(20,6),reserved_points numeric(20,6) DEFAULT 0,charged_points numeric(20,6),refunded_points numeric(20,6) DEFAULT 0)`,
		`CREATE TABLE public.price_versions(id uuid,offering_id uuid,upstream_reference jsonb,billing_unit text,pricing_rule jsonb)`,
		`CREATE TABLE public.upstream_calls(id uuid PRIMARY KEY,job_id uuid,provider text,sequence_no int,upstream_model_id text,credential_scope text,upstream_request_id text,upstream_task_id text,
		 status text,reconciliation_status text,request_fingerprint text,dispatch_review_id uuid,dispatch_constraints jsonb,submitted_at timestamptz, consume_raw numeric(30,12),refund_raw numeric(30,12),observed_result jsonb)`,
		`CREATE TABLE public.usage_records(job_id uuid,upstream_call_id uuid,sequence_no int,source text,reconciliation_status text,upstream_request_id text,upstream_event_id text,
		 user_charged_points numeric(20,6),upstream_consume numeric(20,6),upstream_refund numeric(20,6),usage_dimensions jsonb)`,
	} {
		exec(query)
	}
	migration, err := os.ReadFile("../../migrations/000106_aicost_settlement_adjustments.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration), pgx.QueryExecModeSimpleProtocol)
	exec(`INSERT INTO public.users(id) VALUES($1)`, testUser)
	exec(`INSERT INTO public.api_keys(id,user_id,points_limit,consumed_points) VALUES($1,$2,2,1.5)`, testKey, testUser)
	exec(`INSERT INTO public.wallets(user_id,available_points) VALUES($1,0.3)`, testUser)
	exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,status,request_fingerprint,upstream_request_id,charged_points,due_points,result_reference,result_expires_at,model_billing_snapshot)
	 VALUES ($1,$2,$3,'succeeded','fingerprint','request',1.5,1.5,'aicost-video:original',clock_timestamp()+interval '1 hour',
	 '{"billing_unit":"request","pricing_rule":{"unit":"request"},"upstream_reference":{"provider":"aicost","model_id":"model-one","price_multiplier":"1.5",
	 "aicost_billing":{"group":"g","quota_per_usd":500000,"points_per_usd":"1","markup_percent":"50"}}}')`, testJob, testUser, testKey)
	exec(`INSERT INTO public.upstream_calls(id,job_id,provider,sequence_no,upstream_model_id,credential_scope,upstream_request_id,status,reconciliation_status,request_fingerprint,dispatch_constraints,submitted_at,consume_raw,refund_raw)
	 VALUES ($1,$2,'aicost',1,'model-one','fixture-scope','request','succeeded','matched','fingerprint','{"aicost_billing":{"group":"g","quota_per_usd":500000}}',now()-interval '10 minutes',1,0)`, testCall, testJob)
	exec(`INSERT INTO public.usage_records VALUES($1,$2,1,'upstream_log','matched','request','request',1.5,1,0,NULL)`, testJob, testCall)
	exec(`INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved) VALUES(gen_random_uuid(),$1,'generation_charge',$2,-1.5,0)`, testUser, testJob)
	r := repository{tx: tx}
	claim, err := r.claimSettledLedgerRecheck(ctx)
	if err != nil || claim != (settledLedgerClaim{job: testJob, owner: testUser, call: testCall, request: "request", model: "model-one", scope: "fixture-scope"}) {
		t.Fatalf("claim=%+v err=%v", claim, err)
	}
	if next, err := r.claimSettledLedgerRecheck(ctx); err != nil || next.call != "" {
		t.Fatalf("cooldown claim=%+v err=%v", next, err)
	}
	var rows string
	client, err := aicosttest.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
		return ledgerFixtureTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != "/api/usage/token/logs" || req.URL.Query().Get("request_id") != "request" {
				t.Fatalf("unexpected upstream request %s %s", req.Method, req.URL)
			}
			body := fmt.Sprintf(`{"success":true,"data":{"currency":"CNY","quota_per_unit":500000,"items":[%s]}}`, rows)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	row := func(id int, kind string, quota int, amount string) string {
		return fmt.Sprintf(`{"id":%d,"type":%q,"request_id":"request","model":"model-one","quota":%d,"amount":%s}`, id, kind, quota, amount)
	}
	baseline, extra, refund := row(11, "consume", 500000, "1"), row(12, "consume", 500000, "1"), row(13, "refund", 750000, "1.5")
	verify := func(evidence ...string) settledLedgerBill {
		t.Helper()
		rows = strings.Join(evidence, ",")
		usage, err := client.ReconcileBillingUsage(ctx, "request", "model-one")
		if err != nil {
			t.Fatal(err)
		}
		b, err := verifySettledLedgerBill("request", 500000, usage)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	apply := func(b settledLedgerBill) {
		t.Helper()
		if err := r.applySettledLedgerBill(ctx, claim, "g", b); err != nil {
			t.Fatal(err)
		}
	}
	assert := func(effective, available, consumed, overage string, reviews, postings int) {
		t.Helper()
		var paid, walletAvailable, keySpent, keyOverage string
		var n, m int
		var unchanged, verified bool
		err := tx.QueryRow(ctx, `SELECT `+wallet.EffectiveGenerationChargeSQL+`::text,w.available_points::text,k.consumed_points::text,k.settled_ledger_limit_overage::text,
		 (SELECT count(*) FROM public.aicost_settlement_adjustments),(SELECT count(*) FROM public.wallet_ledger WHERE entry_type='generation_ledger_adjustment' AND settled_ledger_job_id=j.id),
		 (j.result_reference='aicost-video:original' AND j.result_expires_at>now() AND j.status='succeeded' AND j.charged_points=1.5 AND j.due_points=1.5 AND j.refunded_points=0
		 AND c.consume_raw=1 AND c.refund_raw=0 AND c.status='succeeded' AND u.user_charged_points=1.5 AND w.reserved_points=0),`+wallet.UpstreamBillVerifiedSQL+`
		 FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id JOIN public.api_keys k ON k.id=j.api_key_id
		 JOIN public.upstream_calls c ON c.job_id=j.id JOIN public.usage_records u ON u.job_id=j.id`).Scan(&paid, &walletAvailable, &keySpent, &keyOverage, &n, &m, &unchanged, &verified)
		if err != nil || !unchanged || verified != (reviews > 0) || paid != effective || walletAvailable != available || keySpent != consumed || keyOverage != overage || n != reviews || m != postings {
			t.Fatalf("effective=%s wallet=%s key=%s overage=%s reviews=%d postings=%d unchanged=%t verified=%t err=%v", paid, walletAvailable, keySpent, keyOverage, n, m, unchanged, verified, err)
		}
	}
	assert("1.500000", "0.300000", "1.500000", "0.000000", 0, 0)
	// An initially response-priced item must independently reproduce the original
	// debit before its first authenticated ledger can establish a baseline.
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`UPDATE public.generation_jobs SET model_billing_snapshot=jsonb_set(jsonb_set(model_billing_snapshot,'{upstream_reference,billing_mode}','"response_usage"'),'{pricing_rule,per_request}','"1.5"')`,
		`UPDATE public.upstream_calls SET observed_result='{}',reconciliation_status='pending'`,
		`UPDATE public.usage_records SET source='upstream_response',reconciliation_status='pending',usage_dimensions='{"requests":1}'`,
	} {
		if _, err := sp.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := (repository{tx: sp}).applySettledLedgerBill(ctx, claim, "g", verify(extra, baseline)); err != nil {
		t.Fatal(err)
	}
	assert("3.000000", "-1.200000", "3.000000", "1.000000", 1, 1)
	if err := sp.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	apply(verify(row(11, "consume", 1000000, "2"))) // Rewritten baseline cannot prove prior bill.
	assert("1.500000", "0.300000", "1.500000", "0.000000", 0, 0)
	apply(verify(baseline)) // Real confirmation, not a wallet posting.
	assert("1.500000", "0.300000", "1.500000", "0.000000", 1, 0)
	up := verify(extra, baseline)
	apply(up)
	apply(up)
	assert("3.000000", "-1.200000", "3.000000", "1.000000", 2, 1)
	charge, _ := wallet.ParseAmount("0.000001")
	if err := apikey.ChargePostpayTx(ctx, tx, testUser, testKey, charge); err != apikey.ErrLimit {
		t.Fatalf("ordinary spending exceeded Key limit: %v", err)
	}
	apply(verify(refund, extra, baseline))
	apply(up) // A stale read never re-debits.
	assert("0.750000", "1.050000", "0.750000", "0.000000", 3, 2)
	inner, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inner.Exec(ctx, `UPDATE public.aicost_settlement_adjustments SET delta_points=0`); err == nil {
		t.Fatal("expected immutable events")
	}
	if err := inner.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	inner, err = tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inner.Exec(ctx, `UPDATE public.generation_jobs SET settled_ledger_effective_points=0`); err == nil {
		t.Fatal("unverified direct projection write allowed")
	}
	if err := inner.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
}
