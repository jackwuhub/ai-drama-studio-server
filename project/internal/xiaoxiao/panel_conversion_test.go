package xiaoxiao

import (
	"encoding/json"
	"testing"
)

func TestBillingStatusCNYQuotaFactor(t *testing.T) {
	valid := BillingStatus{QuotaDisplayType: "CNY", DisplayInCurrency: true, QuotaPerUnit: 500000,
		USDExchangeRate: json.Number("1.0"), CustomCurrencyExchangeRate: json.Number("1.000")}
	if factor, ok := valid.CNYQuotaFactor(); !ok || factor != 500000 {
		t.Fatalf("unexpected CNY factor: %d, %t", factor, ok)
	}
	for name, mutate := range map[string]func(*BillingStatus){
		"not currency":       func(s *BillingStatus) { s.DisplayInCurrency = false },
		"wrong currency":     func(s *BillingStatus) { s.QuotaDisplayType = "USD" },
		"zero quota":         func(s *BillingStatus) { s.QuotaPerUnit = 0 },
		"non-unity exchange": func(s *BillingStatus) { s.CustomCurrencyExchangeRate = "0.5" },
		"missing exchange":   func(s *BillingStatus) { s.USDExchangeRate = "" },
		"not a decimal":      func(s *BillingStatus) { s.USDExchangeRate = "1e1000000000" },
	} {
		t.Run(name, func(t *testing.T) {
			status := valid
			mutate(&status)
			if factor, ok := status.CNYQuotaFactor(); ok || factor != 0 {
				t.Fatalf("unsupported conversion admitted: %d, %t", factor, ok)
			}
		})
	}
}
