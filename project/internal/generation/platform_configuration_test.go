package generation

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlatformConfirmedImageCount(t *testing.T) {
	for _, tc := range []struct {
		parameters string
		images     uint64
		valid      bool
	}{
		{`{}`, 1, true}, {`{}`, 2, false},
		{`{"count":4}`, 3, true}, {`{"count":4}`, 5, false},
		{`{"count":17}`, 1, false}, {`{"count":0}`, 1, false},
		{`{"count":"4"}`, 1, false},
	} {
		if got := validConfirmedImageCount([]byte(tc.parameters), tc.images); got != tc.valid {
			t.Errorf("%s, %d images: got %v", tc.parameters, tc.images, got)
		}
	}
}

// Audit the actual frozen projections, without contacting an upstream.
func TestPublishedPlatformDispatchContracts(t *testing.T) {
	dsn := os.Getenv("PLATFORM_CONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("set PLATFORM_CONFIG_TEST_DSN for the local read-only audit")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT o.id::text,o.capability,o.upstream_model_id,
		COALESCE(o.channel_scope,s.source_scope,''),c.execution_constraints,
		COALESCE(p.upstream_reference,c.upstream_reference)
		FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
		LEFT JOIN public.price_versions p ON p.id=c.price_version_id
		LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		WHERE o.status='published' AND c.specification->>'platform_owned'='true'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var d dispatchRecord
		var source struct {
			BillingMode string          `json:"billing_mode"`
			Spec        json.RawMessage `json:"upstream_spec"`
		}
		var raw []byte
		if err := rows.Scan(&d.JobID, &d.Capability, &d.Model, &d.Scope, &d.Constraints, &raw); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(raw, &source) != nil {
			t.Fatal("invalid price source")
		}
		d.BillingMode, d.Catalog = source.BillingMode, source.Spec
		if _, _, err := readDiagnosticContract(d); err != nil {
			t.Errorf("%s (%s): %v", d.JobID, d.Capability, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("no published platform configurations")
	}
	t.Logf("audited %d frozen contracts", count)
}
