package generation

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise the actual scan, decision transaction and public state projection
// against a disposable PostgreSQL database. All fixtures are rolled back.
func TestBillingDispositionPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("disposable database not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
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
	exec(`SET LOCAL session_replication_role=replica`)
	const owner = "00000000-0000-4000-8000-000000004001"
	const op = "00000000-0000-4000-8000-000000004002"
	const offering = "00000000-0000-4000-8000-000000004003"
	const price = "00000000-0000-4000-8000-000000004004"
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,'dispop','dispop','test')`, op)
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,'dispuser','dispuser','test')`, owner)
	exec(`INSERT INTO public.wallets(user_id,available_points,reserved_points) VALUES($1,10,2)`, owner)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,display_name,capability,status,created_by,updated_by)
	  VALUES($1,'disp-model','Disposition','image_generation','unpublished',$2,$2)`, offering, op)
	exec(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,currency_or_unit,effective_at,created_by)
	  VALUES($1,$2,1,'image','{}','points',clock_timestamp(),$3)`, price, offering, op)
	r := repository{tx: tx}
	for _, tc := range []struct {
		name, status, callStatus, request string
		statement, unusable               bool
		hold                              int
		disposition, settlement           string
	}{
		{"failed with statement", "failed", "failed", "req-statement", true, false, 0, "awaiting_verification", "awaiting_bill"},
		{"aicost failed with receipt", "failed", "failed", "req-aicost", false, false, 0, "awaiting_verification", "awaiting_bill"},
		{"failed without query", "failed", "failed", "req-response", false, false, 2, "failed", "failed"},
		{"unusable completed response", "succeeded", "succeeded", "req-unusable", false, true, 0, "failed", "failed"},
		{"unusable usage with receipt", "succeeded", "succeeded", "req-usage", true, true, 0, "awaiting_verification", "awaiting_bill"},
		{"still running", "running", "running", "req-running", false, false, 0, "", "processing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var job, call string
			if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&job, &call); err != nil {
				t.Fatal(err)
			}
			mode := "response_usage"
			var quota any
			if tc.statement {
				mode = "xiaoxiao_statement"
				quota = 1000
			}
			exec(`INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,
			 request_fingerprint,validated_parameters,quoted_points,reserved_points,model_billing_snapshot)
			 VALUES($1::uuid,$2,$3,$4,'image_generation',$5,($1::uuid)::text,repeat('a',64),'{}',0,$6,
			 jsonb_build_object('upstream_reference',jsonb_build_object('billing_mode',$7::text)))`,
				job, owner, offering, price, tc.status, tc.hold, mode)
			exec(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,status,provider,credential_scope,upstream_model_id,
			 upstream_request_id,dispatch_constraints,request_fingerprint,xiaoxiao_statement_quota_per_cny,billing_response_unusable)
			 VALUES($1,$2,1,$3,'xiaoxiao','channel:xiaoxiao','disp-model',$4,'{}',repeat('a',64),$5,$6)`,
				call, job, tc.callStatus, tc.request, quota, tc.unusable)
			if tc.name == "unusable usage with receipt" {
				exec(`UPDATE public.upstream_calls SET observed_result='{"usage_unavailable":true}' WHERE id=$1`, call)
			}
			aicost := tc.name == "aicost failed with receipt"
			if aicost {
				exec(`UPDATE public.upstream_calls SET provider='aicost',credential_scope='channel:aicost',
				 aicost_credential_ref=repeat('a',64) WHERE id=$1`, call)
			}
			items, err := r.pendingDispatchLane(ctx, "", responseBillingLane)
			if aicost {
				items, err = r.pendingAICostBills(ctx, "", strings.Repeat("a", 64), false)
			}
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, item := range items {
				found = found || item.JobID == job
			}
			if found != (tc.disposition != "") {
				t.Fatalf("scan found=%t", found)
			}
			if aicost {
				if changed, err := r.decideUnbillableResponse(ctx, dispatchRecord{JobID: job, CallID: call}); err != nil || !changed {
					t.Fatalf("AICost decision changed=%t err=%v", changed, err)
				}
			} else if tc.disposition != "" {
				service := &Service{DB: mediaFixtureDB{tx}}
				if _, err := service.refreshDispatch(ctx, owner, "", dispatchRecord{JobID: job}, responseBillingLane); err != nil {
					t.Fatalf("worker refresh: %v", err)
				}
			}
			again, err := r.decideUnbillableResponse(ctx, dispatchRecord{JobID: job, CallID: call})
			if err != nil || again {
				t.Fatalf("repeat changed=%t err=%v", again, err)
			}
			var disposition, settlement string
			if err := tx.QueryRow(ctx, `SELECT COALESCE(c.billing_disposition,''),job_state.settlement_status
			 FROM public.generation_jobs j `+jobstate.Join+` JOIN public.upstream_calls c ON c.job_id=j.id
			 WHERE j.id=$1`, job).Scan(&disposition, &settlement); err != nil {
				t.Fatal(err)
			}
			if disposition != tc.disposition || settlement != tc.settlement {
				t.Fatalf("disposition=%s settlement=%s", disposition, settlement)
			}
			if tc.disposition == "awaiting_verification" {
				items, err := r.pendingDispatchLane(ctx, "", statementBillLane)
				if aicost {
					items, err = r.pendingAICostBills(ctx, "", strings.Repeat("a", 64), true)
				}
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, item := range items {
					found = found || item.JobID == job
				}
				if !found {
					t.Fatal("verification lane did not pick up the original receipt")
				}
			}
			if tc.hold > 0 {
				var available, reserved string
				var releases, charges int
				if err := tx.QueryRow(ctx, `SELECT available_points::text,reserved_points::text,
				 (SELECT count(*) FROM public.wallet_ledger WHERE source_id=$2 AND entry_type='generation_release'),
				 (SELECT count(*) FROM public.wallet_ledger WHERE source_id=$2 AND entry_type='generation_charge')
				 FROM public.wallets WHERE user_id=$1`, owner, job).Scan(&available, &reserved, &releases, &charges); err != nil {
					t.Fatal(err)
				}
				if available != "12.000000" || reserved != "0.000000" || releases != 1 || charges != 0 {
					t.Fatalf("wallet %s/%s releases=%d charges=%d", available, reserved, releases, charges)
				}
			}
		})
	}
}
