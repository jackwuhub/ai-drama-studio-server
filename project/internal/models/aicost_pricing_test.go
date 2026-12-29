package models

import (
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestAICostFixedUSDPricing(t *testing.T) {
	for _, tc := range []struct {
		name, spec string
		unit       pricing.Unit
		usage      pricing.Usage
		usd        string
		rule       pricing.Rule
	}{
		{
			name: "group override replaces base and ratio",
			// Synthetic catalog values exercise the observed 0.007 USD charge.
			spec: `{"model_name":"gpt-image-2","model_type":"image","quota_type":1,"model_price":0.01,"enable_groups":["g"],"group_model_prices":{"g":0.007},"group_ratios":{"g":0.5}}`,
			unit: pricing.Request, usage: pricing.Usage{Requests: 1}, usd: "7/1000",
			rule: pricing.Rule{Unit: pricing.Request, PerRequest: "0.007000"},
		},
		{
			name: "group override can be zero without a group ratio",
			spec: `{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":0}}`,
			unit: pricing.Request, usage: pricing.Usage{Requests: 1}, usd: "0",
			rule: pricing.Rule{Unit: pricing.Request, PerRequest: "0.000000"},
		},
		{
			name: "base times group ratio per second",
			spec: `{"model_name":"video","model_type":"video","quota_type":1,"video_billing_unit":"second","model_price":0.15,"enable_groups":["g"],"group_ratios":{"g":0.8}}`,
			unit: pricing.Second, usage: pricing.Usage{Seconds: 4}, usd: "12/25",
			rule: pricing.Rule{Unit: pricing.Second, PerSecond: "0.120000"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			price, err := DecodeAICostUSDPricing(json.RawMessage(tc.spec), "g", 0)
			if err != nil || price.Unit() != tc.unit {
				t.Fatalf("decode: unit=%q err=%v", price.Unit(), err)
			}
			usd, err := price.CalculateUSD(tc.usage)
			if err != nil || usd.RatString() != tc.usd {
				t.Fatalf("calculate: usd=%v err=%v", usd, err)
			}
			if _, err := price.CalculateUSD(pricing.Usage{Images: 1}); !errors.Is(err, pricing.ErrUsage) {
				t.Fatalf("image counts require image pricing: %v", err)
			}
			if rule, err := price.ToPricingRule(); err != nil || rule != tc.rule {
				t.Fatalf("convert: rule=%+v err=%v", rule, err)
			}
		})
	}
}

const aicostTextPricingSpec = `{"model_name":"text","model_type":"language","quota_type":0,"model_ratio":0.5,"completion_ratio":2,"enable_groups":["g"],"group_ratios":{"g":0.8}`

func TestAICostTextTokenUSDPricing(t *testing.T) {
	raw := json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0.25,"create_cache_ratio":1.25}`)
	price, err := DecodeAICostUSDPricing(raw, "g", 500000)
	if err != nil || price.Unit() != pricing.Token {
		t.Fatalf("decode text: unit=%q err=%v", price.Unit(), err)
	}
	usage := pricing.Usage{UncachedInput: 11, Output: 13, CacheRead: 17, CacheWrite: 19}
	usd, err := price.CalculateUSD(usage)
	if err != nil || usd.Cmp(big.NewRat(13, 250000)) != 0 {
		t.Fatalf("calculate text: usd=%v err=%v", usd, err)
	}
	usd.SetInt64(9)
	if again, err := price.CalculateUSD(usage); err != nil || again.Cmp(big.NewRat(13, 250000)) != 0 {
		t.Fatalf("recalculate after caller mutation: usd=%v err=%v", again, err)
	}
	rule, err := price.ToPricingRule()
	want := pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.000800", Per1000Output: "0.001600", Per1000CacheRead: "0.000200", Per1000CacheWrite: "0.001000"}
	if err != nil || rule != want.MillionTokenRates() {
		t.Fatalf("convert text: rule=%+v err=%v", rule, err)
	}
	if _, err := DecodeAICostUSDPricing(raw, "g", 0); !errors.Is(err, ErrAICostPricing) {
		t.Fatalf("accepted missing quota per USD: %v", err)
	}
	price, err = DecodeAICostUSDPricing(raw, "g", 3)
	if err != nil {
		t.Fatal(err)
	}
	if usd, err := price.CalculateUSD(pricing.Usage{UncachedInput: 1}); err != nil || usd.RatString() != "2/15" {
		t.Fatalf("nonterminating quote: usd=%v err=%v", usd, err)
	}
	if _, err := price.ToPricingRule(); !errors.Is(err, ErrAICostPoints) {
		t.Fatalf("rounded repeating point rate: %v", err)
	}
}

func TestAICostTokenCacheRequiresExplicitRates(t *testing.T) {
	price, err := DecodeAICostUSDPricing(json.RawMessage(aicostTextPricingSpec+`,"cache_ratio":0,"create_cache_ratio":null}`), "g", 500000)
	if err != nil {
		t.Fatal(err)
	}
	if usd, err := price.CalculateUSD(pricing.Usage{CacheRead: 7}); err != nil || usd.Sign() != 0 {
		t.Fatalf("explicit zero read rate: usd=%v err=%v", usd, err)
	}
	if _, err := price.CalculateUSD(pricing.Usage{CacheWrite: 1}); !errors.Is(err, pricing.ErrUsage) {
		t.Fatalf("accepted unpriced cache writes: %v", err)
	}
	if got, err := price.ToPricingRule(); err != nil || got.Per1000000CacheRead != "0" || got.Per1000000CacheWrite != "" {
		t.Fatalf("converted quote did not preserve zero and unquoted rates: %+v %v", got, err)
	}
}

func TestPartialAICostEstimateSkipsUnpricedUsage(t *testing.T) {
	raw := json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0.1` + `}`)
	if !json.Valid(raw) {
		t.Fatal("invalid test catalog fixture")
	}
	billing := AICostBilling{QuotaPerUSD: 500000, MarkupPercent: "0"}
	rule, group, err := billing.lowestPricingRule(raw, "1")
	if err != nil || group != "g" || rule.Per1000000CacheRead == "" || rule.Per1000000CacheWrite != "" || validateListingRule(rule) != nil {
		t.Fatalf("partial estimate was rejected or invented a cache price: %+v %s %v", rule, group, err)
	}
	known := pricing.Usage{UncachedInput: 1000, Output: 1000, CacheRead: 1000}
	want, err := pricing.Calculate(rule, known)
	if err != nil || want.Sign() <= 0 {
		t.Fatalf("known usage: %v %v", want, err)
	}
	known.CacheWrite = 1000
	if got, err := pricing.Calculate(rule, known); err != nil || got.Cmp(want) != 0 {
		t.Fatalf("unpriced cache write changed known charges: %v %v", got, err)
	}
}

func TestAICostRejectsUnsupportedPricing(t *testing.T) {
	for _, fragment := range []string{
		`,"billing_expr":"x"`,
		`,"billing_mode":"tiered"`,
		`,"audio_ratio":1`,
		`,"image_ratio":0`,
		`,"tiered_prices":[]`,
		`,"cache_write_ratio":1`,
		`,"cache_ratio":"0.5"`,
		`,"cache_ratio":-1`,
		`,"group_model_prices":{"g":0.01}`,
		`,"model_ratio":5`,
		`,"Model_Ratio":5`,
		`,"group_model_prices":{"g":1,"g":2}`,
	} {
		t.Run(fragment, func(t *testing.T) {
			if _, err := DecodeAICostUSDPricing(json.RawMessage(aicostTextPricingSpec+fragment+`}`), "g", 500000); !errors.Is(err, ErrAICostPricing) {
				t.Fatalf("accepted unsupported pricing: %v", err)
			}
		})
	}
	for _, raw := range []string{
		strings.Replace(aicostTextPricingSpec+`}`, `"enable_groups":["g"]`, `"enable_groups":["other"]`, 1),
		strings.Replace(aicostTextPricingSpec+`}`, `"group_ratios":{"g":0.8}`, `"group_ratios":{"other":0.8}`, 1),
		strings.Replace(aicostTextPricingSpec+`}`, `"group_ratios":{"g":0.8}`, `"group_ratios":{"g":0}`, 1),
		strings.Replace(aicostTextPricingSpec+`}`, `"model_type":"language"`, `"model_type":"image"`, 1),
	} {
		if _, err := DecodeAICostUSDPricing(json.RawMessage(raw), "g", 500000); !errors.Is(err, ErrAICostPricing) {
			t.Fatalf("accepted invalid spec %s: %v", raw, err)
		}
	}
}

func TestAICostChannelMarkups(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"fixed","model_type":"image","quota_type":1,"enable_groups":["g","other","unsupported"],"group_model_prices":{"g":0.0000008,"other":0.05}}`)
	for _, tc := range []struct {
		name   string
		markup map[string]string
		want   string
	}{
		{"exact uplift before decimal validation", map[string]string{"g": "25", "other": "0"}, "0.000001"},
		{"enabled unsupported channel included", map[string]string{"g": "25", "other": "0", "unsupported": "0"}, "0.000001"},
		{"missing selected", map[string]string{"other": "0"}, ""},
		{"only selected channel", map[string]string{"g": "25"}, "0.000001"},
		{"unknown channel", map[string]string{"g": "25", "other": "0", "unknown": "0"}, ""},
		{"negative channel markup", map[string]string{"g": "25", "other": "-1"}, ""},
		{"empty channel markup", map[string]string{"g": "25", "other": ""}, ""},
		{"exponent channel markup", map[string]string{"g": "25", "other": "1e1"}, ""},
		{"inexact result", map[string]string{"g": "20.5", "other": "0"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			billing := AICostBilling{Group: "g", EvidenceReference: "reviewed-test", ChannelMarkups: tc.markup}
			rule, err := billing.pricingRule(raw)
			if (tc.want == "" && err == nil) || (tc.want != "" && (err != nil || rule.PerRequest != tc.want)) {
				t.Fatalf("got rule %+v, err=%v, want %q", rule, err, tc.want)
			}
		})
	}
}

func TestAICostTokenChannelMarkup(t *testing.T) {
	raw := json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0.25,"create_cache_ratio":1.25}`)
	billing := AICostBilling{Group: "g", QuotaPerUSD: 250000, EvidenceReference: "reviewed-test", ChannelMarkups: map[string]string{"g": "12.5"}}
	rule, err := billing.pricingRule(raw)
	want := pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.001800", Per1000Output: "0.003600", Per1000CacheRead: "0.000450", Per1000CacheWrite: "0.002250"}
	if err != nil || rule != want.MillionTokenRates() {
		t.Fatalf("got rule %+v, err=%v, want %+v", rule, err, want)
	}
}

func TestAICostChannelPricePreview(t *testing.T) {
	data := aicostCatalogData{Models: []json.RawMessage{
		json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0}`),
		json.RawMessage(`{"model_name":"gpt-image-2","model_type":"image","quota_type":1,"enable_groups":["g","zero","default","警"],"group_model_prices":{"zero":0},"model_price":0.000000000000000000000000000000000001,"group_ratios":{"g":0.5}}`),
	}}
	groups := groupAICostModels("snapshot", data)
	text := groups.Text[0]
	if text.Capability != "text" || len(text.ChannelPrices) != 1 {
		t.Fatalf("unexpected text model: %+v", text)
	}
	channel := text.ChannelPrices[0]
	if channel.Group != "g" || channel.GroupRatio != "0.8" || channel.FixedOverride || len(channel.USDRates) != 3 ||
		channel.USDRates["per_1000_uncached_input"] != "0.0008" || channel.USDRates["per_1000_output"] != "0.0016" ||
		channel.USDRates["per_1000_cache_read"] != "0" {
		t.Fatalf("unexpected token preview: %+v", channel)
	}
	image := groups.Image[0]
	if image.Capability != "image_generation" || len(image.ChannelPrices) != 2 {
		t.Fatalf("unexpected image model: %+v", image)
	}
	base, override := image.ChannelPrices[0], image.ChannelPrices[1]
	if base.FixedOverride || base.GroupRatio != "0.5" || base.USDRates["per_request"] != "0.0000000000000000000000000000000000005" ||
		!override.FixedOverride || override.GroupRatio != "" || override.USDRates["per_request"] != "0" {
		t.Fatalf("unexpected image previews: %+v", image.ChannelPrices)
	}
}

func TestCatalogCheapestChannelUsesUnroundedRates(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"tiny","model_type":"image","quota_type":1,
		"model_price":0.000000000000000000000000000000000001,
		"enable_groups":["a","z"],"group_ratios":{
			"a":0.000000000000000000000000000000000009,
			"z":0.000000000000000000000000000000000008}}`)
	channels, lowest := aicostChannelPrices(raw, []string{"a", "z"}, aicostPreviewQuotaPerUSD)
	if len(channels) != 2 || lowest != "z" {
		t.Fatalf("display lost the cheapest channel: %q %+v", lowest, channels)
	}
	billing := AICostBilling{MarkupPercent: "12.5", QuotaPerUSD: aicostPreviewQuotaPerUSD}
	_, saved, err := billing.lowestPricingRule(raw, "1")
	if err != nil || saved != lowest {
		t.Fatalf("catalog channel %q and saved channel %q differ: %v", lowest, saved, err)
	}
}

func TestAICostLowestPricingRule(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		quota     uint64
		wantGroup string
		wantRule  pricing.Rule
	}{
		{
			name:      "fixed text uses group override before comparing USD prices",
			raw:       `{"model_name":"text","model_type":"language","quota_type":1,"model_price":0.02,"enable_groups":["base","override","missing"],"group_model_prices":{"override":0.007,"disabled":0},"group_ratios":{"base":0.5,"override":0.1}}`,
			wantGroup: "override",
			wantRule:  pricing.Rule{Unit: pricing.Request, PerRequest: "0.008750"},
		},
		{
			name:      "per second exact tie uses group name",
			raw:       `{"model_name":"video","model_type":"video","quota_type":1,"video_billing_unit":"second","model_price":0.15,"enable_groups":["z","a"],"group_model_prices":{"a":0.12},"group_ratios":{"z":0.8}}`,
			wantGroup: "a",
			wantRule:  pricing.Rule{Unit: pricing.Second, PerSecond: "0.150000"},
		},
		{
			name:      "zero fixed override is a valid minimum",
			raw:       `{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["base","free"],"group_model_prices":{"base":0.01,"free":0}}`,
			wantGroup: "free",
			wantRule:  pricing.Rule{Unit: pricing.Request, PerRequest: "0.000000"},
		},
		{
			name:  "token dimensions use the same cheapest group and multiplier",
			raw:   `{"model_name":"text","model_type":"language","quota_type":0,"model_ratio":0.5,"completion_ratio":2,"cache_ratio":0.25,"create_cache_ratio":1.25,"enable_groups":["expensive","cheap"],"group_ratios":{"expensive":1,"cheap":0.8}}`,
			quota: 500000, wantGroup: "cheap",
			wantRule: pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.001000", Per1000Output: "0.002000", Per1000CacheRead: "0.000250", Per1000CacheWrite: "0.001250"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			billing := AICostBilling{Group: "ignored", QuotaPerUSD: tc.quota}
			rule, group, err := billing.lowestPricingRule([]byte(tc.raw), "1.25")
			if err != nil || group != tc.wantGroup || rule != tc.wantRule.MillionTokenRates() {
				t.Fatalf("group=%q rule=%+v err=%v, want group=%q rule=%+v", group, rule, err, tc.wantGroup, tc.wantRule)
			}
		})
	}
}

func TestAICostLowestPricingRuleUsesGroupMarkups(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["cheap","other"],"group_model_prices":{"cheap":0.01,"other":0.02}}`)
	billing := AICostBilling{ChannelMarkups: map[string]string{"cheap": "200", "other": "0"}}
	rule, group, err := billing.lowestPricingRule(raw, "1.25")
	if err != nil || group != "other" || rule.PerRequest != "0.020000" {
		t.Fatalf("group=%q rule=%+v err=%v", group, rule, err)
	}
}

func TestAICostLowestPricingRuleRejectsUnrepresentableRates(t *testing.T) {
	fixed := json.RawMessage(`{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["cheap","expensive"],"group_model_prices":{"cheap":0.0000008,"expensive":1}}`)
	billing := AICostBilling{}
	for _, multiplier := range []string{"", "0", "-1", "1e0", "1"} {
		if _, _, err := billing.lowestPricingRule(fixed, multiplier); !errors.Is(err, ErrAICostPoints) {
			t.Fatalf("multiplier %q: want points error, got %v", multiplier, err)
		}
	}
	if rule, group, err := billing.lowestPricingRule(fixed, "1.25"); err != nil || group != "cheap" || rule.PerRequest != "0.000001" {
		t.Fatalf("exact product before validation: group=%q rule=%+v err=%v", group, rule, err)
	}

	billing = AICostBilling{QuotaPerUSD: 500000}
	incomplete := json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0}`)
	if got, _, err := billing.lowestPricingRule(incomplete, "1"); err != nil || got.Per1000000CacheRead != "0" || got.Per1000000CacheWrite != "" {
		t.Fatalf("missing and zero cache dimensions: %+v %v", got, err)
	}
}

func TestAICostTieredPricingIsLedgerOnly(t *testing.T) {
	raw := `{"model_name":"m","model_type":"language","quota_type":0,"enable_groups":["z","a"],"billing_mode":"tiered_expr","billing_expr":"len <= 100000 ? tier(\"standard\", p*0.1+c*0.5+cr*0.01+cc*0.125+cc1h*0.2) : tier(\"long_context\", p*0.5+c*2.5+cr*0.05+cc*0.625+cc1h*1)"}`
	billing := AICostBilling{QuotaPerUSD: 500000, MarkupPercent: "12.5"}
	rule, group, err := billing.lowestPricingRule([]byte(raw), "1")
	if err != nil || !rule.IsTiered() || group != "a" || validateListingRule(rule) != nil {
		t.Fatalf("rule=%+v group=%q err=%v", rule, group, err)
	}
	if err := validateListingRule(pricing.Rule{Unit: pricing.Tiered, PerRequest: "0"}); !errors.Is(err, pricing.ErrRule) {
		t.Fatalf("tiered marker accepted an injected rate: %v", err)
	}
	price, err := DecodeAICostUSDPricing(json.RawMessage(raw), "z", billing.QuotaPerUSD)
	if err != nil || price.Unit() != pricing.Tiered {
		t.Fatalf("price=%+v err=%v", price, err)
	}
	if amount, err := price.CalculateUSD(pricing.Usage{UncachedInput: 100}); !errors.Is(err, ErrAICostPricing) || amount != nil {
		t.Fatalf("local USD amount=%v err=%v", amount, err)
	}
	if _, err := price.ToPricingRule(); !errors.Is(err, ErrAICostPricing) {
		t.Fatalf("converted an unknown catalog amount: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(raw, `"tiered_expr"`, `"unknown_expr"`, 1),
		strings.Replace(raw, `"language"`, `"image"`, 1),
		strings.Replace(raw, `"quota_type":0`, `"quota_type":1`, 1),
		strings.Replace(raw, `["z","a"]`, `[]`, 1),
		raw[:strings.Index(raw, `,"billing_expr"`)] + `}`,
		raw[:strings.Index(raw, `,"billing_expr"`)] + `,"billing_expr":{}}`,
		raw[:strings.Index(raw, `,"billing_expr"`)] + `,"billing_expr":" "}`,
	} {
		if _, _, err := billing.lowestPricingRule([]byte(bad), "1"); !errors.Is(err, ErrAICostPricing) {
			t.Errorf("accepted malformed or unsupported tiered spec %q: %v", bad, err)
		}
	}
	for _, group := range []string{"", "not-enabled"} {
		if _, err := DecodeAICostUSDPricing(json.RawMessage(raw), group, billing.QuotaPerUSD); !errors.Is(err, ErrAICostPricing) {
			t.Errorf("accepted unavailable group %q: %v", group, err)
		}
	}
	if _, err := DecodeAICostUSDPricing(json.RawMessage(raw), "a", 0); !errors.Is(err, ErrAICostPricing) {
		t.Fatalf("accepted missing quota denominator: %v", err)
	}
}

func TestAICostPointPrecisionAndBounds(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"fixed","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":0.0000001}}`)
	price, err := DecodeAICostUSDPricing(raw, "g", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := price.ToPricingRule(); !errors.Is(err, ErrAICostPoints) {
		t.Fatalf("accepted unrepresentable points: %v", err)
	}
	rule, err := price.toPricingRule(big.NewRat(10, 1))
	if err != nil || rule.PerRequest != "0.000001" {
		t.Fatalf("exact minimum point amount: rule=%+v err=%v", rule, err)
	}
}
