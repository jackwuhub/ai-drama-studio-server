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

func TestLegacyVideoShortcutsBecomeRange(t *testing.T) {
	original := pricing.Contract{Unit: pricing.Second, FixedMaximum: 15, PlatformMaximum: 15, AllowedParameters: map[string]pricing.ParameterSpec{
		"count": {Minimum: 5, Maximum: 15, Numbers: []uint64{5, 10, 15}, Step: 5},
		"fps":   {Maximum: 120, Numbers: []uint64{60, 120}},
	}}
	normalized := normalizeVideoDurationShortcuts(original)
	if !normalized.AllowedParameters["count"].AcceptsNumber(8) || normalized.AllowedParameters["count"].AcceptsNumber(16) ||
		normalized.AllowedParameters["fps"].AcceptsNumber(90) || original.AllowedParameters["count"].AcceptsNumber(8) {
		t.Fatalf("unexpected normalization: %+v", normalized)
	}
}

func TestLegacyVideoStepsBecomeShortcuts(t *testing.T) {
	original := pricing.Contract{Unit: pricing.Second, FixedMaximum: 15, PlatformMaximum: 15, AllowedParameters: map[string]pricing.ParameterSpec{
		"count": {Minimum: 5, Maximum: 15, Step: 5, Default: "10"},
		"fps":   {Minimum: 30, Maximum: 60, Step: 30},
	}}
	normalized := normalizeVideoDurationShortcuts(original)
	count := normalized.AllowedParameters["count"]
	if !count.AcceptsNumber(5) || !count.AcceptsNumber(7) || !count.AcceptsNumber(15) ||
		count.AcceptsNumber(4) || count.AcceptsNumber(16) || len(count.Shortcuts) != 3 ||
		normalized.AllowedParameters["fps"].AcceptsNumber(45) || original.AllowedParameters["count"].AcceptsNumber(7) {
		t.Fatalf("unexpected step normalization: %+v", normalized)
	}
}

func TestXiaoxiaoDurationOptionsAreShortcuts(t *testing.T) {
	for _, field := range []xiaoxiaoParameter{
		{Minimum: json.RawMessage(`5`), Maximum: json.RawMessage(`15`), Step: json.RawMessage(`5`), Default: json.RawMessage(`7`)},
		{AllowedValues: []uint64{5, 10, 15}, Default: json.RawMessage(`7`)},
	} {
		spec, ok := xiaoxiaoDurationInRange(field, 3, 20)
		if !ok || !spec.AcceptsNumber(7) || !spec.AcceptsNumber(5) || !spec.AcceptsNumber(15) ||
			spec.AcceptsNumber(4) || spec.AcceptsNumber(16) || spec.Step != 0 || len(spec.Numbers) != 0 ||
			len(spec.Shortcuts) != 3 || spec.Default != "7" {
			t.Fatalf("unexpected duration options: %+v, %v", spec, ok)
		}
	}
	spec, ok := xiaoxiaoDurationInRange(xiaoxiaoParameter{
		Minimum: json.RawMessage(`5`), Maximum: json.RawMessage(`14`), Step: json.RawMessage(`5`),
	}, 3, 20)
	if !ok || !spec.AcceptsNumber(14) || !spec.AcceptsNumber(13) || spec.Maximum != 14 {
		t.Fatalf("duration range was rounded: %+v, %v", spec, ok)
	}
}
