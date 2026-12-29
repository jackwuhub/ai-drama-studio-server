package generation

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type responseFixtureDB struct{ tx pgx.Tx }

func (db responseFixtureDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := db.tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return keyLiabilityFixtureTx{tx}, nil
}

// Exercise the real locking, settlement, wallet and Key SQL against temporary
// relations. This test never sends a generation or provider status request.
func TestXiaoxiaoHeldVideoSettlementPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var tx pgx.Tx
	var err error
	if socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR"); socket != "" {
		cfg, configErr := pgx.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
		if configErr != nil || cfg.Host != socket || len(cfg.Fallbacks) != 0 || len(socket) == 0 || socket[0] != '/' {
			t.Fatal("requires isolated Unix socket")
		}
		cfg.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
		conn, connErr := pgx.ConnectConfig(ctx, cfg)
		if connErr != nil {
			t.Fatal(connErr)
		}
		defer conn.Close(context.Background())
		var marker bool
		if err := conn.QueryRow(ctx, `SELECT isolated FROM public.xiaoxiao_video_test_marker`).Scan(&marker); err != nil || !marker {
			t.Fatalf("requires isolated Xiaoxiao video test marker: %v", err)
		}
		tx, err = conn.Begin(ctx)
	} else {
		if url == "" {
			t.Skip("neither disposable local database nor isolated PGlite socket configured")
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
	for _, sql := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE api_keys (id uuid PRIMARY KEY, user_id uuid, points_limit numeric,
			consumed_points numeric DEFAULT 0, reserved_points numeric DEFAULT 0)`,
		`CREATE TEMP TABLE wallets (user_id uuid PRIMARY KEY, available_points numeric DEFAULT 0,
			reserved_points numeric DEFAULT 0, version int DEFAULT 0, updated_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger (id uuid PRIMARY KEY, entry_type text, source_id uuid, user_id uuid,
			delta_available numeric, delta_reserved numeric, available_after numeric, reserved_after numeric, description text,
			UNIQUE(entry_type,source_id))`,
		`CREATE TEMP TABLE price_versions (id uuid PRIMARY KEY, offering_id uuid, billing_unit text, pricing_rule jsonb, upstream_reference jsonb)`,
		`CREATE TEMP TABLE generation_jobs (id uuid PRIMARY KEY, user_id uuid, api_key_id uuid, reservation_id uuid,
			capability text, offering_id uuid, price_version_id uuid, status text, request_fingerprint text DEFAULT 'same',
			upstream_request_id text, upstream_task_id text, due_points numeric(20,6), charged_points numeric(20,6) DEFAULT 0,
			reserved_points numeric, result_reference text, result_expires_at timestamptz, error_code text, completed_at timestamptz, updated_at timestamptz)`,
		`CREATE TEMP TABLE upstream_calls (billing_response_unusable boolean DEFAULT false, billing_disposition text, billing_disposition_reason text, id uuid PRIMARY KEY, job_id uuid, sequence_no int DEFAULT 1, status text,
			provider text, credential_scope text, request_fingerprint text DEFAULT 'same', upstream_request_id text, upstream_task_id text,
			dispatch_constraints jsonb, consume_raw numeric, refund_raw numeric, reconciliation_status text, completed_at timestamptz, observed_result jsonb, xiaoxiao_statement_quota_per_cny bigint)`,
		`CREATE TEMP TABLE usage_records (id uuid PRIMARY KEY, job_id uuid, upstream_call_id uuid, sequence_no int, source text,
			upstream_request_id text, upstream_event_id text, usage_dimensions jsonb, upstream_consume numeric, upstream_refund numeric,
			reconciliation_status text, occurred_at timestamptz, user_charged_points numeric DEFAULT 0, UNIQUE(job_id,sequence_no))`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	hold, err := wallet.ParseAmount("2.500000")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                          string
		seconds                       uint64
		charge, available, unusedHold string
	}{
		{"full duration", 5, "2.500000", "7.500000", "0"},
		{"shorter output", 4, "2.000000", "8.000000", "0.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer fixture.Rollback(context.Background())
			for _, step := range []struct {
				query string
				args  []any
			}{
				{`INSERT INTO pg_temp.users VALUES ($1)`, []any{testUser}},
				{`INSERT INTO pg_temp.api_keys (id,user_id,points_limit) VALUES ($1,$2,5)`, []any{testKey, testUser}},
				{`INSERT INTO pg_temp.wallets (user_id,available_points) VALUES ($1,10)`, []any{testUser}},
				{`INSERT INTO pg_temp.price_versions VALUES ($1,$2,'second','{"unit":"second","per_second":"0.5"}',
					'{"provider":"xiaoxiao","billing_mode":"response_usage"}')`, []any{testPrice, testOffering}},
				{`INSERT INTO pg_temp.generation_jobs (id,user_id,api_key_id,capability,offering_id,price_version_id,status,reserved_points,upstream_task_id)
					VALUES ($1,$2,$3,'video_generation',$4,$5,'running',2.5,'task_1')`, []any{testJob, testUser, testKey, testOffering, testPrice}},
				{`INSERT INTO pg_temp.upstream_calls (id,job_id,status,provider,credential_scope,upstream_task_id)
					VALUES ($1,$2,'running','xiaoxiao','channel:xiaoxiao','task_1')`, []any{testCall, testJob}},
			} {
				if _, err := fixture.Exec(ctx, step.query, step.args...); err != nil {
					t.Fatal(err)
				}
			}
			db := keyLiabilityFixtureTx{fixture}
			if err := wallet.HoldPostpayTx(ctx, db, testUser, testJob, hold); err != nil {
				t.Fatal(err)
			}
			d := dispatchRecord{Model: "h3-video", TaskID: "task_1", Scope: models.XiaoxiaoCatalogScope, RequestParameters: []byte(`{"count":5}`)}
			o, err := xiaoxiaoVideoObservation(d, dispatchContract{ResponseUnit: pricing.Second}, upstreammedia.VideoStatus{
				TaskID: d.TaskID, Status: "succeeded", Height: 480, DurationSeconds: tc.seconds,
			})
			if err != nil {
				t.Fatal(err)
			}
			expires := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
			req := PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall, Usage: o.Usage,
				Evidence: &PostpayEvidence{Source: "upstream_response", ResultReference: o.Reference, ResultExpiresAt: &expires}}
			for _, replay := range []bool{false, true} {
				got, err := (Store{}).SettlePostpayTx(ctx, db, req)
				if err != nil || got.Status != Succeeded || got.Replayed != replay || got.ChargedPoints.String() != tc.charge {
					t.Fatalf("replay=%v settlement=%+v err=%v", replay, got, err)
				}
			}
			var ok bool
			err = fixture.QueryRow(ctx, `SELECT j.status='succeeded' AND j.charged_points=$2::text::numeric AND j.reserved_points=0
				AND w.available_points=$3::text::numeric AND w.reserved_points=0
				AND k.consumed_points=$2::text::numeric AND k.reserved_points=0
				AND u.source='upstream_response' AND u.user_charged_points=$2::text::numeric
				AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE source_id=j.id)=2
				AND EXISTS (SELECT 1 FROM pg_temp.wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge'
					AND delta_available=$4::text::numeric AND delta_reserved=-2.5)
				FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id
				JOIN pg_temp.api_keys k ON k.id=j.api_key_id JOIN pg_temp.usage_records u ON u.job_id=j.id
				WHERE j.id=$1`, testJob, tc.charge, tc.available, tc.unusedHold).Scan(&ok)
			if err != nil || !ok {
				t.Fatalf("wallet, Key, or ledger mismatch after settlement and replay: %v", err)
			}
		})
	}
	for _, status := range []string{"succeeded", "failed"} {
		t.Run("Omni "+status, func(t *testing.T) {
			fixture, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer fixture.Rollback(context.Background())
			for _, step := range []struct {
				query string
				args  []any
			}{
				{`INSERT INTO pg_temp.users VALUES ($1)`, []any{testUser}},
				{`INSERT INTO pg_temp.api_keys (id,user_id,points_limit) VALUES ($1,$2,5)`, []any{testKey, testUser}},
				{`INSERT INTO pg_temp.wallets (user_id,available_points) VALUES ($1,10)`, []any{testUser}},
				{`INSERT INTO pg_temp.price_versions VALUES ($1,$2,'request','{"unit":"request","per_request":"0.44"}',
					'{"provider":"xiaoxiao","billing_mode":"response_usage"}')`, []any{testPrice, testOffering}},
				{`INSERT INTO pg_temp.generation_jobs (id,user_id,api_key_id,capability,offering_id,price_version_id,status,reserved_points,upstream_task_id)
					VALUES ($1,$2,$3,'video_generation',$4,$5,'running',0.44,'task_1')`, []any{testJob, testUser, testKey, testOffering, testPrice}},
				{`INSERT INTO pg_temp.upstream_calls (id,job_id,status,provider,credential_scope,upstream_task_id)
					VALUES ($1,$2,'running','xiaoxiao','channel:xiaoxiao','task_1')`, []any{testCall, testJob}},
			} {
				if _, err := fixture.Exec(ctx, step.query, step.args...); err != nil {
					t.Fatal(err)
				}
			}
			db := keyLiabilityFixtureTx{fixture}
			hold, _ := wallet.ParseAmount("0.44")
			if err := wallet.HoldPostpayTx(ctx, db, testUser, testJob, hold); err != nil {
				t.Fatal(err)
			}
			spec := omniVideoContract()
			d := dispatchRecord{JobID: testJob, CallID: testCall, Model: spec.Model, TaskID: "task_1", Scope: models.XiaoxiaoCatalogScope,
				RequestParameters: []byte(`{"count":11,"resolution":"1080p"}`)}
			o, err := xiaoxiaoVideoObservation(d, dispatchContract{ResponseUnit: pricing.Request, XiaoxiaoVideo: &spec}, upstreammedia.VideoStatus{
				TaskID: d.TaskID, Status: status, DurationSeconds: 11,
			})
			charge, balance, records := "0", "10", 0
			if status == "succeeded" {
				if err != nil || o.Usage != (pricing.Usage{Requests: 1}) {
					t.Fatalf("expected one request, got %+v %v", o, err)
				}
				expires := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
				req := PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall, Usage: o.Usage,
					Evidence: &PostpayEvidence{Source: "upstream_response", ResultReference: o.Reference, ResultExpiresAt: &expires}}
				for _, replay := range []bool{false, true} {
					got, err := (Store{}).SettlePostpayTx(ctx, db, req)
					if err != nil || got.Status != Succeeded || got.Replayed != replay || got.ChargedPoints.String() != "0.440000" {
						t.Fatalf("replay=%v settlement=%+v err=%v", replay, got, err)
					}
				}
				charge, balance, records = "0.44", "9.56", 1
			} else {
				if err != ErrEvidence {
					t.Fatalf("failed output yielded settlement evidence: %+v %v", o, err)
				}
				for _, dispatch := range []bool{true, false} {
					got, err := (repository{tx: db}).markDispatchFailed(ctx, d, "UPSTREAM_FAILED")
					if got != dispatch || err != nil {
						t.Fatalf("failure expected transition %v, got %v %v", dispatch, got, err)
					}
				}
			}
			var ok bool
			err = fixture.QueryRow(ctx, `SELECT j.status=$2 AND j.charged_points=$3::text::numeric AND j.reserved_points=0
				AND w.available_points=$4::text::numeric AND w.reserved_points=0 AND k.consumed_points=$3::text::numeric
				AND (SELECT count(*) FROM pg_temp.usage_records WHERE job_id=j.id)=$5
				AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')=$5
				FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id
				JOIN pg_temp.api_keys k ON k.id=j.api_key_id WHERE j.id=$1`, testJob, status, charge, balance, records).Scan(&ok)
			if err != nil || !ok {
				t.Fatalf("wallet, Key, or ledger mismatch after %s and replay: %v", status, err)
			}
		})
	}
}

func TestXiaoxiaoFinalStatementPostgres(t *testing.T) {
	ctx := t.Context()
	var tx pgx.Tx
	var err error
	if socket := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR"); socket != "" {
		cfg, configErr := pgx.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
		if configErr != nil || cfg.Host != socket || len(cfg.Fallbacks) != 0 || socket[0] != '/' {
			t.Fatal("requires isolated Unix socket")
		}
		cfg.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
		conn, connErr := pgx.ConnectConfig(ctx, cfg)
		if connErr != nil {
			t.Fatal(connErr)
		}
		defer conn.Close(context.Background())
		var marker bool
		if err := conn.QueryRow(ctx, `SELECT isolated FROM public.xiaoxiao_video_test_marker`).Scan(&marker); err != nil || !marker {
			t.Fatalf("requires isolated Xiaoxiao video test marker: %v", err)
		}
		tx, err = conn.Begin(ctx)
	} else {
		url := os.Getenv("GENERATION_TEST_DATABASE_URL")
		if url == "" {
			t.Skip("isolated database not configured")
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
	for _, sql := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE api_keys (id uuid PRIMARY KEY,user_id uuid,points_limit numeric,consumed_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,
		 settled_ledger_limit_overage numeric NOT NULL DEFAULT 0, CHECK (consumed_points+reserved_points <= points_limit+settled_ledger_limit_overage))`,
		`CREATE FUNCTION pg_temp.shrink_settled_ledger_key_overage() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		 NEW.settled_ledger_limit_overage := LEAST(NEW.settled_ledger_limit_overage,CASE WHEN NEW.points_limit IS NULL THEN 0 ELSE
		 GREATEST(0,NEW.consumed_points+NEW.reserved_points-NEW.points_limit) END); RETURN NEW;
		 END; $$`,
		`CREATE TRIGGER api_keys_shrink_ledger_overage BEFORE UPDATE OF consumed_points,reserved_points,points_limit,settled_ledger_limit_overage
		 ON pg_temp.api_keys FOR EACH ROW EXECUTE FUNCTION pg_temp.shrink_settled_ledger_key_overage()`,
		`CREATE TEMP TABLE wallets (user_id uuid PRIMARY KEY,available_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,version int DEFAULT 0,updated_at timestamptz)`,
		`CREATE TEMP TABLE wallet_ledger (id uuid PRIMARY KEY,entry_type text,source_id uuid,user_id uuid,delta_available numeric,delta_reserved numeric,
		 available_after numeric,reserved_after numeric,description text,UNIQUE(entry_type,source_id))`,
		`CREATE TEMP TABLE price_versions (id uuid PRIMARY KEY,offering_id uuid,billing_unit text,pricing_rule jsonb,upstream_reference jsonb)`,
		`CREATE TEMP TABLE generation_jobs (id uuid PRIMARY KEY,user_id uuid,api_key_id uuid,reservation_id uuid,capability text,offering_id uuid,price_version_id uuid,status text,
		 request_fingerprint text DEFAULT 'same',upstream_request_id text,upstream_task_id text,due_points numeric(20,6),charged_points numeric(20,6) DEFAULT 0,
		 refunded_points numeric(20,6) DEFAULT 0,reserved_points numeric(20,6) DEFAULT 0,result_reference text,result_expires_at timestamptz,error_code text,completed_at timestamptz,
		 updated_at timestamptz,task_completed_at timestamptz,billing_pending_since timestamptz,created_at timestamptz DEFAULT now(),validated_parameters jsonb,
		 model_billing_snapshot jsonb DEFAULT '{}')`,
		`CREATE TEMP TABLE upstream_calls (billing_response_unusable boolean DEFAULT false, billing_disposition text, billing_disposition_reason text, id uuid PRIMARY KEY,job_id uuid,sequence_no int DEFAULT 1,status text,provider text,credential_scope text,
		 upstream_model_id text,request_fingerprint text DEFAULT 'same',upstream_request_id text,upstream_task_id text,dispatch_constraints jsonb,dispatch_pricing jsonb,
		 consume_raw numeric(30,12) DEFAULT 0,refund_raw numeric(30,12) DEFAULT 0,reconciliation_status text DEFAULT 'pending',completed_at timestamptz,submitted_at timestamptz,
		 observed_result jsonb,dispatch_review_id uuid,xiaoxiao_statement_quota_per_cny bigint,xiaoxiao_statement_checked_at timestamptz)`,
		`CREATE TEMP TABLE usage_records (id uuid PRIMARY KEY,job_id uuid,upstream_call_id uuid,sequence_no int,source text,
		 upstream_request_id text,upstream_event_id text,usage_dimensions jsonb,upstream_consume numeric,upstream_refund numeric,reconciliation_status text,
		 occurred_at timestamptz,user_charged_points numeric DEFAULT 0,UNIQUE(job_id,sequence_no))`,
		`CREATE TEMP TABLE aicost_original_bills (call_id uuid PRIMARY KEY)`,
		`CREATE TEMP TABLE xiaoxiao_statement_confirmations (call_id uuid PRIMARY KEY,request_id text UNIQUE,provider_model text,log_id bigint,quota bigint,
		 quota_per_cny bigint,markup_percent numeric,final_points numeric(20,6),matched_tier text,refund_quota bigint DEFAULT 0)`,
		`CREATE TEMP TABLE xiaoxiao_billing_adjustments (id uuid DEFAULT gen_random_uuid(),job_id uuid,call_id uuid,request_id text,net_quota bigint,refund_quota bigint,effective_points numeric,delta_points numeric,UNIQUE(call_id,net_quota,refund_quota))`,
		`CREATE TEMP TABLE skill_continuity_recognitions (child_job_id uuid)`,
		`CREATE TEMP TABLE audit_events (id uuid,actor_type text,action text,resource_type text,resource_id uuid,request_id text,outcome text,metadata jsonb)`,
		`CREATE TEMP TABLE unconfirmed_submission_checks (call_id uuid,matched_at timestamptz)`,
	} {
		if _, err = tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("authorized legacy text posts exact difference and is replay safe", func(t *testing.T) {
		fixture, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer fixture.Rollback(ctx)
		db := keyLiabilityFixtureTx{fixture}
		r := repository{tx: db}
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := db.Exec(ctx, q, args...); err != nil {
				t.Fatal(err)
			}
		}
		exec(`INSERT INTO public.users VALUES($1)`, testUser)
		exec(`INSERT INTO public.wallets(user_id,available_points) VALUES($1,9)`, testUser)
		exec(`INSERT INTO public.price_versions VALUES($1,$2,'token','{"unit":"token","per_1000000_input":"1.1","per_1000000_output":"2.2"}',
 '{"provider":"xiaoxiao","billing_mode":"response_usage","platform_markup_percent":"10","platform_reference_rule":{"unit":"token","per_1000000_input":"1","per_1000000_output":"2"}}')`, testPrice, testOffering)
		exec(`INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,upstream_request_id,due_points,charged_points) VALUES($1,$2,$3,$4,'text','succeeded','legacy-request',1,1)`, testJob, testUser, testOffering, testPrice)
		exec(`INSERT INTO public.upstream_calls(id,job_id,status,provider,credential_scope,upstream_model_id,upstream_request_id,dispatch_constraints,observed_result) VALUES($1,$2,'succeeded','xiaoxiao','channel:xiaoxiao','legacy-model','legacy-request','{"platform_owned":true}','{}')`, testCall, testJob)
		exec(`INSERT INTO public.wallet_ledger(id,entry_type,source_id,user_id,delta_available,delta_reserved) VALUES(gen_random_uuid(),'generation_charge',$1,$2,-1,0)`, testJob, testUser)
		exec(`INSERT INTO public.usage_records(id,job_id,upstream_call_id,sequence_no,source,user_charged_points) VALUES(gen_random_uuid(),$1,$2,1,'upstream_response',1)`, testJob, testCall)
		exec(`INSERT INTO public.audit_events(resource_type,resource_id,request_id,action,outcome,actor_type,metadata) VALUES('upstream_call',$1,'legacy-request','xiaoxiao.legacy_statement_cost_verified','succeeded','system','{"log_id":42,"consume_quota":250000,"refund_quota":0,"observed_quota_per_cny":500000}')`, testCall)
		exec(`INSERT INTO public.unconfirmed_submission_checks VALUES($1,now())`, testCall)
		d, a, err := r.readLegacyXiaoxiaoAudit(ctx, testJob)
		if err != nil || a.log != 42 {
			t.Fatalf("cost audit: %+v %v", a, err)
		}
		e := xiaoxiao.BillingEvidence{RequestID: d.RequestID, ModelName: d.Model, LogID: 42, ConsumeQuota: 250000, Quota: 250000}
		for _, tc := range []struct {
			apply bool
			want  string
		}{{false, "credit"}, {true, "credit"}, {true, "already_final"}} {
			got, err := r.finalizeLegacyXiaoxiaoText(ctx, a.owner, d, e, 500000, tc.apply)
			if err != nil || got != tc.want {
				t.Fatalf("%+v: %s %v", tc, got, err)
			}
		}
		var correct bool
		if err := db.QueryRow(ctx, `SELECT j.charged_points-j.refunded_points=0.55 AND j.due_points=0.55 AND w.available_points=9.45
 AND c.xiaoxiao_statement_quota_per_cny IS NULL AND c.reconciliation_status='matched'
 AND (SELECT count(*) FROM public.xiaoxiao_billing_adjustments)=1
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id JOIN public.wallets w ON w.user_id=j.user_id`).Scan(&correct); err != nil || !correct {
			t.Fatalf("final amounts not applied: %v %v", correct, err)
		}
	})
	for _, tc := range []struct {
		name, initialWallet, initialKey, after, charge string
		quota                                          int64
		skipProvisional                                bool
		failProvisional                                bool
		pendingDelivery                                bool
		competingCharges                               bool
		expiredDelivery                                bool
		legacyFrozenDue                                bool
		frozenResponsePrice                            bool
	}{
		{name: "refund excess hold", initialWallet: "10", initialKey: "10", after: "9", charge: "1", quota: 400000},
		{name: "collect top up", initialWallet: "10", initialKey: "10", after: "7", charge: "3", quota: 1200000},
		{name: "explicit zero releases all", initialWallet: "2.5", initialKey: "10", after: "2.5", charge: "0"},
		{name: "microcharge applies a percentage once", initialWallet: "10", initialKey: "10", after: "9.999970", charge: "0.000030", quota: 12},
		{name: "equal charge writes no adjustment", initialWallet: "10", initialKey: "10", after: "8", charge: "2", quota: 800000},
		{name: "positive adjustment exceeds wallet and Key", initialWallet: "2.5", initialKey: "2.5", after: "-0.5", charge: "3", quota: 1200000},
		{name: "provisional and adjustment exceed both gates", initialWallet: "2.5", initialKey: "2.5", after: "-3", charge: "4", quota: 1600000, competingCharges: true},
		{name: "refund reduces existing Key overage", initialWallet: "2.5", initialKey: "2.5", after: "0", charge: "1", quota: 400000, competingCharges: true},
		{name: "direct statement exceeds both gates", initialWallet: "2.5", initialKey: "2.5", after: "-0.5", charge: "3", quota: 1200000, skipProvisional: true},
		{name: "failed provisional rolls back before direct statement", initialWallet: "10", initialKey: "10", after: "7", charge: "3", quota: 1200000, skipProvisional: true, failProvisional: true},
		{name: "resume legacy confirmed but unposted due", initialWallet: "2.5", initialKey: "2.5", after: "-0.5", charge: "3", quota: 1200000, skipProvisional: true, legacyFrozenDue: true},
		{name: "direct statement leaves pending delivery alone", initialWallet: "2.5", initialKey: "2.5", after: "-0.5", charge: "3", quota: 1200000, skipProvisional: true, pendingDelivery: true},
		{name: "verified output with expired delivery can bill without restoring delivery", initialWallet: "2.5", initialKey: "2.5", after: "-0.5", charge: "3", quota: 1200000, expiredDelivery: true},
		{name: "admitted statement from immutable response price", initialWallet: "10", initialKey: "10", after: "7", charge: "3", quota: 1200000, frozenResponsePrice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer fixture.Rollback(context.Background())
			db := keyLiabilityFixtureTx{fixture}
			r := repository{tx: db}
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := fixture.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO pg_temp.users VALUES ($1)`, testUser)
			exec(`INSERT INTO pg_temp.api_keys (id,user_id,points_limit) VALUES ($1,$2,$3::text::numeric)`, testKey, testUser, tc.initialKey)
			exec(`INSERT INTO pg_temp.wallets (user_id,available_points) VALUES ($1,$2::text::numeric)`, testUser, tc.initialWallet)
			exec(`INSERT INTO pg_temp.price_versions VALUES ($1,$2,'second','{"unit":"second","per_second":"0.5"}',
			 '{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","xiaoxiao_statement_markup_percent":"25"}')`, testPrice, testOffering)
			exec(`INSERT INTO pg_temp.generation_jobs (id,user_id,api_key_id,capability,offering_id,price_version_id,status,reserved_points,upstream_task_id,upstream_request_id)
			 VALUES ($1,$2,$3,'video_generation',$4,$5,'running',2.5,'task','request')`, testJob, testUser, testKey, testOffering, testPrice)
			exec(`INSERT INTO pg_temp.upstream_calls (id,job_id,status,provider,credential_scope,upstream_task_id,upstream_request_id,upstream_model_id,xiaoxiao_statement_quota_per_cny)
			 VALUES ($1,$2,'running','xiaoxiao','channel:xiaoxiao','task','request','h3-video',500000)`, testCall, testJob)
			if tc.frozenResponsePrice {
				exec(`UPDATE pg_temp.price_versions SET upstream_reference='{"provider":"platform","billing_mode":"response_usage",
				 "platform_markup_percent":"25","platform_reference_rule":{"unit":"second","per_second":"0.4"}}'::jsonb`)
				exec(`UPDATE pg_temp.upstream_calls SET dispatch_constraints='{"platform_owned":true,"billing_mode":"response_usage","response_billing_unit":"second"}'::jsonb`)
			}
			hold, _ := wallet.ParseAmount("2.5")
			if err := wallet.HoldPostpayTx(ctx, db, testUser, testJob, hold); err != nil {
				t.Fatal(err)
			}
			obs := observedGeneration{Usage: pricing.Usage{Seconds: 4}, RequestedSeconds: 5, Reference: "xiaoxiao-video:task"}
			obs.VideoCompletionVerified = tc.frozenResponsePrice
			d := dispatchRecord{JobID: testJob, CallID: testCall, Scope: models.XiaoxiaoCatalogScope, Capability: "video_generation", Model: "h3-video", RequestID: "request", TaskID: "task"}
			raw, err := r.encodeObservation(ctx, &obs)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.recordObservation(ctx, d, raw); err != nil {
				t.Fatal(err)
			}
			// The panel reuses its local log ID for a distinct exact request.
			// Keep request_id and call_id unique; log_id is evidence, not identity.
			exec(`INSERT INTO pg_temp.xiaoxiao_statement_confirmations
				(call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points,matched_tier)
				VALUES ('95000000-0000-4000-8000-000000000101','prior-request','h3-video',1,10,500000,25,0.000025,'prior')`)
			got, err := r.readDispatch(ctx, testUser, testKey, testJob, true)
			if err != nil || !got.Downloadable || got.Status != "succeeded" || got.XiaoxiaoTerms == nil || got.XiaoxiaoTerms.Markup != "25" {
				t.Fatalf("delivery should already be available: status=%s downloadable=%t err=%v", got.Status, got.Downloadable, err)
			}
			if tc.frozenResponsePrice {
				contract, _, err := readContract(got)
				if err != nil || contract.BillingMode != models.BillingXiaoxiaoStatement || !got.XiaoxiaoTerms.ConfiguredProvisional {
					t.Fatalf("response price with admitted quota lost statement terms: %+v %v", got.XiaoxiaoTerms, err)
				}
			}
			provisionalWallet, otherKeyConsumption := tc.initialWallet, 0
			if tc.competingCharges {
				// Spend part of the wallet on a different order between admission
				// and response; another accepted charge exhausts most of the Key.
				provisionalWallet, otherKeyConsumption = "1", 2
				exec(`UPDATE pg_temp.api_keys SET consumed_points=2`)
				exec(`UPDATE pg_temp.wallets SET available_points=-1.5`)
			}
			finalStatus := "succeeded"
			if tc.expiredDelivery {
				finalStatus = "failed"
				exec(`UPDATE pg_temp.generation_jobs SET status='failed',error_code='VIDEO_RESULT_EXPIRED',result_reference=NULL`)
				exec(`UPDATE pg_temp.upstream_calls SET status='failed',observed_result=observed_result || '{"video_completion_verified":true}'::jsonb`)
			}
			if tc.failProvisional {
				attempt, err := fixture.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := attempt.Exec(ctx, `ALTER TABLE pg_temp.wallet_ledger ADD CHECK (entry_type <> 'generation_charge')`); err != nil {
					t.Fatal(err)
				}
				_, err = (repository{tx: keyLiabilityFixtureTx{attempt}}).postXiaoxiaoProvisional(ctx, testUser, d)
				if err == nil {
					t.Fatal("expected provisional ledger failure")
				}
				if err := attempt.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				var unchanged bool
				err = fixture.QueryRow(ctx, `SELECT j.reserved_points=2.5 AND j.charged_points=0
				 AND w.available_points=$1::text::numeric-2.5 AND w.reserved_points=2.5
				 AND NOT EXISTS (SELECT 1 FROM pg_temp.wallet_ledger WHERE entry_type='generation_charge')
				 FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id`, tc.initialWallet).Scan(&unchanged)
				if err != nil || !unchanged {
					t.Fatalf("failed provisional must retain hold without charging: %v", err)
				}
			}
			if !tc.skipProvisional {
				for _, reason := range []string{"posted", "already_posted"} {
					if decision, err := r.postXiaoxiaoProvisional(ctx, testUser, d); err != nil || decision.Reason != reason {
						t.Fatalf("provisional: %+v; expected %s: %v", decision, reason, err)
					}
				}
				var provisional bool
				err = fixture.QueryRow(ctx, `SELECT j.status=$3 AND j.reserved_points=0 AND j.charged_points=2
				 AND w.available_points=$1::text::numeric-2 AND w.reserved_points=0 AND k.consumed_points=2+$2::int
				 AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE entry_type='generation_charge')=1
				 FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id JOIN pg_temp.api_keys k ON k.id=j.api_key_id`, provisionalWallet, otherKeyConsumption, finalStatus).Scan(&provisional)
				if err != nil || !provisional {
					t.Fatalf("provisional charge mismatch: %v", err)
				}
			}
			if tc.pendingDelivery {
				finalStatus = "settlement_pending"
				exec(`UPDATE pg_temp.generation_jobs SET status='settlement_pending',task_completed_at=NULL,completed_at=NULL,result_reference=NULL`)
				exec(`UPDATE pg_temp.upstream_calls SET status='running',completed_at=NULL,observed_result=observed_result || '{"video_cache_pending":true}'::jsonb`)
			}
			if claimed, confirmed, err := r.claimXiaoxiaoStatement(ctx, testUser, d); !claimed || confirmed || err != nil {
				t.Fatalf("claim = %t / %t / %v", claimed, confirmed, err)
			}
			if claimed, _, err := r.claimXiaoxiaoStatement(ctx, testUser, d); claimed || err != nil {
				t.Fatalf("replay claim = %t / %v", claimed, err)
			}
			exec(`UPDATE pg_temp.upstream_calls SET xiaoxiao_statement_checked_at=statement_timestamp()-interval '4 seconds'`)
			if claimed, _, err := r.claimXiaoxiaoStatement(ctx, testUser, d); claimed || err != nil {
				t.Fatalf("early claim = %t / %v", claimed, err)
			}
			exec(`UPDATE pg_temp.upstream_calls SET xiaoxiao_statement_checked_at=statement_timestamp()-interval '5 seconds'`)
			if claimed, _, err := r.claimXiaoxiaoStatement(ctx, testUser, d); !claimed || err != nil {
				t.Fatalf("retry claim = %t / %v", claimed, err)
			}
			evidence := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: d.RequestID, ModelName: d.Model, LogType: 2, LogID: 1, Quota: tc.quota, ConsumeQuota: tc.quota, BillingSource: "wallet", MatchedTier: "standard"}
			if tc.charge == "0" || tc.charge == "0.000030" {
				evidence.RefundQuota = 1
				evidence.ConsumeQuota++
			}
			candidate := &evidence
			if tc.legacyFrozenDue {
				// The previous implementation could commit exact evidence without
				// posting a direct charge. Resume from that immutable confirmation.
				exec(`INSERT INTO pg_temp.xiaoxiao_statement_confirmations
				 (call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points,matched_tier)
				 VALUES ($1,'request','h3-video',1,1200000,500000,25,3,'standard')`, testCall)
				j, err := r.lockXiaoxiaoSettlement(ctx, testUser, d)
				if err != nil {
					t.Fatal(err)
				}
				charged, _ := wallet.ParseAmount("3")
				if err := r.recordXiaoxiaoStatement(ctx, d, j, evidence, charged); err != nil {
					t.Fatal(err)
				}
				candidate = nil
			}
			if tc.after == "-3" {
				attempt, err := fixture.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := attempt.Exec(ctx, `ALTER TABLE pg_temp.wallet_ledger ADD CHECK (entry_type <> 'generation_statement_adjustment')`); err != nil {
					t.Fatal(err)
				}
				err = scheduledXiaoxiaoStatement(ctx, repository{tx: keyLiabilityFixtureTx{attempt}}, testUser, d, *got.XiaoxiaoTerms, &evidence)
				if err == nil {
					t.Fatal("expected ledger write failure to abort transaction")
				}
				if err := attempt.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				var unchanged bool
				if err := fixture.QueryRow(ctx, `SELECT j.due_points IS NULL AND j.charged_points=2 AND w.available_points=-1
				 AND k.consumed_points=4 AND NOT EXISTS (SELECT 1 FROM pg_temp.xiaoxiao_statement_confirmations WHERE call_id=$1)
				 AND NOT EXISTS (SELECT 1 FROM pg_temp.xiaoxiao_billing_adjustments)
				 FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id JOIN pg_temp.api_keys k ON k.id=j.api_key_id`, testCall).Scan(&unchanged); err != nil || !unchanged {
					t.Fatalf("failed statement update did not roll back atomically: %v", err)
				}
			}
			if err := scheduledXiaoxiaoStatement(ctx, r, testUser, d, *got.XiaoxiaoTerms, candidate); err != nil {
				t.Fatal(err)
			}
			if err := scheduledXiaoxiaoStatement(ctx, r, testUser, d, *got.XiaoxiaoTerms, nil); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE pg_temp.usage_records SET usage_dimensions='{}'::jsonb`)
			changed, err := r.refreshXiaoxiaoStatementDimensions(ctx, testUser, d, evidence)
			if err != nil || !changed {
				t.Fatalf("refresh billed dimensions: changed=%t err=%v", changed, err)
			}
			changed, err = r.refreshXiaoxiaoStatementDimensions(ctx, testUser, d, evidence)
			if err != nil || changed {
				t.Fatalf("refresh replay: changed=%t err=%v", changed, err)
			}
			other := evidence
			other.Quota++
			other.ConsumeQuota++
			if _, err := r.refreshXiaoxiaoStatementDimensions(ctx, testUser, d, other); err == nil {
				t.Fatal("changed monetary statement must not be treated as a dimensions refresh")
			}
			var final bool
			adjustments := 1
			if tc.skipProvisional || tc.charge == "2" {
				adjustments = 0
			}
			err = fixture.QueryRow(ctx, `SELECT j.status=$3 AND j.reserved_points=0 AND j.charged_points-j.refunded_points=$1::text::numeric
			 AND j.due_points=$1::text::numeric AND u.user_charged_points=$1::text::numeric
			 AND (j.status<>'settlement_pending' OR (j.completed_at IS NULL AND c.status='running' AND c.completed_at IS NULL))
			 AND (j.status<>'failed' OR (j.error_code='VIDEO_RESULT_EXPIRED' AND j.result_reference IS NULL AND c.status='failed'))
			 AND w.reserved_points=0 AND w.available_points=$2::text::numeric AND k.consumed_points=$1::text::numeric+$4::int
			 AND k.points_limit=$5::text::numeric AND k.settled_ledger_limit_overage=GREATEST(0,k.consumed_points-k.points_limit)
			 AND (SELECT count(*) FROM pg_temp.xiaoxiao_statement_confirmations WHERE matched_tier='standard')=1
			 AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE entry_type='generation_charge')=1
			 AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE entry_type='generation_statement_adjustment')=$6::int
			 AND (SELECT count(*) FROM pg_temp.xiaoxiao_billing_adjustments)=$6::int
			 FROM pg_temp.generation_jobs j JOIN pg_temp.wallets w ON w.user_id=j.user_id JOIN pg_temp.api_keys k ON k.id=j.api_key_id
			 JOIN pg_temp.upstream_calls c ON c.job_id=j.id JOIN pg_temp.usage_records u ON u.job_id=j.id`, tc.charge, tc.after, finalStatus, otherKeyConsumption, tc.initialKey, adjustments).Scan(&final)
			if err != nil || !final {
				t.Fatalf("final, wallet, key or exact-once mismatch: %v", err)
			}
			if tc.after == "-3" {
				// The general strict charge and wallet admission must remain strict.
				if err := apikey.ChargePostpayTx(ctx, db, testUser, testKey, wallet.Amount{}); !errors.Is(err, apikey.ErrLimit) {
					t.Fatalf("unrelated strict Key charge ignored limit: %v", err)
				}
				if err := wallet.HoldPostpayTx(ctx, db, testUser, testJob, wallet.Amount{}); !errors.Is(err, wallet.ErrInsufficientPoints) {
					t.Fatalf("wallet debt admitted new job: %v", err)
				}
			}
		})
	}
	t.Run("legacy text uses only frozen response pricing", func(t *testing.T) {
		fixture, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer fixture.Rollback(context.Background())
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := fixture.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		exec(`INSERT INTO pg_temp.users VALUES ($1)`, testUser)
		exec(`INSERT INTO pg_temp.wallets (user_id,available_points) VALUES ($1,10)`, testUser)
		exec(`INSERT INTO pg_temp.price_versions VALUES ($1,$2,'token','{"unit":"token","per_1000000_uncached_input":"1000","per_1000000_output":"2000","per_1000000_cache_read":"0","per_1000000_cache_write":"0"}',
		 '{"provider":"platform","billing_mode":"response_usage","platform_markup_percent":"25"}')`, testPrice, testOffering)
		exec(`INSERT INTO pg_temp.generation_jobs (id,user_id,capability,offering_id,price_version_id,status,upstream_request_id)
		 VALUES ($1,$2,'text',$3,$4,'running','frozen-request')`, testJob, testUser, testOffering, testPrice)
		exec(`INSERT INTO pg_temp.upstream_calls (id,job_id,status,provider,credential_scope,upstream_model_id,upstream_request_id,dispatch_constraints,observed_result)
		 VALUES ($1,$2,'running','xiaoxiao','channel:xiaoxiao','frozen-model','frozen-request','{"platform_owned":true}',
		 '{"Usage":{"UncachedInput":500,"Output":250},"input_tokens":500,"output_tokens":250}')`, testCall, testJob)
		s := &Service{DB: responseFixtureDB{fixture}, XiaoxiaoOnly: true} // No provider exit configured.
		if items, err := s.pendingReconciliation(ctx, "", statementBillLane); err != nil || len(items) != 0 {
			t.Fatalf("no statement terms may be inferred for the historical job: %+v %v", items, err)
		}
		if items, err := s.pendingReconciliation(ctx, "", responseBillingLane); err != nil || len(items) != 1 || items[0].JobID != testJob {
			t.Fatalf("response job was missed by the Xiaoxiao-only scan: %+v %v", items, err)
		}
		for range 2 {
			if _, err := scheduledDispatch(ctx, s, testUser, "", dispatchRecord{JobID: testJob}, responseBillingLane); err != nil {
				t.Fatal(err)
			}
		}
		var correct bool
		err = fixture.QueryRow(ctx, `SELECT j.status='succeeded' AND j.charged_points=1 AND u.source='upstream_response'
		 AND w.available_points=9 AND (SELECT count(*) FROM pg_temp.wallet_ledger WHERE entry_type='generation_charge')=1
		 AND NOT EXISTS(SELECT 1 FROM pg_temp.xiaoxiao_statement_confirmations)
		 FROM pg_temp.generation_jobs j JOIN pg_temp.usage_records u ON u.job_id=j.id JOIN pg_temp.wallets w ON w.user_id=j.user_id`).Scan(&correct)
		if err != nil || !correct {
			t.Fatalf("legacy charge should be the frozen rate, not that rate plus markup: %v", err)
		}
	})
}
