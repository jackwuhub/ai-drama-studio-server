package models

import (
	"encoding/json"
	"math/big"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// The catalog must describe a supported combination. Parsing the actual
// rates and corroborating the structured price are separate activation gates.
func xiaoxiaoCompositeVideoContract(id string, endpoint, params json.RawMessage, description string) (xiao.VideoContract, bool) {
	var zero xiao.VideoContract
	compact := strings.ReplaceAll(description, " ", "")
	unit := pricing.Unit("")
	switch {
	case strings.Contains(compact, "按秒") && xiaoFixedPlusSecond.MatchString(xiaoxiaoCompositeIntroPrice(description)):
		unit = pricing.Second
	case strings.Contains(compact, "不传参考视频不加收") && strings.Contains(compact, "按条计费") && strings.Contains(compact, "参考视频按秒另计"):
		unit = pricing.Request
	default:
		return zero, false
	}
	// Only text generation is enabled until the supplier confirms the exact
	// reference upload field names. Other modes remain available for review.
	var lines []string
	lines = append(lines, "视频（POST /v1/videos · "+map[pricing.Unit]string{pricing.Second: "按输出秒数", pricing.Request: "一口价"}[unit]+" ¥1/"+map[pricing.Unit]string{pricing.Second: "秒", pricing.Request: "次"}[unit]+"）。")
	for _, line := range strings.Split(description, "\n") {
		if strings.HasPrefix(line, "• 规格参数：") || strings.HasPrefix(line, "• 支持模式：") {
			lines = append(lines, line)
		}
	}
	lines = append(lines, "• 支持模式：文生视频。")
	c, ok := xiaoxiaoGenericPromptVideoContract(id, endpoint, params, strings.Join(lines, "\n"))
	if !ok {
		return zero, false
	}
	c.BillingUnit = unit
	return c, c.Valid()
}

func xiaoxiaoCompositeIntroPrice(description string) string {
	first, _, _ := strings.Cut(description, "\n")
	_, rest, ok := strings.Cut(first, "按秒 ")
	if !ok {
		return ""
	}
	price, _, _ := strings.Cut(rest, "，")
	return price
}

func xiaoxiaoCompositeVideoTariffs(e XiaoxiaoPriceEvidence) map[string]pricing.VideoTariff {
	parts := e.Components
	if len(parts) == 2 && parts[0].Quantity == "output_seconds" && parts[1].Quantity == "request" {
		t := pricing.VideoTariff{Unit: pricing.Second, Base: parts[0].Rate, RequestFee: parts[1].Rate}
		if t.Valid() && e.VideoContract != nil {
			out := map[string]pricing.VideoTariff{}
			for res := range e.VideoContract.Resolutions {
				out[res] = t
			}
			return out
		}
	}
	out := map[string]pricing.VideoTariff{}
	for _, part := range parts {
		if part.Resolution == "" {
			return nil
		}
		t := out[part.Resolution]
		t.Unit = pricing.Request
		switch part.Quantity {
		case "request":
			if t.Base != "" {
				return nil
			}
			t.Base = part.Rate
		case "reference_video_seconds":
			if t.ReferencePerSecond != "" {
				return nil
			}
			t.ReferencePerSecond = part.Rate
		default:
			return nil
		}
		out[part.Resolution] = t
	}
	for _, t := range out {
		if !t.Valid() {
			return nil
		}
	}
	return out
}

// A scalar ceiling is retained for the existing quote storage format. For
// second-based tariffs adding the fixed fee to the per-second ceiling safely
// covers every positive duration; the displayed estimate uses the exact sum.
func xiaoxiaoCompositeReserveRule(tariffs map[string]pricing.VideoTariff, resolutions []string, markup string) (pricing.Rule, bool) {
	var highest *big.Rat
	var unit pricing.Unit
	for _, res := range resolutions {
		t, ok := tariffs[strings.ToLower(res)]
		if !ok || !t.Valid() || unit != "" && unit != t.Unit {
			return pricing.Rule{}, false
		}
		unit = t.Unit
		base, _ := new(big.Rat).SetString(t.Base)
		if t.RequestFee != "" {
			fee, _ := new(big.Rat).SetString(t.RequestFee)
			base.Add(base, fee)
		}
		if highest == nil || base.Cmp(highest) > 0 {
			highest = base
		}
	}
	if highest == nil {
		return pricing.Rule{}, false
	}
	return xiaoxiaoCompositeRoundedRule(unit, highest, markup)
}

func xiaoxiaoCompositeRoundedRule(unit pricing.Unit, amount *big.Rat, markup string) (pricing.Rule, bool) {
	if unit == pricing.Second {
		return xiaoxiaoVideoReserveRule(amount.FloatString(6), markup)
	}
	if unit != pricing.Request {
		return pricing.Rule{}, false
	}
	if _, ok := normalizeXiaoxiaoMarkup(markup); !ok {
		return pricing.Rule{}, false
	}
	n := new(big.Rat).Mul(amount, xiaoxiaoMarkupFactor(markup))
	n.Mul(n, big.NewRat(1_000_000, 1))
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(n.Num(), n.Denom(), rem)
	if rem.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: new(big.Rat).SetFrac(q, big.NewInt(1_000_000)).FloatString(6)}
	_, err := pricing.Calculate(rule, pricing.Usage{})
	return rule, err == nil
}
