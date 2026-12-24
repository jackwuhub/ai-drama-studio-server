package models

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestCatalogRateEstimateFromLegacyResolutionQuote(t *testing.T) {
	evidence := XiaoxiaoPriceEvidence{RawPrice: "480p ¥0.091/秒 · 720p ¥0.156/秒 · 1080p ¥0.325/秒", Reason: "mixed_video_pricing"}
	rates := XiaoxiaoCatalogRateEstimates(evidence, "10")
	if len(rates) != 3 || rates[0].Tier != "480p" || rates[0].Points != "0.1001" {
		t.Fatalf("legacy quote estimates = %+v", rates)
	}
	evidence.Reason = ""
	if rates := XiaoxiaoCatalogRateEstimates(evidence, "10"); len(rates) != 3 {
		t.Fatalf("raw-only legacy quote estimates = %+v", rates)
	}
	evidence.Reason = "description_price_conflict"
	evidence.Basis = XiaoxiaoBasisVideoOutputAndReferenceSeconds
	if rates := XiaoxiaoCatalogRateEstimates(evidence, "10"); len(rates) != 0 {
		t.Fatalf("conflicting quote was displayed: %+v", rates)
	}
}

func TestOperatorPolicyShowsHistoricalResolutionQuoteWithoutEnablingPricing(t *testing.T) {
	item := XiaoxiaoPriceEvidence{RawPrice: "480p ¥0.091/秒 · 720p ¥0.156/秒 · 1080p ¥0.325/秒", Reason: "mixed_video_pricing"}
	observed := xiaoxiaoPriceObservation{id: "snapshot", scopeOutcome: "failed", evidence: map[string]XiaoxiaoPriceEvidence{"happywan-seconds": item}}
	view := xiaoxiaoPolicyView(xiaoxiaoPriceTarget{modelID: "happywan-seconds", capability: "video_generation"},
		xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFollow, markup: "10"}, observed)
	if view.EvidenceReason != "catalog_not_current" || view.CostReference != nil || len(view.ResolutionRates) != 3 ||
		len(view.CatalogRateEstimates) != 3 || view.CatalogRateEstimates[0].Points != "0.1001" {
		t.Fatalf("historical policy = %+v", view)
	}
}

func TestXiaoxiaoCatalogTierEstimatesFromArchivedRows(t *testing.T) {
	raw, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("local catalog archive not present")
	}
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 88 {
		t.Fatalf("unexpected archive size: %d", len(rows))
	}
	for model, want := range map[string][]XiaoxiaoCatalogRateEstimate{
		"gpt-6.2-sol": {
			{Tier: "base", Dimension: "input", Unit: "per_1m_tokens", Threshold: "≤272K", Points: "0.190125"},
			{Tier: "base", Dimension: "output", Unit: "per_1m_tokens", Threshold: "≤272K", Points: "0.950625"},
			{Tier: "base", Dimension: "cache_read", Unit: "per_1m_tokens", Threshold: "≤272K", Points: "0.00950625"},
			{Tier: "long_context", Dimension: "input", Unit: "per_1m_tokens", Threshold: ">272K", Points: "0.38025"},
			{Tier: "long_context", Dimension: "output", Unit: "per_1m_tokens", Threshold: ">272K", Points: "1.4259375"},
			{Tier: "long_context", Dimension: "cache_read", Unit: "per_1m_tokens", Threshold: ">272K", Points: "0.0190125"},
		},
		"H3满血版": {
			{Tier: "480p", Dimension: "generation", Unit: "per_second", Points: "0.0405"},
			{Tier: "608p", Dimension: "generation", Unit: "per_second", Points: "0.051975"},
			{Tier: "768p", Dimension: "generation", Unit: "per_second", Points: "0.0693"},
			{Tier: "1088p", Dimension: "generation", Unit: "per_second", Points: "0.1040625"},
		},
		"sd2.0满血稳定版": {
			{Tier: "480p", Dimension: "generation", Unit: "per_second", Points: "0.0592875"},
			{Tier: "720p", Dimension: "generation", Unit: "per_second", Points: "0.1175625"},
		},
		"magi-2": {
			{Tier: "1080p", Dimension: "generation", Unit: "per_request", Threshold: "4–28s", Points: "4.5"},
		},
		"happywan-pro": {
			{Tier: "480p", Dimension: "generation", Unit: "per_request", Points: "2.6325"},
			{Tier: "480p", Dimension: "reference_video", Unit: "per_second", Qualifier: "reference_video_surcharge", Points: "0.0585"},
			{Tier: "720p", Dimension: "generation", Unit: "per_request", Points: "5.11875"},
			{Tier: "720p", Dimension: "reference_video", Unit: "per_second", Qualifier: "reference_video_surcharge", Points: "0.117"},
			{Tier: "1080p", Dimension: "generation", Unit: "per_request", Points: "9.6525"},
			{Tier: "1080p", Dimension: "reference_video", Unit: "per_second", Qualifier: "reference_video_surcharge", Points: "0.219375"},
		},
		"pixverse-v7": {
			{Tier: "480p", Dimension: "generation", Unit: "per_second", Qualifier: "includes_reference_video", Points: "0.131625"},
			{Tier: "720p", Dimension: "generation", Unit: "per_second", Qualifier: "includes_reference_video", Points: "0.190125"},
			{Tier: "1080p", Dimension: "generation", Unit: "per_second", Qualifier: "includes_reference_video", Points: "0.32175"},
			{Tier: "2k", Dimension: "generation", Unit: "per_second", Qualifier: "includes_reference_video", Points: "0.55575"},
		},
	} {
		t.Run(model, func(t *testing.T) {
			// Round-trip through the persisted price observation JSON shape.
			encoded, err := json.Marshal(rows[model])
			if err != nil {
				t.Fatal(err)
			}
			var row XiaoxiaoPriceEvidence
			if err := json.Unmarshal(encoded, &row); err != nil {
				t.Fatal(err)
			}
			if got := XiaoxiaoCatalogRateEstimates(row, "12.5"); !slices.Equal(got, want) {
				t.Fatalf("got %+v; want %+v", got, want)
			}
		})
	}
	for id, row := range rows {
		if len(row.CatalogRates) == 0 {
			t.Errorf("no explicit price component survived for %s", id)
		}
	}
}

func TestXiaoxiaoCatalogVideoQuoteReservesHighestTierButEstimatesSelection(t *testing.T) {
	raw, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("local catalog archive not present")
	}
	if err != nil {
		t.Fatal(err)
	}
	const id = "h3-video-flex"
	const percent = "12.5"
	const template = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"}]}]}`
	now := time.Now().UTC()
	var archive struct {
		API json.RawMessage `json:"catalog_api"`
	}
	if err := json.Unmarshal(raw, &archive); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ImportXiaoxiaoSnapshot(archive.API, XiaoxiaoCatalogScope, now)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		t.Fatal(err)
	}
	item := evidence[id]
	rates, maxRate, ok := xiaoxiaoStatementVideoRates([]byte(template), item)
	if !ok || len(rates) != 5 || maxRate != "0.1048" || rates["768p"] != "0.0555" {
		t.Fatalf("incorrect confirmed rates: %v, %q, %v", rates, maxRate, ok)
	}
	if xiaoxiaoFixedVideoBase([]byte(template), item) != nil {
		t.Fatal("resolution schedule must not flatten in response usage mode")
	}
	reserveRule, ok := xiaoxiaoVideoReserveRule(maxRate, percent)
	if !ok || reserveRule.PerSecond != "0.1179" {
		t.Fatalf("unexpected reserve tariff: %+v", reserveRule)
	}
	source := PriceSource{Provider: "xiaoxiao", ModelID: id, Specification: snapshot.Models[id], BillingMode: BillingXiaoxiaoStatement,
		XiaoxiaoStatementMarkup: percent, XiaoxiaoCatalogVideoRates: rates}
	candidate := activationCandidate{OfferingID: "test-offering", PriceID: "test-price", UpstreamModel: id, Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
	settings := CurrentConfiguration{Specification: []byte(template)}
	p, err := prepareXiaoxiaoExecution(candidate, settings, source, reserveRule)
	if err != nil {
		t.Fatal(err)
	}
	a := p.Activation
	a.ID, a.CurrentConfiguration, a.Price.Number, a.Price.EffectiveAt = "test-contract", true, 1, now.Add(-time.Minute)
	contract, err := activationQuoteContract(a)
	if err != nil {
		t.Fatal(err)
	}
	serialized, _ := json.Marshal(reserveRule)
	for _, tc := range []struct{ resolution, estimate, hold string }{{"480p", "0.173250", "0.173250"}, {"768p", "0.312187", "0.312190"}, {"1080p", "0.589500", "0.589500"}} {
		tx := &listingTestTx{t: t, steps: []listingStep{{query: "INSERT INTO public.quotes"}}}
		params := json.RawMessage(`{"resolution":"` + tc.resolution + `","count":5}`)
		q, err := writeReviewedQuote(context.Background(), tx, "user", "", candidate.OfferingID, id, params, now, contract, a.Price, serialized)
		if err != nil || !q.Provisional || q.CatalogEstimatedPoints != tc.estimate || q.ReservePoints != tc.hold || q.MaxPoints != "" || len(tx.steps) != 0 {
			t.Errorf("%s: got %+v, error %v", tc.resolution, q, err)
		}
	}
	if rounded, ok := xiaoxiaoVideoReserveRule("0.000001", "0.000001"); !ok || rounded.PerSecond != "0.000002" {
		t.Fatalf("reserve must round upwards at persistence precision: %+v, %v", rounded, ok)
	}
	if _, err := prepareXiaoxiaoExecution(candidate, settings, source, pricing.Rule{Unit: pricing.Second, PerSecond: "0.03"}); err == nil {
		t.Fatal("underfunded scalar applied to an exact quote schedule")
	}
	delete(source.XiaoxiaoCatalogVideoRates, "1080p")
	if _, err := prepareXiaoxiaoExecution(candidate, settings, source, reserveRule); err == nil {
		t.Fatal("schedule missing an enabled resolution must not be executable")
	}
}

func TestXiaoxiaoCatalogRateEstimateNeverInventsAmountOrUnit(t *testing.T) {
	for _, tc := range []struct{ category, mode, amount, description string }{
		{"video", "tiered_expr", "720p: ¥0.2/秒 | unknown option ¥0.3/秒", ""},
		{"video", "tiered_expr", "720p: ¥0.2/秒起", ""},
		{"chat", "tiered_expr", "输入¥0.1/M | long_context: 输入¥0.2/M | unknown: 输入¥0.3/M", ""},
		{"chat", "ratio", "缓存读取¥0.1/M · 缓存读¥0.1/M", ""},
		{"image", "per_request", "", "一口价 ¥0.2/次"},
		{"image", "tiered_expr", "¥0.2/次", "一口价 ¥0.2/次"},
		{"image", "per_request", "¥0.2/次", "一口价 ¥0.25/张"},
	} {
		got := xiaoxiaoEvidenceWithAdvertised(tc.category, tc.mode, tc.amount, tc.description)
		if rates := XiaoxiaoCatalogRateEstimates(got, "0"); len(rates) != 0 {
			t.Errorf("%+v leaked usable rates: %+v", tc, rates)
		}
	}
	got := xiaoxiaoEvidenceWithAdvertised("video", "tiered_expr", "高峰时段（08:00–20:00）：¥0.2/秒 | 非高峰（20:00–08:00）：¥0.1/秒", "")
	want := []XiaoxiaoCatalogRateEstimate{
		{Tier: "off_peak", Dimension: "generation", Unit: "per_second", Threshold: "20:00–08:00", Points: "0.100000001"},
		{Tier: "peak", Dimension: "generation", Unit: "per_second", Threshold: "08:00–20:00", Points: "0.200000002"},
	}
	if rates := XiaoxiaoCatalogRateEstimates(got, "0.000001"); !slices.Equal(rates, want) || got.BaseRule != nil {
		t.Fatalf("unsupported time zone became executable or rounded: %+v; row %+v", rates, got)
	}
	if rates := XiaoxiaoCatalogRateEstimates(got, "-1"); len(rates) > 0 {
		t.Fatalf("invalid markup produced estimates: %+v", rates)
	}
}
