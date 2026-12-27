package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestMatchingSavedXiaoxiaoReference(t *testing.T) {
	sale, _ := json.Marshal(pricing.Rule{Unit: pricing.Second, PerSecond: "1.1"})
	current := CurrentConfiguration{BillingUnit: "second", PricingRule: sale}
	source := PriceSource{BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "10"}
	policy := xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFollow, markup: "20",
		basis: &xiaoxiaoPolicyBasis{Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "1"}}}
	// The serving version's percentage is authoritative for this import.
	if got := matchingSavedXiaoxiaoReference(current, source, policy); got == nil || got.PerSecond != "1" {
		t.Fatalf("expected matching saved reference, got %+v", got)
	}
	source.XiaoxiaoStatementMarkup = "20"
	if matchingSavedXiaoxiaoReference(current, source, policy) != nil {
		t.Fatal("accepted a reference that changes the sale")
	}
	source.XiaoxiaoStatementMarkup = "10"
	policy.basis = nil
	if matchingSavedXiaoxiaoReference(current, source, policy) != nil {
		t.Fatal("accepted missing historical evidence")
	}
}
