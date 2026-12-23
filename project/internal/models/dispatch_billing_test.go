package models

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestNewCatalogResponseBillingOnlyDefaultsFixedImages(t *testing.T) {
	for _, tc := range []struct {
		cap, mode, conversion string
		unit                  pricing.Unit
		want                  string
	}{
		{"image_generation", "", "1", pricing.Request, BillingResponseUsage},
		{"image_edit", BillingProviderLedger, "1", pricing.Request, BillingProviderLedger},
		{"image_generation", "", "2", pricing.Request, ""},
		{"image_generation", "", "1", pricing.Image, ""},
		{"video_generation", "", "1", pricing.Request, ""},
		{"text", "", "1", pricing.Token, ""},
	} {
		s := PriceSource{Provider: "aicost", CatalogVersion: "catalog-v1", BillingMode: tc.mode,
			AICostBilling: &AICostBilling{PointsPerUSD: tc.conversion, QuotaPerUSD: 500000}}
		defaultNewCatalogResponseBilling(&s, tc.cap, pricing.Rule{Unit: tc.unit, PerRequest: "1"})
		if s.BillingMode != tc.want {
			t.Fatalf("%+v: got %q", tc, s.BillingMode)
		}
	}
}
