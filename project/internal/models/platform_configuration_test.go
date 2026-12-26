package models

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlatformOwnedSpecification(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		owned bool
	}{
		{`{"schema_version":1,"platform_owned":true}`, true},
		{`{"schema_version":1}`, false},
		{`null`, false},
		{`{`, false},
	} {
		if got := platformOwnedSpecification([]byte(tc.raw)); got != tc.owned {
			t.Errorf("owned = %v, want %v", got, tc.owned)
		}
	}
}

// An optional read-only audit of the locally restored catalog.
func TestPlatformCompileSavedPublished(t *testing.T) {
	dsn := os.Getenv("PLATFORM_CONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("set PLATFORM_CONFIG_TEST_DSN to audit a local database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT id::text,capability,coalesce(channel_scope,''),upstream_model_id
		FROM public.model_offerings WHERE status='published' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type item struct{ id, capability, scope, model string }
	var items []item
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.id, &i.capability, &i.scope, &i.model); err != nil {
			t.Fatal(err)
		}
		items = append(items, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		current, err := ReadCurrentConfiguration(ctx, pool, i.id)
		if err != nil {
			t.Errorf("%s read: %v", i.id, err)
			continue
		}
		var spec map[string]json.RawMessage
		if json.Unmarshal(current.Specification, &spec) != nil || spec == nil {
			t.Errorf("%s missing specification", i.id)
			continue
		}
		spec["platform_owned"] = json.RawMessage(`true`)
		next := current
		next.Specification, _ = json.Marshal(spec)
		var source PriceSource
		if json.Unmarshal(current.UpstreamReference, &source) != nil {
			t.Errorf("%s missing source", i.id)
			continue
		}
		c := activationCandidate{OfferingID: i.id, Capability: i.capability, Scope: i.scope, UpstreamModel: i.model}
		if _, err := preparePlatformExecution(c, current, next, source); err != nil {
			t.Errorf("%s (%s): %v", i.id, i.capability, err)
		}
	}
	t.Logf("audited %d published configurations", len(items))
}
