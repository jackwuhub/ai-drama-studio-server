package pricing

import "testing"

func TestVersionEqualWithIndependentSchedules(t *testing.T) {
	makeVersion := func(rate string) Version {
		return Version{ID: "price", Rule: Rule{Unit: Image, PerImage: "2", MediaPrices: &MediaPrices{
			Fields: []string{"size"}, Rows: []MediaPriceRow{{Values: map[string]string{"size": "square"}, Rate: rate}},
		}}}
	}
	if !makeVersion("1").Equal(makeVersion("1")) || makeVersion("1").Equal(makeVersion("2")) {
		t.Fatal("version equality must compare schedule contents")
	}
}

func TestMediaPriceSelectionAndReservation(t *testing.T) {
	rule := Rule{Unit: Second, PerSecond: "0.3", MediaPrices: &MediaPrices{
		Fields: []string{"resolution", "aspect_ratio"},
		Rows: []MediaPriceRow{
			{Values: map[string]string{"resolution": "720p", "aspect_ratio": "16:9"}, Rate: "0.1"},
			{Values: map[string]string{"resolution": "1080p", "aspect_ratio": "16:9"}, Rate: "0.3"},
		},
	}}
	params := []byte("{\"resolution\":\"720p\",\"aspect_ratio\":\"16:9\",\"count\":5}")
	selected, err := SelectMediaRule(rule, params)
	if err != nil || selected.PerSecond != "0.1" || selected.MediaPrices != nil {
		t.Fatalf("selection = %+v, %v", selected, err)
	}
	contract := Contract{Unit: Second, FixedMaximum: 5, PlatformMaximum: 5}
	amount, err := MediaReservation(contract, Version{Rule: rule}, params, Usage{Seconds: 5}, Usage{Seconds: 5})
	if err != nil || amount.String() != "0.500000" {
		t.Fatalf("reservation = %s, %v", amount, err)
	}
	if _, err := SelectMediaRule(rule, []byte("{\"resolution\":\"720p\"}")); err == nil {
		t.Fatal("missing combination must not select a rate")
	}
	rule.MediaPrices.Rows[0].Rate = "0.4"
	if _, err := Calculate(rule, Usage{Seconds: 1}); err == nil {
		t.Fatal("rate above ceiling must be rejected")
	}
	rule.MediaPrices.Rows[0] = rule.MediaPrices.Rows[1]
	if _, err := Calculate(rule, Usage{Seconds: 1}); err == nil {
		t.Fatal("duplicate combination must be rejected")
	}
}

func TestImagePriceSelection(t *testing.T) {
	rule := Rule{Unit: Image, PerImage: "2", MediaPrices: &MediaPrices{
		Fields: []string{"size"},
		Rows:   []MediaPriceRow{{Values: map[string]string{"size": "1024x1024"}, Rate: "1.25"}},
	}}
	selected, err := SelectMediaRule(rule, []byte("{\"size\":\"1024x1024\"}"))
	if err != nil {
		t.Fatal(err)
	}
	amount, err := Calculate(selected, Usage{Images: 2})
	if err != nil || amount.String() != "2.500000" {
		t.Fatalf("charge = %s, %v", amount, err)
	}
}

func TestConfiguredVideoDurationPrice(t *testing.T) {
	rule := Rule{Unit: Second, PerSecond: "0.4", MediaPrices: &MediaPrices{
		Fields: []string{"resolution", "duration_seconds"},
		Rows: []MediaPriceRow{
			{Values: map[string]string{"resolution": "720p", "duration_seconds": "5"}, Rate: "0.2"},
			{Values: map[string]string{"resolution": "720p", "duration_seconds": "10"}, Rate: "0.4"},
		},
	}}
	selected, err := SelectMediaRule(rule, []byte(`{"resolution":"720p","count":10}`))
	if err != nil || selected.PerSecond != "0.4" {
		t.Fatalf("selected = %+v, %v", selected, err)
	}
	amount, err := Calculate(selected, Usage{Seconds: 10})
	if err != nil || amount.String() != "4.000000" {
		t.Fatalf("charge = %s, %v", amount, err)
	}
	if _, err := SelectMediaRule(rule, []byte(`{"resolution":"720p","count":7}`)); err == nil {
		t.Fatal("unknown duration must not select a rate")
	}
	rule.MediaPrices.Rows[0].Values["duration_seconds"] = "05"
	if _, err := Calculate(rule, Usage{Seconds: 1}); err == nil {
		t.Fatal("noncanonical duration must be rejected")
	}
}

func TestMediaPriceExplicitDefault(t *testing.T) {
	for _, tc := range []struct {
		unit Unit
		rule Rule
		want string
	}{
		{Request, Rule{Unit: Request, PerRequest: "3"}, "1"},
		{Image, Rule{Unit: Image, PerImage: "3"}, "1"},
		{Second, Rule{Unit: Second, PerSecond: "3"}, "1"},
	} {
		rule := tc.rule
		rule.MediaPrices = &MediaPrices{DefaultRate: "1", Fields: []string{"resolution"},
			Rows: []MediaPriceRow{{Values: map[string]string{"resolution": "720p"}, Rate: "2"}}}
		for _, params := range []string{`{"resolution":"4k"}`, `{}`} {
			selected, err := SelectMediaRule(rule, []byte(params))
			if err != nil {
				t.Fatal(err)
			}
			rate := selected.PerRequest
			if tc.unit == Image {
				rate = selected.PerImage
			}
			if tc.unit == Second {
				rate = selected.PerSecond
			}
			if rate != tc.want || selected.MediaPrices != nil {
				t.Fatalf("fallback: %+v", selected)
			}
		}
		selected, err := SelectMediaRule(rule, []byte(`{"resolution":"720p"}`))
		if err != nil || baseMediaRate(&selected) == nil || *baseMediaRate(&selected) != "2" {
			t.Fatalf("matched: %+v %v", selected, err)
		}
		rule.MediaPrices.DefaultRate = "4"
		if _, err := SelectMediaRule(rule, []byte(`{}`)); err == nil {
			t.Fatal("default exceeds reservation ceiling")
		}
		rule.MediaPrices.DefaultRate = ""
		if _, err := SelectMediaRule(rule, []byte(`{}`)); err == nil {
			t.Fatal("legacy schedule changed")
		}
	}
}
