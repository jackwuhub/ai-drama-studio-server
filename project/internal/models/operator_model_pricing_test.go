package models

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestUpdateCurrentPriceMarkupPreservesPinnedEvidence(t *testing.T) {
	const scope = "channel:pinned"
	store := (CatalogStore{repository: &manualCatalogRepo{}}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
	for _, amount := range []string{"2", ""} {
		input := &ManualAICostModel{ModelID: "manual-image", BillingGroup: "group", MarkupPercent: "10", Protocol: "openai_images", UpstreamUSD: amount}
		if amount != "" {
			input.BillingUnit = pricing.Request
		}
		prepared, err := store.PrepareOperatorModelCreation(t.Context(), testCatalogOperatorID, scope, nil, input)
		if err != nil {
			t.Fatal(err)
		}
		rule, _ := json.Marshal(prepared.price.Rule)
		source, _ := json.Marshal(prepared.price.Source)
		previous := CurrentConfiguration{BillingUnit: string(prepared.price.Rule.Unit), PricingRule: rule, UpstreamReference: source, VerifiedChannelScope: scope}
		preview := CurrentOperatorPricePreview(previous)
		if amount == "" && preview != nil || amount != "" && (preview == nil || preview.UpstreamRates == nil || preview.UpstreamRates.PerRequest != "2.000000" || preview.PointsPerYuan != "1") {
			t.Fatalf("unexpected preview for declared amount %q: %+v", amount, preview)
		}
		next, err := UpdateCurrentPriceMarkup(previous, "20")
		if err != nil || !sameCurrentPriceOrigin(CurrentConfiguration{Revision: 1, UpstreamReference: source}, decodeTestPriceSource(t, next.UpstreamReference)) {
			t.Fatalf("amount=%q did not preserve the pinned source: %+v %v", amount, next, err)
		}
		if markup, editable := CurrentPriceMarkup(next); markup != "20.000000" && markup != "20" || !editable {
			t.Fatalf("amount=%q current markup %q editable %v", amount, markup, editable)
		}
		if amount == "" && !equalCatalogJSON(next.PricingRule, rule) {
			t.Fatal("adding markup invented a numeric price for unpriced media")
		}
		if amount != "" {
			var got pricing.Rule
			if err := json.Unmarshal(next.PricingRule, &got); err != nil || got.PerRequest != "2.400000" {
				t.Fatalf("expected recomputed price, got %+v (%v)", got, err)
			}
		}
		previous.VerifiedChannelScope = ""
		if CurrentOperatorPricePreview(previous) != nil {
			t.Fatal("unverified source must not be used for preview")
		}
		if _, err := UpdateCurrentPriceMarkup(previous, "20"); !errors.Is(err, ErrPriceDraftConflict) {
			t.Fatalf("unverified source edit accepted: %v", err)
		}
	}
}

func decodeTestPriceSource(t *testing.T, raw []byte) PriceSource {
	t.Helper()
	var source PriceSource
	if err := json.Unmarshal(raw, &source); err != nil {
		t.Fatal(err)
	}
	return source
}

func TestNormalizeCurrentAICostPriceRemovesLegacyExchangeRate(t *testing.T) {
	previous := CurrentConfiguration{BillingUnit: "request", VerifiedChannelScope: AICostPrimaryScope,
		PricingRule:       []byte(`{"unit":"request","per_request":"8.316000"}`),
		UpstreamReference: []byte(`{"provider":"aicost","model_id":"seedance2.0-900-fast","group":"g","price_multiplier":"1","upstream_spec":{"model_name":"seedance2.0-900-fast","model_type":"video","quota_type":1,"video_billing_unit":"request","model_price":1.05,"group_ratios":{"g":1},"enable_groups":["g"]},"aicost_billing":{"group":"g","quota_per_usd":500000,"points_per_usd":"7.2","markup_percent":"10"}}`)}
	preview := CurrentOperatorPricePreview(previous)
	if preview == nil || preview.PointsPerYuan != "1" || preview.UpstreamRates.PerRequest != "1.050000" {
		t.Fatalf("unexpected RMB preview: %+v", preview)
	}
	for _, run := range []func() (CurrentConfiguration, error){
		func() (CurrentConfiguration, error) {
			next, changed, err := NormalizeCurrentAICostPrice(previous)
			if !changed {
				t.Errorf("old conversion was not normalized: %v", err)
			}
			return next, err
		},
		func() (CurrentConfiguration, error) { return UpdateCurrentPriceMarkup(previous, "10") },
	} {
		next, err := run()
		if err != nil {
			t.Fatal(err)
		}
		var rule pricing.Rule
		if err := json.Unmarshal(next.PricingRule, &rule); err != nil || rule.PerRequest != "1.155000" {
			t.Fatalf("expected 1.155 points: %+v (%v)", rule, err)
		}
		source := decodeTestPriceSource(t, next.UpstreamReference)
		if source.AICostBilling.PointsPerUSD != "1" || aicostMarkupFactor(source.AICostBilling.MarkupPercent).Cmp(aicostMarkupFactor("10")) != 0 {
			t.Fatalf("expected yuan conversion and original markup: %+v", source.AICostBilling)
		}
		if _, changed, err := NormalizeCurrentAICostPrice(next); changed || err != nil {
			t.Fatalf("normalization must be idempotent: changed=%v err=%v", changed, err)
		}
	}
}
