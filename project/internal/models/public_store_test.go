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

const reviewedOfferingUUID = "11111111-1111-4111-8111-111111111111"

func TestPublicStoreFailsClosedWithoutPersistedApprovals(t *testing.T) {
	store := PublicStore{}
	for _, key := range []string{"", "platform-key"} {
		list, err := store.ListPublic(context.Background(), key, map[string]bool{"offering": true}, time.Now())
		if !errors.Is(err, ErrReviewUnavailable) || len(list) != 0 {
			t.Fatalf("key=%q: unreviewed schema yielded %#v, %v", key, list, err)
		}
	}
	if _, err := store.ListPublishedReviewGaps(context.Background(), "bad", time.Now(), 10); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("invalid operator accepted: %v", err)
	}
	if _, err := store.ListPublishedReviewGaps(context.Background(), "00000000-0000-4000-8000-000000000000", time.Now(), 101); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("unbounded read accepted: %v", err)
	}
}

func TestReviewChecklistCannotMistakeStatusForApproval(t *testing.T) {
	// Even when every field available in migration 000001 passes its SQL
	// checks, the publication gate still lacks independent review evidence.
	missing := reviewMissing(true, true, true, true, true, true)
	for _, required := range []string{"source_reviewed", "public_copy_reviewed", "upstream_visible", "adapter_reviewed", "reviewed_public_parameters", "usage_reconciled", "result_verified", "conversion_verified", "upper_bound_verified", "max_points"} {
		if !slices.Contains(missing, required) {
			t.Fatalf("omitted required review %q: %v", required, missing)
		}
	}
	for _, absent := range []string{"source_snapshot", "capability_missing", "active_price", "matching_test_evidence"} {
		if slices.Contains(missing, absent) {
			t.Fatalf("SQL-proven condition falsely reported absent: %q", absent)
		}
	}
	for _, missingField := range []string{"source_snapshot", "publication_time", "capability_missing", "active_price"} {
		if !slices.Contains(reviewMissing(false, false, false, false, false, false), missingField) {
			t.Fatalf("missing condition omitted: %q", missingField)
		}
	}
	if !slices.Contains(reviewMissing(true, true, true, false, false, true), "capability_test_status") ||
		!slices.Contains(reviewMissing(true, true, true, false, false, true), "matching_test_evidence") {
		t.Fatal("untested or unmatched capability was not flagged")
	}
	data, err := json.Marshal(ReviewGap{OfferingID: "opaque-id", PublicModelID: "public-model", Missing: missing})
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"upstream_model_id", "credential_scope", "pricing_rule", "source_scope"} {
		if strings.Contains(string(data), `"`+private+`":`) {
			t.Fatalf("internal value key leaked: %s", data)
		}
	}
}

func TestReviewQueryScopesPublishedAndMatchingEvidence(t *testing.T) {
	for _, clause := range []string{
		"WHERE o.status='published'", "c.test_status <> 'passed'", "t.offering_id=o.id",
		"t.endpoint_type=c.endpoint_type", "t.test_status='passed'", "t.upstream_request_id IS NOT NULL",
		"t.tested_at >= c.tested_at", "p.effective_at <= $1", "p.retired_at > $1", "LIMIT $2",
	} {
		if !strings.Contains(publishedReviewQuery, clause) {
			t.Errorf("review SQL missing %q", clause)
		}
	}
}

func TestPublicQueryRequiresLatestDecisionAndCurrentEvidence(t *testing.T) {
	for _, clause := range []string{
		"SELECT o.id::text, public.offering_legacy_model_key(o.id)",
		"ORDER BY r.reviewed_at DESC, r.id DESC LIMIT 1", "r ON r.decision='approved'",
		"o.upstream_snapshot_id=r.source_snapshot_id", "s.fetch_status='succeeded'",
		"JOIN public.model_source_receipts s ON s.id=r.source_snapshot_id",
		"s.source_scope=r.credential_scope", "o.upstream_model_id=r.upstream_model_id",
		"o.display_name=r.reviewed_display_name", "o.public_description IS NOT DISTINCT FROM r.reviewed_public_description",
		"c.offering_id=o.id", "c.test_status='passed'", "c.request_schema=r.reviewed_request_schema",
		"c.endpoint_type=r.reviewed_endpoint_type",
		"other_c.offering_id=o.id AND other_c.id<>r.capability_id",
		"c.response_schema=r.reviewed_response_schema", "c.constraints_json=r.reviewed_constraints",
		"t.id=r.test_id", "t.offering_id=o.id", "t.endpoint_type=c.endpoint_type",
		"t.test_status='passed'", "t.tested_at >= c.tested_at",
		"newer_test.offering_id=o.id", "newer_test.endpoint_type=c.endpoint_type",
		"(newer_test.tested_at, newer_test.id) > (t.tested_at, t.id)",
		"t.evidence->>'credential_scope'=r.credential_scope",
		"t.evidence->>'upstream_model_id'=o.upstream_model_id",
		"t.evidence->>'usage_reconciled'='true'", "t.evidence->>'result_verified'='true'",
		"p.id=r.price_version_id", "p.offering_id=o.id", "p.pricing_rule=r.reviewed_pricing_rule",
		"p.billing_unit=r.reviewed_billing_unit",
		"p.effective_at <= $1", "p.retired_at > $1", "newer.offering_id=o.id",
		"r.reviewed_public_parameters", "r.public_price_rule->>'rule'", "r.max_points::text",
	} {
		if !strings.Contains(publicModelsQuery, clause) {
			t.Errorf("public SQL missing %q", clause)
		}
	}
	for _, forbidden := range []string{"s.payload", "p.upstream_reference", "p.currency_or_unit", "t.evidence,", "r.reviewed_pricing_rule,"} {
		if strings.Contains(publicModelColumns, forbidden) {
			t.Errorf("public SQL selects internal field %q", forbidden)
		}
	}
}

func TestReviewedPublicModelOnlyProjectsApprovedPublicFields(t *testing.T) {
	item, ok := reviewedPublicModel(reviewedOfferingUUID, "safe-model", "Safe model", "Safe description", "text",
		[]byte(`{"output":{"limit":8}}`), "request", "one request costs two points", "2.000000")
	if !ok {
		t.Fatal("safe reviewed public projection rejected")
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"upstream_model_id", "credential_scope", "upstream_reference", "pricing_rule", "request_schema", "source_scope", "raw_json"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("internal field %q leaked: %s", private, encoded)
		}
	}
	if item.OfferingID != reviewedOfferingUUID || item.ID != "safe-model" || item.Price.MaxPoints != "2.000000" || item.Parameters["output"].(map[string]any)["limit"] != float64(8) {
		t.Fatalf("unexpected public projection: %#v", item)
	}
	if !strings.Contains(string(encoded), `"offering_id":"`+reviewedOfferingUUID+`"`) {
		t.Fatalf("reviewed offering UUID missing from public JSON: %s", encoded)
	}
	for _, raw := range []string{`{}`, `{"api_key":"secret"}`, `{"nested":{"credential_scope":"secret"}}`, `{"upstream_cost":"12"}`, `{"nested":{"source_scope":"internal"}}`, `{"safe":1,"safe":2}`, `[]`, `{invalid`} {
		if _, ok := reviewedPublicModel(reviewedOfferingUUID, "safe-model", "Safe", "", "text", []byte(raw), "request", "safe", "1"); ok {
			t.Fatalf("unsafe reviewed parameter %s accepted", raw)
		}
	}
	if _, ok := reviewedPublicModel(reviewedOfferingUUID, "safe-model", "Safe", "", "text", []byte(`{"n":1}`), "request", "safe", "-1"); ok {
		t.Fatal("negative points accepted")
	}
	for _, invalid := range []string{"", "safe-model", "upstream-secret-model", "11111111-1111-4111-8111-11111111111x"} {
		if _, ok := reviewedPublicModel(invalid, "safe-model", "Safe", "", "text", []byte(`{"n":1}`), "request", "safe", "1"); ok {
			t.Fatalf("invalid offering ID %q accepted", invalid)
		}
	}
}

func TestValidatePublicModelIDsRequiresApprovedPublicProjection(t *testing.T) {
	store := PublicStore{}
	if err := store.ValidatePublicModelIDs(context.Background(), []string{"model-a"}, time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("unavailable review schema did not fail closed: %v", err)
	}
	if err := store.ValidatePublicModelIDs(context.Background(), nil, time.Now()); err != nil {
		t.Fatalf("generic skill should not need catalog lookup: %v", err)
	}
}

func TestDetailPublicFailsClosedWithoutReviewedCatalog(t *testing.T) {
	store := PublicStore{}
	for _, tc := range []struct {
		id      string
		wantErr error
	}{
		{"bad id with spaces", ErrPublicModelNotFound},
		{"model-a", ErrReviewUnavailable},
	} {
		item, err := store.DetailPublic(context.Background(), tc.id, time.Now().UTC())
		if !errors.Is(err, tc.wantErr) || item.ID != "" {
			t.Fatalf("id=%q item=%+v err=%v", tc.id, item, err)
		}
	}
}

func TestReviewedPublicModelRejectsUnsafeCopyAndNestedValues(t *testing.T) {
	base := func(name, description, rule string, params string) bool {
		_, ok := reviewedPublicModel(reviewedOfferingUUID, "public-1", name, description, "text", []byte(params), "request", rule, "1")
		return ok
	}
	if !base("中文模型", "支持中文描述及公开枚举", "每次调用计一点", `{"choices":[{"label":"快速","value":"text-generation"}],"model":"public-model-1"}`) {
		t.Fatal("legitimate Chinese copy and enum rejected")
	}
	for _, tc := range []struct{ name, description, rule, params string }{
		{"Safe", "Safe", "Safe", `{"nested":{"labels":["ok", "Bearer secret-token"]}}`},
		{"Safe", "Safe", "Safe", `{"nested":{"value":"ads_sk_example"}}`},
		{"Safe", "Safe", "Safe", `{"nested":{"value":"sk-secretkey"}}`},
		{"Safe", "Safe", "Safe", `{"nested":{"value":"https://private.example/path"}}`},
		{"Safe", "Safe", "sk-secretkey", `{"n":1}`},
		{"Safe", "Safe", "http://private.example", `{"n":1}`},
		{"Safe\nInjected", "Safe", "Safe", `{"n":1}`},
		{"Safe", "Safe", "Safe", `{"nested":{"value":"bad\u0000value"}}`},
		{strings.Repeat("x", 257), "Safe", "Safe", `{"n":1}`},
		{"Safe", "Safe", strings.Repeat("x", 4097), `{"n":1}`},
		{"Safe", "Safe", "Safe", `{"nested":{"value":"` + strings.Repeat("x", 4097) + `"}}`},
	} {
		if base(tc.name, tc.description, tc.rule, tc.params) {
			t.Fatalf("accepted unsafe public copy: %#v", tc)
		}
	}
	deep := `"leaf"`
	for i := 0; i < maxPublicParameterDepth+2; i++ {
		deep = `{"nested":` + deep + `}`
	}
	if base("Safe", "", "Safe", deep) {
		t.Fatal("accepted deeply nested parameters")
	}
}
