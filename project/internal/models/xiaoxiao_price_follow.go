package models

import (
	"encoding/json"
	"math/big"
	"reflect"
	"regexp"
	"strings"

	"ai-drama-studio-server/internal/pricing"
)

const (
	XiaoxiaoPriceFixed  = "fixed"
	XiaoxiaoPriceFollow = "follow"
)

type XiaoxiaoPricePolicyInput struct {
	Mode                    string  `json:"mode,omitempty"`
	MarkupPercent           *string `json:"markup_percent,omitempty"`
	ExpectedRevision        int64   `json:"expected_revision"`
	ExpectedConfigToken     string  `json:"expected_config_token"`
	ExpectedCatalogSequence int64   `json:"expected_catalog_sequence,omitempty"`
}

// XiaoxiaoPricePolicy is operator-only. PricingRule is the currently saved
// sale rule; CostReference is normalized CNY reference evidence in matching
// units, never a sale price or settlement input.
type XiaoxiaoPricePolicy struct {
	CompositeVideo          bool                           `json:"composite_video,omitempty"`
	Components              []XiaoxiaoPriceComponent       `json:"components,omitempty"`
	ProvisionalBaseRule     *pricing.Rule                  `json:"provisional_base_rule,omitempty"`
	ProvisionalPrice        bool                           `json:"provisional_price,omitempty"`
	Mode                    string                         `json:"mode"`
	MarkupPercent           string                         `json:"markup_percent,omitempty"`
	Status                  string                         `json:"status"`
	Reason                  string                         `json:"reason,omitempty"`
	CatalogSnapshotID       string                         `json:"catalog_snapshot_id,omitempty"`
	CatalogSequence         int64                          `json:"catalog_sequence,omitempty"`
	RawPrice                string                         `json:"raw_price,omitempty"`
	EvidenceReason          string                         `json:"evidence_reason,omitempty"`
	MatchIssue              string                         `json:"match_issue,omitempty"`
	ResolutionRates         []XiaoxiaoResolutionRate       `json:"resolution_rates,omitempty"`
	VideoBasePricing        *XiaoxiaoVideoBasePricing      `json:"video_base_pricing,omitempty"`
	ReferenceVideoPricing   *XiaoxiaoReferenceVideoPricing `json:"reference_video_pricing,omitempty"`
	AdvertisedBaseRule      *pricing.Rule                  `json:"advertised_base_rule,omitempty"`
	AdvertisedRates         []XiaoxiaoAdvertisedRate       `json:"advertised_rates,omitempty"`
	CatalogRateEstimates    []XiaoxiaoCatalogRateEstimate  `json:"catalog_rate_estimates,omitempty"`
	CostReference           *pricing.Rule                  `json:"cost_reference,omitempty"`
	CanSetMarkup            bool                           `json:"can_set_markup"`
	CanApplyMarkup          bool                           `json:"can_apply_markup"`
	Revision                int64                          `json:"revision"`
	ConfigToken             string                         `json:"config_token"`
	PricingRule             *pricing.Rule                  `json:"pricing_rule,omitempty"`
	PinnedCostReference     *pricing.Rule                  `json:"pinned_cost_reference,omitempty"`
	PinnedCatalogSnapshotID string                         `json:"pinned_catalog_snapshot_id,omitempty"`
	PinnedCatalogSequence   int64                          `json:"pinned_catalog_sequence,omitempty"`
}

// XiaoxiaoCatalogRateEstimate is a per-unit calculation from the public
// directory. It is neither a quote, a charge limit, nor a settlement input.
type XiaoxiaoCatalogRateEstimate struct {
	Tier      string `json:"tier"`
	Dimension string `json:"dimension"`
	Unit      string `json:"unit"`
	Threshold string `json:"threshold,omitempty"`
	Qualifier string `json:"qualifier,omitempty"`
	Points    string `json:"points"`
}

// XiaoxiaoCatalogRateEstimates applies the same exact percentage to each
// explicit rate without changing its condition, unit, or basis. It preserves
// the full decimal product; posting precision belongs to final settlement.
func XiaoxiaoCatalogRateEstimates(evidence XiaoxiaoPriceEvidence, markup string) []XiaoxiaoCatalogRateEstimate {
	if _, ok := normalizeXiaoxiaoMarkup(markup); !ok {
		return nil
	}
	factor := xiaoxiaoMarkupFactor(markup)
	var result []XiaoxiaoCatalogRateEstimate
	rates := evidence.CatalogRates
	// Older observations predate catalog_rates. Recover display-only video
	// quotations from a complete, unambiguous resolution schedule. This never
	// creates a billing rule or overrides a recorded price conflict.
	if len(rates) == 0 {
		for _, rate := range xiaoxiaoResolutionDisplayRates(evidence) {
			rates = append(rates, XiaoxiaoAdvertisedRate{Tier: rate.Resolution, Dimension: "generation", Unit: "per_second", Rate: rate.PerSecond})
		}
	}
	for _, row := range rates {
		if !xiaoxiaoAdvertisedDecimal.MatchString(row.Rate) {
			continue
		}
		amount, _ := new(big.Rat).SetString(row.Rate)
		points := strings.TrimRight(strings.TrimRight(amount.Mul(amount, factor).FloatString(20), "0"), ".") // 12 source + 8 markup fractional places.
		result = append(result, XiaoxiaoCatalogRateEstimate{Tier: row.Tier, Dimension: row.Dimension, Unit: row.Unit,
			Threshold: row.Threshold, Qualifier: row.Qualifier, Points: points})
	}
	return result
}

func xiaoxiaoResolutionDisplayRates(evidence XiaoxiaoPriceEvidence) []XiaoxiaoResolutionRate {
	if evidence.Reason == "description_price_conflict" || evidence.Reason == "ambiguous_price" || evidence.Reason == "pricing_basis_changed" || evidence.Reason == "resolution_rate_changed" {
		return nil
	}
	if len(evidence.ResolutionRates) != 0 {
		return evidence.ResolutionRates
	}
	// Some older observations stored only raw_price. Require the entire
	// quotation to parse as distinct resolution rates before displaying it.
	parsed, reason, ok := xiaoxiaoResolutionEvidence(evidence.RawPrice, "")
	if !ok || reason != "" {
		return nil
	}
	return parsed
}

var xiaoxiaoMarkupPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,4})(\.[0-9]{1,6})?$`)

// An omitted price edit is independent of the stored mode. Every explicit
// price edit must instead be a percentage that authorizes following.
func requestedXiaoxiaoMarkup(mode string, markup *string, manual *pricing.Rule) (string, error) {
	if manual != nil || mode != "" && mode != XiaoxiaoPriceFollow || mode == XiaoxiaoPriceFollow && markup == nil {
		return "", ErrCatalogInput
	}
	if markup == nil {
		return "", nil
	}
	percent, valid := normalizeXiaoxiaoMarkup(*markup)
	if !valid {
		return "", ErrCatalogInput
	}
	return percent, nil
}

func normalizeXiaoxiaoMarkup(s string) (string, bool) {
	if !xiaoxiaoMarkupPattern.MatchString(s) {
		return "", false
	}
	v, ok := new(big.Rat).SetString(s)
	if !ok || v.Cmp(big.NewRat(10000, 1)) > 0 {
		return "", false
	}
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s, true
}

func xiaoxiaoMarkupFactor(markup string) *big.Rat {
	factor, _ := new(big.Rat).SetString(markup)
	return factor.Add(factor.Quo(factor, big.NewRat(100, 1)), big.NewRat(1, 1))
}

func xiaoxiaoFollowRule(base pricing.Rule, markup string) (pricing.Rule, bool) {
	if _, ok := normalizeXiaoxiaoMarkup(markup); !ok {
		return pricing.Rule{}, false
	}
	if base.Unit != pricing.Request && base.Unit != pricing.Second && base.Unit != pricing.Token && base.Unit != pricing.Image {
		return pricing.Rule{}, false
	}
	if _, err := pricing.Calculate(base, pricing.Usage{}); err != nil {
		return pricing.Rule{}, false
	}
	factor := xiaoxiaoMarkupFactor(markup)
	result := base
	media := base.MediaPrices
	result.MediaPrices = nil
	if base.IsTwoRateToken() || base.IsFourRateMillionToken() {
		fields := []*string{&result.Per1000000Input, &result.Per1000000Output}
		if base.IsFourRateMillionToken() {
			fields = []*string{&result.Per1000000UncachedInput, &result.Per1000000Output, &result.Per1000000CacheRead, &result.Per1000000CacheWrite}
		}
		for _, dst := range fields {
			if *dst == "" {
				continue
			}
			amount, _ := new(big.Rat).SetString(*dst)
			amount.Mul(amount, factor)
			decimal := amount.FloatString(14)
			if exact, _ := new(big.Rat).SetString(decimal); exact.Cmp(amount) != 0 {
				return pricing.Rule{}, false
			}
			*dst = strings.TrimRight(strings.TrimRight(decimal, "0"), ".")
		}
	} else {
		markUpLegacyXiaoxiaoRates(&result, factor)
	}
	if media != nil {
		prices := &pricing.MediaPrices{Fields: append([]string(nil), media.Fields...)}
		if media.DefaultRate != "" {
			rate := pricing.Rule{Unit: pricing.Request, PerRequest: media.DefaultRate}
			markUpLegacyXiaoxiaoRates(&rate, factor)
			prices.DefaultRate = rate.PerRequest
		}
		for _, row := range media.Rows {
			rate := pricing.Rule{Unit: pricing.Request, PerRequest: row.Rate}
			markUpLegacyXiaoxiaoRates(&rate, factor)
			prices.Rows = append(prices.Rows, pricing.MediaPriceRow{Values: row.Values, Rate: rate.PerRequest})
		}
		result.MediaPrices = prices
	}
	if base.AdditivePrices != nil {
		result.AdditivePrices = &pricing.AdditivePrices{}
		for _, dimension := range base.AdditivePrices.Dimensions {
			d := pricing.AdditiveDimension{Field: dimension.Field, Unit: dimension.Unit}
			if dimension.Rate != "" {
				rate := pricing.Rule{Unit: pricing.Request, PerRequest: dimension.Rate}
				markUpLegacyXiaoxiaoRates(&rate, factor)
				d.Rate = rate.PerRequest
			}
			if len(dimension.Rates) > 0 {
				d.Rates = map[string]string{}
				for value, amount := range dimension.Rates {
					rate := pricing.Rule{Unit: pricing.Request, PerRequest: amount}
					markUpLegacyXiaoxiaoRates(&rate, factor)
					d.Rates[value] = rate.PerRequest
				}
			}
			result.AdditivePrices.Dimensions = append(result.AdditivePrices.Dimensions, d)
		}
	}
	if _, err := pricing.Calculate(result, pricing.Usage{}); err != nil {
		return pricing.Rule{}, false
	}
	return result, true
}

func markUpLegacyXiaoxiaoRates(result *pricing.Rule, factor *big.Rat) {
	for _, dst := range []*string{&result.PerRequest, &result.PerSecond, &result.PerImage,
		&result.Per1000UncachedInput, &result.Per1000Output, &result.Per1000CacheRead, &result.Per1000CacheWrite} {
		if *dst == "" {
			continue
		}
		amount, _ := new(big.Rat).SetString(*dst)
		amount.Mul(amount, factor)
		micro := amount.Mul(amount, big.NewRat(1_000_000, 1))
		units := new(big.Int).Quo(micro.Num(), micro.Denom())
		*dst = strings.TrimRight(strings.TrimRight(new(big.Rat).SetFrac(units, big.NewInt(1_000_000)).FloatString(6), "0"), ".")
	}
}

func equalXiaoxiaoRules(a, b pricing.Rule) bool {
	// Formatting variations from operator-entered decimal strings are not price
	// changes; compare valid rules after trimming insignificant fractional zeros.
	a, ok := xiaoxiaoFollowRule(a, "0")
	if !ok {
		return false
	}
	b, ok = xiaoxiaoFollowRule(b, "0")
	return ok && reflect.DeepEqual(a.MillionTokenRates(), b.MillionTokenRates())
}

func xiaoxiaoPolicyRule(raw json.RawMessage) *pricing.Rule {
	var r pricing.Rule
	if strictJSON(raw, &r) != nil {
		return nil
	}
	return &r
}
