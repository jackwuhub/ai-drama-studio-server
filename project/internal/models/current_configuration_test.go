package models

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

const currentTestOffering = "10000000-0000-4000-8000-000000000001"
const currentTestSnapshot = "10000000-0000-4000-8000-000000000002"
const currentTestOperator = "10000000-0000-4000-8000-000000000003"
const currentTestToken = "10000000-0000-4000-8000-000000000004"

const currentTestSpec = `{"schema_version":1,"capabilities":[{"id":"text_responses","adapter":"openai_responses","parameters":[{"name":"max_output_tokens","type":"integer","maximum":1024}]}]}`

type currentTestRow struct {
	values []any
	err    error
}

func (r currentTestRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("unexpected current configuration projection width")
	}
	for i, v := range r.values {
		if v != nil {
			reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
		}
	}
	return nil
}

type currentTestDB func(query string, args ...any) pgx.Row

func (f currentTestDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	return f(query, args...)
}

func currentTestPrice(t *testing.T, modelSpec string) CurrentConfiguration {
	t.Helper()
	price := pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "1", Per1000Output: "2"}
	source := PriceSource{Provider: "aicost", ModelID: "text", SnapshotID: currentTestSnapshot, Specification: json.RawMessage(modelSpec),
		Group: "g", PriceMultiplier: "1", AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
	rawPrice, err := json.Marshal(price)
	if err != nil {
		t.Fatal(err)
	}
	rawSource, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	return CurrentConfiguration{OfferingID: currentTestOffering, BillingUnit: string(price.Unit), PricingRule: rawPrice, UpstreamReference: rawSource}
}

func currentTestIdentity(t *testing.T, status string, verify bool) currentTestDB {
	t.Helper()
	return func(query string, args ...any) pgx.Row {
		switch query {
		case currentConfigurationIdentitySQL:
			if !reflect.DeepEqual(args, []any{currentTestOffering}) {
				t.Fatalf("unexpected offering identity arguments: %v", args)
			}
			return currentTestRow{values: []any{currentTestOffering, "text", currentTestSnapshot, AICostPrimaryScope,
				"text", "Example", "", status, true}}
		case currentConfigurationVerifySourceSQL:
			if !verify || len(args) != 4 || args[0] != currentTestSnapshot || args[1] != AICostPrimaryScope || args[2] != "text" {
				t.Fatalf("unexpected verification of retained source: %v", args)
			}
			return currentTestRow{values: []any{true}}
		default:
			t.Fatalf("unexpected query: %s", query)
			return nil
		}
	}
}

func TestPrepareCurrentConfigurationUsesFinalPriceAndTemplate(t *testing.T) {
	price := currentTestPrice(t, aicostTextPricingSpec+`,"supported_endpoint_types":["openai"]}`)
	price.Specification = []byte(currentTestSpec)
	prepared, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", true), CurrentConfiguration{}, price, false)
	if err != nil || !prepared.HasPublicationContract() || prepared.VerifiedChannelScope != AICostPrimaryScope ||
		!strings.Contains(prepared.PublicPriceRule, "积分") || !strings.Contains(string(prepared.ExecutionConstraints), `"activation_max_output_tokens":1024`) ||
		!strings.Contains(string(prepared.ExecutionConstraints), `"text_wire_protocols":["openai_responses"]`) {
		t.Fatalf("draft contract was not derived from final inputs: %+v; %s; %v", prepared, prepared.ExecutionConstraints, err)
	}
	prepared.Revision = 1 // Saved row can reuse the verified source after import retention.
	price.PricingRule = []byte(`{"unit":"token","per_1000_uncached_input":"3","per_1000_output":"4"}`)
	price.Specification = []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}`)
	updated, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "published", false), prepared, price, false)
	if err != nil || !updated.HasPublicationContract() || !strings.Contains(updated.PublicPriceRule, "3") ||
		!strings.Contains(string(updated.ExecutionConstraints), `"platform_text_config_version":2`) ||
		!strings.Contains(string(updated.ExecutionConstraints), `"text_wire_protocols":["openai_chat"]`) {
		t.Fatalf("published edit did not replace projection: %+v; %s; %v", updated, updated.ExecutionConstraints, err)
	}
	price.Specification = []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"unsupported"}]}`)
	if _, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "published", false), prepared, price, false); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatalf("unsupported live template silently accepted: %v", err)
	}
	editable, err := PrepareEditableConfiguration(t.Context(), currentTestIdentity(t, "published", false), prepared, price, true)
	if err != nil || !publicationOnly(editable.ExecutionConstraints) || string(editable.Specification) != string(price.Specification) {
		t.Fatalf("editor must retain input without activating an unsupported route: %+v, %v", editable, err)
	}
}

func TestPrepareCurrentConfigurationRejectsRunnableDowngrade(t *testing.T) {
	price := currentTestPrice(t, aicostTextPricingSpec+`,"supported_endpoint_types":["openai"]}`)
	prepared, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", true), CurrentConfiguration{}, price, false)
	if err != nil || !prepared.HasPublicationContract() || publicationOnly(prepared.ExecutionConstraints) {
		t.Fatalf("expected runnable baseline: %s; %v", prepared.ExecutionConstraints, err)
	}
	prepared.Revision = 1
	next := currentTestPrice(t, aicostTextPricingSpec+`,"supported_endpoint_types":["unsupported"]}`)
	if cfg, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", true), CurrentConfiguration{}, next, false); err != nil || !cfg.HasPublicationContract() || !publicationOnly(cfg.ExecutionConstraints) {
		t.Fatalf("expected display-only leaf configuration, got %s; %v", cfg.ExecutionConstraints, err)
	}
	if _, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "published", true), prepared, next, false); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatalf("runnable live model silently downgraded: %v", err)
	}
	noPrice := CurrentConfiguration{OfferingID: currentTestOffering, Specification: []byte(currentTestSpec)}
	if cfg, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", false), CurrentConfiguration{}, noPrice, false); err != nil || cfg.HasPublicationContract() {
		t.Fatalf("incomplete draft is not publishable but remains editable: %+v; %v", cfg, err)
	}
	if _, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "published", false), prepared, noPrice, false); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatalf("live pricing cleared silently: %v", err)
	}
}

func TestPrepareCurrentConfigurationAdoptsVerifiedLegacySourceAfterPruning(t *testing.T) {
	legacy := currentTestPrice(t, aicostTextPricingSpec+`,"supported_endpoint_types":["openai"]}`)
	legacy.VerifiedChannelScope = AICostPrimaryScope
	next := legacy
	next.Specification = []byte(currentTestSpec)
	got, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", false), legacy, next, false)
	if err != nil || !got.HasPublicationContract() || got.VerifiedChannelScope != AICostPrimaryScope ||
		!strings.Contains(string(got.ExecutionConstraints), `"platform_text_config_version":1`) {
		t.Fatalf("legacy source adoption needed another import or derived the wrong revision: %s, %v", got.ExecutionConstraints, err)
	}
}

func TestWriteCurrentConfigurationCAS(t *testing.T) {
	price := CurrentConfiguration{OfferingID: currentTestOffering}
	storedAt := time.Now().UTC()
	for _, tc := range []struct {
		name     string
		expected int64
		missing  bool
		query    string
	}{
		{"first insert", 0, false, insertCurrentConfigurationSQL},
		{"stale absent", 0, true, insertCurrentConfigurationSQL},
		{"matching update", 4, false, updateCurrentConfigurationSQL},
		{"stale update", 4, true, updateCurrentConfigurationSQL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := currentTestDB(func(query string, args ...any) pgx.Row {
				if query != tc.query || len(args) < 12 || args[0] != currentTestOffering || args[1] != currentTestOperator || args[2] != nil || args[4] != nil {
					t.Fatalf("unintended mutation: %v, %v", query, args)
				}
				if tc.expected > 0 && (len(args) != 13 || args[12] != tc.expected) || tc.expected == 0 && len(args) != 12 {
					t.Fatalf("unexpected revision arguments %v", args)
				}
				if tc.missing {
					return currentTestRow{err: pgx.ErrNoRows}
				}
				return currentTestRow{values: []any{currentTestOffering, currentTestToken, tc.expected + 1, nil,
					"", nil, nil, "", "", nil, nil, "", "", storedAt, currentTestOperator}}
			})
			got, err := WriteCurrentConfiguration(t.Context(), db, currentTestOperator, tc.expected, price)
			if tc.missing && !errors.Is(err, ErrCurrentConfigurationConflict) || !tc.missing && (err != nil || got.Revision != tc.expected+1 || got.Token != currentTestToken || got.SavedAt != storedAt) {
				t.Fatalf("saved state: %+v; %v", got, err)
			}
		})
	}
}

func TestReadCurrentActivationRejectsInvalidWithoutLegacyFallback(t *testing.T) {
	price := currentTestPrice(t, aicostTextPricingSpec+`,"supported_endpoint_types":["openai"]}`)
	prepared, err := PrepareCurrentConfiguration(t.Context(), currentTestIdentity(t, "draft", true), CurrentConfiguration{}, price, false)
	if err != nil {
		t.Fatal(err)
	}
	var source PriceSource
	if err := json.Unmarshal(prepared.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, tc := range []struct {
		name     string
		row      currentTestRow
		expected error
		priceID  string
	}{
		{"absent", currentTestRow{err: pgx.ErrNoRows}, ErrReviewUnavailable, ""},
		{"hidden", currentTestRow{values: []any{currentTestToken, "text", "chat", AICostPrimaryScope, "text", "", prepared.ExecutionConstraints,
			[]byte(source.Specification), price.PricingRule, currentTestOffering, 3, now, price.UpstreamReference, price.BillingUnit, false, currentTestToken, nil}}, ErrActivationConfiguration, ""},
		{"snapshot fallback", currentTestRow{values: []any{currentTestToken, "text", "chat", AICostPrimaryScope, "text", "", prepared.ExecutionConstraints,
			[]byte(source.Specification), price.PricingRule, currentTestOffering, 3, now, price.UpstreamReference, price.BillingUnit, true, currentTestToken, nil}}, nil, currentTestToken},
		{"persistent price", currentTestRow{values: []any{currentTestToken, "text", "chat", AICostPrimaryScope, "text", "", prepared.ExecutionConstraints,
			[]byte(source.Specification), price.PricingRule, currentTestOffering, 2, now, price.UpstreamReference, price.BillingUnit, true, currentTestSnapshot, nil}}, nil, currentTestSnapshot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := currentTestDB(func(query string, args ...any) pgx.Row {
				if !strings.Contains(query, "public.model_current_configurations") || !reflect.DeepEqual(args, []any{now, "public-example"}) {
					t.Fatalf("unexpected current projection: %s / %v", query, args)
				}
				return tc.row
			})
			got, err := readCurrentActivation(t.Context(), db, "public-example", now)
			if !errors.Is(err, tc.expected) || err == nil && (!got.CurrentConfiguration || got.ID != currentTestToken || got.Price.ID != tc.priceID || got.Price.OfferingID != currentTestOffering) {
				t.Fatalf("unexpected activation provenance: %+v; %v", got, err)
			}
		})
	}
}
