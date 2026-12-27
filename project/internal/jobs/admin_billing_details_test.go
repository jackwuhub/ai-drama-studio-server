package jobs

import "testing"

func TestAdminBillingKeepsCurrentConfigurationSeparateFromTaskEvidence(t *testing.T) {
	e := adminBillingEvidence{currentUnit: "second", currentBasis: "response_usage", unit: "request", statement: true}
	b, _ := e.project("video_generation", "", "", "")
	if b == nil || b.CurrentPricingMode != "second" || b.CurrentBillingBasis != "response_usage" ||
		b.PricingMode != "request" || b.BillingBasis != "original_statement" || b.StatementConfirmed {
		t.Fatalf("current configuration changed historical evidence: %+v", b)
	}
	e.currentUnit, e.currentBasis = "unknown", "private"
	b, _ = e.project("video_generation", "", "", "")
	if b == nil || b.CurrentPricingMode != "" || b.CurrentBillingBasis != "" || b.PricingMode != "request" {
		t.Fatalf("unknown current configuration leaked: %+v", b)
	}
}

func TestAdminBillingSettlementReasonAndEvidence(t *testing.T) {
	for _, tc := range []struct {
		state, stage, request string
		due, confirmed        bool
		want                  string
	}{
		{"awaiting_evidence", "awaiting_calculation", "", false, false, "missing_request_id"},
		{"awaiting_bill", "awaiting_calculation", "provider-1", false, false, "awaiting_statement"},
		{"pending", "awaiting_calculation", "provider-1", true, true, "awaiting_charge"},
		{"settled", "awaiting_calculation", "provider-1", true, true, "awaiting_charge"},
		{"settled", "awaiting_accounting", "provider-1", false, false, "awaiting_final_verification"},
		{"settled", "settled", "provider-1", false, true, ""},
	} {
		e := adminBillingEvidence{unit: "tiered", statement: true, input: "13031", output: "58", hasDue: tc.due}
		if tc.confirmed {
			tier := "standard"
			e.confirmedTier = &tier
		}
		b, reason := e.project("text", tc.request, tc.state, tc.stage)
		source := "response"
		if tc.confirmed {
			source = "statement"
		}
		if reason != tc.want || b == nil || b.PricingMode != "tiered" || b.BillingBasis != "original_statement" || b.UsageSource != source || *b.TotalTokens != 13089 || b.StatementConfirmed != tc.confirmed || (b.MatchedTier == "standard") != tc.confirmed {
			t.Fatalf("%+v: %s, %+v", tc, reason, b)
		}
	}
}

func TestAdminBillingDoesNotInventUsageOrProjectUnknownValues(t *testing.T) {
	e := adminBillingEvidence{unit: "private value", basis: "secret", input: "14", output: ""}
	if b, _ := e.project("text", "", "", ""); b != nil {
		t.Fatalf("partial or unsafe evidence was exposed: %+v", b)
	}
	e.output = "9007199254740991"
	if b, _ := e.project("text", "", "", ""); b != nil {
		t.Fatalf("unsafe integer sum was exposed: %+v", b)
	}
	tier := "private metadata"
	e.confirmedTier = &tier
	if b, _ := e.project("image_generation", "", "", ""); b == nil || !b.StatementConfirmed || b.MatchedTier != "" || b.InputTokens != nil {
		t.Fatalf("invalid tier or text usage leaked into media projection: %+v", b)
	}
}

func TestAdminBillingLegacyConfirmationPreservesOriginalResponsePricing(t *testing.T) {
	tier := "standard"
	e := adminBillingEvidence{unit: "token", basis: "response_usage", input: "31", output: "8", hasDue: true, confirmedTier: &tier}
	b, reason := e.project("text", "provider-1", "settled", "settled")
	if b == nil || b.PricingMode != "token" || b.BillingBasis != "response_usage" || !b.StatementConfirmed || b.UsageSource != "statement" || reason != "" {
		t.Fatalf("incorrect legacy settlement evidence: %+v (%s)", b, reason)
	}
}
