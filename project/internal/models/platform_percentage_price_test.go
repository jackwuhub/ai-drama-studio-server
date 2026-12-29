package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPlatformReferencePercentagePrice(t *testing.T) {
	base := pricing.Rule{Unit: pricing.Second, PerSecond: "12",
		AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{
			{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"720p": "2"}},
		}}}
	for _, scope := range []string{XiaoxiaoCatalogScope, "channel:other"} {
		c, err := PlatformReferencePriceTerms(CurrentConfiguration{}, base, "10", "11111111-1111-4111-8111-111111111111", "model", scope)
		if err != nil {
			t.Fatal(err)
		}
		var sale pricing.Rule
		var source PriceSource
		if json.Unmarshal(c.PricingRule, &sale) != nil || json.Unmarshal(c.UpstreamReference, &source) != nil {
			t.Fatal("invalid price")
		}
		if sale.PerSecond != "13.2" || sale.AdditivePrices.Dimensions[0].Rates["720p"] != "2.2" {
			t.Fatalf("wrong sale: %+v", sale)
		}
		if source.PlatformReferenceRule == nil || source.PlatformReferenceRule.PerSecond != "12" || source.PlatformMarkupPercent != "10" {
			t.Fatalf("wrong reference: %+v", source)
		}
		if scope == XiaoxiaoCatalogScope && (source.BillingMode != BillingXiaoxiaoStatement || source.XiaoxiaoStatementMarkup != "10" || !source.PlatformConfiguredSettlement) {
			t.Fatalf("upstream percentage settlement lost: %+v", source)
		}
		normalized, err := PlatformPriceTerms(c, sale, "11111111-1111-4111-8111-111111111111", "model")
		if err != nil || string(normalized.PricingRule) != string(c.PricingRule) {
			t.Fatalf("normalization changed price: %v", err)
		}
	}
	if base.PerSecond != "12" || base.AdditivePrices.Dimensions[0].Rates["720p"] != "2" {
		t.Fatal("reference mutated")
	}
	if _, err := PlatformReferencePriceTerms(CurrentConfiguration{}, base, "-1", "11111111-1111-4111-8111-111111111111", "model", XiaoxiaoCatalogScope); err == nil {
		t.Fatal("negative markup accepted")
	}
}

func TestPlatformReferenceRequiresSavedValue(t *testing.T) {
	source, _ := json.Marshal(PriceSource{BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "30"})
	if ref := PlatformReferencePrice(source); ref != nil {
		t.Fatalf("unexpected inferred reference: %+v", ref)
	}
	base := pricing.Rule{Unit: pricing.Second, PerSecond: "12"}
	source, _ = json.Marshal(PriceSource{PlatformReferenceRule: &base})
	if ref := PlatformReferencePrice(source); ref == nil || ref.PerSecond != "12" {
		t.Fatal("saved reference missing")
	}
}

func TestPlatformReferenceTokenRatesPreserveBlankAndZeroAcrossChannels(t *testing.T) {
	base := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "0.169", Per1000000Output: "0.845", Per1000000CacheRead: "0.00845"}
	for _, scope := range []string{XiaoxiaoCatalogScope, AICostCatalogScope, "channel:other"} {
		for _, write := range []string{"", "0"} {
			base.Per1000000CacheWrite = write
			c, err := PlatformReferencePriceTerms(CurrentConfiguration{}, base, "10", "11111111-1111-4111-8111-111111111111", "model", scope)
			var sale pricing.Rule
			if err != nil || json.Unmarshal(c.PricingRule, &sale) != nil || sale.Per1000000CacheRead != "0.009295" || sale.Per1000000CacheWrite != write {
				t.Fatalf("%s write=%q: %+v %v", scope, write, sale, err)
			}
			points, err := pricing.Calculate(sale, pricing.Usage{UncachedInput: 1688, Output: 68, CacheRead: 42996, CacheWrite: 100})
			if err != nil || points.String() != "0.000776" {
				t.Fatalf("%s write=%q: %v %v", scope, write, points, err)
			}
		}
	}
}
