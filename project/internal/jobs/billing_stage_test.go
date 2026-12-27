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
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE xiaoxiao_statement_confirmations(call_id int,request_id text,quota_per_cny bigint,final_points numeric);
	  INSERT INTO xiaoxiao_statement_confirmations VALUES (1,'request',500000,2),(3,'wrong-request',500000,2),(4,'request',400000,2),(5,'request',500000,0);
	  CREATE TEMP TABLE xiaoxiao_billing_adjustments(id int,job_id int,call_id int,request_id text);
	  CREATE TEMP TABLE wallet_ledger(source_id int,entry_type text,user_id int,delta_available numeric,delta_reserved numeric);
	  INSERT INTO xiaoxiao_billing_adjustments VALUES (6,3,1,'request');
	  INSERT INTO wallet_ledger VALUES (6,'generation_statement_adjustment',1,1,0);`); err != nil {
		t.Fatal(err)
	}
	const from = ` FROM (SELECT $1::text settlement_status) job_state
	CROSS JOIN (SELECT $2::boolean posted) state_evidence
	CROSS JOIN (SELECT $3::integer id,'request'::text upstream_request_id,$4::text provider,$5::bigint xiaoxiao_statement_quota_per_cny,$6::text reconciliation_status) state_call
	CROSS JOIN (SELECT $7::numeric charged_points, $8::int id, 1 user_id) j`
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
}

func testStatementQuota() *int64 { v := int64(500000); return &v }
