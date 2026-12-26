package pricing

import "testing"

func additiveFixture() Rule {
	return Rule{Unit: Second, PerSecond: "0.1", AdditivePrices: &AdditivePrices{Dimensions: []AdditiveDimension{
		{Field: "resolution", Unit: Second, Rates: map[string]string{"720p": "0.02", "1080p": "0.05"}},
		{Field: "aspect_ratio", Unit: Second, Rates: map[string]string{"16:9": "0", "9:16": "0.01"}},
		{Field: "reference_video_seconds", Unit: Second, Rate: "0.03"},
	}}}
}

func TestAdditivePricesAccumulateAndFallback(t *testing.T) {
	r := additiveFixture()
	selected, err := SelectMediaRule(r, []byte(`{"resolution":"1080P","aspect_ratio":"9:16","reference_video_seconds":3}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Calculate(selected, Usage{Seconds: 5})
	if err != nil || got.String() != "0.890000" {
		t.Fatalf("got %s %v", got, err)
	}
	selected, err = SelectMediaRule(r, []byte(`{"resolution":"unknown"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err = Calculate(selected, Usage{Seconds: 5})
	if err != nil || got.String() != "0.500000" {
		t.Fatalf("fallback %s %v", got, err)
	}
	low, high, err := AdditiveRange(r)
	if err != nil || low.String() != "0.120000" || high.String() != "3.760000" {
		t.Fatalf("range %s–%s %v", low, high, err)
	}
	// Admission reserves a bounded maximum while the selected fee is per request.
	maximum, err := Calculate(r, Usage{Seconds: 5})
	if err != nil || maximum.String() != "4.400000" {
		t.Fatalf("maximum %s %v", maximum, err)
	}
}

func TestAdditiveRuleValidation(t *testing.T) {
	r := additiveFixture()
	r.AdditivePrices.Dimensions[0].Unit = Image
	if _, err := Calculate(r, Usage{Seconds: 1}); err == nil {
		t.Fatal("accepted mismatched unit")
	}
	r = additiveFixture()
	r.MediaPrices = &MediaPrices{}
	if _, err := Calculate(r, Usage{Seconds: 1}); err == nil {
		t.Fatal("accepted conflicting schedules")
	}
}

func TestZeroBaseAllowsZeroSelectedReservation(t *testing.T) {
	rule := Rule{Unit: Second, PerSecond: "0", AdditivePrices: &AdditivePrices{
		Dimensions: []AdditiveDimension{{Field: "resolution", Unit: Second, Rates: map[string]string{"720p": "0.1", "1080p": "0.2"}}},
	}}
	c := Contract{Unit: Second, FixedMaximum: 10, PlatformMaximum: 10}
	v := Version{Rule: rule}
	u := Usage{Seconds: 10}
	amount, err := MediaReservation(c, v, []byte(`{"resolution":"720p"}`), u, u)
	if err != nil || amount.String() != "1.000000" {
		t.Fatalf("positive selection: %s %v", amount, err)
	}
	if amount, err := MediaReservation(c, v, []byte(`{"resolution":"unknown"}`), u, u); err != nil || amount.Sign() != 0 {
		t.Fatalf("zero selection: %s %v", amount, err)
	}
}
