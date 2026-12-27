package models

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoAdmissionTermsRequireMatchingSavedTariff(t *testing.T) {
	base := pricing.Rule{Unit: pricing.Request, PerRequest: "2", AdditivePrices: &pricing.AdditivePrices{
		Dimensions: []pricing.AdditiveDimension{{Field: "resolution", Unit: pricing.Request, Rates: map[string]string{"720p": "1"}}},
	}}
	sale, ok := xiaoxiaoFollowRule(base, "20")
	if !ok {
		t.Fatal("fixture price is invalid")
	}
	source := PriceSource{Provider: "platform", BillingMode: BillingResponseUsage, PlatformReferenceRule: &base, PlatformMarkupPercent: "20"}
	for _, tc := range []struct {
		name  string
		owned bool
		alter func(*PriceSource, *pricing.Rule)
		want  string
	}{
		{name: "saved", owned: true, want: "20"},
		{name: "valid original provider", owned: true, want: "20", alter: func(s *PriceSource, _ *pricing.Rule) { s.Provider = "xiaoxiao" }},
		{name: "explicit zero", owned: true, want: "0", alter: func(s *PriceSource, r *pricing.Rule) { s.PlatformMarkupPercent, *r = "0", base }},
		{name: "not platform owned", owned: false},
		{name: "unknown provider", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.Provider = "aicost" }},
		{name: "no frozen percentage", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.PlatformMarkupPercent = "" }},
		{name: "no frozen reference", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.PlatformReferenceRule = nil }},
		{name: "noncanonical percentage", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.PlatformMarkupPercent = "20.0" }},
		{name: "inconsistent markup", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.XiaoxiaoStatementMarkup = "5" }},
		{name: "other settlement contract", owned: true, alter: func(s *PriceSource, _ *pricing.Rule) { s.PriceMultiplier = "2" }},
		{name: "addition mismatches although base matches", owned: true, alter: func(_ *PriceSource, r *pricing.Rule) {
			r.AdditivePrices = base.AdditivePrices
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, rule := source, sale
			if tc.alter != nil {
				tc.alter(&original, &rule)
			}
			terms, ok := original.WithXiaoxiaoAdmissionTerms(rule, tc.owned)
			if tc.want == "" {
				if ok {
					t.Fatal("unproven terms admitted")
				}
				return
			}
			percent, valid := terms.XiaoxiaoStatementPercent()
			if !ok || !valid || !terms.PlatformConfiguredSettlement || percent != tc.want || original.BillingMode != BillingResponseUsage {
				t.Fatalf("terms = %+v, ok = %v, original = %+v", terms, ok, original)
			}
		})
	}
}
