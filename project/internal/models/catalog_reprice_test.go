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

func TestCurrentCatalogPriceRoundRejectsStaleFutureAndMixedReceipts(t *testing.T) {
	now := time.Unix(10000, 0)
	for _, tt := range []struct {
		name       string
		start, end time.Time
		ok         bool
	}{
		{"same refresh", now.Add(-time.Minute), now.Add(-20 * time.Second), true},
		{"no timestamp", time.Time{}, now, false},
		{"different refreshes", now.Add(-2 * time.Minute), now, false},
		{"stale", now.Add(-31 * time.Minute), now.Add(-31 * time.Minute), false},
		{"future", now, now.Add(time.Second), false},
		{"inverted", now, now.Add(-time.Second), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := currentCatalogPriceRound(now, tt.start, tt.end); got != tt.ok {
				t.Errorf("currentCatalogPriceRound=%t, want %t", got, tt.ok)
			}
		})
	}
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

func TestObservedCatalogRepriceDistinguishesExplicitNullTariff(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "4.18"})
	const base = `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"]`
	for _, tc := range []struct{ fields, reason string }{
		{`,"model_price":null`, "binding_catalog_tariff_explicitly_unavailable"},
		{"", "no_verified_comparable_quote"},
		{`,"model_price":0`, "no_verified_comparable_quote"},
		{`,"model_price":"bad"`, "no_verified_comparable_quote"},
		{`,"model_price":null,"group_model_prices":{"execution":0}`, "no_verified_comparable_quote"},
		{`,"model_price":null,"completion_ratio":1`, "no_verified_comparable_quote"},
	} {
		bound := repriceSnapshot(AICostPrimaryScope, base+tc.fields+`}`)
		d := planAICostCatalogReprice(current, []string{AICostPrimaryScope}, []CatalogRepriceSnapshot{bound}, true)
		if d.Status != CatalogRepriceHold || d.Reason != tc.reason || d.Proposed.Unit != "" {
			t.Errorf("fields %s: %+v; want hold with %q", tc.fields, d, tc.reason)
		}
	}
	bound := repriceSnapshot(AICostPrimaryScope, base+`,"model_price":null}`)
	d := planAICostCatalogReprice(current, []string{AICostPrimaryScope}, []CatalogRepriceSnapshot{bound}, true)
	if d.Withdrawal == nil || d.Withdrawal.Scope != AICostPrimaryScope || d.Withdrawal.Group != "execution" || d.Withdrawal.FetchedAt != bound.Snapshot.FetchedAt || d.Withdrawal.Unit != pricing.Request {
		t.Fatalf("wrong accepted withdrawal evidence: %+v", d.Withdrawal)
	}
	responseBilling := current
	responseBilling.UpstreamReference = append([]byte(`{"billing_mode":"response_usage",`), current.UpstreamReference[1:]...)
	d = planAICostCatalogReprice(responseBilling, []string{AICostPrimaryScope}, []CatalogRepriceSnapshot{bound}, true)
	if d.Status != CatalogRepriceHold || d.Withdrawal == nil || d.Reason != "binding_catalog_tariff_unavailable_actual_billing_unsupported" {
		t.Fatalf("response billing must not be reinterpreted as provider ledger: %+v", d)
	}
	other := repriceSnapshot("channel:other", base+`,"group_model_prices":{"execution":2.9}}`)
	d = planAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{bound, other}, true)
	if d.Status != CatalogRepriceProposed || d.Reference.Scope != "channel:other" {
		t.Fatalf("a positive comparable quote takes precedence over a null tariff: %+v", d)
	}
	other = repriceSnapshot("channel:other", base+`,"group_model_prices":{"execution":"corrupt"}}`)
	d = planAICostCatalogReprice(current, []string{AICostPrimaryScope, "channel:other"}, []CatalogRepriceSnapshot{bound, other}, true)
	if d.Status != CatalogRepriceHold || d.Reason != "no_verified_comparable_quote" {
		t.Fatalf("inconclusive comparison cannot authorize withdrawal: %+v", d)
	}
}

func TestActualCatalogBasisPreservesPinnedExecutionAndMarkup(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "4.18"})
	current.EndpointType = "chat"
	quote := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"language","quota_type":1,"enable_groups":["execution"],"model_price":null}`)
	scopes := []string{AICostPrimaryScope}
	d := planAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{quote}, true)
	const receipt = "00000000-0000-4000-8000-000000000002"
	next, err := buildActualCatalogBilling(current, d, receipt)
	if err != nil || !sameCatalogExecutionSource(current.UpstreamReference, next.UpstreamReference) || !equalCatalogJSON(current.PricingRule, next.PricingRule) {
		t.Fatalf("withdrawal changed the pinned execution rule: %+v %v", next, err)
	}
	updated, err := UpdateCurrentPriceMarkup(next, "20")
	var source PriceSource
	if err != nil || strictJSON(updated.UpstreamReference, &source) != nil || !source.UsesActualCatalogBilling() || source.AICostBilling.MarkupPercent != "20" || CurrentOperatorPricePreview(updated) != nil {
		t.Fatalf("editing markup restored a stale quote or lost withdrawal evidence: %+v %v", source, err)
	}
	quote = repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"language","quota_type":1,"enable_groups":["execution"],"group_model_prices":{"execution":2.9}}`)
	d = planAICostCatalogReprice(updated, scopes, []CatalogRepriceSnapshot{quote}, true)
	restored, err := buildCurrentCatalogReprice(updated, d, receipt)
	if err != nil || strictJSON(restored.UpstreamReference, &source) != nil || source.UsesActualCatalogBilling() || CurrentOperatorPricePreview(restored) == nil {
		t.Fatalf("valid quote did not restore the estimate: %+v %v", restored, err)
	}
}

func TestObservedCatalogRepriceUsesOnlyPositiveComparableQuotes(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Request, PerRequest: "4.18"})
	bound := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["auto","free","execution"],"group_model_prices":{"auto":1,"free":0,"execution":3.8}}`)
	other := repriceSnapshot("channel:other", `{"model_name":"model","model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["discount","invalid"],"group_model_prices":{"discount":2.9,"invalid":"invalid"}}`)
	bound.Complete, other.Complete = false, false
	scopes := []string{AICostPrimaryScope, "channel:other"}
	d := planAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{bound, other}, true)
	if d.Status != CatalogRepriceProposed || d.Proposed.PerRequest != "3.190000" || d.Reference.Group != "discount" {
		t.Fatalf("incorrect observed minimum: %+v", d)
	}
	current.PricingRule = []byte(`{"unit":"request","per_request":"3.190000"}`)
	if d := planAICostCatalogReprice(current, scopes[:1], []CatalogRepriceSnapshot{bound}, true); d.Proposed.PerRequest != "4.180000" {
		t.Fatalf("did not follow an observed increase: %+v", d)
	}
	if d := planAICostCatalogReprice(current, scopes[1:], []CatalogRepriceSnapshot{other}, true); d.Status != CatalogRepriceHold {
		t.Fatalf("published without an accepted binding scope: %+v", d)
	}
	other = repriceSnapshot("channel:other", `{"model_name":"model","model_type":"video","quota_type":1,"model_price":"bad","group_model_prices":[]}`)
	if d := planAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{bound, other}, true); d.Status != CatalogRepriceProposed || d.Reference.Scope != AICostPrimaryScope {
		t.Fatalf("secondary malformed price blocked valid binding quote: %+v", d)
	}
}

func TestPlanAICostCatalogRepriceTokenTupleAndStableTie(t *testing.T) {
	snapshot := repriceSnapshot(AICostPrimaryScope, `{"model_name":"model","model_type":"language","quota_type":0,"enable_groups":["b","a"],"group_ratios":{"a":1,"b":1},"model_ratio":1,"completion_ratio":2,"cache_ratio":0.5}`)
	scopes := []string{AICostPrimaryScope}
	current := repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.0022", Per1000Output: "0.0044", Per1000CacheRead: "0.0011"})
	for i := 0; i < 10; i++ {
		d := PlanAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{snapshot})
		if d.Status != CatalogRepriceUnchanged || d.Reference.Group != "a" || d.Reference.Rates["per_1000_output"] != "0.004" || d.Proposed.Per1000CacheWrite != "" {
			t.Fatalf("unexpected tie, notification or invented cache price: %+v", d)
		}
	}
	current = repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.0022", Per1000Output: "0.0045", Per1000CacheRead: "0.0011"})
	d := PlanAICostCatalogReprice(current, scopes, []CatalogRepriceSnapshot{snapshot})
	if d.Status != CatalogRepriceProposed || d.Previous.Per1000Output == d.Proposed.Per1000Output {
		t.Fatalf("output-only changes matter: %+v", d)
	}
}

func TestPlanAICostCatalogRepriceIgnoresManualAndIncompleteTokenEvidence(t *testing.T) {
	current := repriceFixture(pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.0022", Per1000Output: "0.0044"})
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
	current.UpstreamReference = []byte(`{"group":"a","snapshot_id":"original","billing_mode":"provider_ledger"}`)
	next := current
	next.UpstreamReference = []byte(`{"group":"a","snapshot_id":"original","billing_mode":"provider_ledger","catalog_price_basis":{"group":"lower"}}`)
	next.ExecutionConstraints = []byte(`{"platform_media_config_version":2,"aicost_billing":{"group":"a"}}`)
	if !sameCatalogRepriceExecution(current, next) {
		t.Fatal("metadata-only revision must match")
	}
	unsafe := next
	unsafe.UpstreamReference = []byte(`{"group":"a","snapshot_id":"new","billing_mode":"provider_ledger"}`)
	if sameCatalogRepriceExecution(current, unsafe) {
		t.Fatal("changing the pinned evidence must fail even with identical routing")
	}
	next.ExecutionConstraints = []byte(`{"platform_media_config_version":2,"aicost_billing":{"group":"b"}}`)
	if sameCatalogRepriceExecution(current, next) {
		t.Fatal("execution routing changes must not pass")
	}
}

func TestCatalogRepriceCannotEnableImageModes(t *testing.T) {
	current := CurrentConfiguration{
		EndpointType: "image_generation", VerifiedChannelScope: "primary-token",
		Specification: []byte(`{}`), PublicParameters: []byte(`{}`),
		UpstreamReference:    []byte(`{"group":"a"}`),
		ExecutionConstraints: []byte(`{"platform_media_config_version":1}`),
	}
	next := current
	next.ExecutionConstraints = []byte(`{"platform_media_config_version":2,"platform_image_modes":["image_generation","image_edit"]}`)
	if sameCatalogRepriceExecution(current, next) {
		t.Fatal("price sync may not activate a new route on a legacy image configuration")
	}
	current.ExecutionConstraints = []byte(`{"platform_media_config_version":1,"platform_image_modes":["image_generation","image_edit"]}`)
	if !sameCatalogRepriceExecution(current, next) {
		t.Fatal("price sync may still reprice with identical, explicitly saved modes")
	}
}
