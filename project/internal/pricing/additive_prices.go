package pricing

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/wallet"
)

// AdditivePrices supplements a base media rate. Option rates use the base
// billing unit. Reference video is charged separately per measured second.
type AdditivePrices struct {
	Dimensions []AdditiveDimension `json:"dimensions"`
}

type AdditiveDimension struct {
	Field string            `json:"field"`
	Unit  Unit              `json:"unit"`
	Rates map[string]string `json:"rates,omitempty"`
	Rate  string            `json:"rate,omitempty"`
}

const MaxReferenceVideoSeconds uint64 = 120

func (r Rule) validAdditivePrices() bool {
	if r.AdditivePrices == nil {
		return true
	}
	if r.MediaPrices != nil || r.Unit != Request && r.Unit != Image && r.Unit != Second ||
		len(r.AdditivePrices.Dimensions) == 0 || len(r.AdditivePrices.Dimensions) > 10 {
		return false
	}
	allowed := map[string]bool{"size": true, "resolution": true, "aspect_ratio": true, "quality": true, "duration_seconds": true,
		"first_frame": true, "last_frame": true, "reference_image": true, "reference_audio": true}
	seen := map[string]bool{}
	for _, d := range r.AdditivePrices.Dimensions {
		if seen[d.Field] {
			return false
		}
		seen[d.Field] = true
		if d.Field == "reference_video_seconds" {
			if d.Unit != Second || len(d.Rates) != 0 {
				return false
			}
			if _, err := price(d.Rate); err != nil {
				return false
			}
			continue
		}
		if !allowed[d.Field] || d.Unit != r.Unit || d.Rate != "" || len(d.Rates) == 0 || len(d.Rates) > 256 {
			return false
		}
		for value, rate := range d.Rates {
			if value == "" || len(value) > 256 {
				return false
			}
			if d.Field == "duration_seconds" {
				n, err := strconv.ParseUint(value, 10, 64)
				if err != nil || n == 0 || n > 120 || strconv.FormatUint(n, 10) != value {
					return false
				}
			}
			if IsMaterialPresencePrice(d.Field) && value != "true" && value != "false" {
				return false
			}
			if _, err := price(rate); err != nil {
				return false
			}
		}
	}
	return true
}

// IsMaterialPresencePrice identifies server-derived input presence dimensions.
func IsMaterialPresencePrice(field string) bool {
	return field == "first_frame" || field == "last_frame" || field == "reference_image" || field == "reference_audio"
}

func baseMediaRate(r *Rule) *string {
	switch r.Unit {
	case Request:
		return &r.PerRequest
	case Image:
		return &r.PerImage
	case Second:
		return &r.PerSecond
	}
	return nil
}

// resolvedAdditiveRule returns an ordinary media rate and an independent
// per-request fee. The latter uses only server-bound reference duration.
func resolvedAdditiveRule(r Rule, fields map[string]json.RawMessage, maximum bool) (Rule, error) {
	if !r.validAdditivePrices() {
		return Rule{}, ErrRule
	}
	base := baseMediaRate(&r)
	if base == nil {
		return Rule{}, ErrRule
	}
	total, err := price(*base)
	if err != nil {
		return Rule{}, err
	}
	for _, d := range r.AdditivePrices.Dimensions {
		if d.Field == "reference_video_seconds" {
			var seconds uint64
			if maximum {
				seconds = MaxReferenceVideoSeconds
			} else if fields[d.Field] != nil && json.Unmarshal(fields[d.Field], &seconds) != nil {
				return Rule{}, ErrUsage
			}
			if seconds > MaxReferenceVideoSeconds {
				return Rule{}, ErrUsage
			}
			rate, _ := price(d.Rate)
			r.submissionFee = rate.Mul(rate, new(big.Rat).SetInt(new(big.Int).SetUint64(seconds))).FloatString(6)
			continue
		}
		var rate *big.Rat
		if maximum {
			rate = new(big.Rat)
			for _, value := range d.Rates {
				n, _ := price(value)
				if n.Cmp(rate) > 0 {
					rate.Set(n)
				}
			}
		} else {
			var value string
			if d.Field == "duration_seconds" {
				var seconds uint64
				if json.Unmarshal(fields["count"], &seconds) != nil {
					continue
				}
				value = strconv.FormatUint(seconds, 10)
			} else if IsMaterialPresencePrice(d.Field) {
				var present bool
				if json.Unmarshal(fields[d.Field], &present) != nil {
					continue
				}
				value = strconv.FormatBool(present)
			} else if json.Unmarshal(fields[d.Field], &value) != nil {
				continue
			}
			raw, ok := d.Rates[value]
			if !ok && d.Field == "resolution" {
				for option, candidate := range d.Rates {
					if strings.EqualFold(option, value) {
						raw, ok = candidate, true
						break
					}
				}
			}
			if !ok {
				continue // Unknown options use the base rate until statement reconciliation.
			}
			rate, _ = price(raw)
		}
		total.Add(total, rate)
	}
	*base = total.FloatString(6)
	r.AdditivePrices = nil
	return r, nil
}

func maximumAdditiveRule(r Rule) (Rule, error) {
	return resolvedAdditiveRule(r, nil, true)
}

func HasReferenceVideoSeconds(r Rule) bool {
	if r.AdditivePrices == nil {
		return false
	}
	for _, d := range r.AdditivePrices.Dimensions {
		if d.Field == "reference_video_seconds" {
			return true
		}
	}
	return false
}

// AdditiveRange estimates one base unit. Reference duration ranges from zero
// to the platform's bounded maximum and is charged once per request.
func AdditiveRange(r Rule) (wallet.Amount, wallet.Amount, error) {
	if r.AdditivePrices == nil || !r.validAdditivePrices() {
		return wallet.Amount{}, wallet.Amount{}, ErrRule
	}
	fields := map[string]json.RawMessage{}
	for _, d := range r.AdditivePrices.Dimensions {
		if d.Field == "reference_video_seconds" {
			continue
		}
		var chosen, lowest string
		for option, raw := range d.Rates {
			n, _ := price(raw)
			if lowest == "" {
				chosen, lowest = option, raw
			} else if prev, _ := price(lowest); n.Cmp(prev) < 0 {
				chosen, lowest = option, raw
			}
		}
		if d.Field == "duration_seconds" {
			n, err := strconv.ParseUint(chosen, 10, 64)
			if err != nil {
				return wallet.Amount{}, wallet.Amount{}, ErrRule
			}
			fields["count"], _ = json.Marshal(n)
		} else if IsMaterialPresencePrice(d.Field) {
			present := chosen == "true"
			fields[d.Field], _ = json.Marshal(present)
		} else {
			fields[d.Field], _ = json.Marshal(chosen)
		}
	}
	lowRule, err := resolvedAdditiveRule(r, fields, false)
	if err != nil {
		return wallet.Amount{}, wallet.Amount{}, err
	}
	highRule, err := maximumAdditiveRule(r)
	if err != nil {
		return wallet.Amount{}, wallet.Amount{}, err
	}
	var usage Usage
	switch r.Unit {
	case Request:
		usage.Requests = 1
	case Image:
		usage.Images = 1
	case Second:
		usage.Seconds = 1
	default:
		return wallet.Amount{}, wallet.Amount{}, ErrRule
	}
	low, err := Calculate(lowRule, usage)
	if err != nil {
		return wallet.Amount{}, wallet.Amount{}, err
	}
	high, err := Calculate(highRule, usage)
	return low, high, err
}
