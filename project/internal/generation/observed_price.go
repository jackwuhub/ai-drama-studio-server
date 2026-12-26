package generation

import (
	"encoding/json"
	"fmt"
	"regexp"

	"ai-drama-studio-server/internal/pricing"
)

var priceOptionPattern = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,32}$`)

func safePriceOption(s string) string {
	if !priceOptionPattern.MatchString(s) || s == "auto" {
		return ""
	}
	return s
}

// observedPriceParameters uses only response metadata and the server-measured
// reference duration. Unreported options are left out and incur no surcharge.
func observedPriceParameters(frozen []byte, observation *observedGeneration) []byte {
	fields := map[string]any{}
	var request map[string]json.RawMessage
	if json.Unmarshal(frozen, &request) == nil {
		for _, name := range []string{"first_frame", "last_frame", "reference_image", "reference_audio"} {
			var present bool
			if json.Unmarshal(request[name], &present) == nil {
				fields[name] = present
			}
		}
	}
	if json.Unmarshal(frozen, &request) == nil && request["reference_video_seconds"] != nil {
		var seconds uint64
		if json.Unmarshal(request["reference_video_seconds"], &seconds) == nil {
			fields["reference_video_seconds"] = seconds
		}
	}
	if observation != nil {
		if v := safePriceOption(observation.ResultSize); v != "" {
			fields["size"] = v
		}
		if v := safePriceOption(observation.ResultQuality); v != "" {
			fields["quality"] = v
		}
		if v := safePriceOption(observation.ResultAspectRatio); v != "" {
			fields["aspect_ratio"] = v
		}
		if observation.ResultResolution != "" {
			fields["resolution"] = observation.ResultResolution
		}
		if observation.Usage.Seconds > 0 {
			fields["count"] = observation.Usage.Seconds
		}
		w, h := observation.ResultWidth, observation.ResultHeight
		if w > 0 && h > 0 {
			if fields["size"] == nil {
				fields["size"] = fmt.Sprintf("%dx%d", w, h)
			}
			a, b := w, h
			for b != 0 {
				a, b = b, a%b
			}
			if fields["aspect_ratio"] == nil {
				fields["aspect_ratio"] = fmt.Sprintf("%d:%d", w/a, h/a)
			}
		}
	}
	data, _ := json.Marshal(fields)
	return data
}

func selectObservedPrice(rule pricing.Rule, frozen []byte, observation *observedGeneration) (pricing.Rule, error) {
	if rule.AdditivePrices != nil {
		return pricing.SelectMediaRule(rule, observedPriceParameters(frozen, observation))
	}
	if rule.MediaPrices != nil && rule.MediaPrices.DefaultRate != "" && observation != nil {
		// New schedules prefer verified result metadata where available.
		// Keep request-only dimensions and fall back to the frozen request
		// when the response does not report a value.
		var fields, observed map[string]json.RawMessage
		if json.Unmarshal(frozen, &fields) != nil || fields == nil {
			return pricing.Rule{}, pricing.ErrUsage
		}
		if json.Unmarshal(observedPriceParameters(frozen, observation), &observed) == nil {
			for _, key := range []string{"size", "resolution", "quality", "aspect_ratio", "count"} {
				if value, ok := observed[key]; ok {
					fields[key] = value
				}
			}
		}
		frozen, _ = json.Marshal(fields)
	}
	selected, err := pricing.SelectMediaRule(rule, frozen)
	if err == pricing.ErrUsage && rule.MediaPrices != nil {
		rule.MediaPrices = nil // Legacy schedules retain their scalar fallback.
		return rule, nil
	}
	return selected, err
}
