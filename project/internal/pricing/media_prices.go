package pricing

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// MediaPrices is an operator-owned schedule. The scalar rate on Rule is its
// upper bound. Every row specifies the same fields, in any order.
type MediaPrices struct {
	DefaultRate string          `json:"default_rate,omitempty"`
	Fields      []string        `json:"fields"`
	Rows        []MediaPriceRow `json:"rows"`
}

type MediaPriceRow struct {
	Values map[string]string `json:"values"`
	Rate   string            `json:"rate"`
}

func (r Rule) validMediaPrices() bool {
	p := r.MediaPrices
	if p == nil {
		return true
	}
	if r.Unit != Request && r.Unit != Second && r.Unit != Image || len(p.Fields) == 0 || len(p.Fields) > 6 || len(p.Rows) == 0 || len(p.Rows) > 256 {
		return false
	}
	allowed := []string{"size", "resolution", "aspect_ratio", "quality", "duration_seconds", "reference_video"}
	seenFields := map[string]bool{}
	for _, field := range p.Fields {
		if !slices.Contains(allowed, field) || seenFields[field] {
			return false
		}
		seenFields[field] = true
	}
	base := r.PerRequest
	if r.Unit == Second {
		base = r.PerSecond
	}
	if r.Unit == Image {
		base = r.PerImage
	}
	ceiling, err := price(base)
	if err != nil {
		return false
	}
	if p.DefaultRate != "" {
		fallback, err := price(p.DefaultRate)
		if err != nil || fallback.Cmp(ceiling) > 0 {
			return false
		}
	}
	seen := map[string]bool{}
	for _, row := range p.Rows {
		if len(row.Values) != len(p.Fields) {
			return false
		}
		for _, field := range p.Fields {
			if value := row.Values[field]; strings.TrimSpace(value) == "" || len(value) > 256 {
				return false
			}
		}
		if seenFields["duration_seconds"] {
			seconds, err := strconv.ParseUint(row.Values["duration_seconds"], 10, 64)
			if err != nil || seconds == 0 || seconds > 120 || strconv.FormatUint(seconds, 10) != row.Values["duration_seconds"] {
				return false
			}
		}
		if seenFields["reference_video"] && row.Values["reference_video"] != "true" && row.Values["reference_video"] != "false" {
			return false
		}
		key, _ := json.Marshal(row.Values)
		if seen[string(key)] {
			return false
		}
		seen[string(key)] = true
		rate, err := price(row.Rate)
		if err != nil || rate.Sign() < 0 || rate.Cmp(ceiling) > 0 {
			return false
		}
	}
	return true
}

// SelectMediaRule resolves a saved tariff against the frozen, normalized
// request. Missing or unknown combinations cannot be billed safely.
func SelectMediaRule(r Rule, parameters []byte) (Rule, error) {
	if r.AdditivePrices != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(parameters, &fields) != nil {
			return Rule{}, ErrUsage
		}
		return resolvedAdditiveRule(r, fields, false)
	}
	if r.MediaPrices == nil {
		return r, nil
	}
	if !r.validMediaPrices() {
		return Rule{}, ErrRule
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(parameters, &fields) != nil {
		return Rule{}, ErrUsage
	}
	for _, row := range r.MediaPrices.Rows {
		matches := true
		for _, name := range r.MediaPrices.Fields {
			var value string
			if name == "reference_video" {
				var present bool
				if json.Unmarshal(fields[name], &present) != nil {
					matches = false
					break
				}
				value = strconv.FormatBool(present)
			} else if name == "duration_seconds" {
				var seconds uint64
				if json.Unmarshal(fields["count"], &seconds) != nil || seconds == 0 {
					matches = false
					break
				}
				value = strconv.FormatUint(seconds, 10)
			} else if json.Unmarshal(fields[name], &value) != nil {
				matches = false
				break
			}
			if value != row.Values[name] {
				matches = false
				break
			}
		}
		if matches {
			r.MediaPrices = nil
			if r.Unit == Second {
				r.PerSecond = row.Rate
			} else if r.Unit == Image {
				r.PerImage = row.Rate
			} else {
				r.PerRequest = row.Rate
			}
			return r, nil
		}
	}
	// An explicit default opts a new price version into fallback pricing.
	// Older frozen schedules retain their original behavior.
	if r.MediaPrices.DefaultRate != "" {
		rate := r.MediaPrices.DefaultRate
		r.MediaPrices = nil
		switch r.Unit {
		case Second:
			r.PerSecond = rate
		case Image:
			r.PerImage = rate
		default:
			r.PerRequest = rate
		}
		return r, nil
	}
	return Rule{}, ErrUsage
}
