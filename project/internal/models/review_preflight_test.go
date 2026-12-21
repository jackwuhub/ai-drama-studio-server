package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReviewPreflightInputFailsClosed(t *testing.T) {
	store := ReviewPreflightStore{}
	operator := "00000000-0000-4000-8000-000000000000"
	if _, err := store.ListGaps(context.Background(), operator, time.Now(), 101); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("unbounded gap read: %v", err)
	}
	if _, err := store.PendingSnapshots(context.Background(), operator, 0); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("unbounded pending source read: %v", err)
	}
	if _, err := store.Preflight(context.Background(), operator, "invalid", time.Now()); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("invalid offering accepted: %v", err)
	}
	if _, err := store.Preflight(context.Background(), operator, operator, time.Now()); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("missing operator store accepted: %v", err)
	}
}

func TestReviewPreflightReportsCurrentListingRequirements(t *testing.T) {
	if missing := preflightMissing(false, false, false, false, false, false); !slices.Equal(missing,
		[]string{"publication_state", "matching_source_snapshot", "capability_contract", "matching_real_test", "active_platform_price"}) {
		t.Fatalf("unexpected draft diagnostics: %v", missing)
	}
	if missing := preflightMissing(false, true, true, true, true, false); !slices.Equal(missing, []string{"publication_state"}) {
		t.Fatalf("ready draft must report only its listing state: %v", missing)
	}
	if missing := preflightMissing(true, true, true, true, true, false); !slices.Equal(missing, []string{"publication_evidence"}) {
		t.Fatalf("stale listing evidence was not reported: %v", missing)
	}
	if missing := preflightMissing(true, true, true, true, true, true); len(missing) != 0 {
		t.Fatalf("current listing has unexpected gaps: %v", missing)
	}
}

func TestReviewPreflightOnlyProjectsSafeSummaries(t *testing.T) {
	for _, query := range []string{modelReviewPreflightQuery, pendingSourceSnapshotsQuery} {
		if !strings.HasPrefix(query, "SELECT") || strings.Contains(query, "UPDATE ") || strings.Contains(query, "INSERT ") || strings.Contains(query, "DELETE ") {
			t.Fatalf("diagnostic query is not a read-only projection")
		}
		for _, selected := range []string{"s.payload,", "t.evidence,", "r.evidence_summary,", "s.source_scope,"} {
			if strings.Contains(query, selected) {
				t.Fatalf("private field selected: %q", selected)
			}
		}
	}
	for _, clause := range []string{"ORDER BY r.reviewed_at DESC, r.id DESC LIMIT 1", "public.offering_legacy_model_key(o.id)=r.reviewed_public_model_id", "o.capability=r.reviewed_capability", "c.endpoint_type=r.reviewed_endpoint_type", "other_c.offering_id=o.id", "t.evidence->>'usage_reconciled'='true'", "t.evidence->>'result_verified'='true'", "newer.offering_id=o.id", "p.pricing_rule=r.reviewed_pricing_rule", "p.billing_unit=r.reviewed_billing_unit", "LIMIT $3"} {
		if !strings.Contains(modelReviewPreflightQuery, clause) {
			t.Fatalf("evidence predicate missing %q", clause)
		}
	}
	value, err := json.Marshal(ModelReviewPreflight{OfferingID: "public", Missing: []string{"matching_real_test"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"credential_scope", "upstream_model_id", "pricing_rule", "upstream_reference", "secret"} {
		if strings.Contains(string(value), forbidden) {
			t.Fatalf("internal field leaked: %s", value)
		}
	}
}

func TestReviewPreflightRejectsUnsafeReviewedPublicCopy(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `{"public":{"credential_scope":"internal"}}`,
		`{"parameters":[{"upstream_cost":"private"}]}`,
		`{"safe":"visible","safe":"ambiguous"}`,
		`{"prompt":"https://example.com"}`,
		`{"prompt":"Bearer token"}`,
		`{"prompt":"line\nbreak"}`,
		`{"prompt":"` + strings.Repeat("x", 4097) + `"}`,
		`{"` + strings.Repeat("k", 257) + `":true}`,
		`{"prompt":"` + strings.Repeat("x", 64<<10) + `"}`,
	} {
		if safeReviewedParameters([]byte(raw)) {
			t.Fatalf("unsafe public parameters passed review preflight: %s", raw)
		}
	}
	if !safeReviewedParameters([]byte(`{"size":{"values":["small","large"]}}`)) {
		t.Fatal("safe public parameter snapshot rejected")
	}
}
