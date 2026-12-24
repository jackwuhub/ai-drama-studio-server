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
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE billing_confirmations(call_id integer,request_id text,provider_model text)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO billing_confirmations VALUES (1,'request','model')"); err != nil {
		t.Fatal(err)
	}
	stage := strings.ReplaceAll(adminBillingStageSQL, "public.xiaoxiao_statement_confirmations", "billing_confirmations")
	for _, tc := range []struct {
		status    string
		statement bool
		call      int
		want      string
	}{
		{"processing", false, 1, "awaiting_calculation"},
		{"awaiting_evidence", false, 1, "awaiting_calculation"},
		{"awaiting_evidence", true, 2, "awaiting_accounting"},
		{"awaiting_bill", true, 2, "awaiting_accounting"},
		{"pending", false, 1, "awaiting_accounting"},
		{"settled", true, 2, "awaiting_accounting"},
		{"settled", true, 1, "settled"},
		{"settled", false, 2, "settled"},
		{"failed", true, 2, "failed"},
		{"not_applicable", false, 2, "not_applicable"},
	} {
		query := `SELECT ` + stage + ` FROM (SELECT $1::text settlement_status) job_state
   CROSS JOIN (SELECT $2::boolean statement_billing) state_evidence
   CROSS JOIN (SELECT $3::integer id,'request'::text upstream_request_id,'model'::text upstream_model_id) state_call`
		var got string
		if err := tx.QueryRow(ctx, query, tc.status, tc.statement, tc.call).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("%+v: %s, %v", tc, got, err)
		}
		filter := strings.ReplaceAll(strings.ReplaceAll(adminBillingFilterSQL, "public.xiaoxiao_statement_confirmations", "billing_confirmations"), "FILTER_PARAM", "$4")
		query = "SELECT " + filter + ` FROM (SELECT $1::text settlement_status) job_state
   CROSS JOIN (SELECT $2::boolean statement_billing) state_evidence
   CROSS JOIN (SELECT $3::integer id,'request'::text upstream_request_id,'model'::text upstream_model_id) state_call`
		var matches bool
		if err := tx.QueryRow(ctx, query, tc.status, tc.statement, tc.call, tc.want).Scan(&matches); err != nil || !matches {
			t.Fatalf("stage filter %+v: %t, %v", tc, matches, err)
		}
	}
}
