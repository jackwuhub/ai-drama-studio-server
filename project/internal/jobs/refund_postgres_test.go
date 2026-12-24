package jobs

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

func TestVerifiedRefundChargePostgres(t *testing.T) {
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
	for _, sql := range []string{
		`CREATE TEMP TABLE generation_jobs(id uuid,user_id uuid,reservation_id uuid,charged_points numeric,error_code text)`,
		`CREATE TEMP TABLE wallet_ledger(source_id uuid,user_id uuid,entry_type text,delta_available numeric,delta_reserved numeric)`,
		`CREATE TEMP TABLE xiaoxiao_billing_adjustments(id uuid,job_id uuid)`,
		`INSERT INTO generation_jobs VALUES ('` + refundJobID + `','` + owner + `',NULL,2,NULL)`,
		`INSERT INTO wallet_ledger VALUES ('` + refundJobID + `','` + owner + `','generation_charge',-2,0)`,
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	query := `SELECT ` + strings.ReplaceAll(verifiedPostedChargeSQL, "public.", "") + ` FROM generation_jobs j`
	check := func(want bool) {
		t.Helper()
		var got bool
		if err := tx.QueryRow(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("verified=%v want=%v err=%v", got, want, err)
		}
	}
	// No upstream refund or call tables exist in this fixture.
	check(true)
	if _, err := tx.Exec(ctx, `UPDATE generation_jobs SET charged_points=3`); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := tx.Exec(ctx, `UPDATE generation_jobs SET charged_points=2,error_code=$1`, jobstate.SettlementAbortedCode); err != nil {
		t.Fatal(err)
	}
	check(false)
}
