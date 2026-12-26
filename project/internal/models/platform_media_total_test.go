package models

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPlatformMediaTotalWithZeroBase(t *testing.T) {
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0", AdditivePrices: &pricing.AdditivePrices{
		Dimensions: []pricing.AdditiveDimension{{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"720p": "0.1", "1080p": "0.2"}}},
	}}
	if !validatePlatformMediaTotal("video_generation", rule) {
		t.Fatal("positive resolution prices should allow zero base")
	}
	rule.AdditivePrices.Dimensions[0].Rates = map[string]string{"720p": "0"}
	if !validatePlatformMediaTotal("video_generation", rule) {
		t.Fatal("all-zero prices should be allowed")
	}
}
