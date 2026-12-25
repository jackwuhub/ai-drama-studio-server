package jobs

import "testing"

func TestAdminBillingSettlementReasonAndEvidence(t *testing.T) {
	for _, tc := range []struct {
		state, request string
		due, confirmed bool
		want           string
	}{
		{"awaiting_evidence", "", false, false, "missing_request_id"},
		{"awaiting_bill", "provider-1", false, false, "awaiting_statement"},
		{"pending", "provider-1", true, true, "awaiting_charge"},
		{"settled", "provider-1", false, true, ""},
	} {
		e := adminBillingEvidence{unit: "tiered", statement: true, input: "13031", output: "58", settlementStatus: tc.state, hasDue: tc.due}
		b, reason := e.project("text", tc.request, tc.confirmed, "standard")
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
	if b, _ := e.project("text", "", false, ""); b != nil {
		t.Fatalf("partial or unsafe evidence was exposed: %+v", b)
	}
	e.output = "9007199254740991"
	if b, _ := e.project("text", "", false, ""); b != nil {
		t.Fatalf("unsafe integer sum was exposed: %+v", b)
	}
	if b, _ := e.project("image_generation", "", true, "private metadata"); b == nil || !b.StatementConfirmed || b.MatchedTier != "" || b.InputTokens != nil {
		t.Fatalf("invalid tier or text usage leaked into media projection: %+v", b)
	}
}
