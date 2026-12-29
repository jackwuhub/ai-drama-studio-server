package generation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The private migration harness provides table shapes. All test data lives in
// temporary tables in a transaction and is rolled back after the test.
func TestWorkerStateRoutingPostgres(t *testing.T) {
	dir := os.Getenv("XIAOXIAO_VIDEO_TEST_SOCKET_DIR")
	if dir == "" || os.Getenv("XIAOXIAO_GENERATION_E2E") != "1" {
		t.Skip("requires disposable migration fixture")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-xiaoxiao-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("requires private disposable socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("host=" + dir + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != dir || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires isolated socket")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var isolated bool
	if err := tx.QueryRow(ctx, "SELECT isolated FROM public.xiaoxiao_video_test_marker").Scan(&isolated); err != nil || !isolated {
		t.Fatal("requires isolated database marker")
	}
	for _, table := range []string{"generation_jobs", "upstream_calls", "price_versions", "wallet_ledger", "usage_records", "xiaoxiao_statement_confirmations", "unconfirmed_submission_checks", "aicost_original_bills"} {
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+table+" AS SELECT * FROM public."+table+" WITH NO DATA"); err != nil {
			t.Fatal(err)
		}
	}
	// The wrapper directs production queries to the temporary tables.
	r := repository{tx: keyLiabilityFixtureTx{tx}}
	type scenario struct {
		status, capability, observation                           string
		statement, old, failedCall, task, finalized, noProvenance bool
		lanes                                                     []string
	}
	cases := []scenario{
		{status: "submitting", capability: "video_generation"},
		{status: "running", capability: "video_generation", task: true, lanes: []string{"delivery"}},
		{status: "submit_unknown", capability: "image_generation", task: true, lanes: []string{"delivery"}},
		{status: "running", capability: "text"},
		{status: "running", capability: "video_generation", task: true, noProvenance: true},
		{status: "succeeded", capability: "video_generation", observation: `{}`, statement: true, finalized: true},
		{status: "submit_unknown", capability: "video_generation", old: true, lanes: []string{"deadline"}},
		{status: "running", capability: "video_generation", old: true, lanes: []string{"deadline"}},
		{status: "running", capability: "video_generation", observation: `{"video_cache_pending":true}`, lanes: []string{"delivery"}},
		{status: "succeeded", capability: "image_generation", observation: `{"image_cache_pending":true}`, lanes: []string{"delivery"}},
		{status: "running", capability: "text", observation: `{}`, lanes: []string{"response_billing"}},
		{status: "settlement_pending", capability: "text", observation: `{}`, lanes: []string{"response_billing"}},
		{status: "succeeded", capability: "text", observation: `{}`},
		{status: "running", capability: "video_generation", observation: `{}`, statement: true, lanes: []string{"response_billing", "billing"}},
		{status: "settlement_pending", capability: "video_generation", observation: `{}`, statement: true, lanes: []string{"response_billing", "billing"}},
		{status: "succeeded", capability: "video_generation", observation: `{}`, statement: true, lanes: []string{"response_billing", "billing"}},
		{status: "failed", capability: "video_generation", observation: `{}`, statement: true, failedCall: true, lanes: []string{"response_billing", "billing"}},
		{status: "failed", capability: "video_generation", failedCall: true},
		{status: "expired", capability: "video_generation"},
		{status: "running", capability: "text", observation: `{"usage_unavailable":true}`},
		{status: "settlement_pending", capability: "image_generation", observation: `{"usage_unavailable":true}`},
		{status: "running", capability: "image_edit", observation: `{"usage_unavailable":true}`},
		{status: "succeeded", capability: "video_generation", observation: `{"usage_unavailable":true}`, statement: true, lanes: []string{"billing"}},
		{status: "failed", capability: "video_generation", observation: `{"usage_unavailable":true}`, statement: true, failedCall: true, lanes: []string{"billing"}},
		{status: "running", capability: "video_generation", observation: `{"usage_unavailable":true,"video_cache_pending":true}`, statement: true, lanes: []string{"delivery", "billing"}},
		{status: "succeeded", capability: "image_generation", observation: `{"usage_unavailable":true,"image_cache_pending":true}`, lanes: []string{"delivery"}},
		{status: "running", capability: "text", observation: `{"usage_unavailable":false}`, lanes: []string{"response_billing"}},
	}
	want := map[string]map[string]bool{"delivery": {}, responseBillingLane: {}, statementBillLane: {}, "deadline": {}}
	for i, tc := range cases {
		// Deterministic UUIDs make the scan order and expected membership explicit.
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		var snapshot any = `{"upstream_reference":{"billing_mode":"response_usage"}}`
		if tc.noProvenance {
			snapshot = nil
		}
		var task any
		if tc.task {
			task = "upstream-task"
		}
		var quota any
		if tc.statement {
			quota = 500000
		}
		var observation any
		if tc.observation != "" {
			observation = tc.observation
		}
		callStatus := "accepted"
		if tc.failedCall {
			callStatus = "failed"
		}
		age := "1 minute"
		if tc.old {
			age = "40 minutes"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pg_temp.generation_jobs
			(id,user_id,status,capability,model_billing_snapshot,created_at,updated_at,charged_points,refunded_points)
			VALUES ($1,'00000000-0000-4000-8000-999999999999',$2,$3,$4::jsonb,now()-$5::interval,now()-$5::interval,0,0)`,
			id, tc.status, tc.capability, snapshot, age); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pg_temp.upstream_calls
			(id,job_id,sequence_no,status,reconciliation_status,credential_scope,upstream_request_id,observed_result,
			xiaoxiao_statement_quota_per_cny,submitted_at,upstream_task_id)
			VALUES ($1,$1,1,$2,'pending','channel:xiaoxiao','request',$3::jsonb,$4,now()-$5::interval,$6)`,
			id, callStatus, observation, quota, age, task); err != nil {
			t.Fatal(err)
		}
		if tc.finalized {
			if _, err := tx.Exec(ctx, "INSERT INTO pg_temp.xiaoxiao_statement_confirmations(call_id) VALUES ($1)", id); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO pg_temp.wallet_ledger(user_id,source_id,entry_type) VALUES ('00000000-0000-4000-8000-999999999999',$1,'generation_charge')", id); err != nil {
				t.Fatal(err)
			}
		}
		for _, lane := range tc.lanes {
			want[lane][id] = true
		}
	}
	for _, lane := range []string{"delivery", responseBillingLane, statementBillLane, "deadline"} {
		var items []pendingDispatch
		var err error
		if lane == "deadline" {
			items, err = r.pendingMediaDeadlines(ctx, "")
		} else {
			items, err = r.pendingDispatchLaneForScopes(ctx, "", lane, "", true)
		}
		if err != nil {
			t.Fatalf("%s scan: %v", lane, err)
		}
		got := map[string]bool{}
		for _, item := range items {
			got[item.JobID] = true
		}
		if !reflect.DeepEqual(got, want[lane]) {
			t.Fatalf("%s got %v want %v", lane, got, want[lane])
		}
		kind := taskBilling
		if lane == "delivery" {
			kind = taskProcessing
		}
		if lane == "deadline" {
			kind = taskProcessingFailed
		}
		for _, item := range items {
			if err := runFixtureWorker(ctx, kind, item, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("%s worker: %v", lane, err)
			}
		}
	}
}
