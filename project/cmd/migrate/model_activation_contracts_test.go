package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These assertions only inspect migration SQL; they never connect to a database.
func TestModelActivationContractsMigrationGuards(t *testing.T) {
	items, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var sql string
	for _, m := range items {
		if m.version == 18 {
			if m.name != "model_activation_contracts" || len(m.sha256) != 64 {
				t.Fatalf("unexpected v18 metadata: %+v", m)
			}
			sql = activationMigrationSQL(t, "000018_model_activation_contracts.sql")
		}
	}
	if sql == "" {
		t.Fatal("migration version 18 absent")
	}
	for _, required := range []string{
		"price_version_id uuid NOT NULL UNIQUE REFERENCES public.price_versions(id) ON DELETE RESTRICT",
		"source_snapshot_id uuid NOT NULL REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT",
		"activated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT",
		"NEW.activated_at := clock_timestamp()",
		"BEFORE UPDATE OR DELETE ON public.model_activation_contracts",
		"BEFORE TRUNCATE ON public.model_activation_contracts",
		"p.offering_id IS DISTINCT FROM o.id",
		"candidate.effective_at <= $5",
		"candidate.retired_at IS NULL OR candidate.retired_at > $5",
		"ORDER BY candidate.effective_at DESC, candidate.version_no DESC LIMIT 1 ) p JOIN public.model_activation_contracts",
		"WHERE $4 <= $5 AND a.activated_at <= $4",
		"jsonb_typeof(p.pricing_rule) = 'object' AND p.pricing_rule->>'unit' = p.billing_unit",
		"p.upstream_reference->>'snapshot_id' = a.source_snapshot_id::text",
		"p.upstream_reference->>'model_id' = a.upstream_model_id",
		"s.fetch_status = 'succeeded' AND s.source_scope = a.credential_scope",
		"ADD COLUMN dispatch_activation_id uuid REFERENCES public.model_activation_contracts(id) ON DELETE RESTRICT",
		"CHECK (num_nonnulls(dispatch_review_id, dispatch_activation_id) <= 1)",
		"ALTER COLUMN publication_review_id DROP NOT NULL",
		"ADD COLUMN activation_id uuid REFERENCES public.model_activation_contracts(id) ON DELETE RESTRICT",
		"CHECK (num_nonnulls(publication_review_id, activation_id) = 1)",
		"activation_id IS NOT NULL AND usage_source = 'activation_contract' AND source_reference = 'model-activation:' || activation_id::text",
		"a.activated_at > q.created_at OR o.published_at > q.created_at",
		"a.max_points IS NULL OR q.max_points > a.max_points",
		"a.id IS DISTINCT FROM public.current_model_activation_id(",
		"NEW.reviewed_pricing_rule IS DISTINCT FROM p.pricing_rule",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing v18 activation invariant %q", required)
		}
	}
	for _, forbidden := range []string{
		"INSERT INTO public.model_publication_reviews", "INSERT INTO public.model_tests",
		"INSERT INTO public.quote_usage_evidence", "UPDATE public.model_offerings",
	} {
		if strings.Contains(sql, forbidden) {
			t.Errorf("unexpected v18 backfill or fabricated evidence: %s", forbidden)
		}
	}
}

func TestModelActivationContractsKeepsLegacyGuards(t *testing.T) {
	v18 := activationMigrationSQL(t, "000018_model_activation_contracts.sql")
	v3 := activationMigrationSQL(t, "000003_model_publication_review.sql")
	v4 := activationMigrationSQL(t, "000004_quote_usage_evidence.sql")
	for _, check := range []struct {
		legacy, first, last string
		legacyOnly          string
	}{
		{v3, "SELECT * INTO r FROM public.model_publication_reviews", "END $$;", ""},
		{v4, "SELECT * INTO q FROM public.quotes", "SELECT * INTO o FROM public.model_offerings", "OR NEW.usage_source <> 'reviewed_contract' "},
		{v4, "SELECT * INTO r FROM public.model_publication_reviews", "END IF; -- The pricing.Usage wire representation", ""},
		{v4, "-- The pricing.Usage wire representation", "END $$;", ""},
	} {
		_, start, ok := strings.Cut(check.legacy, check.first)
		body, _, ends := strings.Cut(start, check.last)
		if !ok || !ends {
			t.Fatalf("legacy SQL guard not found at %q", check.first)
		}
		want := strings.TrimSpace(check.first + strings.Replace(body, check.legacyOnly, "", 1))
		got := strings.NewReplacer(
			"OR NEW.usage_source NOT IN ('reviewed_contract','activation_contract') ", "",
			"OR NEW.usage_source IS DISTINCT FROM 'reviewed_contract' ", "",
		).Replace(v18)
		if !strings.Contains(got, want) {
			t.Errorf("v18 changed legacy SQL guard starting at %q", check.first)
		}
	}
}

func activationMigrationSQL(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}
