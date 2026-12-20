package models

import (
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
)

const (
	tieredReferenceTokens = 1_000_000
	tieredSpace           = `[ \t\r\n]*`
	tieredDecimal         = `(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,12})?`
)

// Match the entire admin preview grammar, including both branches, all cache
// dimensions and any service suffixes. Nothing in the source is executable.
func tieredTokens(tokens ...string) string { return strings.Join(tokens, tieredSpace) }

func tieredBranch(capture bool) string {
	input, output := tieredDecimal, tieredDecimal
	if capture {
		input, output = "("+input+")", "("+output+")"
	}
	return tieredTokens(`tier`, `\(`, `"[\p{L}\p{N}_-]{1,48}"`, `,`, `p`, `\*`, input, `\+`, `c`, `\*`, output,
		`\+`, `cr`, `\*`, tieredDecimal, `\+`, `cc`, `\*`, tieredDecimal, `\)`)
}

var (
	tieredBase = regexp.MustCompile(`^` + tieredTokens(`\(`, `len`, `(<=?)`, `([1-9][0-9]{0,11})`, `\?`,
		tieredBranch(true), `:`, tieredBranch(false), `\)`))
	tieredService = regexp.MustCompile(`^` + tieredTokens(`\*`, `\(`, `param`, `\(`, `"service_tier"`, `\)`, `==`,
		`"(priority|\x{200B}priority|fast|ultrafast)"`, `\?`, `(`+tieredDecimal+`)`, `:`, `1`, `\)`))
)

type tieredLowerReference struct {
	inclusive     bool
	threshold     uint64
	input, output *big.Rat
}

func parseTieredLowerReference(expression string) (tieredLowerReference, bool) {
	var result tieredLowerReference
	if len(expression) > 2048*3 || !utf8.ValidString(expression) {
		return result, false
	}
	// The browser limits UTF-16 code units, not UTF-8 bytes or runes.
	length := 0
	for _, r := range expression {
		length++
		if r > 0xffff {
			length++
		}
	}
	if length > 2048 {
		return result, false
	}
	trim := func(s string) string { return strings.TrimLeft(s, " \t\r\n") }
	expression = trim(expression)
	match := tieredBase.FindStringSubmatch(expression)
	if match == nil {
		return result, false
	}
	remaining := trim(expression[len(match[0]):])
	serviceProduct := make(map[string]float64)
	for remaining != "" {
		term := tieredService.FindStringSubmatch(remaining)
		if term == nil {
			return result, false
		}
		factor, _ := strconv.ParseFloat(term[2], 64)
		if previous, exists := serviceProduct[term[1]]; exists {
			factor *= previous
		}
		if factor <= 0 || math.IsInf(factor, 0) {
			return result, false
		}
		serviceProduct[term[1]] = factor
		remaining = trim(remaining[len(term[0]):])
	}
	result.inclusive = match[1] == "<="
	result.threshold, _ = strconv.ParseUint(match[2], 10, 64)
	result.input = aicostCatalogDecimal(match[3])
	result.output = aicostCatalogDecimal(match[4])
	return result, true
}

func publicTieredPriceEstimate(row publicModelRow) *PublicTieredPriceEstimate {
	if len(row.tieredSource) == 0 || len(row.tieredSource) > MaxCatalogBytes || hasDuplicateJSONKeys(row.tieredSource) {
		return nil
	}
	var origin struct {
		Scope     string      `json:"scope"`
		Reference PriceSource `json:"reference"`
	}
	var rule map[string]string
	if strictJSON(row.priceVersionRule, &rule) != nil || hasDuplicateJSONKeys(row.priceVersionRule) || len(rule) != 1 || rule["unit"] != string(pricing.Tiered) ||
		strictJSON(row.tieredSource, &origin) != nil || !validIdentifier(origin.Scope, 120) {
		return nil
	}
	source := origin.Reference
	billing := source.AICostBilling
	if source.Provider != "aicost" || source.ModelID != row.upstreamModel || !validCatalogUUID(source.SnapshotID) ||
		billing == nil || billing.QuotaPerUSD == 0 || billing.MarkupPercent != "" && len(billing.ChannelMarkups) > 0 {
		return nil
	}
	pointsPerUnit := aicostCatalogDecimal(billing.PointsPerUSD) // Legacy name; currently 1 point per RMB billed.
	if pointsPerUnit == nil || pointsPerUnit.Sign() <= 0 {
		return nil
	}
	spec, err := decodeAICostPricingSpec(source.Specification)
	if err != nil || spec.ID != source.ModelID || spec.capability() != "text" || spec.billingUnit() != pricing.Tiered {
		return nil
	}
	var expression string
	if json.Unmarshal(spec.BillingExpr, &expression) != nil {
		return nil
	}
	lower, ok := parseTieredLowerReference(expression)
	if !ok {
		return nil
	}
	var locked struct {
		MaxOutput uint64 `json:"activation_max_output_tokens"`
		Billing   struct {
			Group       string `json:"group"`
			QuotaPerUSD uint64 `json:"quota_per_usd"`
		} `json:"aicost_billing"`
	}
	if strictJSON(row.constraints, &locked) != nil || hasDuplicateJSONKeys(row.constraints) ||
		locked.Billing.QuotaPerUSD != billing.QuotaPerUSD || !spec.enabledGroups[locked.Billing.Group] ||
		!MatchesAICostExitScope(origin.Scope, "text", locked.Billing.Group) {
		return nil
	}
	maxInput, maxOutput := uint64(tieredReferenceTokens), locked.MaxOutput
	if maxOutput == 0 {
		maximum, err := textMaximumUsage(row.constraints)
		if err != nil {
			return nil
		}
		maxInput, maxOutput = maximum.UncachedInput, maximum.Output
	}
	var estimate PublicTieredPriceEstimate
	for _, requests := range [...]uint64{10, 20, 100, 1000, 200_000} {
		output := tieredReferenceTokens / 5 / requests
		input := 4 * output
		if input <= maxInput && output <= maxOutput && (input < lower.threshold || lower.inclusive && input == lower.threshold) {
			estimate = PublicTieredPriceEstimate{InputTokensPerRequest: input, OutputTokensPerRequest: output, Requests: requests}
			break
		}
	}
	if estimate.Requests == 0 {
		return nil
	}
	// With len = uncached input, default service (all suffixes are 1), and
	// zero cache, the per-million catalog coefficients use this exact mix.
	// The locked quota denominator is already a ledger conversion; do not
	// divide the catalog's per-million reference coefficients by it again.
	usage := func(tokens uint64, rate *big.Rat) *big.Rat {
		return new(big.Rat).Mul(rate, big.NewRat(int64(tokens*estimate.Requests), tieredReferenceTokens))
	}
	base := usage(estimate.InputTokensPerRequest, lower.input)
	base.Add(base, usage(estimate.OutputTokensPerRequest, lower.output)).Mul(base, pointsPerUnit)
	if base.Sign() <= 0 {
		return nil
	}
	var best *big.Rat
	for group := range spec.enabledGroups {
		if group == "auto" || !MatchesAICostExitScope(origin.Scope, "text", group) ||
			len(billing.ChannelMarkups) > 0 && group != locked.Billing.Group {
			continue
		}
		// Under uniform markup a contract's group can be just a placeholder:
		// dispatch selects a credential, not the upstream group. Under legacy
		// per-group markup settlement selects the markup from the locked group.
		if _, override := spec.GroupModelPrices[group]; override {
			continue // No documented interaction between a fixed override and the expression.
		}
		ratio := tieredGroupRatio(spec.GroupRatios[group])
		markup, err := billing.MarkupMultiplier(group, source.PriceMultiplier)
		if ratio == nil || ratio.Sign() <= 0 || err != nil {
			continue
		}
		adjusted := new(big.Rat).Mul(base, ratio)
		adjusted.Mul(adjusted, markup)
		if adjusted.Sign() > 0 && (best == nil || adjusted.Cmp(best) < 0) {
			best = adjusted
		}
	}
	if best == nil {
		return nil
	}
	// Expose only a positive, bounded public decimal, rounded for display once
	// after selection. This is not per-request settlement rounding.
	estimate.Points = strings.TrimRight(strings.TrimRight(best.FloatString(6), "0"), ".")
	if estimate.Points == "0" || !validPoints(estimate.Points) {
		return nil
	}
	return &estimate
}

func tieredGroupRatio(raw json.RawMessage) *big.Rat {
	value := string(raw)
	if len(value) > 0 && value[0] == '"' && json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return aicostCatalogDecimal(value)
}
