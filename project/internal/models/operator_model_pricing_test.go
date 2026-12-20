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
	store := (CatalogStore{repository: &manualCatalogRepo{}}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(func(context.Context, string, string) error { return nil })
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
