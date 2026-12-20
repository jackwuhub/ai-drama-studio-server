package generation

import (
	"math/big"
	"testing"

	"ai-drama-studio-server/internal/aicosttest"
)

func TestUnconfirmedLedgerAmountsPreserveEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage aicosttest.UsageSummary
		ok    bool
	}{
		{"matched", aicosttest.UsageSummary{LogCount: 2, ConsumeUSD: big.NewRat(73, 500000), RefundUSD: big.NewRat(1, 500000)}, true},
		{"no evidence", aicosttest.UsageSummary{ConsumeUSD: new(big.Rat), RefundUSD: new(big.Rat)}, false},
		{"not exactly representable", aicosttest.UsageSummary{LogCount: 1, ConsumeUSD: big.NewRat(1, 3), RefundUSD: new(big.Rat)}, false},
		{"refund exceeds consume", aicosttest.UsageSummary{LogCount: 1, ConsumeUSD: new(big.Rat), RefundUSD: big.NewRat(1, 500000)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			consume, refund, ok := unconfirmedLedgerAmounts(tc.usage)
			if ok != tc.ok || ok && (consume != "0.000146000000" || refund != "0.000002000000") {
				t.Fatalf("consume=%s refund=%s ok=%v", consume, refund, ok)
			}
		})
	}
}
