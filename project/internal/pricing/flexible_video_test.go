package pricing

import "testing"

func TestFlexibleVideoQuotesRequestedDimensions(t *testing.T) {
	c := Contract{ID: "config", Configured: true, StatementOnly: true, FlexibleVideo: true, Unit: Second,
		FixedMaximum: 15, PlatformMaximum: 15, ReviewMaxPoints: "30", RequestSeconds: true,
		AllowedParameters:      map[string]ParameterSpec{"count": {Minimum: 3, Maximum: 15}, "resolution": {Values: []string{"720p", "1080p"}}, "aspect_ratio": {Values: []string{"16:9"}}},
		ParameterPairs:         []ParameterPairRule{{Fields: [2]string{"resolution", "count"}, Pairs: [][2]string{{"720p", "3"}}}},
		CatalogVideoQuoteRates: map[string]string{"720p": "1", "1080p": "2"}, CatalogQuoteMarkup: "0"}
	v := Version{ID: "price", OfferingID: "offering", Rule: Rule{Unit: Second, PerSecond: "2"}}
	for _, tc := range []struct{ raw, points string }{
		{`{"count":25,"resolution":"720p","aspect_ratio":"4:5"}`, "25.000000"},
		{`{"count":25,"resolution":"1440p","aspect_ratio":"4:5"}`, "50.000000"},
	} {
		b, err := DeriveBounds(c, v, []byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		if b.Maximum.Seconds != 25 {
			t.Fatalf("unexpected bounds: %+v", b)
		}
		amount, err := MediaReservation(c, v, []byte(tc.raw), b.Expected, b.Maximum)
		if err != nil || amount.String() != tc.points {
			t.Fatalf("amount %s err %v", amount.String(), err)
		}
	}
	for _, raw := range []string{`{"count":0,"resolution":"720p"}`, `{"count":-1,"resolution":"720p"}`} {
		if _, err := DeriveBounds(c, v, []byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	c.StatementOnly = false
	if _, err := DeriveBounds(c, v, []byte(`{"count":25,"resolution":"720p"}`)); err == nil {
		t.Fatal("accepted non-statement contract")
	}
}

func TestFlexibleConfiguredVideoOptionalDuration(t *testing.T) {
	c := Contract{ID: "config", Configured: true, StatementOnly: true, FlexibleVideo: true,
		Unit: Second, RequestSeconds: true, OptionalSeconds: true, FixedMaximum: 15, PlatformMaximum: 15,
		ReviewMaxPoints: "30", AllowedParameters: map[string]ParameterSpec{
			"count":   {Minimum: 1, Maximum: 15, Optional: true},
			"quality": {Values: []string{"standard"}, Optional: true},
		}}
	v := Version{ID: "price", OfferingID: "offering", Rule: Rule{Unit: Second, PerSecond: "2"}}
	for _, raw := range []string{`{"quality":"custom"}`, `{"count":45,"quality":"custom"}`} {
		if _, err := DeriveBounds(c, v, []byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}
