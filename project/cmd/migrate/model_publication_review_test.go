package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This test intentionally reads migration SQL only: never contacts the real RDS.
func TestModelPublicationReviewMigrationIsAppendOnlyAndFailClosed(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "000003_model_publication_review.sql")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"LOCK TABLE public.model_offerings IN SHARE ROW EXCLUSIVE MODE",
		"UPDATE public.model_offerings SET status = 'unpublished'",
		"WHERE status = 'published'",
		"CREATE TABLE public.model_publication_reviews",
		"decision varchar(16) NOT NULL DEFAULT 'rejected'",
		"source_snapshot_id uuid REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT",
		"source_reviewed boolean NOT NULL DEFAULT false",
		"public_copy_reviewed boolean NOT NULL DEFAULT false",
		"upstream_visible boolean NOT NULL DEFAULT false",
		"adapter_reviewed boolean NOT NULL DEFAULT false",
		"contract_passed boolean NOT NULL DEFAULT false",
		"usage_reconciled boolean NOT NULL DEFAULT false",
		"result_verified boolean NOT NULL DEFAULT false",
		"conversion_verified boolean NOT NULL DEFAULT false",
		"upper_bound_verified boolean NOT NULL DEFAULT false",
		"price_public_copy_reviewed boolean NOT NULL DEFAULT false",
		"max_points numeric(20,6)",
		"reviewed_by uuid NOT NULL REFERENCES public.operators(id)",
		"reviewed_at timestamptz NOT NULL DEFAULT clock_timestamp()",
		"CHECK (decision <> 'approved' OR (",
		"reviewed_endpoint_type varchar(80)",
		"nullif(btrim(reviewed_endpoint_type), '') IS NOT NULL",
		"reviewed_billing_unit varchar(40)",
		"reviewed_billing_unit IN ('token','request','image','second','tiered')",
		"CREATE TRIGGER model_offerings_publication_review_gate",
		"BEFORE INSERT OR UPDATE ON public.model_offerings",
		"IF NOT FOUND OR r.decision <> 'approved'",
		"NEW.upstream_snapshot_id IS DISTINCT FROM r.source_snapshot_id",
		"NEW.upstream_model_id IS DISTINCT FROM r.upstream_model_id",
		"NEW.public_model_id IS DISTINCT FROM r.reviewed_public_model_id",
		"NEW.capability IS DISTINCT FROM r.reviewed_capability",
		"c.offering_id = NEW.id",
		"c.endpoint_type = r.reviewed_endpoint_type",
		"t.offering_id = NEW.id AND t.endpoint_type = c.endpoint_type",
		"t.test_status = 'passed' AND t.tested_at >= c.tested_at",
		"p.id = r.price_version_id AND p.offering_id = NEW.id",
		"p.billing_unit IN ('token','request','image','second','tiered')",
		"p.billing_unit = r.reviewed_billing_unit",
		"AND p.effective_at <= gate_now",
		"AND (p.retired_at IS NULL OR p.retired_at > gate_now)",
		"newer.offering_id = NEW.id AND newer.id <> p.id",
		"newer.effective_at <= gate_now",
		"(newer.retired_at IS NULL OR newer.retired_at > gate_now)",
		"(newer.effective_at, newer.version_no) >= (p.effective_at, p.version_no)",
		"jsonb_typeof(r.public_price_rule) IS DISTINCT FROM 'object'",
		"CASE WHEN jsonb_typeof(r.public_price_rule) = 'object' THEN r.public_price_rule ELSE '{}'::jsonb END",
		"AS keys(key) WHERE keys.key <> 'rule'",
		"nullif(btrim(r.public_price_rule->>'rule'), '') IS NULL",
		"r.max_points IS NULL OR r.max_points < 0",
		"r.conversion_verified IS DISTINCT FROM true",
		"r.upper_bound_verified IS DISTINCT FROM true",
		"r.price_public_copy_reviewed IS DISTINCT FROM true",
		"nullif(btrim(public_price_rule->>'rule'), '') IS NOT NULL",
		"BEFORE UPDATE OR DELETE ON public.model_publication_reviews",
		"AFTER INSERT ON public.model_publication_reviews",
		"NEW.decision = 'rejected'",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing SQL safety invariant %q", required)
		}
	}
	upper := strings.ToUpper(sql)
	for _, forbidden := range []string{"DROP TABLE", "DROP FUNCTION", "CASCADE", "DELETE FROM PUBLIC.MODEL_PUBLICATION_REVIEWS"} {
		if strings.Contains(upper, forbidden) {
			t.Errorf("destructive SQL fragment: %s", forbidden)
		}
	}
}

func TestModelPublicationReviewIsNewMigration(t *testing.T) {
	items, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range items {
		if m.version == 3 {
			found = true
			if m.name != "model_publication_review" || len(m.sha256) != 64 {
				t.Errorf("unexpected migration 3 metadata: %+v", m)
			}
		}
	}
	if !found {
		t.Fatal("migration version 3 absent")
	}
}

// Approved reviews reference historical model_tests rows. A blanket append-only
// policy also prevents an approval INSERT racing an UPDATE/DELETE of that evidence.
func TestModelTestsEvidenceIsAppendOnlyInPublicationReviewMigration(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "000003_model_publication_review.sql")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"CREATE FUNCTION public.prevent_model_test_evidence_mutation() RETURNS trigger",
		"RAISE EXCEPTION 'model test evidence is append-only'",
		"CREATE TRIGGER model_tests_evidence_immutable\nBEFORE UPDATE OR DELETE ON public.model_tests\nFOR EACH ROW EXECUTE FUNCTION public.prevent_model_test_evidence_mutation()",
		"CREATE TRIGGER model_tests_evidence_no_truncate\nBEFORE TRUNCATE ON public.model_tests\nFOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_test_evidence_mutation()",
		"including rows predating this migration",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing append-only model test evidence invariant %q", required)
		}
	}
}

// Approved adapters are historical evidence: no in-place UPDATE may alter
// schemas, status, timestamps or operator, even while an approval is inserted.
func TestModelCapabilitiesEvidenceIsAppendOnlyInPublicationReviewMigration(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "000003_model_publication_review.sql")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"CREATE FUNCTION public.prevent_model_capability_evidence_mutation() RETURNS trigger",
		"RAISE EXCEPTION 'model capability evidence is append-only'",
		"CREATE TRIGGER model_capabilities_evidence_immutable\nBEFORE UPDATE OR DELETE ON public.model_capabilities\nFOR EACH ROW EXECUTE FUNCTION public.prevent_model_capability_evidence_mutation()",
		"CREATE TRIGGER model_capabilities_evidence_no_truncate\nBEFORE TRUNCATE ON public.model_capabilities\nFOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_capability_evidence_mutation()",
		"v1 UNIQUE(offering_id, endpoint_type) prevents an append-only replacement",
		"same-endpoint edits remain blocked pending an isolated",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing append-only model capability evidence invariant %q", required)
		}
	}
}

// Verify the SQL guard text only; this test never opens a database connection.
func TestPublicationReviewSnapshotAndPriceEvidenceCannotBeRewritten(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "000003_model_publication_review.sql")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"CREATE FUNCTION public.prevent_catalog_snapshot_mutation() RETURNS trigger",
		"RAISE EXCEPTION 'upstream catalog snapshots are append-only'",
		"CREATE TRIGGER upstream_catalog_snapshots_immutable\nBEFORE UPDATE OR DELETE ON public.upstream_catalog_snapshots\nFOR EACH ROW EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation()",
		"CREATE TRIGGER upstream_catalog_snapshots_no_truncate\nBEFORE TRUNCATE ON public.upstream_catalog_snapshots\nFOR EACH STATEMENT EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation()",
		"CREATE FUNCTION public.prevent_price_version_rewrite() RETURNS trigger",
		"ROW(NEW.id, NEW.offering_id, NEW.version_no, NEW.billing_unit,",
		"NEW.pricing_rule, NEW.upstream_reference, NEW.currency_or_unit,",
		"NEW.effective_at, NEW.created_by, NEW.created_at)",
		"IS DISTINCT FROM\n       ROW(OLD.id, OLD.offering_id, OLD.version_no, OLD.billing_unit,",
		"OLD.pricing_rule, OLD.upstream_reference, OLD.currency_or_unit,",
		"OLD.effective_at, OLD.created_by, OLD.created_at)",
		"NEW.retired_at IS DISTINCT FROM OLD.retired_at",
		"OLD.retired_at IS NULL AND NEW.retired_at IS NOT NULL",
		"NEW.retired_at >= clock_timestamp()",
		"RETURN NEW;",
		"CREATE TRIGGER price_versions_core_immutable\nBEFORE UPDATE ON public.price_versions\nFOR EACH ROW EXECUTE FUNCTION public.prevent_price_version_rewrite()",
		"CREATE FUNCTION public.prevent_price_version_removal() RETURNS trigger",
		"RAISE EXCEPTION 'price versions cannot be deleted or truncated'",
		"CREATE TRIGGER price_versions_no_delete\nBEFORE DELETE ON public.price_versions\nFOR EACH ROW EXECUTE FUNCTION public.prevent_price_version_removal()",
		"CREATE TRIGGER price_versions_no_truncate\nBEFORE TRUNCATE ON public.price_versions\nFOR EACH STATEMENT EXECUTE FUNCTION public.prevent_price_version_removal()",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing immutable snapshot/price SQL invariant %q", required)
		}
	}
}
