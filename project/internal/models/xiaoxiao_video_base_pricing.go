package models

import (
	"regexp"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
)

// Convert explicit base and surcharge quotes to the same catalog format used
// by operator previews. Each component retains its own billing unit.
func xiaoxiaoVideoBaseCatalogRates(base *XiaoxiaoVideoBasePricing) []XiaoxiaoAdvertisedRate {
	if base == nil {
		return nil
	}
	var rates []XiaoxiaoAdvertisedRate
	add := func(tier string, rule pricing.Rule) {
		unit, amount := "", ""
		switch rule.Unit {
		case pricing.Second:
			unit, amount = "per_second", rule.PerSecond
		case pricing.Request:
			unit, amount = "per_request", rule.PerRequest
		}
		if unit != "" && amount != "" {
			rates = append(rates, XiaoxiaoAdvertisedRate{Tier: tier, Dimension: "generation", Unit: unit, Rate: amount})
		}
	}
	if base.Base != nil {
		tier := base.FixedResolution
		if tier == "" {
			tier = "base"
		}
		add(tier, *base.Base)
	}
	tiers := make([]string, 0, len(base.ByResolution))
	for tier := range base.ByResolution {
		tiers = append(tiers, tier)
	}
	slices.Sort(tiers)
	for _, tier := range tiers {
		add(tier, base.ByResolution[tier])
	}
	if base.PerRequestFee != "" {
		rates = append(rates, XiaoxiaoAdvertisedRate{Tier: "base", Dimension: "request_fee", Unit: "per_request", Rate: base.PerRequestFee})
	}
	return rates
}

var (
	xiaoxiaoScopedRequestPrice    = regexp.MustCompile(`^([¥￥][0-9]+(?:\.[0-9]+)?/(?:次|条))（([0-9]{3,4}[pP])(?: 全能参考)? · [0-9]+–[0-9]+s 同价）$`)
	xiaoxiaoFixedNativeResolution = regexp.MustCompile(`固定原生 ([0-9]{3,4}[pP])`)
)

// Extract only explicit base prices. Reference surcharges remain separate.
// This projection never enables a model or changes an operator's settings.
func xiaoxiaoVideoBasePricing(e XiaoxiaoPriceEvidence, raw, description string) *XiaoxiaoVideoBasePricing {
	if len(e.ResolutionRates) > 0 {
		rates := make(map[string]pricing.Rule, len(e.ResolutionRates))
		for _, r := range e.ResolutionRates {
			if _, reason := xiaoxiaoEvidenceRate("¥"+r.PerSecond+"/秒", "秒", 1); reason != "" {
				return nil
			}
			rates[r.Resolution] = pricing.Rule{Unit: pricing.Second, PerSecond: r.PerSecond}
		}
		return &XiaoxiaoVideoBasePricing{ByResolution: rates}
	}
	components := xiaoxiaoVideoPriceComponents(raw, description)
	if len(components) == 2 && components[0].Quantity == "output_seconds" && components[1].Quantity == "request" {
		second, a := xiaoxiaoEvidenceRate("¥"+components[0].Rate+"/秒", "秒", 1)
		fee, b := xiaoxiaoEvidenceRate("¥"+components[1].Rate+"/次", "次", 1)
		if a == "" && b == "" {
			out := &XiaoxiaoVideoBasePricing{Base: &pricing.Rule{Unit: pricing.Second, PerSecond: second}, PerRequestFee: fee}
			if m := xiaoxiaoFixedNativeResolution.FindStringSubmatch(description); m != nil {
				out.FixedResolution = strings.ToLower(m[1])
			}
			return out
		}
		return nil
	}
	if len(components) > 0 {
		rates := map[string]pricing.Rule{}
		for _, c := range components {
			if c.Quantity == "request" && c.Resolution != "" {
				rate, reason := xiaoxiaoEvidenceRate("¥"+c.Rate+"/次", "次", 1)
				if reason != "" {
					return nil
				}
				rates[c.Resolution] = pricing.Rule{Unit: pricing.Request, PerRequest: rate}
			}
		}
		if len(rates) > 0 {
			return &XiaoxiaoVideoBasePricing{ByResolution: rates}
		}
		return nil
	}
	if match := xiaoxiaoScopedRequestPrice.FindStringSubmatch(raw); match != nil {
		rate, reason := xiaoxiaoEvidenceRate(match[1], strings.Split(match[1], "/")[1], 1)
		if reason == "" && xiaoxiaoVideoBasis.FindString(description) == "" &&
			strings.Contains(description, "一口价") && xiaoxiaoVideoClaimsAgree(description, rate, "次") {
			return &XiaoxiaoVideoBasePricing{FixedResolution: strings.ToLower(match[2]), Base: &pricing.Rule{Unit: pricing.Request, PerRequest: rate}}
		}
		return nil
	}
	if e.BaseRule != nil && (e.BaseRule.Unit == pricing.Second || e.BaseRule.Unit == pricing.Request) {
		return &XiaoxiaoVideoBasePricing{Base: e.BaseRule, FixedResolution: e.Resolution}
	}
	if native := xiaoxiaoFixedNativeResolution.FindStringSubmatch(description); native != nil {
		rate, reason := xiaoxiaoEvidenceRate(raw, "秒", 1)
		if reason == "" && !xiaoxiaoVideoBasis.MatchString(description) && xiaoxiaoVideoClaimsAgree(description, rate, "秒") {
			return &XiaoxiaoVideoBasePricing{FixedResolution: strings.ToLower(native[1]), Base: &pricing.Rule{Unit: pricing.Second, PerSecond: rate}}
		}
	}
	return nil
}

func xiaoxiaoVideoClaimsAgree(description, rate, unit string) bool {
	claims := xiaoxiaoPriceClaim.FindAllStringSubmatch(description, -1)
	if len(claims) == 0 || len(claims) != len(xiaoxiaoMoneyAmount.FindAllString(description, -1)) {
		return false
	}
	for _, claim := range claims {
		if claim[2] != unit && !(unit == "次" && claim[2] == "条") || !xiaoxiaoClaimMatches(claim[1], rate, 1) {
			return false
		}
	}
	return true
}
