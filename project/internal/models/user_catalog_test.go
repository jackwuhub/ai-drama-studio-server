package models

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestUserDirectoryHappyWanStartingRate(t *testing.T) {
	// The archived supplier row describes both generated and source seconds.
	// A corroborated per-second component can still be shown as a starting
	// reference independently of the execution contract and the total cost.
	evidence, err := ParseXiaoxiaoPriceEvidence([]byte(`{"currency":"CNY","count":1,"data":[{
		"id":"happywan-seconds","category":"video","endpoint":"/v1/videos","billing_mode":"tiered_expr",
		"pricing_cny":"480p ¥0.091/秒 · 720p ¥0.156/秒 · 1080p ¥0.325/秒",
		"description":"HappyWan 按秒版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。计费说明：480P ¥0.091/秒 · 720P ¥0.156/秒 · 1080P ¥0.325/秒（不传参考视频不收费），失败自动退额。"
	}]}`))
	if err != nil {
		t.Fatal(err)
	}
	row := evidence["happywan-seconds"]
	if unit, points := directoryStartingRate("video_generation", row, "10"); unit != pricing.Second || points != "0.1001" {
		t.Fatalf("got %s / %s from %#v", unit, points, row.CatalogRates)
	}
	if _, points := directoryStartingRate("text", row, "10"); points != "" {
		t.Fatal("media price calculation must never reach text")
	}
}

func TestUserDirectoryUsesPinnedMediaTiersNotHighestReserve(t *testing.T) {
	contract := pricing.Contract{CatalogVideoQuoteRates: map[string]string{"480p": "0.20", "1080p": "0.80"}, CatalogQuoteMarkup: "10"}
	if points := pinnedMediaStartingRate(contract, pricing.Rule{Unit: pricing.Second, PerSecond: "0.88"}); points != "0.22" {
		t.Fatalf("got %q instead of lowest marked-up tier", points)
	}
	contract.CatalogVideoQuoteRates["480p"] = "garbled"
	if points := pinnedMediaStartingRate(contract, pricing.Rule{Unit: pricing.Second, PerSecond: "0.88"}); points != "" {
		t.Fatalf("displaying %q from invalid schedule", points)
	}
}
