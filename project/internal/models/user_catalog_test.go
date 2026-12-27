package models

import (
	"encoding/json"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestUserDirectoryDisplaysSavedPlatformPriceWithoutExecutionProjection(t *testing.T) {
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "12"}
	raw, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	rows := []userDirectoryRow{{model: PublicModel{OfferingID: "offering", Capability: "video_generation"},
		platformOwned: true, platformPriceUnit: "second", platformPriceRule: raw}}
	items := mergeUserDirectory(rows, nil, nil)
	if len(items) != 1 || items[0].Price.Unit != "second" || !strings.Contains(items[0].Price.Rule, "12 积分 / 秒") {
		t.Fatalf("saved platform price missing: %+v", items)
	}
	if price := platformDirectoryPrice("image", raw); price != (PublicPrice{}) {
		t.Fatalf("mismatched price unit exposed: %+v", price)
	}
	if price := platformDirectoryPrice("second", []byte(`{"unit":"second","per_second":"bad"}`)); price != (PublicPrice{}) {
		t.Fatalf("invalid price exposed: %+v", price)
	}
}

func TestUserDirectoryDoesNotInventPriceForUnconfiguredModel(t *testing.T) {
	rows := []userDirectoryRow{{model: PublicModel{OfferingID: "offering", Capability: "video_generation"}}}
	items := mergeUserDirectory(rows, nil, nil)
	if len(items) != 1 || items[0].Price != (PublicPrice{}) || items[0].Callable == nil || *items[0].Callable {
		t.Fatalf("unconfigured model acquired a price or callable contract: %+v", items)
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
