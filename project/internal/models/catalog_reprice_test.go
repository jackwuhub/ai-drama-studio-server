package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func repriceFixture(rule pricing.Rule) CurrentConfiguration {
	raw, _ := json.Marshal(rule)
	return CurrentConfiguration{
		OfferingID: "offering", Revision: 7, BillingUnit: string(rule.Unit), PricingRule: raw,
		VerifiedChannelScope: AICostPrimaryScope,
		UpstreamReference:    []byte(`{"provider":"aicost","model_id":"model","catalog_version":"previous","group":"execution","price_multiplier":"1.1","aicost_billing":{"group":"execution","points_per_usd":"1","quota_per_usd":500000,"markup_percent":"10"}}`),
	}
}

func repriceSnapshot(scope, raw string) CatalogRepriceSnapshot {
	return CatalogRepriceSnapshot{Complete: true, QuotaPerUnit: 500000, Snapshot: Snapshot{
		SourceScope: scope, CatalogVersion: "new", FetchedAt: time.Unix(10, 0),
		Models: map[string]json.RawMessage{"model": json.RawMessage(raw)},
	}}
}

func TestPlanAICostCatalogRepriceLowestDoesNotWriteExecutionBinding(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "3.8"})
	primary := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"],"group_model_prices":{"execution":3.8}}`)
	secondary := repriceSnapshot("channel:other", `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["discount"],"group_model_prices":{"discount":2.9}}`)
	d := PlanAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{primary, secondary})
	if d.Status != CatalogRepriceProposed || d.ConfigurationRevision != 7 || d.Proposed.PerRequest != "3.190000" || d.Reference.Group != "discount" || d.Reference.Rates["per_request"] != "2.9" || d.Reference.Scope != "channel:other" || d.Previous.PerRequest != "3.8" {
		t.Fatalf("wrong price proposal: %+v", d)
	}
	var source PriceSource
	if err := strictJSON(current.UpstreamReference, &source); err != nil || source.Group != "execution" || source.AICostBilling.Group != "execution" {
		t.Fatalf("pinned evidence changed: %+v %v", source, err)
	}
	for _, snapshots := range [][]CatalogRepriceSnapshot{{primary}, {primary, primary}, {primary, {Snapshot: secondary.Snapshot}}} {
		d := PlanAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, snapshots)
		if d.Status != CatalogRepriceHold || d.Reason != "incomplete_quote_round" {
			t.Fatalf("incomplete round would mutate price: %+v", d)
		}
	}
}

func TestPlanAICostCatalogRepriceUnitChangeRemainsAdvisory(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "3.8"})
	primary := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"second","enable_groups":["auto","g"],"group_model_prices":{"auto":0,"g":0.3}}`)
	d := PlanAICostCatalogReprice(current, []string{AICostPrimaryScope}, []CatalogRepriceSnapshot{primary})
	if d.Status != CatalogRepriceProposed || d.Proposed.Unit != pricing.Second || d.Proposed.PerSecond != "0.330000" || d.Reference.Group != "g" {
		t.Fatalf("wrong unit change: %+v", d)
	}
	secondary := repriceSnapshot("channel:other", `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["g"],"group_model_prices":{"g":0.1}}`)
	d = PlanAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{primary, secondary})
	if d.Status != CatalogRepriceHold || d.Reason != "conflicting_catalog_units" {
		t.Fatalf("mixed units must not be compared: %+v", d)
	}
	if d.Reference.Group != "" || d.Proposed.Unit != "" {
		t.Fatalf("hold must not expose a candidate from an incomplete comparison: %+v", d)
	}
}

func TestPlanAICostCatalogRepriceTokenTupleAndStableTie(t *testing.T) {
	snapshot := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"language","quota_type":0,"enable_groups":["b","a"],"group_ratios":{"a":1,"b":1},"model_ratio":1,"completion_ratio":2,"cache_ratio":0.5}`)
	scopes := []string{AICostPrimaryScope}
	current := repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "2.2", Per1000000Output: "4.4", Per1000000CacheRead: "1.1"})
	for i := 0; i < 10; i++ {
		d := PlanAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{snapshot})
		if d.Status != CatalogRepriceUnchanged || d.Reference.Group != "a" || d.Reference.Rates["per_1000000_output"] != "4" || d.Proposed.Per1000000CacheWrite != "" {
			t.Fatalf("unexpected tie, notification or invented cache price: %+v", d)
		}
	}
	current = repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "2.2", Per1000000Output: "4.5", Per1000000CacheRead: "1.1"})
	d := PlanAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{snapshot})
	if d.Status != CatalogRepriceProposed || d.Previous.Per1000000Output == d.Proposed.Per1000000Output {
		t.Fatalf("output-only changes matter: %+v", d)
	}
}

func TestPlanAICostCatalogRepriceIgnoresManualAndIncompleteTokenEvidence(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "2.2", Per1000000Output: "4.4"})
	primary := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"language","quota_type":0,"enable_groups":["a"],"group_ratios":{"a":1},"model_ratio":1,"completion_ratio":2}`)
	secondary := repriceSnapshot("channel:other", string(primary.Snapshot.Models["model"]))
	secondary.QuotaPerUnit = 0
	d := PlanAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{primary, secondary})
	if d.Status != CatalogRepriceHold || d.Reason != "invalid_catalog_price" {
		t.Fatalf("must not reuse the binding scope token denominator for another scope: %+v", d)
	}
	current.UpstreamReference = []byte(strings.Replace(string(current.UpstreamReference), `"previous"`, `"`+manualCatalogVersion+`"`, 1))
	d = PlanAICostCatalogReprice(current, []string{AICostPrimaryScope}, []CatalogRepriceSnapshot{primary})
	if d.Status != CatalogRepriceSkip || d.Reason != "non_catalog_price" {
		t.Fatalf("manual price must not be considered for automatic repricing: %+v", d)
	}
}

func TestCatalogRepricePreservesExecutionAndMarkupUsesNewBasis(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "4.180000"})
	oldSpec := json.RawMessage(`{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"],"group_model_prices":{"execution":3.8}}`)
	var old PriceSource
	if err := strictJSON(current.UpstreamReference, &old); err != nil {
		t.Fatal(err)
	}
	old.Specification = oldSpec
	old.SnapshotID = "00000000-0000-4000-8000-000000000001"
	current.UpstreamReference, _ = json.Marshal(old)
	primary := repriceSnapshot(AICostPrimaryScope, string(oldSpec))
	secondary := repriceSnapshot("channel:other", `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["discount"],"group_model_prices":{"discount":2.9}}`)
	decision := PlanAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{primary, secondary})
	next, err := buildCurrentCatalogReprice(current, decision, "00000000-0000-4000-8000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	var source PriceSource
	if err := strictJSON(next.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	if source.CatalogPriceBasis == nil || source.CatalogPriceBasis.Group != "discount" || source.CatalogPriceBasis.Scope != "channel:other" {
		t.Fatalf("missing reference-only basis: %+v", source)
	}
	source.CatalogPriceBasis = nil
	src, _ := json.Marshal(source)
	if !equalCatalogJSON(src, current.UpstreamReference) {
		t.Fatalf("execution and settlement changed: %s", src)
	}
	preview := CurrentOperatorPricePreview(next)
	if preview == nil || preview.UpstreamRates.PerRequest != "2.900000" {
		t.Fatalf("preview reads old execution rates: %+v", preview)
	}
	markup, err := UpdateCurrentPriceMarkup(next, "20")
	if err != nil || string(markup.PricingRule) != `{"unit":"request","per_request":"3.480000"}` {
		t.Fatalf("editing markup would restore old source price: %s %v", markup.PricingRule, err)
	}
	if err := strictJSON(markup.UpstreamReference, &source); err != nil || source.CatalogPriceBasis.Group != "discount" || source.AICostBilling.Group != "execution" {
		t.Fatalf("editing markup dropped basis or altered execution: %+v, %v", source, err)
	}
}

func TestCatalogRepriceExecutionComparison(t *testing.T) {
	current := CurrentConfiguration{EndpointType: "video_generation", VerifiedChannelScope: "primary-token", PublicParameters: []byte(`{"images":true}`), Specification: []byte(`{}`), ExecutionConstraints: []byte(`{"platform_media_config_version":1,"aicost_billing":{"group":"a"}}`)}
	next := current
	next.ExecutionConstraints = []byte(`{"platform_media_config_version":2,"aicost_billing":{"group":"a"}}`)
	if !sameCatalogRepriceExecution(current, next) {
		t.Fatal("metadata-only revision must match")
	}
	next.ExecutionConstraints = []byte(`{"platform_media_config_version":2,"aicost_billing":{"group":"b"}}`)
	if sameCatalogRepriceExecution(current, next) {
		t.Fatal("execution routing changes must not pass")
	}
}
