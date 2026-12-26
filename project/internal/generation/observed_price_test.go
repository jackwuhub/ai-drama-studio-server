package generation

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestObservedAdditivePriceUsesResponseAndReferenceDuration(t *testing.T) {
	r := pricing.Rule{Unit: pricing.Second, PerSecond: "1", AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{
		{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"720p": "0.2", "1080p": "0.5"}},
		{Field: "reference_video_seconds", Unit: pricing.Second, Rate: "0.1"},
	}}}
	frozen := []byte(`{"resolution":"720p","reference_video_seconds":3}`)
	selected, err := selectObservedPrice(r, frozen, &observedGeneration{ResultResolution: "1080p", Usage: pricing.Usage{Seconds: 4}})
	if err != nil {
		t.Fatal(err)
	}
	amount, err := pricing.Calculate(selected, pricing.Usage{Seconds: 4})
	if err != nil || amount.String() != "6.300000" {
		t.Fatalf("got %s %v", amount, err)
	}
	selected, err = selectObservedPrice(r, frozen, &observedGeneration{ResultResolution: "unlisted"})
	if err != nil {
		t.Fatal(err)
	}
	amount, err = pricing.Calculate(selected, pricing.Usage{Seconds: 4})
	if err != nil || amount.String() != "4.300000" {
		t.Fatalf("fallback %s %v", amount, err)
	}
}

func TestObservedPriceKeepsServerMaterialPresence(t *testing.T) {
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "1", AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{
		{Field: "first_frame", Unit: pricing.Second, Rates: map[string]string{"true": "0.25", "false": "0"}},
		{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"1080p": "0.5"}},
	}}}
	selected, err := selectObservedPrice(rule, []byte(`{"first_frame":true,"resolution":"1080p"}`), &observedGeneration{})
	if err != nil {
		t.Fatal(err)
	}
	amount, err := pricing.Calculate(selected, pricing.Usage{Seconds: 4})
	if err != nil || amount.String() != "5.000000" {
		t.Fatalf("missing response resolution should be skipped, got %s %v", amount, err)
	}
}

func TestObservedExplicitTierPrefersResult(t *testing.T) {
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "3", MediaPrices: &pricing.MediaPrices{
		DefaultRate: "1", Fields: []string{"resolution"},
		Rows: []pricing.MediaPriceRow{
			{Values: map[string]string{"resolution": "720p"}, Rate: "2"},
			{Values: map[string]string{"resolution": "1080p"}, Rate: "3"},
		},
	}}
	for _, tc := range []struct{ resolution, want string }{{"1080p", "3"}, {"4k", "1"}, {"", "2"}} {
		selected, err := selectObservedPrice(rule, []byte(`{"resolution":"720p"}`), &observedGeneration{ResultResolution: tc.resolution})
		if err != nil || selected.PerSecond != tc.want {
			t.Fatalf("%q: %+v %v", tc.resolution, selected, err)
		}
	}
}
