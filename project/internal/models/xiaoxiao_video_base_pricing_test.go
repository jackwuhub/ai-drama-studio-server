package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoVideoBasePricingSchedules(t *testing.T) {
	for _, tc := range []struct {
		raw, description, resolution, rate, fee string
		unit                                    pricing.Unit
	}{
		{"¥6.8/次（1080P · 3–45s 同价）", "一口价 ¥6.8/次", "1080p", "6.8", "", pricing.Request},
		{"¥3.8/次（480P 全能参考 · 3–45s 同价）", "一口价 ¥3.8/次", "480p", "3.8", "", pricing.Request},
		{"¥0.022/秒", "固定原生 720P；按秒计费 ¥0.022/秒", "720p", "0.022", "", pricing.Second},
		{"¥0.022/秒 + ¥0.0033/次", "固定原生 720P；按秒 ¥0.022/秒 + ¥0.0033/次", "720p", "0.022", "0.0033", pricing.Second},
		{"¥0.022/秒 + ¥0.0011/次", "固定原生 720P；按秒 ¥0.022/秒 + ¥0.0011/次", "720p", "0.022", "0.0011", pricing.Second},
	} {
		row := map[string]json.RawMessage{}
		for k, v := range map[string]string{"category": "video", "endpoint": xiaoxiaoAsyncVideoEndpoint, "billing_mode": "tiered_expr", "pricing_cny": tc.raw, "description": tc.description} {
			row[k], _ = json.Marshal(v)
		}
		got := xiaoxiaoEvidenceRow("fixture", row).VideoBasePricing
		if got == nil || got.Base == nil || got.FixedResolution != tc.resolution || got.PerRequestFee != tc.fee ||
			got.Base.Unit != tc.unit || tc.unit == pricing.Request && got.Base.PerRequest != tc.rate || tc.unit == pricing.Second && got.Base.PerSecond != tc.rate {
			t.Errorf("%s: unexpected pricing %+v", tc.raw, got)
		}
	}
}

func TestXiaoxiaoVideoBasePricingRejectsConflictingFees(t *testing.T) {
	if got := xiaoxiaoVideoBasePricing(XiaoxiaoPriceEvidence{}, "¥0.022/秒 + ¥0.0033/次", "按秒 ¥0.022/秒 + ¥0.004/次"); got != nil {
		t.Fatalf("conflicting fees accepted: %+v", got)
	}
}
