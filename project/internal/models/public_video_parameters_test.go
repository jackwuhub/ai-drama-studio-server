package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPublicVideoQuoteNamesMatchVideoWire(t *testing.T) {
	internal := pricing.Contract{
		AllowedParameters: map[string]pricing.ParameterSpec{
			"count":      {Minimum: 4, Maximum: 45},
			"resolution": {Values: []string{"720P"}},
		},
		ParameterPairs: []pricing.ParameterPairRule{{Fields: [2]string{"count", "resolution"}, Pairs: [][2]string{{"4", "720P"}}}},
	}
	public := publicVideoQuoteContract(internal)
	if public.AllowedParameters["seconds"].Maximum != 45 || public.AllowedParameters["count"].Maximum != 0 ||
		public.ParameterPairs[0].Fields[0] != "seconds" || internal.ParameterPairs[0].Fields[0] != "count" ||
		internal.AllowedParameters["count"].Maximum != 45 {
		t.Fatalf("incorrect public mapping or modified internal contract: %+v / %+v", public, internal)
	}
	for _, raw := range []string{`{"seconds":4,"resolution":"720P"}`, `{"duration":4,"resolution":"720P"}`} {
		got, err := videoQuoteParameters(json.RawMessage(raw))
		if err != nil || string(got) != `{"count":4,"resolution":"720P"}` {
			t.Errorf("%s: %s, %v", raw, got, err)
		}
	}
	for _, raw := range []string{`{"count":4}`, `{"seconds":4,"duration":4}`, `{"seconds":4,"seconds":5}`, `null`, `{}{}`} {
		if _, err := videoQuoteParameters(json.RawMessage(raw)); err == nil {
			t.Errorf("accepted invalid public quote: %s", raw)
		}
	}
}
