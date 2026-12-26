package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestBindReferenceVideoPriceUsesSubmittedMedia(t *testing.T) {
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "2", MediaPrices: &pricing.MediaPrices{
		Fields: []string{"reference_video"},
		Rows: []pricing.MediaPriceRow{
			{Values: map[string]string{"reference_video": "false"}, Rate: "1"},
			{Values: map[string]string{"reference_video": "true"}, Rate: "2"},
		},
	}}
	for _, present := range []bool{false, true} {
		req := PostpayRequest{Capability: "video_generation", referenceVideoPresent: present,
			ReserveRequest: ReserveRequest{RequestParameters: json.RawMessage(`{"reference_video":false}`)}}
		if err := bindReferenceVideoPrice(&req, rule); err != nil {
			t.Fatal(err)
		}
		selected, err := pricing.SelectMediaRule(rule, req.RequestParameters)
		expected := "1"
		if present {
			expected = "2"
		}
		if err != nil || selected.PerSecond != expected {
			t.Fatalf("present=%v: %+v %v", present, selected, err)
		}
	}
}
