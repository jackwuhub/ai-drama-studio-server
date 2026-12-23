package models

import (
	"math/big"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

// CatalogRepriceSnapshot is one result from the current refresh round. Complete
// must be asserted by the fetcher from upstream completeness evidence, not by
// successful JSON parsing or an HTTP status alone. Never supply cached rows in
// place of a failed fetch.
type CatalogRepriceSnapshot struct {
	Snapshot  Snapshot
	Complete  bool
	QuoteOnly bool   // Coverage warning; may support positive quotes, never withdrawal.
	ReceiptID string // retained snapshot receipt, required for publication
	// QuotaPerUnit is optional for the binding scope (which has frozen
	// evidence). A second scope needs its own proven token denominator.
	QuotaPerUnit uint64
}

type CatalogRepriceStatus string

const (
	CatalogRepriceSkip      CatalogRepriceStatus = "skip"
	CatalogRepriceHold      CatalogRepriceStatus = "hold"
	CatalogRepriceUnchanged CatalogRepriceStatus = "unchanged"
	CatalogRepriceProposed  CatalogRepriceStatus = "proposed"
)

// CatalogRepriceReference is pricing evidence, never an execution or settlement
// binding. Rates are pre-markup and retain unknown cache dimensions as absent.
type CatalogRepriceReference struct {
	Scope, Group, CatalogVersion string
	FetchedAt                    time.Time
	Unit                         pricing.Unit
	Rates                        map[string]string
}

// CatalogRepriceDecision is an advisory event input. Proposed is NOT effective:
// it must not be published as a successful price change or written as a
// replacement UpstreamReference. Current price versions require the provider
// snapshot and execution group to match the offering and settlement contract.
type CatalogRepriceDecision struct {
	Status                CatalogRepriceStatus
	Reason                string
	OfferingID            string
	ConfigurationRevision int64
	Previous, Proposed    pricing.Rule
	Reference             CatalogRepriceReference
	// Withdrawal identifies the exact accepted binding observation. It is not
	// a replacement execution receipt or evidence of a verified net charge.
	Withdrawal *CatalogRepriceReference
	price      AICostUSDPricing
}

// PlanAICostCatalogReprice chooses the lowest comparable offer in the complete
// refresh round. This pure planner never activates a price version, changes a
// route, queries the provider, or edits settlement. expectedScopes must include
// the binding scope and every quote source participating in lowest-price
// comparison. A failed or missing source cannot be replaced by an old quote.
func PlanAICostCatalogReprice(current CurrentConfiguration, expectedScopes []string, snapshots []CatalogRepriceSnapshot) CatalogRepriceDecision {
	return planAICostCatalogReprice(current, expectedScopes, snapshots, false)
}

// Observed quotes do not establish catalog completeness or model removal.
// An explicit no-quote observation is advisory, never a price to publish.
func planAICostCatalogReprice(current CurrentConfiguration, expectedScopes []string, snapshots []CatalogRepriceSnapshot, observed bool) CatalogRepriceDecision {
	d := CatalogRepriceDecision{OfferingID: current.OfferingID, ConfigurationRevision: current.Revision}
	d.Status, d.Reason = CatalogRepriceSkip, "non_catalog_price"
	var source PriceSource
	if strictJSON(current.UpstreamReference, &source) != nil || source.Provider != "aicost" || source.CatalogVersion == "" || source.CatalogVersion == manualCatalogVersion {
		return d
	}
	d.Status, d.Reason = CatalogRepriceHold, "unsupported_current_pricing"
	markup, ok := CurrentPriceMarkup(current)
	if !ok || source.AICostBilling.QuotaPerUSD == 0 || source.AICostBilling.PointsPerUSD != AICostPointsPerYuan ||
		source.LedgerOnly ||
		!validIdentifier(source.ModelID, 200) || strictJSON(current.PricingRule, &d.Previous) != nil ||
		string(d.Previous.Unit) != current.BillingUnit || validateListingRule(d.Previous) != nil || d.Previous.Unit == pricing.Tiered {
		return d
	}
	// A source-less offer or an untrusted snapshot must not act as the authority
	// for a new billing unit. Requiring complete scopes also makes it impossible
	// to report a cheapest price while a participating catalog fetch failed.
	d.Reason = "incomplete_quote_round"
	scopes := make(map[string]bool, len(expectedScopes))
	for _, scope := range expectedScopes {
		if !validIdentifier(scope, 120) || scopes[scope] {
			return d
		}
		scopes[scope] = true
	}
	if !scopes[current.VerifiedChannelScope] || len(snapshots) != len(scopes) {
		return d
	}
	for _, input := range snapshots {
		s := input.Snapshot
		if !scopes[s.SourceScope] || (!observed && !input.Complete) || len(s.Models) == 0 || s.CatalogVersion == "" || s.CatalogVersion == manualCatalogVersion || s.FetchedAt.IsZero() {
			return d
		}
		delete(scopes, s.SourceScope)
	}
	var best AICostUSDPricing
	var reference CatalogRepriceReference
	var unit pricing.Unit
	var withdrawal *CatalogRepriceReference
	var inconclusiveComparison bool
	for _, input := range snapshots {
		s := input.Snapshot
		raw, exists := s.Models[source.ModelID]
		if !exists {
			if s.SourceScope == current.VerifiedChannelScope {
				d.Reason = "binding_catalog_missing_model"
				return d
			}
			continue
		}
		spec, err := decodeAICostPricingSpec(raw)
		if err != nil || spec.ID != source.ModelID {
			if observed && s.SourceScope != current.VerifiedChannelScope {
				inconclusiveComparison = true
				continue
			}
			d.Reason = "invalid_catalog_price"
			return d
		}
		candidateUnit := spec.billingUnit()
		if observed && candidateUnit != d.Previous.Unit {
			if s.SourceScope == current.VerifiedChannelScope {
				d.Reason = "binding_catalog_unit_unverified"
				return d
			}
			inconclusiveComparison = true
			continue
		}
		if candidateUnit != pricing.Request && candidateUnit != pricing.Second && candidateUnit != pricing.Token {
			d.Reason = "unsupported_catalog_price"
			return d
		}
		if unit != "" && candidateUnit != unit {
			d.Reason = "conflicting_catalog_units"
			return d
		}
		unit = candidateUnit
		if observed && s.SourceScope == current.VerifiedChannelScope && spec.explicitlyWithdrawsCatalogTariff(source.Group) {
			withdrawal = &CatalogRepriceReference{Scope: s.SourceScope, Group: source.Group,
				CatalogVersion: s.CatalogVersion, FetchedAt: s.FetchedAt, Unit: candidateUnit}
		}
		comparable := false
		for group := range spec.enabledGroups {
			if group == "auto" {
				continue // aggregator/dispatch policy, not a concrete quote
			}
			quota := input.QuotaPerUnit
			if quota == 0 && s.SourceScope == current.VerifiedChannelScope {
				quota = source.AICostBilling.QuotaPerUSD
			}
			price, err := spec.usdPricing(group, quota)
			if rate := price.comparisonRate(); err != nil || rate == nil || rate.Sign() <= 0 {
				if observed {
					continue
				}
				d.Reason = "invalid_catalog_price"
				return d
			}
			comparable = true
			if best.Unit() != "" {
				cmp := price.comparisonRate().Cmp(best.comparisonRate())
				if cmp > 0 || (cmp == 0 && (s.SourceScope > reference.Scope || (s.SourceScope == reference.Scope && group >= reference.Group))) {
					continue
				}
			}
			best = price
			reference = CatalogRepriceReference{Scope: s.SourceScope, Group: group, CatalogVersion: s.CatalogVersion, FetchedAt: s.FetchedAt, Unit: price.Unit()}
		}
		if !comparable && !observed {
			d.Reason = "missing_catalog_price"
			return d
		}
		if observed && !comparable && !spec.explicitlyWithdrawsCatalogTariff(source.Group) {
			inconclusiveComparison = true
		}
	}
	if best.Unit() == "" {
		d.Reason = "no_verified_comparable_quote"
		if withdrawal != nil && !inconclusiveComparison {
			d.Reason = "binding_catalog_tariff_explicitly_unavailable"
			d.Withdrawal = withdrawal
			if !source.supportsVerifiedActualCatalogBilling() {
				d.Reason = "binding_catalog_tariff_unavailable_actual_billing_unsupported"
			}
		}
		return d
	}
	proposed, err := best.pricingRuleForEstimate(AICostPointsPerYuan, aicostMarkupFactor(markup), true)
	if err != nil {
		d.Reason = "invalid_platform_price"
		return d
	}
	reference.Rates = make(map[string]string)
	best.appendUSDRates(reference.Rates)
	d.Reference = reference
	d.price = best
	d.Proposed = proposed
	d.Status, d.Reason = CatalogRepriceProposed, "price_version_requires_detached_reference"
	if sameCatalogPrices(d.Previous, proposed) {
		d.Status, d.Reason = CatalogRepriceUnchanged, ""
	}
	return d
}

// Only a narrowly recognized null tariff is evidence that the returned route
// does not offer a numeric estimate. An omitted quote, group, or model is not
// the same signal. Reject any other tariff dimensions, including numeric zero.
func (spec aicostPricingSpec) explicitlyWithdrawsCatalogTariff(group string) bool {
	switch spec.billingUnit() {
	case pricing.Request, pricing.Second:
	default:
		return false
	}
	if group == "auto" || !spec.enabledGroups[group] {
		return false
	}
	if string(spec.fields["model_price"]) != "null" {
		return false
	}
	for _, field := range []string{"model_ratio", "completion_ratio", "cache_ratio", "create_cache_ratio"} {
		if value := string(spec.fields[field]); value != "" && value != "null" {
			return false
		}
	}
	for _, raw := range spec.GroupModelPrices {
		if string(raw) != "null" {
			return false
		}
	}
	return true
}

// AICostCatalogPriceBasis is embedded in the immutable platform price version,
// alongside but deliberately separate from the preexisting execution basis.
// Rates are exact reduced rational yuan-per-unit (token: per token).
type AICostCatalogPriceBasis struct {
	ReceiptID      string       `json:"receipt_id"`
	Scope          string       `json:"scope"`
	Group          string       `json:"group"`
	ModelID        string       `json:"model_id"`
	CatalogVersion string       `json:"catalog_version"`
	Unit           pricing.Unit `json:"unit"`
	Fixed          string       `json:"fixed,omitempty"`
	Input          string       `json:"input,omitempty"`
	Output         string       `json:"output,omitempty"`
	CacheRead      string       `json:"cache_read,omitempty"`
	CacheWrite     string       `json:"cache_write,omitempty"`
}

func catalogPriceBasis(d CatalogRepriceDecision, receiptID, modelID string) *AICostCatalogPriceBasis {
	encode := func(v *big.Rat) string {
		if v == nil {
			return ""
		}
		return v.RatString()
	}
	p := d.price
	return &AICostCatalogPriceBasis{ReceiptID: receiptID, Scope: d.Reference.Scope, Group: d.Reference.Group, ModelID: modelID,
		CatalogVersion: d.Reference.CatalogVersion, Unit: p.unit, Fixed: encode(p.fixed), Input: encode(p.input), Output: encode(p.output), CacheRead: encode(p.cacheRead), CacheWrite: encode(p.cacheWrite)}
}

func (b *AICostCatalogPriceBasis) pricing(modelID string, unit pricing.Unit) (AICostUSDPricing, error) {
	var p AICostUSDPricing
	if b == nil || !validCatalogUUID(b.ReceiptID) || b.ModelID != modelID || b.Unit != unit ||
		!validIdentifier(b.Scope, 120) || !validIdentifier(b.Group, 200) || !validIdentifier(b.CatalogVersion, 256) {
		return p, ErrAICostPricing
	}
	p.unit = b.Unit
	for i, raw := range []string{b.Fixed, b.Input, b.Output, b.CacheRead, b.CacheWrite} {
		if raw == "" {
			continue
		}
		if len(raw) > 512 {
			return AICostUSDPricing{}, ErrAICostPricing
		}
		v, ok := new(big.Rat).SetString(raw)
		if !ok || v.Sign() < 0 || v.RatString() != raw || i < 3 && v.Sign() == 0 && i != 0 {
			return AICostUSDPricing{}, ErrAICostPricing
		}
		*[]**big.Rat{&p.fixed, &p.input, &p.output, &p.cacheRead, &p.cacheWrite}[i] = v
	}
	if ((unit == pricing.Request || unit == pricing.Second) && p.fixed != nil && p.input == nil && p.output == nil && p.cacheRead == nil && p.cacheWrite == nil) ||
		(unit == pricing.Token && p.fixed == nil && p.input != nil && p.output != nil) {
		return p, nil
	}
	return AICostUSDPricing{}, ErrAICostPricing
}

func sameCatalogPrices(a, b pricing.Rule) bool {
	if a.Unit != b.Unit {
		return false
	}
	fields := [][2]string{
		{a.PerRequest, b.PerRequest}, {a.PerImage, b.PerImage}, {a.PerSecond, b.PerSecond},
		{a.Per1000UncachedInput, b.Per1000UncachedInput}, {a.Per1000Output, b.Per1000Output},
		{a.Per1000CacheRead, b.Per1000CacheRead}, {a.Per1000CacheWrite, b.Per1000CacheWrite},
	}
	for _, field := range fields {
		if field[0] == field[1] {
			continue
		}
		x, y := aicostCatalogDecimal(field[0]), aicostCatalogDecimal(field[1])
		if x == nil || y == nil || x.Cmp(y) != 0 {
			return false // absent is not the same as zero
		}
	}
	return true
}
