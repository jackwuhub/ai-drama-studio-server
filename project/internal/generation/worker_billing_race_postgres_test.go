package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osExec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This test requires a freshly initialized private PostgreSQL cluster. The
// launcher supplies a unique cluster name and a private Unix socket.
func TestWorkerBillingRacePostgres(t *testing.T) {
	socket, nonce := os.Getenv("WORKER_RACE_SOCKET"), os.Getenv("WORKER_RACE_NONCE")
	if socket == "" || nonce == "" {
		t.Skip("requires disposable worker race cluster")
	}
	info, err := os.Stat(socket)
	if err != nil || !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "worker-race-") || !info.IsDir() || info.Mode().Perm() != 0700 || len(nonce) != 32 {
		t.Fatal("requires private disposable socket and nonce")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires private socket")
	}
	cfg.MaxConns = 5
	pool, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { pool.Close() }()
	var name string
	var empty bool
	if err = pool.QueryRow(ctx, "SELECT current_setting('cluster_name'), to_regclass('public.users') IS NULL").Scan(&name, &empty); err != nil || name != "worker-race-"+nonce || !empty {
		t.Fatal("requires a fresh isolated cluster with matching name")
	}
	for _, sql := range []string{
		`CREATE TABLE users (id uuid PRIMARY KEY)`,
		`CREATE TABLE api_keys (id uuid PRIMARY KEY,user_id uuid,points_limit numeric,consumed_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,
		 settled_ledger_limit_overage numeric NOT NULL DEFAULT 0, CHECK (consumed_points+reserved_points <= points_limit+settled_ledger_limit_overage))`,
		`CREATE FUNCTION public.shrink_settled_ledger_key_overage() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		 NEW.settled_ledger_limit_overage := LEAST(NEW.settled_ledger_limit_overage,CASE WHEN NEW.points_limit IS NULL THEN 0 ELSE
		 GREATEST(0,NEW.consumed_points+NEW.reserved_points-NEW.points_limit) END); RETURN NEW;
		 END; $$`,
		`CREATE TRIGGER api_keys_shrink_ledger_overage BEFORE UPDATE OF consumed_points,reserved_points,points_limit,settled_ledger_limit_overage
		 ON public.api_keys FOR EACH ROW EXECUTE FUNCTION public.shrink_settled_ledger_key_overage()`,
		`CREATE TABLE wallets (user_id uuid PRIMARY KEY,available_points numeric DEFAULT 0,reserved_points numeric DEFAULT 0,version int DEFAULT 0,updated_at timestamptz)`,
		`CREATE TABLE wallet_ledger (id uuid PRIMARY KEY,entry_type text,source_id uuid,user_id uuid,delta_available numeric,delta_reserved numeric,
		 available_after numeric,reserved_after numeric,description text,UNIQUE(entry_type,source_id))`,
		`CREATE TABLE price_versions (id uuid PRIMARY KEY,offering_id uuid,billing_unit text,pricing_rule jsonb,upstream_reference jsonb)`,
		`CREATE TABLE generation_jobs (id uuid PRIMARY KEY,user_id uuid,api_key_id uuid,reservation_id uuid,capability text,offering_id uuid,price_version_id uuid,status text,
		 request_fingerprint text DEFAULT 'same',upstream_request_id text,upstream_task_id text,due_points numeric(20,6),charged_points numeric(20,6) DEFAULT 0,
		 refunded_points numeric(20,6) DEFAULT 0,reserved_points numeric(20,6) DEFAULT 0,result_reference text,result_expires_at timestamptz,error_code text,completed_at timestamptz,
		 updated_at timestamptz,task_completed_at timestamptz,billing_pending_since timestamptz,created_at timestamptz DEFAULT now(),validated_parameters jsonb,
		 model_billing_snapshot jsonb DEFAULT '{}')`,
		`CREATE TABLE upstream_calls (id uuid PRIMARY KEY,job_id uuid,sequence_no int DEFAULT 1,status text,provider text,credential_scope text,
		 upstream_model_id text,request_fingerprint text DEFAULT 'same',upstream_request_id text,upstream_task_id text,dispatch_constraints jsonb,dispatch_pricing jsonb,
		 consume_raw numeric(30,12) DEFAULT 0,refund_raw numeric(30,12) DEFAULT 0,reconciliation_status text DEFAULT 'pending',completed_at timestamptz,submitted_at timestamptz,
		 observed_result jsonb,dispatch_review_id uuid,xiaoxiao_statement_quota_per_cny bigint,xiaoxiao_statement_checked_at timestamptz)`,
		`CREATE TABLE usage_records (id uuid PRIMARY KEY,job_id uuid,upstream_call_id uuid,sequence_no int,source text,
		 upstream_request_id text,upstream_event_id text,usage_dimensions jsonb,upstream_consume numeric,upstream_refund numeric,reconciliation_status text,
		 occurred_at timestamptz,user_charged_points numeric DEFAULT 0,UNIQUE(job_id,sequence_no))`,
		`CREATE TABLE xiaoxiao_statement_confirmations (call_id uuid PRIMARY KEY,request_id text UNIQUE,provider_model text,log_id bigint,quota bigint,
		 quota_per_cny bigint,markup_percent numeric,final_points numeric(20,6),matched_tier text,refund_quota bigint DEFAULT 0)`,
		`CREATE TABLE xiaoxiao_billing_adjustments (id uuid DEFAULT gen_random_uuid(),job_id uuid,call_id uuid,request_id text,net_quota bigint,refund_quota bigint,effective_points numeric,delta_points numeric,UNIQUE(call_id,net_quota,refund_quota))`,
		`CREATE TABLE skill_continuity_recognitions (child_job_id uuid)`,
		`CREATE TABLE audit_events (id uuid,actor_type text,action text,resource_type text,resource_id uuid,request_id text,outcome text,metadata jsonb)`,
		`CREATE TABLE unconfirmed_submission_checks (call_id uuid,matched_at timestamptz)`,
	} {
		if _, err = pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                string
		finalFirst, restart bool
		quota               int64
		final               string
	}{
		{"response-first-refund", false, false, 400000, "1"},
		{"response-first-debit", false, false, 1200000, "3"},
		{"original-first", true, false, 1200000, "3"},
		{"response-restart-original", false, true, 400000, "1"},
		{"original-restart-response", true, true, 1200000, "3"},
		{"crash-during-response-original", false, true, 1200000, "3"},
		{"process-crash-recovery", false, true, 1200000, "3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec("TRUNCATE public.users,public.api_keys,public.wallets,public.wallet_ledger,public.price_versions,public.generation_jobs,public.upstream_calls,public.usage_records,public.xiaoxiao_statement_confirmations,public.xiaoxiao_billing_adjustments,public.skill_continuity_recognitions,public.audit_events,public.unconfirmed_submission_checks")
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			r := repository{tx: tx}
			seed := func(sql string, args ...any) {
				t.Helper()
				if _, err := tx.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			seed("INSERT INTO public.users VALUES ($1)", testUser)
			seed("INSERT INTO public.api_keys (id,user_id,points_limit) VALUES ($1,$2,10)", testKey, testUser)
			seed("INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)", testUser)
			seed(`INSERT INTO public.price_versions VALUES ($1,$2,'second','{"unit":"second","per_second":"0.5"}',
    '{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","xiaoxiao_statement_markup_percent":"25"}')`, testPrice, testOffering)
			seed(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,capability,offering_id,price_version_id,status,reserved_points,upstream_task_id,upstream_request_id)
    VALUES ($1,$2,$3,'video_generation',$4,$5,'running',2.5,'task','request')`, testJob, testUser, testKey, testOffering, testPrice)
			seed(`INSERT INTO public.upstream_calls(id,job_id,status,provider,credential_scope,upstream_task_id,upstream_request_id,upstream_model_id,xiaoxiao_statement_quota_per_cny)
    VALUES ($1,$2,'running','xiaoxiao','channel:xiaoxiao','task','request','h3-video',500000)`, testCall, testJob)
			hold, _ := wallet.ParseAmount("2.5")
			if err := wallet.HoldPostpayTx(ctx, tx, testUser, testJob, hold); err != nil {
				t.Fatal(err)
			}
			obs := observedGeneration{Usage: pricing.Usage{Seconds: 4}, RequestedSeconds: 5, Reference: "xiaoxiao-video:task"}
			d := dispatchRecord{JobID: testJob, CallID: testCall, Scope: models.XiaoxiaoCatalogScope, Capability: "video_generation", Model: "h3-video", RequestID: "request", TaskID: "task"}
			raw, err := r.encodeObservation(ctx, &obs)
			if err != nil {
				t.Fatal(err)
			}
			if err = r.recordObservation(ctx, d, raw); err != nil {
				t.Fatal(err)
			}
			got, err := r.readDispatch(ctx, testUser, testKey, testJob, true)
			if err != nil || got.XiaoxiaoTerms == nil {
				t.Fatalf("read terms: %v", err)
			}
			terms := *got.XiaoxiaoTerms
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			evidence := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: d.RequestID, ModelName: d.Model, LogType: 2, LogID: 1, Quota: tc.quota, ConsumeQuota: tc.quota, BillingSource: "wallet", MatchedTier: "standard"}
			apply := func(tx pgx.Tx, final bool) error {
				r := repository{tx: tx}
				if final {
					return r.applyXiaoxiaoStatement(ctx, testUser, d, terms, &evidence)
				}
				_, err := r.postXiaoxiaoProvisional(ctx, testUser, d)
				return err
			}
			if tc.name == "process-crash-recovery" {
				exe, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				for _, step := range []struct {
					mode string
					exit int
				}{
					{"crash-response", 91}, {"commit-final", 92}, {"replay-final", 0},
				} {
					cmd := osExec.CommandContext(ctx, exe, "-test.run=^TestWorkerBillingProcessChild$", "-test.timeout=20s")
					cmd.Env = append(os.Environ(), "WORKER_RACE_CHILD="+step.mode)
					output, err := cmd.CombinedOutput()
					code := 0
					if err != nil {
						var exit *osExec.ExitError
						if !errors.As(err, &exit) {
							t.Fatal(err)
						}
						code = exit.ExitCode()
					}
					if code != step.exit {
						t.Fatalf("child %s exit=%d: %s", step.mode, code, output)
					}
				}
			} else {
				first, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer first.Rollback(context.Background())
				if err = apply(first, tc.finalFirst); err != nil {
					t.Fatal(err)
				}
				if tc.restart {
					if tc.name == "crash-during-response-original" {
						var terminated bool
						if err := pool.QueryRow(ctx, "SELECT pg_terminate_backend($1)", first.Conn().PgConn().PID()).Scan(&terminated); err != nil || !terminated {
							t.Fatalf("terminate uncommitted worker connection: %v", err)
						}
						_ = first.Rollback(context.Background())
					} else if err = first.Commit(ctx); err != nil {
						t.Fatal(err)
					}
					pool.Close()
					pool, err = pgxpool.NewWithConfig(ctx, cfg.Copy())
					if err != nil {
						t.Fatal(err)
					}
					err = runFixtureWorker(ctx, taskBilling, pendingDispatch{JobID: testJob, UserID: testUser}, func(ctx context.Context) error {
						second, err := pool.Begin(ctx)
						if err != nil {
							return err
						}
						defer second.Rollback(context.Background())
						if err = apply(second, !tc.finalFirst); err != nil {
							return err
						}
						return second.Commit(ctx)
					})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					pidCh := make(chan uint32, 1)
					done := make(chan error, 1)
					go func() {
						second, err := pool.Begin(ctx)
						if err != nil {
							done <- err
							return
						}
						defer second.Rollback(context.Background())
						pidCh <- second.Conn().PgConn().PID()
						if err = apply(second, !tc.finalFirst); err == nil {
							err = second.Commit(ctx)
						}
						done <- err
					}()
					var pid uint32
					select {
					case pid = <-pidCh:
					case err = <-done:
						t.Fatalf("second begin: %v", err)
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					blocked := false
					for !blocked {
						if err = pool.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1))>0", pid).Scan(&blocked); err != nil {
							t.Fatal(err)
						}
						if !blocked {
							select {
							case err = <-done:
								t.Fatalf("second did not wait for lock: %v", err)
							case <-ctx.Done():
								t.Fatal(ctx.Err())
							case <-time.After(5 * time.Millisecond):
							}
						}
					}
					if err = first.Commit(ctx); err != nil {
						t.Fatal(err)
					}
					if err = <-done; err != nil {
						t.Fatal(err)
					}
				}
			}
			// A restart or duplicate delivery must not create another charge.
			replay, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err = apply(replay, false); err == nil {
				err = apply(replay, true)
			}
			if err != nil {
				replay.Rollback(ctx)
				t.Fatal(err)
			}
			if err = replay.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			var ok bool
			err = pool.QueryRow(ctx, `SELECT j.reserved_points=0 AND w.reserved_points=0 AND j.charged_points-j.refunded_points=$1::text::numeric
    AND w.available_points=10-$1::text::numeric AND k.consumed_points=$1::text::numeric
    AND (SELECT count(*) FROM public.wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')=1
    AND (SELECT count(*) FROM public.xiaoxiao_statement_confirmations WHERE call_id=$2)=1
    FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id JOIN public.api_keys k ON k.id=j.api_key_id WHERE j.id=$3`, tc.final, testCall, testJob).Scan(&ok)
			if err != nil || !ok {
				t.Fatal(fmt.Errorf("final wallet or ledger mismatch: %v", err))
			}
		})
	}
	t.Run("aicost", func(t *testing.T) { testAICostBillingRace(t, ctx, pool) })
}

func testAICostBillingRace(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE public.upstream_calls ADD COLUMN aicost_credential_ref text")
	exec(`CREATE TABLE public.aicost_original_bills (
	 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), job_id uuid UNIQUE, call_id uuid UNIQUE,
	 request_id text, provider_model text, consume_quota numeric, refund_quota numeric,
	 quota_per_unit numeric, log_count int, markup_percent numeric, final_points numeric, delta_points numeric)`)
	terms, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	for _, tc := range []struct {
		name       string
		finalFirst bool
		points     string
	}{
		{"response-first-refund", false, "1.25"},
		{"response-first-debit", false, "3.75"},
		{"original-first", true, "1.25"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec("TRUNCATE public.users,public.api_keys,public.wallets,public.wallet_ledger,public.price_versions,public.generation_jobs,public.upstream_calls,public.usage_records,public.aicost_original_bills")
			exec("INSERT INTO public.users VALUES ($1)", testUser)
			exec("INSERT INTO public.api_keys(id,user_id,points_limit) VALUES ($1,$2,10)", testKey, testUser)
			exec("INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)", testUser)
			exec("INSERT INTO public.price_versions VALUES ($1,$2,'request',$3::jsonb,$4::jsonb)", testPrice, testOffering, string(cfg.PricingRule), string(cfg.UpstreamReference))
			exec(`INSERT INTO public.generation_jobs(id,user_id,api_key_id,capability,offering_id,price_version_id,status,reserved_points,upstream_request_id)
			 VALUES ($1,$2,$3,'text',$4,$5,'succeeded',2.5,'request')`, testJob, testUser, testKey, testOffering, testPrice)
			obs, err := json.Marshal(observedGeneration{Usage: pricing.Usage{Requests: 1}})
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO public.upstream_calls(id,job_id,status,provider,credential_scope,upstream_model_id,upstream_request_id,aicost_credential_ref,observed_result)
			 VALUES ($1,$2,'succeeded','aicost','channel:aicost','test-model','request',$3,$4::jsonb)`, testCall, testJob, terms.CredentialRef, string(obs))
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			hold, _ := wallet.ParseAmount("2.5")
			if err = wallet.HoldPostpayTx(ctx, tx, testUser, testJob, hold); err != nil {
				tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			d := dispatchRecord{JobID: testJob, CallID: testCall, Model: "test-model", Capability: "text", Scope: models.AICostCatalogScope, RequestID: "request", AICostTerms: &terms}
			points, err := wallet.ParseAmount(tc.points)
			if err != nil {
				t.Fatal(err)
			}
			bill := aicostExactBill{points: points, consume: "100", refund: "0", quota: "100", consumeRaw: "1", refundRaw: "0", logs: 1}
			apply := func(tx pgx.Tx, final bool) error {
				r := repository{tx: tx}
				if final {
					return r.postAICostOriginal(ctx, testUser, d, bill)
				}
				return r.postAICostResponse(ctx, testUser, d)
			}
			first, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Rollback(context.Background())
			if err = apply(first, tc.finalFirst); err != nil {
				t.Fatal(err)
			}
			pidCh := make(chan uint32, 1)
			done := make(chan error, 1)
			go func() {
				second, err := pool.Begin(ctx)
				if err != nil {
					done <- err
					return
				}
				defer second.Rollback(context.Background())
				pidCh <- second.Conn().PgConn().PID()
				if err = apply(second, !tc.finalFirst); err == nil {
					err = second.Commit(ctx)
				}
				done <- err
			}()
			var pid uint32
			select {
			case pid = <-pidCh:
			case err = <-done:
				t.Fatalf("second begin: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			for {
				var blocked bool
				if err = pool.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1))>0", pid).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case err = <-done:
					t.Fatalf("second did not wait for lock: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(5 * time.Millisecond):
				}
			}
			if err = first.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			replay, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err = apply(replay, false); err == nil {
				err = apply(replay, true)
			}
			if err != nil {
				replay.Rollback(ctx)
				t.Fatal(err)
			}
			if err = replay.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			var ok bool
			err = pool.QueryRow(ctx, `SELECT j.reserved_points=0 AND w.reserved_points=0 AND j.charged_points-j.refunded_points=$1::text::numeric
			 AND w.available_points=10-$1::text::numeric AND k.consumed_points=$1::text::numeric
			 AND (SELECT count(*) FROM public.wallet_ledger WHERE source_id=j.id AND entry_type='generation_charge')=1
			 AND (SELECT count(*) FROM public.aicost_original_bills WHERE job_id=j.id)=1
			 FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id JOIN public.api_keys k ON k.id=j.api_key_id WHERE j.id=$2`, tc.points, testJob).Scan(&ok)
			if err != nil || !ok {
				t.Fatalf("AICost wallet or ledger mismatch: %v", err)
			}
		})
	}
}

// The parent launches independent test processes. One exits with an open
// transaction, the next commits the original bill, and a third replays it.
func TestWorkerBillingProcessChild(t *testing.T) {
	mode := os.Getenv("WORKER_RACE_CHILD")
	if mode == "" {
		t.Skip("requires parent process")
	}
	socket, nonce := os.Getenv("WORKER_RACE_SOCKET"), os.Getenv("WORKER_RACE_NONCE")
	if !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "worker-race-") || len(nonce) != 32 {
		t.Fatal("requires private worker race cluster")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("invalid socket")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var name string
	if err = pool.QueryRow(ctx, "SELECT current_setting('cluster_name')").Scan(&name); err != nil || name != "worker-race-"+nonce {
		t.Fatal("invalid cluster")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	r := repository{tx: tx}
	d := dispatchRecord{JobID: testJob, CallID: testCall, Scope: models.XiaoxiaoCatalogScope, Capability: "video_generation", Model: "h3-video", RequestID: "request", TaskID: "task"}
	got, err := r.readDispatch(ctx, testUser, testKey, testJob, true)
	if err != nil || got.XiaoxiaoTerms == nil {
		t.Fatalf("read terms: %v", err)
	}
	terms := *got.XiaoxiaoTerms
	pending, err := r.pendingDispatchLaneForScopes(ctx, "", "billing", models.XiaoxiaoCatalogScope, false)
	if err != nil {
		t.Fatalf("restart scan: %v", err)
	}
	if mode == "replay-final" {
		if len(pending) != 0 {
			t.Fatalf("settled job remained in billing scan: %+v", pending)
		}
	} else if len(pending) != 1 || pending[0].JobID != testJob {
		t.Fatalf("unsettled job missing from restart scan: %+v", pending)
	}
	evidence := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: d.RequestID, ModelName: d.Model, LogType: 2, LogID: 1, Quota: 1200000, ConsumeQuota: 1200000, BillingSource: "wallet", MatchedTier: "standard"}
	err = runFixtureWorker(ctx, taskBilling, pendingDispatch{JobID: testJob, UserID: testUser}, func(ctx context.Context) error {
		if mode == "crash-response" {
			_, err := r.postXiaoxiaoProvisional(ctx, testUser, d)
			if err != nil {
				return err
			}
			os.Exit(91)
		}
		if mode != "commit-final" && mode != "replay-final" {
			return errors.New("invalid child mode")
		}
		return r.applyXiaoxiaoStatement(ctx, testUser, d, terms, &evidence)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if mode == "commit-final" {
		os.Exit(92)
	}
}
