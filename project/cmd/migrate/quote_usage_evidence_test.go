package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SQL-only invariant test. It never opens a database or applies a migration.
func TestQuoteUsageEvidenceMigrationIsFailClosed(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000004_quote_usage_evidence.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(data)
	for _, required := range []string{
		"ALTER TABLE public.quotes ADD COLUMN evidence_eligible boolean NOT NULL DEFAULT false",
		"CREATE TABLE public.quote_usage_evidence_epoch",
		"CREATE TABLE public.quote_usage_evidence (",
		"quote_id uuid PRIMARY KEY REFERENCES public.quotes(id) ON DELETE RESTRICT",
		"verification_status varchar(16) NOT NULL DEFAULT 'unverified'",
		"expected_usage jsonb NOT NULL",
		"maximum_usage jsonb NOT NULL",
		"usage_source varchar(32) NOT NULL CHECK (usage_source IN ('reviewed_contract'))",
		"parameters_fingerprint char(64) NOT NULL",
		"publication_review_id uuid NOT NULL REFERENCES public.model_publication_reviews(id)",
		"OR NOT EXISTS (SELECT 1 FROM public.quote_usage_evidence_epoch WHERE singleton",
		"AND q.created_at >= installed_at",
		"BEFORE UPDATE OR DELETE ON public.quote_usage_evidence_epoch",
		"BEFORE TRUNCATE ON public.quote_usage_evidence_epoch",
		"OR NOT q.evidence_eligible",
		"q.consumed_at IS NOT NULL OR q.expires_at <= clock_timestamp()",
		"q.created_at > clock_timestamp()",
		"NEW.created_at := clock_timestamp()",
		"BEFORE INSERT ON public.quotes",
		"NEW.validated_parameters_snapshot IS DISTINCT FROM q.validated_parameters",
		"r.decision <> 'approved' OR r.price_version_id IS DISTINCT FROM p.id",
		"r.reviewed_at > q.created_at OR r.max_points IS NULL OR q.max_points > r.max_points",
		"p.pricing_rule IS DISTINCT FROM r.reviewed_pricing_rule",
		"NEW.reviewed_pricing_rule IS DISTINCT FROM p.pricing_rule",
		"(SELECT count(*) FROM jsonb_object_keys(NEW.expected_usage)) <> 7",
		"(SELECT count(*) FROM jsonb_object_keys(NEW.maximum_usage)) <> 7",
		"n > m OR m > 18446744073709551615",
		"IF NOT positive THEN RAISE EXCEPTION",
		"BEFORE INSERT ON public.quote_usage_evidence",
		"BEFORE UPDATE OR DELETE ON public.quote_usage_evidence",
		"BEFORE TRUNCATE ON public.quote_usage_evidence",
		"BEFORE UPDATE ON public.quotes",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("missing quote evidence guard %q", required)
		}
	}
	upper := strings.ToUpper(sql)
	for _, forbidden := range []string{"DROP TABLE", "DROP FUNCTION", "CASCADE", "UPDATE PUBLIC.QUOTE_USAGE_EVIDENCE SET", "INSERT INTO PUBLIC.QUOTE_USAGE_EVIDENCE(QUOTE_ID"} {
		if strings.Contains(upper, forbidden) {
			t.Errorf("migration unexpectedly mutates or backfills evidence: %s", forbidden)
		}
	}
}

func TestQuoteUsageEvidenceIsMigrationFour(t *testing.T) {
	items, err := loadMigrations(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range items {
		if m.version == 4 {
			if m.name != "quote_usage_evidence" || len(m.sha256) != 64 {
				t.Errorf("unexpected migration four metadata: %+v", m)
			}
			return
		}
	}
	t.Fatal("migration version four absent")
}
