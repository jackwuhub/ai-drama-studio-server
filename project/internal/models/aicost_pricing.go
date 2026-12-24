package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
)

var (
	ErrAICostPricing = errors.New("unsupported or invalid AICost catalog pricing")
	ErrAICostPoints  = errors.New("AICost price cannot be converted exactly to a points rule")
)

// AICost labels its RMB amounts as USD. New prices use one point per yuan.
// Historic task snapshots continue to use their locked billing inputs.
const AICostPointsPerYuan = "1"

// AICostBilling carries the locked billing inputs and operator-selected uplift.
// EvidenceReference identifies reconciled test evidence on legacy price paths.
type AICostBilling struct {
	Group             string            `json:"group"`
	QuotaPerUSD       uint64            `json:"quota_per_usd"`
	PointsPerUSD      string            `json:"points_per_usd"` // Legacy wire name; new configurations use AICostPointsPerYuan.
	EvidenceReference string            `json:"evidence_reference"`
	ChannelMarkups    map[string]string `json:"channel_markups,omitempty"`
	MarkupPercent     string            `json:"markup_percent,omitempty"`
}

func aicostMarkupFactor(percent string) *big.Rat {
	value := aicostCatalogDecimal(percent)
	if value == nil {
		return nil
	}
	return value.Add(value.Quo(value, big.NewRat(100, 1)), big.NewRat(1, 1))
}

func (b AICostBilling) pricingRule(raw json.RawMessage) (pricing.Rule, error) {
	if !validPublicText(b.EvidenceReference, 256, true) {
		return pricing.Rule{}, ErrAICostPricing
	}
	spec, err := decodeAICostPricingSpec(raw)
	if err != nil {
		return pricing.Rule{}, err
	}
	price, err := spec.usdPricing(b.Group, b.QuotaPerUSD)
	if err != nil {
		return pricing.Rule{}, err
	}
	if price.Unit() == pricing.Tiered {
		// Tiered can only be saved by the ledger-backed pricing path.
		return pricing.Rule{}, ErrAICostPricing
	}
	if len(b.ChannelMarkups) == 0 {
		return price.ToPricingRule(b.PointsPerUSD)
	}

	selected := aicostCatalogDecimal(b.ChannelMarkups[b.Group])
	if selected == nil {
		return pricing.Rule{}, ErrAICostPricing
	}
	for group, percent := range b.ChannelMarkups {
		if !spec.enabledGroups[group] || aicostCatalogDecimal(percent) == nil {
			return pricing.Rule{}, ErrAICostPricing
		}
	}

	uplift := selected.Quo(selected, big.NewRat(100, 1))
	uplift.Add(uplift, big.NewRat(1, 1))
	return price.toPricingRule(b.PointsPerUSD, uplift)
}

var aicostDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// AICostUSDPricing is an independently decoded catalog price or ledger-only
// billing marker for one group.
// Fixed rates are USD per billing unit, and token rates are USD per token.
// A nil cache rate means the catalog does not specify that dimension.
type AICostUSDPricing struct {
	unit                                        pricing.Unit
	fixed, input, output, cacheRead, cacheWrite *big.Rat
}

func (p AICostUSDPricing) Unit() pricing.Unit { return p.unit }

// DecodeAICostUSDPricing uses the raw model spec from an AICost snapshot. For
// token rules quotaPerUSD must be the positive, independently supplied USD
// denominator, for example from the upstream usage ledger's quota_per_unit.
// Fixed prices are already in USD, so they need no quota denominator. Tiered
// models require a denominator for ledger settlement, but have no local USD rate.
func DecodeAICostUSDPricing(raw json.RawMessage, group string, quotaPerUSD uint64) (AICostUSDPricing, error) {
	spec, err := decodeAICostPricingSpec(raw)
	if err != nil {
		return AICostUSDPricing{}, err
	}
	return spec.usdPricing(group, quotaPerUSD)
}

// DecodeAICostDispatchPricing accepts a ledger-only marker solely on an
// immutable, explicitly priced text contract. No catalog estimate is invented.
func DecodeAICostDispatchPricing(raw json.RawMessage, group string, quotaPerUSD uint64, ledgerOnly bool) (AICostUSDPricing, error) {
	if !ledgerOnly {
		return DecodeAICostUSDPricing(raw, group, quotaPerUSD)
	}
	_, groups, err := decodeLedgerOnlyText(raw)
	if err != nil || !groups[group] || quotaPerUSD == 0 {
		return AICostUSDPricing{}, ErrAICostPricing
	}
	return AICostUSDPricing{unit: pricing.Tiered}, nil
}

func (spec aicostModelSpec) ledgerOnlyText() bool {
	return spec.catalogType() == "language" && (slices.Contains(spec.EndpointTypes, "openai") || slices.Contains(spec.EndpointTypes, "anthropic") || spec.supportsResponses() || spec.supportsGeminiText())
}

func decodeLedgerOnlyText(raw []byte) (aicostModelSpec, map[string]bool, error) {
	var spec aicostModelSpec
	var fields map[string]json.RawMessage
	if len(raw) > MaxCatalogBytes || hasDuplicateJSONKeys(raw) || json.Unmarshal(raw, &fields) != nil {
		return spec, nil, ErrAICostPricing
	}
	// Ignore pricing data entirely, including unsupported extra rate dimensions.
	// Identity/routing fields must be unambiguous and still come from the pinned catalog.
	for key := range fields {
		switch canonical := strings.ToLower(key); canonical {
		case "model_name", "model_type", "supported_endpoint_types", "enable_groups":
			if key != canonical {
				return spec, nil, ErrAICostPricing
			}
		default:
			delete(fields, key)
		}
	}
	identity, _ := json.Marshal(fields)
	if json.Unmarshal(identity, &spec) != nil || !validIdentifier(spec.ID, 200) || !spec.ledgerOnlyText() {
		return spec, nil, ErrAICostPricing
	}
	groups := make(map[string]bool)
	for _, group := range spec.EnabledGroups {
		if validIdentifier(group, 200) && group != "auto" {
			groups[group] = true
		}
	}
	return spec, groups, nil
}

func (b AICostBilling) ledgerOnlyPricingRule(raw json.RawMessage, multiplier string) (pricing.Rule, string, error) {
	_, groups, err := decodeLedgerOnlyText(raw)
	if err != nil || b.MarkupPercent == "" || len(b.ChannelMarkups) != 0 {
		return pricing.Rule{}, "", ErrAICostPricing
	}
	group := ""
	for candidate := range groups {
		if group == "" || candidate < group {
			group = candidate
		}
	}
	if _, err := DecodeAICostDispatchPricing(raw, group, b.QuotaPerUSD, true); err != nil {
		return pricing.Rule{}, "", err
	}
	if rate := aicostCatalogDecimal(b.PointsPerUSD); rate == nil || rate.Sign() <= 0 {
		return pricing.Rule{}, "", ErrAICostPoints
	}
	if _, err := b.MarkupMultiplier(group, multiplier); err != nil {
		return pricing.Rule{}, "", err
	}
	return pricing.Rule{Unit: pricing.Tiered}, group, nil
}

// MarkupMultiplier returns the locked multiplier for the requested group.
func (b AICostBilling) MarkupMultiplier(group, fallback string) (*big.Rat, error) {
	percent, exists := b.ChannelMarkups[group]
	if b.MarkupPercent != "" {
		percent, exists = b.MarkupPercent, true
	}
	if exists {
		factor := aicostMarkupFactor(percent)
		if factor == nil {
			return nil, ErrAICostPricing
		}
		return factor, nil
	}
	factor := aicostCatalogDecimal(fallback)
	if factor == nil || factor.Sign() <= 0 {
		return nil, fmt.Errorf("%w: invalid price multiplier", ErrAICostPoints)
	}
	return factor, nil
}

// lowestPricingRule compares enabled group rates after markup. All ordinary
// token dimensions scale together, so the input rate determines their order.
// For a tiered model, it returns a ledger-only marker and a reference group.
func (b AICostBilling) lowestPricingRule(raw []byte, multiplier string) (pricing.Rule, string, error) {
	spec, err := decodeAICostPricingSpec(raw)
	if err != nil {
		return pricing.Rule{}, "", err
	}
	factor := aicostCatalogDecimal(multiplier)
	if factor == nil || factor.Sign() <= 0 {
		return pricing.Rule{}, "", fmt.Errorf("%w: invalid price multiplier", ErrAICostPoints)
	}

	for group, percent := range b.ChannelMarkups {
		if !spec.enabledGroups[group] || aicostCatalogDecimal(percent) == nil {
			return pricing.Rule{}, "", ErrAICostPricing
		}
		if _, err := spec.usdPricing(group, b.QuotaPerUSD); err != nil {
			return pricing.Rule{}, "", err
		}
	}
	if spec.billingUnit() == pricing.Tiered {
		// There is no comparable catalog amount. Choose a stable eligible group
		// for the price source, without claiming that it is the cheapest or the
		// group that will ultimately be used by the upstream request.
		group := ""
		for candidate := range spec.enabledGroups {
			if group == "" || candidate < group {
				group = candidate
			}
		}
		if group == "" {
			return pricing.Rule{}, "", ErrAICostPricing
		}
		if _, err := spec.usdPricing(group, b.QuotaPerUSD); err != nil {
			return pricing.Rule{}, "", err
		}
		if rate := aicostCatalogDecimal(b.PointsPerUSD); rate == nil || rate.Sign() <= 0 {
			return pricing.Rule{}, "", ErrAICostPoints
		}
		if _, err := b.MarkupMultiplier(group, multiplier); err != nil {
			return pricing.Rule{}, "", err
		}
		return pricing.Rule{Unit: pricing.Tiered}, group, nil
	}
	var bestGroup string
	var bestPrice AICostUSDPricing
	var bestRate, bestFactor *big.Rat
	for group := range spec.enabledGroups {
		price, err := spec.usdPricing(group, b.QuotaPerUSD)
		if err != nil {
			continue
		}
		rate := price.comparisonRate()
		groupFactor := factor
		if _, exists := b.ChannelMarkups[group]; exists || b.MarkupPercent != "" {
			groupFactor, err = b.MarkupMultiplier(group, multiplier)
			if err != nil {
				return pricing.Rule{}, "", err
			}
		}
		rate = new(big.Rat).Mul(rate, groupFactor)
		if bestRate != nil {
			order := rate.Cmp(bestRate)
			if order > 0 || (order == 0 && group >= bestGroup) {
				continue
			}
		}
		bestGroup, bestPrice, bestRate, bestFactor = group, price, rate, groupFactor
	}
	if bestRate == nil {
		return pricing.Rule{}, "", ErrAICostPricing
	}
	rule, err := bestPrice.pricingRuleForEstimate(b.PointsPerUSD, bestFactor, b.MarkupPercent != "")
	if err != nil {
		return pricing.Rule{}, "", err
	}
	return rule, bestGroup, nil
}

type aicostPricingSpec struct {
	aicostModelSpec
	GroupRatios      map[string]json.RawMessage `json:"group_ratios"`
	GroupModelPrices map[string]json.RawMessage `json:"group_model_prices"`
	fields           map[string]json.RawMessage
	enabledGroups    map[string]bool
}

func decodeAICostPricingSpec(raw json.RawMessage) (aicostPricingSpec, error) {
	var spec aicostPricingSpec
	if len(raw) > MaxCatalogBytes || hasDuplicateJSONKeys(raw) ||
		json.Unmarshal(raw, &spec.fields) != nil || json.Unmarshal(raw, &spec) != nil || !validIdentifier(spec.ID, 200) {
		return spec, ErrAICostPricing
	}
	for name, value := range spec.fields {
		lower := strings.ToLower(name)
		switch lower {
		case "model_name", "model_type", "enable_groups", "quota_type", "billing_mode", "billing_expr", "video_billing_unit",
			"group_ratios", "group_model_prices", "model_price", "model_ratio", "completion_ratio", "cache_ratio", "create_cache_ratio":
			if lower != name {
				return spec, ErrAICostPricing
			}
			continue
		}
		if string(value) == "null" || (name == "billing_source" && (string(value) == `"system"` || string(value) == `"manual"` || string(value) == `"operator-unpriced-media"`)) {
			continue
		}
		// Other pricing dimensions require an explicit interpretation before use.
		for _, word := range strings.FieldsFunc(lower, func(c rune) bool { return c == '_' || c == '-' }) {
			switch word {
			case "price", "prices", "pricing", "billing", "ratio", "ratios", "quota", "tier", "tiers", "tiered", "multiplier", "multipliers",
				"discount", "discounts", "surcharge", "surcharges", "condition", "conditions", "conditional", "currency", "multimodal":
				return spec, ErrAICostPricing
			}
		}
	}
	spec.enabledGroups = make(map[string]bool, len(spec.EnabledGroups))
	for _, group := range spec.EnabledGroups {
		if validIdentifier(group, 200) {
			spec.enabledGroups[group] = true
		}
	}
	return spec, nil
}

func (spec aicostPricingSpec) usdPricing(group string, quotaPerUSD uint64) (AICostUSDPricing, error) {
	unit := spec.billingUnit()
	if unit == "" || !spec.enabledGroups[group] {
		return AICostUSDPricing{}, ErrAICostPricing
	}
	if unit == pricing.Tiered {
		if quotaPerUSD == 0 {
			return AICostUSDPricing{}, ErrAICostPricing
		}
		return AICostUSDPricing{unit: unit}, nil
	}
	fields := spec.fields
	if unit != pricing.Token {
		if override, exists := spec.GroupModelPrices[group]; exists {
			fixed := aicostCatalogDecimal(string(override))
			if fixed == nil {
				return AICostUSDPricing{}, ErrAICostPricing
			}
			return AICostUSDPricing{unit: unit, fixed: fixed}, nil
		}
	}
	groupRatio := aicostCatalogDecimal(string(spec.GroupRatios[group]))
	if groupRatio == nil || groupRatio.Sign() <= 0 {
		return AICostUSDPricing{}, ErrAICostPricing
	}
	if unit != pricing.Token {
		base := aicostCatalogDecimal(string(fields["model_price"]))
		if base == nil || base.Sign() <= 0 {
			return AICostUSDPricing{}, ErrAICostPricing
		}
		return AICostUSDPricing{unit: unit, fixed: base.Mul(base, groupRatio)}, nil
	}

	if quotaPerUSD == 0 || len(spec.GroupModelPrices) != 0 {
		return AICostUSDPricing{}, ErrAICostPricing
	}
	input := aicostCatalogDecimal(string(fields["model_ratio"]))
	output := aicostCatalogDecimal(string(fields["completion_ratio"]))
	if input == nil || input.Sign() <= 0 || output == nil || output.Sign() <= 0 {
		return AICostUSDPricing{}, ErrAICostPricing
	}
	input.Mul(input, groupRatio).Quo(input, new(big.Rat).SetUint64(quotaPerUSD))
	out := AICostUSDPricing{unit: unit, input: input, output: output.Mul(output, input)}
	for _, cache := range []struct {
		field string
		rate  **big.Rat
	}{
		{"cache_ratio", &out.cacheRead},
		{"create_cache_ratio", &out.cacheWrite},
	} {
		raw := string(fields[cache.field])
		if raw == "" || raw == "null" {
			continue
		}
		ratio := aicostCatalogDecimal(raw)
		if ratio == nil {
			return AICostUSDPricing{}, ErrAICostPricing
		}
		*cache.rate = ratio.Mul(ratio, input)
	}
	return out, nil
}

// Token previews use this quota denominator. For a user-supplied denominator,
// multiply the preview rates by aicostPreviewQuotaPerUSD / actual quota per USD.
const aicostPreviewQuotaPerUSD = 500000

func aicostChannelPrices(raw json.RawMessage, enabledGroups []string, quotaPerUSD uint64) ([]AICostChannelPrice, string) {
	prices := make([]AICostChannelPrice, 0, len(enabledGroups))
	if len(enabledGroups) == 0 {
		return prices, ""
	}
	spec, specErr := decodeAICostPricingSpec(raw)
	if specErr != nil {
		return prices, ""
	}
	var bestRate *big.Rat
	var bestGroup string
	seen := make(map[string]struct{}, len(enabledGroups))
	for _, group := range enabledGroups {
		if _, duplicate := seen[group]; duplicate || !validIdentifier(group, 200) {
			continue
		}
		seen[group] = struct{}{}
		price, err := spec.usdPricing(group, quotaPerUSD)
		if err != nil {
			continue
		}
		channel := AICostChannelPrice{Group: group, USDRates: map[string]string{}}
		if price.Unit() == pricing.Tiered {
			prices = append(prices, channel)
			continue
		}
		if ratio := string(spec.GroupRatios[group]); aicostCatalogDecimal(ratio) != nil {
			channel.GroupRatio = ratio
		}
		_, channel.FixedOverride = spec.GroupModelPrices[group]
		price.appendUSDRates(channel.USDRates)
		prices = append(prices, channel)
		rate := price.comparisonRate()
		if bestRate == nil || rate.Cmp(bestRate) < 0 || (rate.Cmp(bestRate) == 0 && group < bestGroup) {
			bestRate, bestGroup = rate, group
		}
	}
	return prices, bestGroup
}

func (p AICostUSDPricing) comparisonRate() *big.Rat {
	if p.unit == pricing.Token {
		return p.input
	}
	return p.fixed
}

func (p AICostUSDPricing) appendUSDRates(rates map[string]string) {
	switch p.unit {
	case pricing.Request:
		rates["per_request"] = aicostUSDDecimal(p.fixed)
	case pricing.Second:
		rates["per_second"] = aicostUSDDecimal(p.fixed)
	case pricing.Token:
		for field, rate := range map[string]*big.Rat{
			"per_1000_uncached_input": p.input,
			"per_1000_output":         p.output,
			"per_1000_cache_read":     p.cacheRead,
			"per_1000_cache_write":    p.cacheWrite,
		} {
			if rate != nil {
				rates[field] = aicostUSDDecimal(new(big.Rat).Mul(rate, big.NewRat(1000, 1)))
			}
		}
	}
}

func aicostUSDDecimal(rate *big.Rat) string {
	// Up to three ratios have at most 58 fractional digits each. At the preview
	// denominator, converting to per 1,000 tokens adds at most three digits.
	return strings.TrimRight(strings.TrimRight(rate.FloatString(177), "0"), ".")
}

func aicostCatalogDecimal(value string) *big.Rat {
	if len(value) > 60 || !aicostDecimal.MatchString(value) {
		return nil
	}
	rate, _ := new(big.Rat).SetString(value)
	return rate
}

// CalculateUSD returns the exact catalog cost as a fresh rational. Token usage
// must already be split into disjoint uncached, output, read and write counts.
func (p AICostUSDPricing) CalculateUSD(usage pricing.Usage) (*big.Rat, error) {
	var requests, seconds, input, output, cacheRead, cacheWrite *big.Rat
	switch p.unit {
	case pricing.Request:
		requests = p.fixed
	case pricing.Second:
		seconds = p.fixed
	case pricing.Token:
		input, output, cacheRead, cacheWrite = p.input, p.output, p.cacheRead, p.cacheWrite
	default:
		return nil, ErrAICostPricing
	}
	if usage.Images != 0 {
		return nil, pricing.ErrUsage
	}
	total := new(big.Rat)
	for _, item := range []struct {
		count uint64
		rate  *big.Rat
	}{
		{usage.Requests, requests}, {usage.Seconds, seconds},
		{usage.UncachedInput, input}, {usage.Output, output},
		{usage.CacheRead, cacheRead}, {usage.CacheWrite, cacheWrite},
	} {
		if item.count == 0 {
			continue
		}
		if item.rate == nil {
			return nil, pricing.ErrUsage
		}
		total.Add(total, new(big.Rat).Mul(item.rate, new(big.Rat).SetUint64(item.count)))
	}
	return total, nil
}

// ToPricingRule applies an explicitly supplied positive decimal points-per-USD
// rate. Every required dimension must have a catalog rate. Values outside the
// platform's six-decimal point format fail instead of being rounded.
func (p AICostUSDPricing) ToPricingRule(pointsPerUSD string) (pricing.Rule, error) {
	return p.toPricingRule(pointsPerUSD, big.NewRat(1, 1))
}

func (p AICostUSDPricing) toPricingRule(pointsPerUSD string, uplift *big.Rat) (pricing.Rule, error) {
	return p.pricingRuleForEstimate(pointsPerUSD, uplift, false)
}

func (p AICostUSDPricing) pricingRuleForEstimate(pointsPerUSD string, uplift *big.Rat, roundEstimate bool) (pricing.Rule, error) {
	rate := aicostCatalogDecimal(pointsPerUSD)
	if rate == nil || rate.Sign() <= 0 {
		return pricing.Rule{}, ErrAICostPoints
	}
	rate.Mul(rate, uplift)
	rule := pricing.Rule{Unit: p.unit}
	type dimension struct {
		usd    *big.Rat
		points *string
	}
	var prices []dimension
	switch p.unit {
	case pricing.Request:
		prices = append(prices, dimension{p.fixed, &rule.PerRequest})
	case pricing.Second:
		prices = append(prices, dimension{p.fixed, &rule.PerSecond})
	case pricing.Token:
		rate.Mul(rate, big.NewRat(1000, 1))
		prices = append(prices,
			dimension{p.input, &rule.Per1000UncachedInput},
			dimension{p.output, &rule.Per1000Output},
			dimension{p.cacheRead, &rule.Per1000CacheRead},
			dimension{p.cacheWrite, &rule.Per1000CacheWrite},
		)
	default:
		return pricing.Rule{}, ErrAICostPricing
	}
	for _, price := range prices {
		if price.usd == nil {
			// Global-markup prices are catalog estimates. Preserve unknown cache
			// dimensions rather than inventing a free or fallback rate.
			if roundEstimate && p.unit == pricing.Token {
				continue
			}
			return pricing.Rule{}, fmt.Errorf("%w: missing catalog dimension", ErrAICostPoints)
		}
		points := new(big.Rat).Mul(price.usd, rate)
		micro := new(big.Rat).Mul(points, big.NewRat(1_000_000, 1))
		if !micro.IsInt() {
			if !roundEstimate {
				return pricing.Rule{}, fmt.Errorf("%w: exceeds six decimal places", ErrAICostPoints)
			}
			// Round the balance check upward. Final settlement uses the ledger
			// amount and truncates only at the wallet precision boundary.
			units := new(big.Int).Quo(micro.Num(), micro.Denom())
			units.Add(units, big.NewInt(1))
			points.SetFrac(units, big.NewInt(1_000_000))
		}
		*price.points = points.FloatString(6)
	}
	if err := validateListingRule(rule); err != nil {
		return pricing.Rule{}, fmt.Errorf("%w: exceeds platform price bounds", ErrAICostPoints)
	}
	return rule, nil
}

func validateListingRule(rule pricing.Rule) error {
	if rule.Unit == pricing.Tiered {
		if rule.IsTiered() {
			return nil
		}
		return pricing.ErrRule
	}
	// This local copy exists only to validate the shape and known rates. The
	// saved rule retains omitted fields; charging still validates it strictly.
	if rule.Unit == pricing.Token && rule.Per1000000Input == "" && rule.Per1000000Output == "" {
		if rule.Per1000CacheRead == "" {
			rule.Per1000CacheRead = "0"
		}
		if rule.Per1000CacheWrite == "" {
			rule.Per1000CacheWrite = "0"
		}
	}
	_, err := pricing.Calculate(rule, pricing.Usage{})
	return err
}
