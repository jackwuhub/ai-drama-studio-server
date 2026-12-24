package models

import "testing"

func TestXiaoxiaoPreferredComparablePrices(t *testing.T) {
	for _, tc := range []struct{ category, raw, prose, wantRaw, wantProse string }{
		{"video", "480p: ¥0.036/秒 | 1088p: ¥0.0925/秒", "1088p ¥0.0924/秒", "480p: ¥0.036/秒 | 1088p: ¥0.0924/秒", "1088p ¥0.0924/秒"},
		{"chat", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.105/M", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.104/M"},
		{"video", "一口价 ¥0.40/次", "固定价 ¥0.5/次", "一口价 ¥0.40/次", "固定价 ¥0.40/次"},
		{"image", "¥0.005/张", "¥0.005/张", "¥0.005/张", "¥0.005/张"},
		{"video", "720p: ¥0.2/秒", "720p ¥0.1/次", "720p: ¥0.2/秒", "720p ¥0.1/次"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			raw, prose := xiaoxiaoPreferredComparablePrices(tc.category, tc.raw, tc.prose)
			if raw != tc.wantRaw || prose != tc.wantProse {
				t.Fatalf("got %q, %q; want %q, %q", raw, prose, tc.wantRaw, tc.wantProse)
			}
		})
	}
}

func TestXiaoxiaoPreferredPricePreservesOriginalAndSeparatesTiers(t *testing.T) {
	got := xiaoxiaoEvidenceWithAdvertised("video", "tiered_expr",
		"480p: ¥0.036/秒 | 1088p: ¥0.0925/秒",
		"480p ¥0.036/秒 · 1088p ¥0.0924/秒")
	if got.RawPrice != "480p: ¥0.036/秒 | 1088p: ¥0.0925/秒" ||
		len(got.CatalogRates) != 2 || got.CatalogRates[1].Rate != "0.0924" {
		t.Fatalf("unexpected evidence: %+v", got)
	}
	raw, _ := xiaoxiaoPreferredComparablePrices("video",
		"480p: ¥0.2/秒 | 480P: ¥0.1/秒 | 720p: ¥0.3/秒", "")
	if raw != "480P: ¥0.1/秒 | 720p: ¥0.3/秒" {
		t.Fatalf("unexpected duplicate resolution prices: %s", raw)
	}
}

func TestXiaoxiaoPreferredPriceExecutionEvidence(t *testing.T) {
	const endpoint = `"/v1/images/generations"`
	const mode = `"per_request"`
	const params = `{"model":"example-image","prompt":"必填","n":"1","response_format":"url","size":"1024x1024"}`
	got := xiaoxiaoCatalogExecutionBasis("example-image", "image", []byte(endpoint), []byte(mode),
		[]byte(`"¥0.2/次"`), []byte(`"CNY"`), []byte(params), "一口价 ¥0.1/次")
	if got != xiaoxiaoExecutionImage+XiaoxiaoBasisPerRequest {
		t.Fatalf("expected comparable execution evidence, got %q", got)
	}
}

func TestXiaoxiaoMediaReservationAndTextConflict(t *testing.T) {
	for _, tc := range []struct{ category, raw, prose, wantRaw, wantProse string }{
		{"video", "480p: ¥0.0527/秒", "480p ¥0.05269/秒", "480p: ¥0.05269/秒", "480p ¥0.05269/秒"},
		{"video", "1088p: ¥0.0924/秒", "1088p ¥0.0925/秒", "1088p: ¥0.0924/秒", "1088p ¥0.0924/秒"},
		{"image", "¥0.004/张", "¥0.005/张", "¥0.005/张", "¥0.005/张"},
		{"chat", "输入¥0.105/M · 输出¥0.52/M", "输入 ¥0.104/M", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.104/M"},
	} {
		raw, prose := xiaoxiaoPreferredComparablePrices(tc.category, tc.raw, tc.prose)
		if raw != tc.wantRaw || prose != tc.wantProse {
			t.Errorf("%s: got %q, %q", tc.category, raw, prose)
		}
	}
}
