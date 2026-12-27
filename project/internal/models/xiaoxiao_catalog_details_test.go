package models

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestXiaoxiaoCatalogDetailsWithoutPublishedContract(t *testing.T) {
	const snapshot = `{"data":{"models":[{"model_name":"video-new","catalog_provider":"xiaoxiao","catalog_category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","parameters":{"prompt":"必填","resolution":"480p / 720p"},"description":"• 规格参数：480P / 720P；时长 4–30 秒。"}]}}`
	prices := map[string]XiaoxiaoPriceEvidence{
		"video-new": {RawPrice: "¥3.8/次（480P 全能参考 · 3–45s 同价）"},
	}
	details, err := xiaoxiaoCatalogDetailsFromSnapshot([]byte(snapshot), prices)
	if err != nil {
		t.Fatal(err)
	}
	got := details["video-new"]
	if got == nil || !slices.Contains(got.Protocols, "openai_videos") || len(got.Parameters) < 2 ||
		len(got.Endpoints) != 2 || got.RawPrice != "" || len(got.Rates) != 0 {
		t.Fatalf("catalog details missing: %+v", got)
	}
}

func TestXiaoxiaoVideoBaseCatalogRateUnits(t *testing.T) {
	var base XiaoxiaoVideoBasePricing
	if err := json.Unmarshal([]byte(`{"base":{"unit":"second","per_second":"0.022"},"per_request_fee":"0.0033","fixed_resolution":"720p"}`), &base); err != nil {
		t.Fatal(err)
	}
	rates := xiaoxiaoVideoBaseCatalogRates(&base)
	if len(rates) != 2 || rates[0].Tier != "720p" || rates[0].Unit != "per_second" ||
		rates[1].Dimension != "request_fee" || rates[1].Unit != "per_request" {
		t.Fatalf("incorrect components: %+v", rates)
	}
}

func TestXiaoxiaoScopedVideoRequestPriceAppearsInCatalog(t *testing.T) {
	row := map[string]json.RawMessage{}
	for key, value := range map[string]string{
		"category": "video", "endpoint": "/v1/videos", "billing_mode": "tiered_expr",
		"pricing_cny": "¥3.8/次（480P 全能参考 · 3–45s 同价）",
		"description": "视频按次版（一口价 ¥3.8/次，不乘时长）。\n• 计费保障：一口价 ¥3.8/次（3–45 秒同价）。",
	} {
		row[key], _ = json.Marshal(value)
	}
	got := xiaoxiaoEvidenceRow("new-video", row)
	if len(got.CatalogRates) != 1 || got.CatalogRates[0].Unit != "per_request" ||
		got.CatalogRates[0].Rate != "3.8" || got.CatalogRates[0].Tier != "480p" {
		t.Fatalf("scoped request price missing: %+v", got)
	}
}
