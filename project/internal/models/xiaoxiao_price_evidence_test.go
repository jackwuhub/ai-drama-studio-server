package models

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoPartialQuoteIsDisplayOnly(t *testing.T) {
	got, err := ParseXiaoxiaoPriceEvidence([]byte(`{"currency":"CNY","count":1,"data":[{"id":"only-input","category":"chat","endpoint":"/v1/chat/completions","currency":"CNY","billing_mode":"ratio","pricing_cny":"输入¥0.416/M"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	item := got["only-input"]
	if xiaoxiaoHasExecutablePrice(item) || item.BaseRule != nil || item.Reason != "token_rates_missing" ||
		item.AdvertisedBaseRule == nil || item.AdvertisedBaseRule.Per1000000Input != "0.416" || item.AdvertisedBaseRule.Per1000000Output != "" {
		t.Fatalf("unexpected partial quote: %+v", item)
	}
}

func TestXiaoxiaoQuotePreservesOnlyExplicitCacheRates(t *testing.T) {
	got, reason := xiaoxiaoTokenEvidence("输入¥1/M · 输出¥2/M · 缓存读¥0.1/M", "")
	want := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1", Per1000000Output: "2", Per1000000CacheRead: "0.1"}
	if reason != "" || got != want {
		t.Fatalf("quoted cache read lost or unquoted cache write added: %+v (%s)", got, reason)
	}
}

func TestXiaoxiaoAdvertisedTokenTiers(t *testing.T) {
	const raw = "输入¥0.169/M · 输出¥0.845/M · 缓存读¥0.00845/M | long_context: 输入¥0.338/M · 输出¥1.2675/M · 缓存读¥0.0169/M"
	const prose = "规格参数：256K 上下文窗口；缓存读低至 0.5 折。\n• 分档计费：≤272K 标准档（输入 ¥0.169/M · 输出 ¥0.8450/1M tokens · 缓存读 ¥0.00845/M）；>272K 自动切换长上下文档。"
	want := []XiaoxiaoAdvertisedRate{
		{Tier: "base", Dimension: "input", Unit: "per_1m_tokens", Rate: "0.169", Threshold: "≤272K"},
		{Tier: "base", Dimension: "output", Unit: "per_1m_tokens", Rate: "0.845", Threshold: "≤272K"},
		{Tier: "base", Dimension: "cache_read", Unit: "per_1m_tokens", Rate: "0.00845", Threshold: "≤272K"},
		{Tier: "long_context", Dimension: "input", Unit: "per_1m_tokens", Rate: "0.338", Threshold: ">272K"},
		{Tier: "long_context", Dimension: "output", Unit: "per_1m_tokens", Rate: "1.2675", Threshold: ">272K"},
		{Tier: "long_context", Dimension: "cache_read", Unit: "per_1m_tokens", Rate: "0.0169", Threshold: ">272K"},
	}
	got := xiaoxiaoEvidenceWithAdvertised("chat", "tiered_expr", raw, prose)
	if !slices.Equal(got.AdvertisedRates, want) || got.BaseRule != nil || got.Basis != XiaoxiaoBasisTokenUsage || got.TokenTiers == nil || xiaoxiaoHasExecutablePrice(got) || got.Reason != "" {
		t.Fatalf("tier evidence = %+v; want %+v without a billing basis", got, want)
	}
	body, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(body), `"advertised_rates":[{"tier":"base","dimension":"input","unit":"per_1m_tokens","rate":"0.169","threshold":"≤272K"}`) || strings.Contains(string(body), `"base_rule"`) {
		t.Fatalf("wire evidence = %s (%v)", body, err)
	}
	for i := range want {
		want[i].Threshold = ""
	}
	got = xiaoxiaoEvidenceWithAdvertised("chat", "tiered_expr", raw, "支持 272K 上下文和缓存写入（免费）")
	if !slices.Equal(got.AdvertisedRates, want) {
		t.Fatalf("guessed threshold or unquoted rate: %+v", got.AdvertisedRates)
	}
}

func TestXiaoxiaoAdvertisedComponentConflictsAndExactAmounts(t *testing.T) {
	got := xiaoxiaoEvidenceWithAdvertised("chat", "tiered_expr",
		"输入¥0.123456789012/M · 输出¥2/M · 缓存读¥0.3/M · 缓存读¥0.4/M | long_context: 输入¥3/M · 输出¥4/M",
		"标准档（输入 ¥0.1234567890120/1M · 输出 ¥0.2/M · 缓存读 ¥0.3/M）；长上下文档（输入 ¥3/1M · 输出 ¥4/千token · 缓存写 ¥0/M）")
	want := []XiaoxiaoAdvertisedRate{
		{Tier: "long_context", Dimension: "input", Unit: "per_1m_tokens", Rate: "3"},
		{Tier: "long_context", Dimension: "cache_write", Unit: "per_1m_tokens", Rate: "0"},
	}
	// A 13-fractional-digit source is outside the catalog price grammar;
	// it must not be rounded to corroborate the 12-digit quotation.
	if !slices.Equal(got.AdvertisedRates, want) || got.BaseRule != nil {
		t.Fatalf("contradictory evidence = %+v; want %+v", got.AdvertisedRates, want)
	}
	got = xiaoxiaoEvidenceWithAdvertised("chat", "ratio", "输入¥0.123456789012/M · 输出¥2/M", "输入 ¥0.123456789012/1M tokens")
	if len(got.AdvertisedRates) != 2 || got.AdvertisedRates[0].Rate != "0.123456789012" || got.BaseRule == nil || got.BaseRule.Per1000000Input != "0.123456789012" || got.Reason != "" {
		t.Fatalf("exact display precision unexpectedly normalized or executable: %+v", got)
	}
	got = xiaoxiaoEvidenceWithAdvertised("chat", "tiered_expr", "输入¥1/M | long_context: 输入¥2/M", "≤64K 标准档；≤80K 标准档；>64K 长上下文档")
	want = []XiaoxiaoAdvertisedRate{{Tier: "long_context", Dimension: "input", Unit: "per_1m_tokens", Rate: "2", Threshold: ">64K"}}
	if !slices.Equal(got.AdvertisedRates, want) {
		t.Fatalf("disputed tier threshold still represented: %+v", got.AdvertisedRates)
	}
}

func TestXiaoxiaoAdvertisedMediaScopesAndSurcharges(t *testing.T) {
	for _, tc := range []struct {
		name, category, raw, prose string
		want                       []XiaoxiaoAdvertisedRate
	}{
		{"reference fee is distinct", "video", "720p: ¥4.55/次 + 参考视频¥0.104/秒 | 480p: ¥2.34/次 + 参考视频 ¥0.052/秒", "计费说明：480P ¥2.34/条（参考视频 ¥0.052/秒） · 720P ¥4.55/条 + 参考视频 ¥0.105/秒。", []XiaoxiaoAdvertisedRate{
			{Tier: "480p", Dimension: "generation", Unit: "per_request", Rate: "2.34"},
			{Tier: "480p", Dimension: "reference_video", Unit: "per_second", Rate: "0.052", Qualifier: "reference_video_surcharge"},
			{Tier: "720p", Dimension: "generation", Unit: "per_request", Rate: "4.55"},
		}},
		{"composite is not two tariffs", "video", "720p ¥0.126/秒 · 1080p ¥0.21/秒", "参考视频秒数计入。720p ¥0.126/秒 · 1080p ¥0.21/秒", []XiaoxiaoAdvertisedRate{
			{Tier: "720p", Dimension: "generation", Unit: "per_second", Rate: "0.126", Qualifier: "includes_reference_video"},
			{Tier: "1080p", Dimension: "generation", Unit: "per_second", Rate: "0.21", Qualifier: "includes_reference_video"},
		}},
		{"stars and floors remain qualified", "video", "480p: ¥0.03/秒＊ | 720p: ¥0.2/秒", "480p ¥0.03/秒起；720p ¥0.2/秒", []XiaoxiaoAdvertisedRate{
			{Tier: "480p", Dimension: "generation", Unit: "per_second", Rate: "0.03", Qualifier: "starred,starting_at"},
			{Tier: "720p", Dimension: "generation", Unit: "per_second", Rate: "0.2"},
		}},
		{"explicit duration and time schedules", "video", "高峰时段（08:00–20:00）：¥0.2/秒 | 非高峰（20:00–08:00）：¥0.1/秒 | ≤5秒：¥2/次", "低峰（20:00–08:00） ¥0.100/秒。参数支持 4–30 秒。", []XiaoxiaoAdvertisedRate{
			{Tier: "off_peak", Dimension: "generation", Unit: "per_second", Rate: "0.1", Threshold: "20:00–08:00"},
			{Tier: "peak", Dimension: "generation", Unit: "per_second", Rate: "0.2", Threshold: "08:00–20:00"},
			{Tier: "≤5秒", Dimension: "generation", Unit: "per_request", Rate: "2", Threshold: "≤5秒"},
		}},
		{"image units are separate display claims", "image", "¥0.13/次", "一口价 ¥0.130/张", []XiaoxiaoAdvertisedRate{
			{Tier: "base", Dimension: "generation", Unit: "per_request", Rate: "0.13", Qualifier: "image_request_vs_output"},
			{Tier: "base", Dimension: "image_output", Unit: "per_image", Rate: "0.130", Qualifier: "image_request_vs_output"},
		}},
		{"disagreeing image amounts", "image", "¥0.13/次", "一口价 ¥0.14/张", nil},
		{"description-only rate cannot become a billing basis", "image", "", "全分辨率一口价 ¥0.1234/张", []XiaoxiaoAdvertisedRate{
			{Tier: "base", Dimension: "image_output", Unit: "per_image", Rate: "0.1234"},
		}},
		{"unscoped ranges and longer numeric labels not guessed", "video", "¥0.3–0.5/秒", "11080p ¥0.2/秒；¥0.3/秒–¥0.5/秒。", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := xiaoxiaoEvidenceWithAdvertised(tc.category, "tiered_expr", tc.raw, tc.prose)
			if !slices.Equal(got.AdvertisedRates, tc.want) || got.BaseRule != nil || xiaoxiaoHasExecutablePrice(got) {
				t.Fatalf("advertised media = %+v; want %+v, unexecutable", got, tc.want)
			}
		})
	}
}

func xiaoxiaoEvidenceWithAdvertised(category, mode, raw, prose string) XiaoxiaoPriceEvidence {
	endpoints := map[string]string{"chat": "/v1/chat/completions", "image": "/v1/images/generations", "video": "/v1/videos"}
	row := make(map[string]json.RawMessage)
	for key, value := range map[string]string{"category": category, "endpoint": endpoints[category], "billing_mode": mode, "pricing_cny": raw, "description": prose} {
		row[key], _ = json.Marshal(value)
	}
	return xiaoxiaoEvidenceRow("another-model", row)
}

// Representative price fields transcribed from the public 2026-12-23 capture.
const xiaoxiaoEvidenceFixture = `{"currency":"CNY","count":4,"data":[
	{"id":"glm-5.3-flash","category":"chat","endpoint":"/v1/chat/completions","currency":"CNY","billing_mode":"ratio","pricing_cny":"输入¥0.0884/M · 输出¥0.3094/M"},
	{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","currency":"CNY","billing_mode":"per_request","pricing_cny":"¥0.00439/次"},
	{"id":"h3-video","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","billing_mode":"tiered_expr","pricing_cny":"480p: ¥0.0185/秒 | 720p: ¥0.0432/秒 | 960p: ¥0.0925/秒 | 1080p: ¥0.1048/秒 | 768p: ¥0.0432/秒"},
	{"id":"Other model","category":"image","pricing_cny":"¥0.12/次"}]}`

const xiaoxiaoFlexFixture = `{"currency":"CNY","count":1,"data":[{"id":"h3-video-flex","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","billing_mode":"tiered_expr","pricing_cny":"480p: ¥0.0308/秒 | 720p: ¥0.0493/秒 | 960p: ¥0.0925/秒 | 1080p: ¥0.1048/秒 | 768p: ¥0.0555/秒","description":"清晰度 480p / 720p / 768p / 960p / 1080p；时长 4–30 整数秒。计费说明：480p ¥0.0308/秒起，最高 1080p ¥0.1048/秒，失败自动退额。"}]}`

func TestXiaoxiaoResolutionRatesAreReferenceOnly(t *testing.T) {
	rows, err := ParseXiaoxiaoPriceEvidence([]byte(xiaoxiaoFlexFixture))
	if err != nil {
		t.Fatal(err)
	}
	row := rows["h3-video-flex"]
	if xiaoxiaoHasExecutablePrice(row) || row.Type != string(pricing.Second) || row.Protocol != "openai_videos" ||
		row.Reason != "" || row.Basis != XiaoxiaoBasisVideoOutputSeconds || row.Resolution != "" || row.BaseRule != nil || row.MinSeconds != 0 || row.MaxSeconds != 0 {
		t.Fatalf("reference unexpectedly executable or unavailable: %+v", row)
	}
	encoded, err := json.Marshal(row)
	const expected = `"resolution_rates":[{"resolution":"480p","per_second":"0.0308"},{"resolution":"720p","per_second":"0.0493"},{"resolution":"768p","per_second":"0.0555"},{"resolution":"960p","per_second":"0.0925"},{"resolution":"1080p","per_second":"0.1048"}]`
	if err != nil || !strings.Contains(string(encoded), expected) || strings.Contains(string(encoded), `"base_rule"`) {
		t.Fatalf("encoded evidence = %s (%v)", encoded, err)
	}
}

func TestXiaoxiaoResolutionEvidenceDoesNotExposePartialOrDisputedRates(t *testing.T) {
	for _, tc := range []struct{ name, price, description, reason string }{
		{"duration range", "4s: ¥0.1/秒 | 8s: ¥0.2/秒", "", "unsupported_duration_tier"},
		{"duration conditional", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "时长分别计费", "unsupported_duration_tier"},
		{"duration blocks", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "每 5 秒一档", "unsupported_duration_tier"},
		{"malformed tail", "480p: ¥0.1/秒 |", "", "unsupported_duration_tier"},
		{"unit mix", "480p: ¥0.1/次 | 720p: ¥0.2/秒", "", "unsupported_duration_tier"},
		{"raw composite", "480p: ¥0.1/秒（生成时长+参考视频时长）", "", "mixed_video_pricing"},
		{"described composite", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "参考视频秒数同价计入", "mixed_video_pricing"},

		{"description unit conflict", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "720P ¥0.2/次", "description_price_conflict"},
		{"description extra price", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "1080p ¥0.2/秒", "description_price_conflict"},
		{"description longer numeric label", "1080p: ¥0.2/秒", "11080p ¥0.2/秒", "description_price_conflict"},
		{"description flat price", "480p: ¥0.1/秒 | 720p: ¥0.2/秒", "按次计费", "pricing_basis_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := make(map[string]json.RawMessage)
			for k, v := range map[string]string{"category": "video", "endpoint": "/v1/videos", "billing_mode": "tiered_expr", "pricing_cny": tc.price, "description": tc.description} {
				row[k], _ = json.Marshal(v)
			}
			got := xiaoxiaoEvidenceRow("another-model", row)
			if xiaoxiaoHasExecutablePrice(got) || got.Reason != tc.reason || len(got.ResolutionRates) != 0 || got.BaseRule != nil {
				t.Fatalf("got %+v, want hold %s without any rates", got, tc.reason)
			}
		})
	}
}

func TestXiaoxiaoResolutionRatesPreserveExactAdvertisedPrecision(t *testing.T) {
	got, reason, recognized := xiaoxiaoResolutionEvidence("4K ￥1.50/秒 · 1080P ¥0.0123456789/秒 · 2K ¥1/秒", "1080p ¥0.01234567890/秒")
	want := []XiaoxiaoResolutionRate{{"1080p", "0.0123456789"}, {"2k", "1"}, {"4k", "1.50"}}
	if !recognized || reason != "" || !slices.Equal(got, want) {
		t.Fatalf("resolution rates = %+v, %q, %t; want %+v", got, reason, recognized, want)
	}
}

func TestXiaoxiaoPriceEvidencePublicCatalog(t *testing.T) {
	for _, data := range []string{xiaoxiaoEvidenceFixture, `{"catalog_api":` + xiaoxiaoEvidenceFixture + `}`} {
		evidence, err := ParseXiaoxiaoPriceEvidence([]byte(data))
		if err != nil || len(evidence) != 4 {
			t.Fatalf("evidence=%+v err=%v", evidence, err)
		}
		if image := evidence["gpt-image-2.6"]; !xiaoxiaoHasExecutablePrice(image) || image.Type != "request" || image.Reason != "" ||
			image.RawPrice != "¥0.00439/次" || image.BaseRule == nil || *image.BaseRule != (pricing.Rule{Unit: pricing.Request, PerRequest: "0.00439"}) {
			t.Fatalf("image = %+v", image)
		}
		if video := evidence["h3-video"]; video.Type != "second" || video.Reason != "" ||
			video.Basis != XiaoxiaoBasisVideoOutputSeconds || len(video.ResolutionRates) != 5 ||
			video.ResolutionRates[0] != (XiaoxiaoResolutionRate{"480p", "0.0185"}) {
			t.Fatalf("video = %+v", video)
		}
		if text := evidence["glm-5.3-flash"]; !xiaoxiaoHasExecutablePrice(text) || text.Type != "token" || text.Basis != XiaoxiaoBasisTokenInputOutput ||
			text.RawPrice != "输入¥0.0884/M · 输出¥0.3094/M" || text.Reason != "" || text.BaseRule == nil ||
			*text.BaseRule != (pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.0884", Per1000000Output: "0.3094"}) {
			t.Fatalf("text = %+v", text)
		}
		if other := evidence["Other model"]; xiaoxiaoHasExecutablePrice(other) || other.Type != "request" || other.BaseRule != nil || other.RawPrice != "¥0.12/次" || other.Reason != "endpoint_changed" {
			t.Fatalf("other = %+v", other)
		}
	}
}

func TestXiaoxiaoPriceEvidenceExactTokenRates(t *testing.T) {
	data := strings.Replace(xiaoxiaoEvidenceFixture, "输入¥0.0884/M · 输出¥0.3094/M", "输入¥0.088/1M · 输出¥0.31/M · 缓存读¥0.001/M · 缓存写¥0/M", 1)
	evidence, err := ParseXiaoxiaoPriceEvidence([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	text := evidence["glm-5.3-flash"]
	want := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "0.088", Per1000000Output: "0.31", Per1000000CacheRead: "0.001", Per1000000CacheWrite: "0"}
	if !xiaoxiaoHasExecutablePrice(text) || text.BaseRule == nil || *text.BaseRule != want {
		t.Fatalf("text = %+v, want rule %+v", text, want)
	}
}

func TestXiaoxiaoPriceEvidencePreferredMediaAndTextRates(t *testing.T) {
	for _, tc := range []struct{ category, endpoint, mode, raw, description, want string }{
		{"image", "/v1/images/generations", "per_request", "¥0.13/次", "按次 ¥0.15/次", "0.15"},
		{"chat", "/v1/chat/completions", "ratio", "输入¥0.2/M · 输出¥0.5/M", "输入¥0.1/M · 输出¥0.4/M", "0.1"},
	} {
		row := map[string]json.RawMessage{}
		for k, v := range map[string]string{"category": tc.category, "endpoint": tc.endpoint, "billing_mode": tc.mode, "pricing_cny": tc.raw, "description": tc.description} {
			row[k], _ = json.Marshal(v)
		}
		got := xiaoxiaoEvidenceRow("arbitrary-new-model", row)
		if got.BaseRule == nil {
			t.Fatalf("missing rule: %+v", got)
		}
		value := got.BaseRule.PerRequest
		if tc.category == "chat" {
			value = got.BaseRule.Per1000000Input
		}
		if value != tc.want {
			t.Fatalf("%s: got %s want %s", tc.category, value, tc.want)
		}
	}
}

func TestXiaoxiaoCatalogPricingIsModelIndependent(t *testing.T) {
	for _, tc := range []struct{ category, endpoint, mode, price, description string }{
		{"chat", "/v1/chat/completions", "tiered_expr",
			"输入¥1/M · 输出¥2/M | long_context: 输入¥3/M · 输出¥4/M",
			"≤64K 标准档（输入 ¥1/M · 输出 ¥2/M）；>64K 长上下文档（输入 ¥3/M · 输出 ¥4/M）"},
		{"image", "/v1/images/generations", "per_request", "¥0.13/次", "按次 ¥0.15/次"},
		{"video", "/v1/videos", "tiered_expr", "480p: ¥0.1/秒 | 720p: ¥0.2/秒",
			"参考视频秒数同价计入。480p ¥0.1/秒 · 720p ¥0.2/秒"},
	} {
		row := map[string]json.RawMessage{}
		for key, value := range map[string]string{"category": tc.category, "endpoint": tc.endpoint,
			"billing_mode": tc.mode, "pricing_cny": tc.price, "description": tc.description} {
			row[key], _ = json.Marshal(value)
		}
		first := xiaoxiaoEvidenceRow("new-model-a", row)
		second := xiaoxiaoEvidenceRow("new-model-b", row)
		if len(first.CatalogRates) == 0 || !slices.Equal(first.CatalogRates, second.CatalogRates) ||
			!slices.Equal(first.ResolutionRates, second.ResolutionRates) {
			t.Fatalf("%s: inconsistent catalog pricing: %+v / %+v", tc.category, first, second)
		}
		body, err := json.Marshal(first)
		if err != nil || strings.Contains(string(body), `"state"`) {
			t.Fatalf("unexpected catalog status: %s (%v)", body, err)
		}
	}
}

func TestXiaoxiaoPriceEvidenceRejectsUnsupportedRows(t *testing.T) {
	for _, tc := range []struct{ name, field, original, replacement, id, reason string }{
		{"image unit", "pricing_cny", `"¥0.00439/次"`, `"¥0.00439/秒"`, "gpt-image-2.6", "unit_changed"},
		{"image mode", "billing_mode", `"per_request"`, `"ratio"`, "gpt-image-2.6", "billing_mode_changed"},
		{"image row currency", "currency", `"CNY","billing_mode":"per_request"`, `"USD","billing_mode":"per_request"`, "gpt-image-2.6", "currency_changed"},
		{"image condition", "pricing_cny", `"¥0.00439/次"`, `"¥0.00439/次（仅 4K）"`, "gpt-image-2.6", "malformed_price"},
		{"no price", "pricing_cny", `"¥0.00439/次"`, `null`, "gpt-image-2.6", "missing_price"},
		{"not a string", "pricing_cny", `"¥0.00439/次"`, `{"value":"0.00439","unit":"次"}`, "gpt-image-2.6", "malformed_price"},
		{"invisible formatting", "pricing_cny", `"¥0.00439/次"`, `"¥0.00439/次\u202e"`, "gpt-image-2.6", "malformed_price"},
		{"token unit", "pricing_cny", `"输入¥0.0884/M`, `"输入¥0.0884/K`, "glm-5.3-flash", "unit_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := strings.Replace(xiaoxiaoEvidenceFixture, `"`+tc.field+`":`+tc.original, `"`+tc.field+`":`+tc.replacement, 1)
			if data == xiaoxiaoEvidenceFixture {
				t.Fatal("test did not replace fixture data")
			}
			evidence, err := ParseXiaoxiaoPriceEvidence([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if row := evidence[tc.id]; xiaoxiaoHasExecutablePrice(row) || row.BaseRule != nil || row.Reason != tc.reason {
				t.Fatalf("got %+v, want no executable price / %s", row, tc.reason)
			}
		})
	}
}

func TestXiaoxiaoPriceEvidenceUsesExactBasisAcrossModelIDs(t *testing.T) {
	for _, tc := range []struct {
		name, category, endpoint, mode, price, description, protocol, basis, reason string
	}{
		{"fixed image with four outputs", "image", "/v1/images/generations", "per_request", "¥0.13/次", "每次生成固定返回 4 张候选图，按次一口价 ¥0.13/次（出 4 张）", "openai_images", XiaoxiaoBasisPerRequest, ""},
		{"image rate equivalence", "image", "/v1/images/generations", "per_request", "¥0.13/次", "¥0.13/张", "openai_images", XiaoxiaoBasisSingleOutputImage, ""},
		{"typed per image edit", "image", "/v1/images/edits", "per_image", "￥ 0.13/张", "¥0.13/次", "openai_image_edit", XiaoxiaoBasisSingleOutputImage, ""},
		{"per image with fixed batch", "image", "/v1/images/generations", "per_image", "¥0.13/张", "固定返回 4 张", "openai_images", "", "pricing_basis_changed"},
		{"ambiguous image range", "image", "/v1/images/generations", "per_request", "¥0.13/次", "¥0.13/次起", "openai_images", "", "pricing_basis_changed"},
		{"wrong endpoint category", "video", "/v1/images/generations", "per_request", "¥0.13/次", "", "", "", "endpoint_changed"},
		{"URL is not an endpoint declaration", "image", "https://any.example/v1/images/generations", "per_request", "¥0.13/次", "", "", "", "endpoint_changed"},
		{"token explicit zero dimensions", "chat", "/v1/chat/completions", "ratio", "输入¥1/M · 输出¥2/M · 缓存读¥0/M · 缓存写¥0/M", "输入 ¥1 / 1M tokens", "openai_chat", XiaoxiaoBasisTokenUsage, ""},
		{"token ordinary rates precise", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.1040 / 1M tokens，缓存读 1 折", "openai_chat", XiaoxiaoBasisTokenInputOutput, ""},
		{"token partial cache information", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M · 输出¥0.52/M · 缓存读¥0.01/M", "缓存读：¥0.01/M", "openai_chat", XiaoxiaoBasisTokenUsage, ""},
		{"token description cannot supply missing component", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M", "输出 ¥0.52/M", "openai_chat", "", "token_rates_missing"},
		{"token description conflicts with ordinary price", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.105/M", "openai_chat", XiaoxiaoBasisTokenInputOutput, ""},
		{"token description declares tiered price", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M · 输出¥0.52/M", "分档按 Token 计费，272K 以上自动切换", "openai_chat", "", "pricing_basis_changed"},
		{"token ranges not accepted", "chat", "/v1/chat/completions", "ratio", "输入¥0.104/M · 输出¥0.52/M", "输入 ¥0.104/M 起价", "openai_chat", "", "pricing_basis_changed"},
		{"token missing price", "chat", "/v1/chat/completions", "ratio", "", "", "openai_chat", "", "missing_price"},
		{"token disagreeing cache price", "chat", "/v1/chat/completions", "ratio", "输入¥1/M · 输出¥2/M · 缓存读¥0/M · 缓存写¥0/M", "缓存读：¥0.1 / 1M tokens", "openai_chat", XiaoxiaoBasisTokenUsage, ""},
		{"token description tier", "chat", "/v1/chat/completions", "ratio", "输入¥1/M · 输出¥2/M · 缓存读¥0/M · 缓存写¥0/M", "long_context 分档", "openai_chat", "", "pricing_basis_changed"},
		{"token expression without threshold", "chat", "/v1/chat/completions", "tiered_expr", "输入¥1/M · 输出¥2/M · 缓存读¥0/M · 缓存写¥0/M", "", "openai_chat", "", "token_rates_missing"},
		{"invalid invisible description text", "chat", "/v1/chat/completions", "ratio", "输入¥1/M · 输出¥2/M · 缓存读¥0/M · 缓存写¥0/M", "缓存读：¥\u202e0.1 / 1M tokens", "openai_chat", "", "malformed_description"},
		{"unambiguous flat video", "video", "/v1/videos", "tiered_expr", "¥0.40/次", "一口价 ¥0.4/条，不乘时长", "openai_videos", XiaoxiaoBasisPerRequest, ""},
		{"video has no fixed basis", "video", "/v1/videos", "tiered_expr", "¥0.40/次", "", "openai_videos", "", "fixed_video_basis_missing"},
		{"video conflicting rate", "video", "/v1/videos", "tiered_expr", "一口价 ¥0.40/次", "固定价 ¥0.5/次", "openai_videos", XiaoxiaoBasisPerRequest, ""},
		{"video fixed with additional material charge", "video", "/v1/videos", "per_request", "¥0.40/次", "参考视频秒数同价计入", "openai_videos", "", "pricing_basis_changed"},
		{"mixed video", "video", "/v1/videos", "tiered_expr", "480p: ¥2.34/次 + 参考视频¥0.052/秒", "参考视频另行计费", "openai_videos", "", "mixed_video_pricing"},
		{"single video tier", "video", "/v1/videos", "tiered_expr", "480p: ¥0.0527/秒", "480p: ¥0.05269/秒", "openai_videos", XiaoxiaoBasisVideoOutputSeconds, ""},
		{"per-second resolution video", "video", "/v1/videos", "tiered_expr", "720p: ¥0.15/秒", "按输出秒数计费", "openai_videos", XiaoxiaoBasisVideoOutputSeconds, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := make(map[string]json.RawMessage)
			for k, v := range map[string]string{"category": tc.category, "endpoint": tc.endpoint, "billing_mode": tc.mode, "pricing_cny": tc.price, "description": tc.description} {
				row[k], _ = json.Marshal(v)
			}
			got := xiaoxiaoEvidenceRow("another-model", row)
			if got.Protocol != tc.protocol || got.Basis != tc.basis || got.Reason != tc.reason || (got.BaseRule != nil) != (tc.basis != "" && len(got.ResolutionRates) == 0) {
				t.Fatalf("got %+v (%+v), want protocol %q basis %q reason %q", got, got.BaseRule, tc.protocol, tc.basis, tc.reason)
			}
		})
	}
}

func TestXiaoxiaoSameBasisVideoPriceIsEvidenceOnly(t *testing.T) {
	const intro = "HappyWan 按秒版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。"
	const prices = "480p ¥0.091/秒 · 720p ¥0.156/秒 · 1080p ¥0.325/秒"
	const description = intro + "\n• 规格参数：480P / 720P / 1080P；时长 4–45 秒。\n• 计费说明：" + prices + "（不传参考视频不收费），失败自动退额。"
	row := func(raw, prose string) XiaoxiaoPriceEvidence {
		fields := map[string]json.RawMessage{}
		for key, value := range map[string]string{"endpoint": "/v1/videos", "category": "video", "billing_mode": "tiered_expr", "pricing_cny": raw, "description": prose} {
			fields[key], _ = json.Marshal(value)
		}
		return xiaoxiaoEvidenceRow("happywan-seconds", fields)
	}
	want := []XiaoxiaoResolutionRate{{"480p", "0.091"}, {"720p", "0.156"}, {"1080p", "0.325"}}
	if got := row(prices, description); xiaoxiaoHasExecutablePrice(got) || got.Basis != XiaoxiaoBasisVideoOutputAndReferenceSeconds ||
		!slices.Equal(got.ResolutionRates, want) || got.BaseRule != nil || got.VideoContract != nil || got.ExecutionProtocol != "" ||
		got.ReferenceVideoPricing == nil || got.ReferenceVideoPricing.Mode != "same_as_output" ||
		got.ReferenceVideoPricing.UnknownDurationFallback != "base_only" || got.ReferenceVideoPricing.PerSecondByResolution["720p"] != "0.156" {
		t.Fatalf("expected exact, non-executable catalog evidence; got %+v", got)
	}
	for _, tc := range []struct{ name, raw, prose string }{
		{"contradictory unit", prices, strings.Replace(description, "¥0.325/秒", "¥0.325/次", 1)},
		{"prose surcharge", prices, strings.Replace(description, "4–45 秒。", "4–45 秒，参考视频额外计费。", 1)},
		{"surcharge", prices + " + 参考视频 ¥0.052/秒", description},
		{"reference basis absent", prices, strings.Replace(description, "，参考视频秒数同价计入", "", 1)},
		{"duration tier", prices, strings.Replace(description, "时长 4–45 秒", "时长分档", 1)},
		{"prose floor", prices, strings.Replace(description, "¥0.325/秒", "¥0.325/秒起", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := row(tc.raw, tc.prose); got.Basis == XiaoxiaoBasisVideoOutputAndReferenceSeconds || got.BaseRule != nil || xiaoxiaoHasExecutablePrice(got) {
				t.Fatalf("unproven basis classified: %+v", got)
			}
		})
	}
	const pixDescription = "PixVerse V7 全模态超长视频版（POST /v1/videos · 按秒分档计费，参考视频同价，未传不加收）。\n• 计费说明：480p ¥0.117/秒 · 720p ¥0.169/秒 · 1080p ¥0.286/秒 · 2k ¥0.494/秒（参考视频同价，未传不加收），异常自动全额退额。"
	const pixPrices = "2k: ¥0.494/秒（生成时长+参考视频时长） | 1080p: ¥0.286/秒（生成时长+参考视频时长） | 720p: ¥0.169/秒（生成时长+参考视频时长） | 480p: ¥0.117/秒（生成时长+参考视频时长）"
	if rates := xiaoxiaoSameBasisVideoRates(xiaoxiaoAsyncVideoEndpoint, pixPrices, pixDescription); len(rates) != 4 || rates[3] != (XiaoxiaoResolutionRate{"2k", "0.494"}) {
		t.Fatalf("expected all PixVerse rates; got %v", rates)
	}
	if rates := xiaoxiaoSameBasisVideoRates(xiaoxiaoAsyncVideoEndpoint, strings.Replace(pixPrices, "（生成时长+参考视频时长）", "", 1), pixDescription); len(rates) != 0 {
		t.Fatalf("tier without explicit basis considered same-basis: %v", rates)
	}
	const seedancePrices = "720p ¥0.266/秒 · 1080p ¥0.658/秒"
	const seedanceDescription = "Seedance 2.6 标准按秒版（POST /v1/videos · 按秒计费，参考视频秒数计入）。\n• 计费说明：" + seedancePrices + "，失败自动退额。"
	if rates := xiaoxiaoSameBasisVideoRates("/v1/videos", seedancePrices, seedanceDescription); !slices.Equal(rates, []XiaoxiaoResolutionRate{{"720p", "0.266"}, {"1080p", "0.658"}}) {
		t.Fatalf("Seedance same-basis rates = %v", rates)
	}
}

func TestXiaoxiaoReferenceVideoSurchargeFallback(t *testing.T) {
	fields := map[string]json.RawMessage{}
	for key, value := range map[string]string{
		"endpoint": "/v1/videos", "category": "video", "billing_mode": "tiered_expr",
		"pricing_cny": "480p: ¥2.34/次 + 参考视频¥0.052/秒 | 720p: ¥4.55/次 + 参考视频¥0.104/秒",
		"description": "按条计费。480p ¥2.34/条（参考视频 ¥0.052/秒） · 720p ¥4.55/条 + 参考视频 ¥0.104/秒（不传参考视频不加收）",
	} {
		fields[key], _ = json.Marshal(value)
	}
	got := xiaoxiaoEvidenceRow("happywan-pro", fields)
	ref := got.ReferenceVideoPricing
	if ref == nil || ref.Mode != "additional_per_second" || ref.UnknownDurationFallback != "base_only" ||
		ref.PerSecondByResolution["480p"] != "0.052" || ref.PerSecondByResolution["720p"] != "0.104" {
		t.Fatalf("unexpected reference pricing evidence: %+v", got)
	}
}

func TestXiaoxiaoNewVideoModelKeepsExplicitResolutionQuotes(t *testing.T) {
	fields := map[string]json.RawMessage{}
	for key, value := range map[string]string{
		"endpoint": "/v1/videos", "category": "video", "billing_mode": "tiered_expr",
		"pricing_cny": "720p ¥0.156/秒 · 1080p ¥0.325/秒",
		"description": "新视频版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。\n• 计费说明：720p ¥0.156/秒 · 1080p ¥0.325/秒，失败自动退额。",
	} {
		fields[key], _ = json.Marshal(value)
	}
	got := xiaoxiaoEvidenceRow("new-video-model", fields)
	want := []XiaoxiaoResolutionRate{{"720p", "0.156"}, {"1080p", "0.325"}}
	if got.Basis != XiaoxiaoBasisVideoOutputAndReferenceSeconds || !slices.Equal(got.ResolutionRates, want) || got.BaseRule != nil {
		t.Fatalf("unexpected catalog evidence: %+v", got)
	}
}

func TestXiaoxiaoPriceEvidenceArchivedCatalog(t *testing.T) {
	raw, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("optional local catalog archive not present")
	}
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	advertisedModels, advertisedRates := make(map[string]int), make(map[string]int)
	for id, row := range rows {
		key := row.Protocol + "/" + row.Basis
		if row.Reason != "" {
			key = row.Protocol + "/held/" + row.Reason
		}
		counts[key]++
		if len(row.AdvertisedRates) > 0 {
			advertisedModels[row.Protocol]++
			advertisedRates[row.Protocol] += len(row.AdvertisedRates)
		}
		if row.Reason == "description_price_conflict" && id != "H3满血版" && id != "sd2.0满血稳定版" {
			t.Errorf("unexpected explicit conflict for %s", id)
		}
	}
	if len(rows) != 88 || !maps.Equal(advertisedModels, map[string]int{"openai_chat": 43, "openai_images": 20, "openai_videos": 25}) {
		t.Fatalf("catalog coverage = %d, %v", len(rows), advertisedModels)
	}
	t.Logf("catalog pricing breakdown: %v; rates=%v", counts, advertisedRates)
	if sol := rows["gpt-6.2-sol"]; sol.BaseRule != nil || len(sol.AdvertisedRates) != 6 ||
		sol.AdvertisedRates[2] != (XiaoxiaoAdvertisedRate{Tier: "base", Dimension: "cache_read", Unit: "per_1m_tokens", Rate: "0.00845", Threshold: "≤272K"}) ||
		sol.AdvertisedRates[5] != (XiaoxiaoAdvertisedRate{Tier: "long_context", Dimension: "cache_read", Unit: "per_1m_tokens", Rate: "0.0169", Threshold: ">272K"}) {
		t.Fatalf("archived GPT-6.2-sol rates = %+v", sol)
	}
	for id, wantTiers := range map[string][]string{"H3满血版": {"480p", "608p", "768p", "1088p"}, "sd2.0满血稳定版": {"480p", "720p"}} {
		row := rows[id]
		var got []string
		for _, advertised := range row.AdvertisedRates {
			got = append(got, advertised.Tier)
		}
		if row.BaseRule != nil || !slices.Equal(got, wantTiers) {
			t.Errorf("%s disputed tiers = %+v, want only %v without billing", id, row, wantTiers)
		}
	}
	if happywan := rows["happywan-pro"]; happywan.BaseRule != nil || len(happywan.AdvertisedRates) != 6 ||
		happywan.AdvertisedRates[1] != (XiaoxiaoAdvertisedRate{Tier: "480p", Dimension: "reference_video", Unit: "per_second", Rate: "0.052", Qualifier: "reference_video_surcharge"}) {
		t.Fatalf("archived HappyWan reference surcharge = %+v", happywan)
	}
	if pixverse := rows["pixverse-v7"]; pixverse.BaseRule != nil || len(pixverse.AdvertisedRates) != 4 || pixverse.AdvertisedRates[3].Qualifier != "includes_reference_video" {
		t.Fatalf("archived PixVerse composite references = %+v", pixverse)
	}
	for id, count := range map[string]int{
		"happywan-seconds": 3, "pixverse-v7": 4, "seedance-2.0": 3, "seedance-2.0-fast": 2, "seedance-2.0-mini": 2,
		"seedance-2.5": 3, "seedance-2.5-std": 3, "seedance-2.5-flash": 2, "seedance-2.6": 3, "seedance-2.6-std": 2, "seedance-2.6-flash": 2,
	} {
		row := rows[id]
		promptOnly := row.VideoContract != nil && row.VideoContract.PromptOnly
		if row.Basis != XiaoxiaoBasisVideoOutputAndReferenceSeconds || len(row.ResolutionRates) != count || row.BaseRule != nil || xiaoxiaoHasExecutablePrice(row) != promptOnly {
			t.Errorf("%s did not retain same-basis evidence: %+v", id, row)
		}
	}
	if row := rows["magi-2"]; row.Resolution != "1080p" || row.MinSeconds != 4 || row.MaxSeconds != 28 || row.BaseRule == nil || row.BaseRule.PerRequest != "4" || row.VideoContract == nil {
		t.Fatalf("MAGI applicability = %+v / %+v", row, row.BaseRule)
	}
	if row := rows["h3-video-flex"]; row.BaseRule != nil || len(row.ResolutionRates) != 5 || row.ResolutionRates[2] != (XiaoxiaoResolutionRate{"768p", "0.0555"}) {
		t.Fatalf("archived H3 Flex references = %+v", row)
	}
}

func TestXiaoxiaoPriceEvidenceRejectsInvalidEnvelope(t *testing.T) {
	for _, data := range []string{
		``, `{}`, `null`, `null null`,
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":5`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"partial":true`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"complete":false`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"next_cursor":"more"`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"pagination":{}`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"total":5`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"count":4`, `"count":4,"count":4`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"pricing_cny":"¥0.00439/次"`, `"pricing_cny":null,"pricing_cny":"¥0.00439/次"`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"Other model"`, `"h3-video"`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"Other model"`, `"bad\u0000name"`, 1),
		strings.Replace(xiaoxiaoEvidenceFixture, `"currency":"CNY"`, `"currency":"USD"`, 1),
	} {
		if evidence, err := ParseXiaoxiaoPriceEvidence([]byte(data)); err == nil || evidence != nil {
			t.Fatal("accepted invalid or incomplete envelope")
		}
	}
}

func TestXiaoxiaoPriceEvidenceSanitizesUntrustedPrice(t *testing.T) {
	unsafe := "  \r\n<¥0.12/次>\x00\u202e " + strings.Repeat("元", 200)
	encoded, err := json.Marshal(unsafe)
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Replace(xiaoxiaoEvidenceFixture, `"¥0.12/次"`, string(encoded), 1)
	evidence, err := ParseXiaoxiaoPriceEvidence([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	got := evidence["Other model"].RawPrice
	if len(got) > xiaoxiaoRawPriceLimit || !utf8.ValidString(got) || !strings.HasPrefix(got, "¥0.12/次 元") || strings.ContainsAny(got, "<>&\r\n\x00\u202e") {
		t.Fatalf("unsafe raw price %q", got)
	}
}

func TestXiaoxiaoTokenEvidenceKeepsPerMillionPrecision(t *testing.T) {
	rule, reason := xiaoxiaoTokenEvidence("输入¥0.0884/M · 输出¥0.3094/M · 缓存读¥0.0000001/M · 缓存写¥0/M", "")
	if reason != "" || rule.Per1000000CacheRead != "0.0000001" || rule.Per1000000CacheWrite != "0" {
		t.Fatalf("rule=%+v reason=%s", rule, reason)
	}
}
