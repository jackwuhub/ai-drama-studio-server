package jobs

import (
	"context"
	"os"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdminBillingStagePostgres(t *testing.T) {
	dsn := os.Getenv("JOBS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("JOBS_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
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
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE xiaoxiao_statement_confirmations(call_id int,request_id text,quota_per_cny bigint,final_points numeric,log_id bigint);
	  INSERT INTO xiaoxiao_statement_confirmations VALUES
	    (1,'request',500000,2,10),(3,'wrong-request',500000,2,30),(4,'request',400000,2,40),(5,'request',500000,0,50),
	    (6,'request',500000,2,60),(7,'request',500000,2,70),(8,'request',500000,2,80),(9,'request',500000,2,90),
	    (10,'request',500000,2,100),(11,'request',500000,2,110),(12,'request',500000,2,120);
	  CREATE TEMP TABLE audit_events(resource_type text,resource_id int,actor_type text,action text,outcome text,request_id text,metadata jsonb);
	  INSERT INTO audit_events VALUES
	    ('upstream_call',6,'system','xiaoxiao.legacy_statement_settlement_authorized','succeeded','request','{"job_id":"1","quota_per_cny":500000,"log_id":60}'),
	    ('upstream_call',7,'system','xiaoxiao.legacy_statement_cost_verified','succeeded','request','{"job_id":"1","quota_per_cny":500000,"log_id":70}'),
	    ('upstream_call',8,'system','xiaoxiao.legacy_statement_settlement_authorized','succeeded','other','{"job_id":"1","quota_per_cny":500000,"log_id":80}'),
	    ('upstream_call',9,'system','xiaoxiao.legacy_statement_settlement_authorized','succeeded','request','{"job_id":"1","quota_per_cny":500000,"log_id":91}'),
	    ('upstream_call',10,'system','xiaoxiao.legacy_statement_settlement_authorized','succeeded','request','{"job_id":"1","quota_per_cny":400000,"log_id":100}'),
	    ('upstream_call',11,'system','xiaoxiao.legacy_statement_settlement_authorized','failed','request','{"job_id":"1","quota_per_cny":500000,"log_id":110}'),
	    ('upstream_call',12,'operator','xiaoxiao.legacy_statement_settlement_authorized','succeeded','request','{"job_id":"1","quota_per_cny":500000,"log_id":120}');
	  CREATE TEMP TABLE xiaoxiao_billing_adjustments(id int,job_id int,call_id int,request_id text);
	  CREATE TEMP TABLE wallet_ledger(source_id int,entry_type text,user_id int,delta_available numeric,delta_reserved numeric);
	  INSERT INTO xiaoxiao_billing_adjustments VALUES (6,3,1,'request');
	  INSERT INTO wallet_ledger VALUES (6,'generation_statement_adjustment',1,1,0);`); err != nil {
		t.Fatal(err)
	}
	const from = ` FROM (SELECT $1::text settlement_status,'pending'::text delivery_status) job_state
	CROSS JOIN (SELECT $2::boolean posted) state_evidence
	CROSS JOIN (SELECT $3::integer id,1 sequence_no,'request'::text upstream_request_id,$4::text provider,
	  'channel:xiaoxiao'::text credential_scope,$5::bigint xiaoxiao_statement_quota_per_cny,$6::text reconciliation_status) state_call
	CROSS JOIN (SELECT $7::numeric charged_points,NULL::numeric due_points,$8::int id,1 user_id,'text'::text capability,
	  'succeeded'::text status,'request'::text upstream_request_id) j
	CROSS JOIN (SELECT '{"billing_mode":"response_usage"}'::jsonb upstream_reference) state_price`
	stage := strings.ReplaceAll(adminBillingStageSQL, "public.", "pg_temp.")
	filter := strings.ReplaceAll(strings.ReplaceAll(adminBillingFilterSQL, "public.", "pg_temp."), "FILTER_PARAM", "$9")
	for _, tc := range []struct {
		status, provider, reconciliation string
		posted                           bool
		call, points, job                int
		quota                            *int64
		want                             string
	}{
		{"processing", "aicost", "pending", false, 2, 0, 1, nil, "awaiting_calculation"},
		{"awaiting_bill", "xiaoxiao", "pending", false, 2, 0, 1, testStatementQuota(), "awaiting_calculation"},
		{"pending", "xiaoxiao", "matched", false, 1, 0, 1, testStatementQuota(), "awaiting_calculation"},
		{"pending", "aicost", "pending", false, 2, 0, 1, nil, "awaiting_accounting"},
		{"settled", "xiaoxiao", "pending", false, 2, 0, 1, testStatementQuota(), "awaiting_calculation"},
		{"settled", "xiaoxiao", "matched", true, 2, 2, 1, nil, "awaiting_accounting"}, // Historical response debit.
		{"settled", "xiaoxiao", "matched", true, 1, 2, 1, testStatementQuota(), "settled"},
		{"settled", "xiaoxiao", "matched", true, 3, 2, 1, testStatementQuota(), "awaiting_accounting"},
		{"settled", "xiaoxiao", "matched", true, 4, 2, 1, testStatementQuota(), "awaiting_accounting"},
		{"settled", "xiaoxiao", "pending", true, 1, 2, 1, testStatementQuota(), "awaiting_accounting"},
		{"settled", "xiaoxiao", "matched", true, 1, 3, 1, testStatementQuota(), "awaiting_accounting"}, // Unposted final credit.
		{"settled", "xiaoxiao", "matched", true, 1, 3, 3, testStatementQuota(), "settled"},             // Posted final credit.
		{"settled", "xiaoxiao", "matched", true, 5, 0, 1, testStatementQuota(), "settled"},
		{"settled", "xiaoxiao", "matched", false, 5, 0, 1, testStatementQuota(), "awaiting_calculation"}, // Zero is not evidence of posting.
		{"settled", "xiaoxiao", "matched", true, 6, 2, 1, nil, "settled"},                                // Exact legacy authorization and posted final charge.
		{"settled", "xiaoxiao", "matched", true, 6, 3, 1, nil, "awaiting_accounting"},                    // Wrong posted net.
		{"settled", "xiaoxiao", "matched", false, 6, 2, 1, nil, "awaiting_calculation"},                  // Authorization does not post funds.
		{"settled", "xiaoxiao", "matched", true, 6, 2, 2, nil, "awaiting_accounting"},                    // Wrong job UUID.
		{"settled", "xiaoxiao", "pending", true, 6, 2, 1, nil, "awaiting_accounting"},                    // Unmatched call.
		{"settled", "xiaoxiao", "matched", true, 7, 2, 1, nil, "awaiting_accounting"},                    // Cost-only audit.
		{"settled", "xiaoxiao", "matched", true, 8, 2, 1, nil, "awaiting_accounting"},                    // Wrong original request.
		{"settled", "xiaoxiao", "matched", true, 9, 2, 1, nil, "awaiting_accounting"},                    // Wrong log ID.
		{"settled", "xiaoxiao", "matched", true, 10, 2, 1, nil, "awaiting_accounting"},                   // Wrong conversion.
		{"settled", "xiaoxiao", "matched", true, 11, 2, 1, nil, "awaiting_accounting"},                   // Unsuccessful authorization.
		{"settled", "xiaoxiao", "matched", true, 12, 2, 1, nil, "awaiting_accounting"},                   // Wrong actor type.
		{"settled", "aicost", "matched", true, 2, 2, 1, nil, "settled"},
		{"failed", "xiaoxiao", "matched", true, 1, 2, 1, testStatementQuota(), "failed"},
		{"not_applicable", "xiaoxiao", "not_required", false, 2, 0, 1, nil, "not_applicable"},
	} {
		args := []any{tc.status, tc.posted, tc.call, tc.provider, tc.quota, tc.reconciliation, tc.points, tc.job}
		var got string
		if err := tx.QueryRow(ctx, "SELECT "+stage+from, args...).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("%+v: %s, %v", tc, got, err)
		}
		for _, choice := range []string{"awaiting_calculation", "awaiting_accounting", "settled", "failed", "not_applicable"} {
			var matches bool
			if err := tx.QueryRow(ctx, "SELECT "+filter+from, append(args, choice)...).Scan(&matches); err != nil || matches != (choice == tc.want) {
				t.Fatalf("stage filter %s %+v: %t, %v", choice, tc, matches, err)
			}
		}
	}
	// Explicit worker decisions override provider-specific display stages.
	for _, provider := range []string{"xiaoxiao", "aicost", "platform", "other"} {
		for _, disposition := range []string{"awaiting_verification", "failed"} {
			decisionFrom := strings.Replace(from, "1 sequence_no,", "1 sequence_no,$9::text billing_disposition,", 1)
			want := "awaiting_accounting"
			status := "awaiting_bill"
			if disposition == "failed" {
				want, status = "failed", "failed"
			}
			args := []any{status, false, 2, provider, testStatementQuota(), "pending", 0, 1, disposition}
			var got string
			if err := tx.QueryRow(ctx, "SELECT "+stage+decisionFrom, args...).Scan(&got); err != nil || got != want {
				t.Fatalf("decision %s %s: %s, %v", provider, disposition, got, err)
			}
		}
	}
	// Failed delivery without a calculated charge remains subject to verification.
	failedFrom := strings.Replace(from, "'pending'::text delivery_status", "'failed'::text delivery_status", 1)
	for _, provider := range []string{"xiaoxiao", "aicost", "platform", "other"} {
		for _, status := range []string{"awaiting_bill", "awaiting_evidence"} {
			args := []any{status, false, 2, provider, testStatementQuota(), "pending", 0, 1}
			var got string
			if err := tx.QueryRow(ctx, "SELECT "+stage+failedFrom, args...).Scan(&got); err != nil || got != "awaiting_accounting" {
				t.Fatalf("failed %s %s: %s, %v", provider, status, got, err)
			}
			for _, choice := range []string{"awaiting_calculation", "awaiting_accounting"} {
				var matches bool
				if err := tx.QueryRow(ctx, "SELECT "+filter+failedFrom, append(args, choice)...).Scan(&matches); err != nil || matches != (choice == got) {
					t.Fatalf("failed %s %s filter %s: %t, %v", provider, status, choice, matches, err)
				}
			}
		}
	}
}

func testStatementQuota() *int64 { v := int64(500000); return &v }
