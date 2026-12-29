package models

import (
	"encoding/json"
	"testing"
)

func TestXiaoxiaoCatalogTokenTiers(t *testing.T) {
	var row map[string]json.RawMessage
	err := json.Unmarshal([]byte(`{"category":"chat","endpoint":"/v1/chat/completions","currency":"CNY","billing_mode":"tiered_expr","pricing_cny":"输入¥0.169/M · 输出¥0.845/M · 缓存读¥0.00845/M | long_context: 输入¥0.338/M · 输出¥1.2675/M · 缓存读¥0.0169/M","description":"• 分档计费：≤272K 标准档（输入 ¥0.169/M · 输出 ¥0.845/M · 缓存读 ¥0.00845/M）；>272K 自动切换长上下文档。"}`), &row)
	if err != nil {
		t.Fatal(err)
	}
	e := xiaoxiaoEvidenceRow("example", row)
	if e.TokenTiers == nil || e.TokenTiers.InputThreshold != 272000 || e.TokenTiers.Long.Output != "1.2675" || e.TokenTiers.Base.CacheRead != "0.00845" {
		t.Fatalf("missing corroborated tiers: %+v, rates %+v", e.TokenTiers, e.CatalogRates)
	}
	if xiaoxiaoTokenTiers("≤272K 标准档；>300K 自动切换长上下文档", e) != nil {
		t.Fatal("accepted conflicting thresholds")
	}
	for i, rate := range e.CatalogRates {
		if rate.Tier == "long_context" && rate.Dimension == "cache_read" {
			e.CatalogRates = append(e.CatalogRates[:i], e.CatalogRates[i+1:]...)
			break
		}
	}
	if got := xiaoxiaoTokenTiers("≤272K 标准档；>272K 自动切换长上下文档", e); got == nil || got.Base.CacheRead != "0.00845" || got.Long.CacheRead != "" {
		t.Fatalf("optional cache rates must be independent per tier: %+v", got)
	}
}
