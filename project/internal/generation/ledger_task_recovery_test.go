package generation

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

type recoveryTestLedger func(context.Context, string, string) (aicosttest.UsageSummary, error)

func (f recoveryTestLedger) ReconcileUsage(ctx context.Context, request, model string) (aicosttest.UsageSummary, error) {
	return f(ctx, request, model)
}

func TestReadOriginalLedgerUsesExactCredentialScope(t *testing.T) {
	calls := 0
	s := &Service{Exits: map[string]UpstreamClients{
		"original": {Ledger: recoveryTestLedger(func(_ context.Context, request, model string) (aicosttest.UsageSummary, error) {
			calls++
			if request != "req_123" || model != "frozen-model" {
				t.Fatalf("received request=%q and model=%q", request, model)
			}
			return aicosttest.UsageSummary{TaskID: "task_123"}, nil
		})},
	}}
	d := dispatchRecord{RequestID: "req_123", Model: "frozen-model", Scope: "original"}
	if got, err := s.readOriginalLedger(t.Context(), d); err != nil || got.TaskID != "task_123" || calls != 1 {
		t.Fatalf("wrong ledger: %+v %v; calls=%d", got, err, calls)
	}
	d.Scope = "rotated"
	if _, err := s.readOriginalLedger(t.Context(), d); !errors.Is(err, ErrServiceUnavailable) || calls != 1 {
		t.Fatalf("used a fallback exit: %v; calls=%d", err, calls)
	}
}

func TestLedgerTaskRecoverySkipsUntrustworthyInput(t *testing.T) {
	call := unconfirmedLedgerCall{job: "job", owner: "user", call: "call", request: "req_123"}
	base := dispatchRecord{JobID: call.job, CallID: call.call, RequestID: call.request, Capability: "image_generation", Status: string(SubmitUnknown)}
	for _, tc := range []struct {
		name, task string
		change     func(*dispatchRecord)
	}{
		{"no associated task", "", nil},
		{"request ID", "req_123", nil},
		{"unsafe ID", "../task_123", nil},
		{"known task", "task_123", func(d *dispatchRecord) { d.TaskID = "earlier" }},
		{"terminal", "task_123", func(d *dispatchRecord) { d.Status = string(Failed) }},
		{"text", "task_123", func(d *dispatchRecord) { d.Capability = "text" }},
		{"different call", "task_123", func(d *dispatchRecord) { d.CallID = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := base
			if tc.change != nil {
				tc.change(&d)
			}
			if recovered, err := (&Service{}).recoverLedgerTask(t.Context(), call, d, aicosttest.UsageSummary{TaskID: tc.task}); recovered || err != nil {
				t.Fatalf("unsafe recovery: recovered=%v, err=%v", recovered, err)
			}
		})
	}
}

func TestRecordLedgerTaskPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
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
	exec(`CREATE TEMP TABLE generation_jobs (id uuid PRIMARY KEY,user_id uuid,reservation_id uuid,capability text,
		 status text,request_fingerprint text,model_billing_snapshot jsonb,upstream_request_id text,upstream_task_id text,
		 result_reference text,completed_at timestamptz,updated_at timestamptz)`)
	exec(`CREATE TEMP TABLE upstream_calls (id uuid PRIMARY KEY,job_id uuid,sequence_no int,status text,request_fingerprint text,
		 upstream_request_id text,upstream_task_id text,upstream_model_id text,credential_scope text,dispatch_review_id uuid,
		 observed_result jsonb,inline_result bytea,completed_at timestamptz)`)
	exec(`INSERT INTO generation_jobs VALUES ($1,$2,NULL,'video_generation','submit_unknown','original','{}','req_123',NULL,NULL,NULL,now())`, testJob, testUser)
	exec(`INSERT INTO upstream_calls VALUES ($1,$2,1,'unknown','original','req_123',NULL,'frozen-model','original-exit',NULL,NULL,NULL,NULL)`, testCall, testJob)
	r := repository{tx: keyLiabilityFixtureTx{tx}}
	call := unconfirmedLedgerCall{job: testJob, owner: testUser, call: testCall, request: "req_123"}
	d := dispatchRecord{Capability: "video_generation", Model: "frozen-model", Scope: "original-exit"}
	assertRecorded := func(expected bool) {
		t.Helper()
		if recorded, err := r.recordLedgerTask(ctx, call, d, "task_123"); recorded != expected || err != nil {
			t.Fatalf("recorded=%v, expected=%v, err=%v", recorded, expected, err)
		}
	}
	for _, sql := range [][2]string{
		{`UPDATE generation_jobs SET status='failed'`, `UPDATE generation_jobs SET status='submit_unknown'`},
		{`UPDATE generation_jobs SET upstream_task_id='different'`, `UPDATE generation_jobs SET upstream_task_id=NULL`},
		{`UPDATE upstream_calls SET observed_result='{}'`, `UPDATE upstream_calls SET observed_result=NULL`},
		{`UPDATE upstream_calls SET credential_scope='different'`, `UPDATE upstream_calls SET credential_scope='original-exit'`},
		{`UPDATE upstream_calls SET upstream_model_id='different'`, `UPDATE upstream_calls SET upstream_model_id='frozen-model'`},
		{`UPDATE upstream_calls SET upstream_request_id='different'`, `UPDATE upstream_calls SET upstream_request_id='req_123'`},
	} {
		exec(sql[0])
		assertRecorded(false)
		exec(sql[1])
	}
	assertRecorded(true)
	assertRecorded(false) // An already bound task is not replaced.
	var jobStatus, callStatus, jobTask, callTask string
	err = tx.QueryRow(ctx, `SELECT j.status,c.status,j.upstream_task_id,c.upstream_task_id
	 FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id`).Scan(&jobStatus, &callStatus, &jobTask, &callTask)
	if err != nil || jobTask != "task_123" || callTask != "task_123" || jobStatus != "submit_unknown" || callStatus != "unknown" {
		t.Fatalf("unexpected state: task=%q/%q, status=%q/%q, err=%v", jobTask, callTask, jobStatus, callStatus, err)
	}
}
