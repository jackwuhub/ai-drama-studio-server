package models

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPlatformMediaScheduleMarkup(t *testing.T) {
	base := pricing.Rule{Unit: pricing.Second, PerSecond: "0.3", MediaPrices: &pricing.MediaPrices{
		DefaultRate: "0.2", Fields: []string{"resolution", "duration_seconds"},
		Rows: []pricing.MediaPriceRow{
			{Values: map[string]string{"resolution": "720p", "duration_seconds": "5"}, Rate: "0.1"},
			{Values: map[string]string{"resolution": "1080p", "duration_seconds": "10"}, Rate: "0.3"},
		},
	}}
	sale, ok := xiaoxiaoFollowRule(base, "10")
	if !ok || sale.PerSecond != "0.33" || sale.MediaPrices.Rows[0].Rate != "0.11" ||
		sale.MediaPrices.Rows[1].Rate != "0.33" || sale.MediaPrices.DefaultRate != "0.22" || base.MediaPrices.Rows[0].Rate != "0.1" {
		t.Fatalf("unexpected marked-up schedule: %+v", sale)
	}
	selected, err := pricing.SelectMediaRule(sale, []byte(`{"resolution":"720p","count":5}`))
	if err != nil || selected.PerSecond != "0.11" {
		t.Fatalf("unexpected selected rate: %+v, %v", selected, err)
	}
}

func TestXiaoxiaoFollowRule(t *testing.T) {
	for _, test := range []struct{ percent, want string }{
		{"0", "0"}, {"1.000000", "1"}, {"0.000001", "0.000001"}, {"10000.000000", "10000"},
	} {
		if got, valid := normalizeXiaoxiaoMarkup(test.percent); !valid || got != test.want {
			t.Errorf("normalize %q: got %q valid=%v", test.percent, got, valid)
		}
	}
	for _, input := range []string{"", "1e2", " 1", "1 ", "-1", "+1", "01", "1.0000001", "10000.01", "١", "1."} {
		if _, valid := normalizeXiaoxiaoMarkup(input); valid {
			t.Errorf("accepted invalid markup %q", input)
		}
	}
	base := pricing.Rule{Unit: pricing.Request, PerRequest: "0.004391"}
	if got, valid := xiaoxiaoFollowRule(base, "10"); !valid || got.PerRequest != "0.00483" || got.Unit != base.Unit {
		t.Fatalf("unexpected truncated rate: %+v (%v)", got, valid)
	}
	if equalXiaoxiaoRules(base, pricing.Rule{Unit: pricing.Second, PerSecond: base.PerRequest}) ||
		!equalXiaoxiaoRules(pricing.Rule{Unit: pricing.Request, PerRequest: "0.004390"}, pricing.Rule{Unit: pricing.Request, PerRequest: "0.00439"}) {
		t.Fatal("rule comparisons must preserve billing dimension and ignore decimal formatting")
	}
	text := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000", Per1000000CacheRead: "0"}
	if got, valid := xiaoxiaoFollowRule(text, "10"); !valid || got.Per1000000CacheWrite != "" || got.Per1000000CacheRead != "0" {
		t.Fatalf("missing and explicitly zero cache rates were not preserved: %+v (%v)", got, valid)
	}
	if got, valid := xiaoxiaoFollowRule(text, "10"); !valid || got.Per1000000CacheWrite != "" || got.Per1000000CacheRead != "0" {
		t.Fatalf("per-million cache rates were not preserved: %+v (%v)", got, valid)
	}
	text.Per1000000CacheWrite = "500"
	if got, valid := xiaoxiaoFollowRule(text, "5"); !valid || got != (pricing.Rule{
		Unit: pricing.Token, Per1000000UncachedInput: "1050", Per1000000Output: "2100", Per1000000CacheRead: "0", Per1000000CacheWrite: "525",
	}) {
		t.Fatalf("unexpected four-dimension token rule: %+v (%v)", got, valid)
	}
}

func TestXiaoxiaoComparableBasisMatchesSelectedProtocol(t *testing.T) {
	request := pricing.Rule{Unit: pricing.Request, PerRequest: "1"}
	image := XiaoxiaoPriceEvidence{Type: string(pricing.Request), BaseRule: &request,
		Protocol: "openai_images", Basis: XiaoxiaoBasisSingleOutputImage}
	legacy := image
	legacy.Protocol, legacy.Basis = "", ""
	video := XiaoxiaoPriceEvidence{Type: string(pricing.Request), BaseRule: &request,
		Protocol: "openai_videos", Basis: XiaoxiaoBasisPerRequest, Resolution: "1080p", MinSeconds: 4, MaxSeconds: 28}
	textRule := pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.104", Per1000000Output: "0.52"}
	text := XiaoxiaoPriceEvidence{Type: string(pricing.Token), BaseRule: &textRule,
		Protocol: "openai_chat", Basis: XiaoxiaoBasisTokenInputOutput}
	wrongTextBasis := text
	wrongTextBasis.Basis = XiaoxiaoBasisTokenUsage
	for _, tc := range []struct {
		model, capability, selected string
		evidence                    XiaoxiaoPriceEvidence
		want                        bool
	}{
		{"New Image Model", "image_generation", "openai_images", image, true},
		{"New Image Model", "image_edit", "openai_image_edit", image, false},
		{"New Image Model", "image_generation", "gemini_image", image, false},
		{"New Image Model", "image_generation", "", image, false},
		{"New Video Model", "video_generation", "openai_videos", video, false},
		{"gpt-image-2.6", "image_generation", "openai_images", legacy, true},
		{"New Image Model", "image_generation", "openai_images", legacy, false},
		{"new-chat", "text", "openai_chat", text, true},
		{"new-chat", "text", "openai_chat", wrongTextBasis, false},
	} {
		spec := []byte(`{"operator_request_protocol":"` + tc.selected + `"}`)
		if got := xiaoxiaoComparableBasis(tc.model, tc.capability, spec, tc.evidence); got != tc.want {
			t.Fatalf("%+v: got %v", tc, got)
		}
	}
}

func TestXiaoxiaoFollowRuleKeepsExactPerMillionRates(t *testing.T) {
	cost := pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.000001", Per1000000Output: "0.520000"}
	sale, valid := xiaoxiaoFollowRule(cost, "0.000001")
	if !valid || sale != (pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.00000100000001", Per1000000Output: "0.5200000052"}) {
		t.Fatalf("sale rule = %+v, valid %t", sale, valid)
	}
	if _, valid := xiaoxiaoFollowRule(pricing.Rule{Unit: pricing.Token, Per1000000Input: "99999999999999", Per1000000Output: "0.52"}, "1"); valid {
		t.Fatal("accepted rate beyond bounded precision")
	}
}
