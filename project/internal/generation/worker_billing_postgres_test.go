package generation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWorkerClaimsAndPostsUnknownBillPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var tx pgx.Tx
	var err error
	if socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR"); socket != "" {
		info, statErr := os.Stat(socket)
		if statErr != nil || !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "model-current-xiaoxiao-") || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("requires private disposable socket")
		}
		cfg, err := pgx.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
		if err != nil || cfg.Host != socket || len(cfg.Fallbacks) != 0 {
			t.Fatal("requires isolated socket")
		}
		cfg.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(context.Background())
		var isolated bool
		if err := conn.QueryRow(ctx, "SELECT isolated FROM public.xiaoxiao_video_test_marker").Scan(&isolated); err != nil || !isolated {
			t.Fatal("requires isolated marker")
		}
		tx, err = conn.Begin(ctx)
	} else {
		url := os.Getenv("GENERATION_TEST_DATABASE_URL")
		if url == "" {
			t.Skip("disposable database not configured")
		}
		if err := testdb.Validate(url); err != nil {
			t.Fatal(err)
		}
		pool, poolErr := pgxpool.New(ctx, url)
		if poolErr != nil {
			t.Fatal(poolErr)
		}
		defer pool.Close()
		if err := testdb.VerifyConnected(ctx, pool); err != nil {
			t.Fatal(err)
		}
		tx, err = pool.Begin(ctx)
	}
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
	for _, sql := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE generation_jobs (error_code text, refunded_points numeric DEFAULT 0, id uuid PRIMARY KEY,user_id uuid,api_key_id uuid,offering_id uuid,price_version_id uuid,reservation_id uuid,
		 model_billing_snapshot jsonb,request_fingerprint text,status text,capability text DEFAULT 'text',upstream_request_id text,upstream_task_id text,result_reference text,
		 completed_at timestamptz,created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now(),due_points numeric(20,6),
		 reserved_points numeric(20,6) DEFAULT 0,charged_points numeric(20,6) DEFAULT 0)`,
		`CREATE TEMP TABLE upstream_calls (id uuid PRIMARY KEY,job_id uuid,sequence_no int DEFAULT 1,dispatch_review_id uuid,
		 request_fingerprint text,status text,provider text DEFAULT 'aicost',credential_scope text DEFAULT 'primary-token',
		 upstream_request_id text,upstream_task_id text,submitted_at timestamptz,completed_at timestamptz,
		 dispatch_constraints jsonb,consume_raw numeric(30,12),refund_raw numeric(30,12),reconciliation_status text DEFAULT 'pending')`,
		`CREATE TEMP TABLE price_versions (id uuid,offering_id uuid,billing_unit text,pricing_rule jsonb,upstream_reference jsonb)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks (call_id uuid PRIMARY KEY,checked_at timestamptz,matched_at timestamptz,
		 consume_amount numeric,refund_amount numeric)`,
		`CREATE TEMP TABLE usage_records (id uuid,job_id uuid,upstream_call_id uuid,sequence_no int,source text,upstream_request_id text,upstream_event_id text,
		 usage_dimensions jsonb,upstream_consume numeric(20,6),upstream_refund numeric(20,6),user_charged_points numeric(20,6) DEFAULT 0,
		 reconciliation_status text,occurred_at timestamptz,UNIQUE(job_id,sequence_no),UNIQUE(source,upstream_event_id))`,
		`CREATE TEMP TABLE api_keys (id uuid,user_id uuid,points_limit numeric,consumed_points numeric(20,6) DEFAULT 0,reserved_points numeric DEFAULT 0)`,
		`CREATE TEMP TABLE wallets (user_id uuid PRIMARY KEY,available_points numeric(20,6) DEFAULT 0,reserved_points numeric(20,6) DEFAULT 0,
		 version bigint DEFAULT 0,updated_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger (id uuid,user_id uuid,entry_type text,source_id uuid,delta_available numeric(20,6),delta_reserved numeric(20,6),
		 available_after numeric(20,6),reserved_after numeric(20,6),description text,UNIQUE(entry_type,source_id))`,
	} {
		exec(sql)
	}
	exec(`INSERT INTO users VALUES($1)`, testUser)
	exec(`INSERT INTO api_keys(id,user_id,points_limit) VALUES($1,$2,0.5)`, testKey, testUser)
	exec(`INSERT INTO wallets(user_id,available_points) VALUES($1,10)`, testUser)
	exec(`INSERT INTO generation_jobs(id,user_id,api_key_id,model_billing_snapshot,request_fingerprint,status,upstream_request_id)
	 VALUES($1,$2,$3,'{"billing_unit":"image","pricing_rule":{"unit":"image"},"upstream_reference":{"price_multiplier":"1",
	 "aicost_billing":{"group":"g","points_per_usd":"2"}}}','fingerprint','submit_unknown','request')`, testJob, testUser, testKey)
	exec(`INSERT INTO upstream_calls(id,job_id,request_fingerprint,status,upstream_request_id,submitted_at,dispatch_constraints)
	 VALUES($1,$2,'fingerprint','unknown','request',clock_timestamp()-interval '9 minutes','{"aicost_billing":{"group":"g"}}')`, testCall, testJob)
	r := repository{tx: keyLiabilityFixtureTx{tx}}
	claim := func(eligible bool) unconfirmedLedgerCall {
		t.Helper()
		var call unconfirmedLedgerCall
		err := r.tx.QueryRow(ctx, claimUnconfirmedLedgerSQL).Scan(&call.job, &call.owner, &call.call, &call.request)
		if eligible && (err != nil || call.request != "request") || !eligible && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("eligible=%t: %+v, %v", eligible, call, err)
		}
		return call
	}
	assertState := func(wantCharges int, wantKey, wantWallet string) {
		t.Helper()
		var jobStatus, callStatus, key, wallet string
		var charges int
		var noResult bool
		err := tx.QueryRow(ctx, `SELECT j.status,c.status,(j.result_reference IS NULL AND j.completed_at IS NULL AND c.completed_at IS NULL),
		 (SELECT count(*) FROM wallet_ledger WHERE entry_type='generation_charge'),k.consumed_points::text,w.available_points::text
		 FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id JOIN api_keys k ON k.id=j.api_key_id JOIN wallets w ON w.user_id=j.user_id`).
			Scan(&jobStatus, &callStatus, &noResult, &charges, &key, &wallet)
		if err != nil || jobStatus != "submit_unknown" || callStatus != "unknown" || !noResult || charges != wantCharges || key != wantKey || wallet != wantWallet {
			t.Fatalf("job=%s call=%s noResult=%t charges=%d key=%s wallet=%s err=%v", jobStatus, callStatus, noResult, charges, key, wallet, err)
		}
	}
	claim(false)
	exec(`UPDATE upstream_calls SET submitted_at=clock_timestamp()-interval '11 minutes'`)
	exec(`UPDATE upstream_calls SET reconciliation_status='not_required'`)
	claim(false) // Closed customer liability must not be claimed again.
	exec(`UPDATE upstream_calls SET reconciliation_status='pending'`)
	call := claim(true)
	d := dispatchRecord{Status: string(SubmitUnknown)}
	e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: "1", RefundRaw: "0.25"}
	apply := func() {
		t.Helper()
		if err := runFixtureWorker(ctx, taskBilling, pendingDispatch{JobID: call.job, UserID: call.owner}, func(ctx context.Context) error { return r.applyWorkerBill(ctx, call, d, models.AICostUSDPricing{}, e) }); err != nil {
			t.Fatal(err)
		}
	}
	apply() // Key limit is insufficient; evidence is retained, but nothing is charged.
	assertState(0, "0.000000", "10.000000")
	claim(false) // Cooldown applies even though nothing was posted.
	// Switch to exactly the same admitted price on an immutable version while
	// discarding the duplicate billing terms. The same worker must still post.
	exec(`INSERT INTO price_versions SELECT $1,$2,model_billing_snapshot->>'billing_unit',
	 model_billing_snapshot->'pricing_rule',model_billing_snapshot->'upstream_reference' FROM generation_jobs`, testPrice, testOffering)
	exec(`UPDATE generation_jobs SET price_version_id=$1,offering_id=$2,
	 model_billing_snapshot='{"config_token":"fixture","max_points":null}'`, testPrice, testOffering)
	exec(`UPDATE api_keys SET points_limit=2`)
	exec(`UPDATE unconfirmed_submission_checks SET checked_at=clock_timestamp()-interval '6 minutes'`)
	call = claim(true)
	apply()
	apply() // Replay must not debit again.
	assertState(1, "0.750000", "9.250000")
	claim(false)
}
