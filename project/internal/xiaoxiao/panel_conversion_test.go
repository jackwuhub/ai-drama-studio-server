package xiaoxiao

import "testing"

func TestBillingStatusCNYQuotaFactor(t *testing.T) {
	valid := BillingStatus{QuotaPerUnit: 500000}
	if factor, ok := valid.CNYQuotaFactor(); !ok || factor != 500000 {
		t.Fatalf("unexpected CNY factor: %d, %t", factor, ok)
	}
	for name, mutate := range map[string]func(*BillingStatus){
		"zero quota":     func(s *BillingStatus) { s.QuotaPerUnit = 0 },
		"negative quota": func(s *BillingStatus) { s.QuotaPerUnit = -1 },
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
