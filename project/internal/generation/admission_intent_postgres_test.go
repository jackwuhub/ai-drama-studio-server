package generation

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type admissionIntentFixtureTx struct{ pgx.Tx }

func (tx admissionIntentFixtureTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.Tx.QueryRow(ctx, strings.ReplaceAll(sql, "public.", "admission_intent_fixture."), args...)
}

func TestAdmissionIntentPostgres(t *testing.T) {
	url := os.Getenv("GENERATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GENERATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA admission_intent_fixture`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, `DROP SCHEMA admission_intent_fixture CASCADE`); err != nil {
			t.Error(err)
		}
	}()
	for _, sql := range []string{
		`CREATE TABLE admission_intent_fixture.schema_migrations(version int PRIMARY KEY)`,
		`INSERT INTO admission_intent_fixture.schema_migrations VALUES (3),(4),(18),(66),(67),(68),(76),(77)`,
		`CREATE TABLE admission_intent_fixture.quote_usage_evidence(id uuid)`,
		`CREATE TABLE admission_intent_fixture.model_publication_reviews(id uuid)`,
		`CREATE TABLE admission_intent_fixture.model_activation_contracts(id uuid)`,
		`CREATE TABLE admission_intent_fixture.model_current_configurations(
            offering_id uuid, config_token uuid, max_points numeric, billing_unit text, pricing_rule jsonb, upstream_reference jsonb)`,
		`CREATE TABLE admission_intent_fixture.generation_jobs(
            id uuid PRIMARY KEY,user_id uuid,api_key_id uuid,quote_id uuid,offering_id uuid,price_version_id uuid,
            model_billing_snapshot jsonb,capability text,status text,idempotency_key text,request_fingerprint text,
            validated_parameters jsonb,quoted_points numeric,reserved_points numeric)`,
		`CREATE TABLE admission_intent_fixture.upstream_calls(
            id uuid PRIMARY KEY,job_id uuid REFERENCES admission_intent_fixture.generation_jobs(id),sequence_no int,
            credential_scope text,upstream_model_id text,status text,request_fingerprint text,dispatch_constraints jsonb,
            dispatch_pricing jsonb,provider text,xiaoxiao_statement_quota_per_cny bigint)`,
		`INSERT INTO admission_intent_fixture.model_current_configurations VALUES
            ('` + testOffering + `','` + testActivation + `',10,'tiered','{}','{}')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// A partial migration must not be mistaken for a ready configuration.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM admission_intent_fixture.schema_migrations WHERE version IN (18,68)`); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	schema, err := models.ReadAdmissionSchema(ctx, admissionIntentFixtureTx{tx})
	if err != nil || !schema.Quotes || schema.Activation || schema.Current {
		_ = tx.Rollback(ctx)
		t.Fatalf("partial schema: %+v %v", schema, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope     string
		statement bool
	}{
		{"other", false}, {models.XiaoxiaoCatalogScope, false}, {models.XiaoxiaoCatalogScope, true},
	} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		fixture := admissionIntentFixtureTx{tx}
		schema, err := models.ReadAdmissionSchema(ctx, fixture)
		if err != nil || !schema.Quotes || !schema.Activation || !schema.Current {
			_ = tx.Rollback(ctx)
			t.Fatalf("schema: %+v %v", schema, err)
		}
		req := PostpayRequest{ReserveRequest: storeRequest(), Capability: "text"}
		req.QuoteID = ""
		job := PostpayJob{currentConfig: true, activationID: testActivation, CredentialScope: tc.scope,
			UpstreamModel: "upstream", catalogModel: []byte(`{}`), constraints: []byte(`{}`)}
		job.Price.OfferingID, job.Price.ID = testOffering, testPrice
		if tc.statement {
			job.xiaoxiaoTerms = &xiaoxiaoStatementTerms{QuotaPerCNY: 100}
		}
		err = (repository{tx: fixture}).insertPostpayIntent(ctx, req, &job, "0", wallet.Amount{})
		if err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		var provider string
		var quota int64
		err = fixture.QueryRow(ctx, `SELECT COALESCE(provider,''),COALESCE(xiaoxiao_statement_quota_per_cny,0)
            FROM public.upstream_calls WHERE id=$1 AND job_id=$2`, job.CallID, job.JobID).Scan(&provider, &quota)
		if err != nil || (tc.scope == models.XiaoxiaoCatalogScope && provider != "xiaoxiao") ||
			(tc.statement && quota != 100) || (!tc.statement && quota != 0) {
			_ = tx.Rollback(ctx)
			t.Fatalf("dispatch provider=%s quota=%d err=%v", provider, quota, err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
