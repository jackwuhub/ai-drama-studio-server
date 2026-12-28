package consumptionbilling

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
)

func projectAdditive(d *wallet.ConsumptionBilling, rule pricing.Rule, parameters []byte,
	addRate func(*wallet.BillingTier, string, string, string, bool)) {
	unit, base := "", ""
	switch rule.Unit {
	case pricing.Request:
		unit, base = "次", rule.PerRequest
	case pricing.Image:
		unit, base = "张", rule.PerImage
	case pricing.Second:
		unit, base = "秒", rule.PerSecond
	default:
		return
	}
	d.Mode = "组合计费"
	if n, ok := number(base); ok && n.Sign() > 0 {
		tier := wallet.BillingTier{Label: "基础费率"}
		addRate(&tier, "基础", base, unit, false)
		if len(tier.Rates) > 0 {
			d.Tiers = append(d.Tiers, tier)
		}
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(parameters, &fields)
	labels := map[string]string{
		"size": "尺寸", "resolution": "分辨率", "aspect_ratio": "宽高比", "quality": "质量",
		"duration_seconds": "时长（秒）", "first_frame": "首帧", "last_frame": "尾帧",
		"reference_image": "参考图", "reference_audio": "参考音频",
	}
	for _, dimension := range rule.AdditivePrices.Dimensions {
		if dimension.Field == "reference_video_seconds" {
			tier := wallet.BillingTier{Label: "参考视频"}
			addRate(&tier, "附加费率", dimension.Rate, "秒", false)
			if len(tier.Rates) > 0 {
				d.Tiers = append(d.Tiers, tier)
			}
			continue
		}
		label, allowed := labels[dimension.Field]
		if !allowed {
			continue
		}
		selected := additiveOption(dimension.Field, fields)
		options := make([]string, 0, len(dimension.Rates))
		for option := range dimension.Rates {
			options = append(options, option)
		}
		sort.Slice(options, func(i, j int) bool {
			if len(options[i]) != len(options[j]) {
				return len(options[i]) < len(options[j])
			}
			return options[i] < options[j]
		})
		for _, option := range options {
			display := option
			if pricing.IsMaterialPresencePrice(dimension.Field) {
				if option == "true" {
					display = "有"
				} else {
					display = "无"
				}
			}
			matched := selected != "" && (option == selected ||
				dimension.Field == "resolution" && strings.EqualFold(option, selected))
			tier := wallet.BillingTier{Label: label + " " + display, Matched: matched}
			addRate(&tier, "附加费率", dimension.Rates[option], unit, false)
			if len(tier.Rates) == 0 {
				continue
			}
			d.Tiers = append(d.Tiers, tier)
			if matched {
				if d.MatchedTier != "" {
					d.MatchedTier += "、"
				}
				d.MatchedTier += tier.Label
			}
		}
	}
}

func additiveOption(field string, fields map[string]json.RawMessage) string {
	if field == "duration_seconds" {
		var seconds uint64
		if json.Unmarshal(fields["count"], &seconds) == nil {
			return strconv.FormatUint(seconds, 10)
		}
		return ""
	}
	if pricing.IsMaterialPresencePrice(field) {
		var present bool
		if json.Unmarshal(fields[field], &present) == nil {
			return strconv.FormatBool(present)
		}
		return ""
	}
	var value string
	if json.Unmarshal(fields[field], &value) == nil {
		return value
	}
	return ""
}
