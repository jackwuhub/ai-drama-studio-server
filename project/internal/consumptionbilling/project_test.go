package consumptionbilling

import (
	"encoding/json"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/wallet"
)

func TestVideoTiersArePublicPointsOnly(t *testing.T) {
	e := wallet.BillingEvidence{
		Rule:   []byte(`{"unit":"second","per_second":"99"}`),
		Source: []byte(`{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","xiaoxiao_statement_markup_percent":"10","xiaoxiao_catalog_video_rates":{"480p":"0.20","1080p":"0.80","private-key":"9"},"model_id":"private-model"}`),
		Usage:  []byte(`{"seconds":4}`), ConfirmedTier: "480p",
	}
	d := Project(e, "video_generation")
	if d.Mode != "动态计费" || d.MatchedTier != "480p" || len(d.Tiers) != 2 ||
		!d.Tiers[0].Matched || d.Tiers[0].Rates[0].Points != "0.22" || len(d.Usage) != 2 {
		t.Fatalf("unexpected projection: %+v", d)
	}
	raw, _ := json.Marshal(d)
	for _, secret := range []string{"private", "markup", "xiaoxiao", "99"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("private or ceiling data in %s", raw)
		}
	}
}

func TestTokenTiersAndMissingEvidence(t *testing.T) {
	source := []byte(`{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","xiaoxiao_statement_markup_percent":"0","xiaoxiao_catalog_token_tiers":{"input_threshold":100,"base":{"input":"1","output":"2"},"long_context":{"input":"3","output":"4"}}}`)
	d := Project(wallet.BillingEvidence{Source: source, Observed: []byte(`{"input_tokens":101,"output_tokens":0}`)}, "text")
	if d.MatchedTier != "长上下文档" || len(d.Tiers) != 2 || !d.Tiers[1].Matched || len(d.Usage) != 2 {
		t.Fatalf("token tiers: %+v", d)
	}
	missing := Project(wallet.BillingEvidence{Source: source}, "text")
	if missing.MatchedTier != "" || len(missing.Usage) != 0 {
		t.Fatalf("invented usage: %+v", missing)
	}
	fixed := Project(wallet.BillingEvidence{Rule: []byte(`{"unit":"second","per_second":"0.123456"}`), Source: []byte(`{"provider":"other"}`)}, "video_generation")
	if len(fixed.Tiers) != 1 || fixed.Tiers[0].Rates[0].Points != "0.123456" {
		t.Fatalf("fixed rate: %+v", fixed)
	}
	ceiling := Project(wallet.BillingEvidence{Rule: []byte(`{"unit":"second","per_second":"99"}`), Source: source}, "video_generation")
	if len(ceiling.Tiers) != 0 {
		t.Fatalf("statement ceiling exposed: %+v", ceiling)
	}
}

func TestCompositeVideoRatesArePublicPointsOnly(t *testing.T) {
	source := []byte(`{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","xiaoxiao_statement_markup_percent":"10","xiaoxiao_catalog_video_tariffs":{"720p":{"unit":"second","base":"0.02","request_fee":"0.01"},"1080p":{"unit":"request","base":"2","reference_per_second":"0.1"}}}`)
	d := Project(wallet.BillingEvidence{Source: source, ConfirmedTier: "720p"}, "video_generation")
	if d.Mode != "组合计费" || d.MatchedTier != "720p" || len(d.Tiers) != 2 ||
		len(d.Tiers[0].Rates) != 2 || d.Tiers[0].Rates[0].Points != "0.022" ||
		d.Tiers[0].Rates[1].Points != "0.011" || d.Tiers[1].Rates[1].Points != "0.11" {
		t.Fatalf("unexpected projection: %+v", d)
	}
}

func TestAdditiveRatesUseFrozenParametersAndHideZeroBase(t *testing.T) {
	e := wallet.BillingEvidence{
		Rule:       []byte(`{"unit":"request","per_request":"0","additive_prices":{"dimensions":[{"field":"resolution","unit":"request","rates":{"480p":"0.91","720p":"1.274"}}]}}`),
		Source:     []byte(`{"provider":"xiaoxiao","billing_mode":"xiaoxiao_statement","platform_markup_percent":"30"}`),
		Parameters: []byte(`{"resolution":"720p","count":15}`),
	}
	d := Project(e, "video_generation")
	if d.Mode != "组合计费" || d.MatchedTier != "分辨率 720p" || len(d.Tiers) != 2 ||
		d.Tiers[0].Matched || !d.Tiers[1].Matched || d.Tiers[1].Rates[0].Points != "1.274" ||
		d.Tiers[1].Rates[0].Unit != "次" {
		t.Fatalf("unexpected additive rates: %+v", d)
	}
	e.Parameters = nil
	missing := Project(e, "video_generation")
	if missing.MatchedTier != "" || missing.Tiers[0].Matched || missing.Tiers[1].Matched {
		t.Fatalf("missing parameters matched: %+v", missing)
	}
}

func TestAdditiveNonzeroBaseAndMultipleDimensions(t *testing.T) {
	e := wallet.BillingEvidence{
		Rule:       []byte(`{"unit":"second","per_second":"0.1","additive_prices":{"dimensions":[{"field":"resolution","unit":"second","rates":{"720p":"0.2"}},{"field":"reference_image","unit":"second","rates":{"true":"0.03","false":"0"}},{"field":"reference_video_seconds","unit":"second","rate":"0.04"}]}}`),
		Parameters: []byte(`{"resolution":"720P","reference_image":true}`),
	}
	d := Project(e, "video_generation")
	if len(d.Tiers) != 5 || d.Tiers[0].Rates[0].Points != "0.1" ||
		d.MatchedTier != "分辨率 720p、参考图 有" || d.Tiers[4].Rates[0].Unit != "秒" {
		t.Fatalf("unexpected mixed rates: %+v", d)
	}
}
