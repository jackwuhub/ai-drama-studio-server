package models

import (
	"context"
	"encoding/json"
	"math/big"

	"ai-drama-studio-server/internal/pricing"
)

// ReadLegacyPriceForAdoption returns the exact retained price of an old
// price-only draft. A published, previously published or previously configured
// row cannot use this path. No catalog body is needed.
func ReadLegacyPriceForAdoption(ctx context.Context, db quoteReader, offeringID string) (string, CurrentConfiguration, error) {
	var p CurrentConfiguration
	var id string
	if !validCatalogUUID(offeringID) {
		return "", p, ErrCatalogInput
	}
	err := db.QueryRow(ctx, `SELECT p.id::text,p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope
		FROM public.model_offerings o
		JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		JOIN LATERAL (SELECT * FROM public.price_versions p WHERE offering_id=o.id AND version_no IS NOT NULL ORDER BY version_no DESC LIMIT 1) p ON true
		WHERE o.id=$1 AND o.status IN ('unpublished','draft') AND o.published_at IS NULL AND o.listed_at IS NULL
		AND p.retired_at IS NULL AND p.verified_channel_scope=o.channel_scope AND p.verified_channel_scope=s.source_scope
		AND s.fetch_status='succeeded' AND p.upstream_reference->>'provider'='aicost'
		AND p.upstream_reference->>'snapshot_id'=s.id::text AND p.upstream_reference->>'model_id'=o.upstream_model_id
		AND NOT EXISTS (SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=o.id)
		AND NOT EXISTS (SELECT 1 FROM public.model_capability_template_versions t WHERE t.offering_id=o.id OR t.model_id=public.offering_legacy_model_key(o.id))
		AND NOT EXISTS (SELECT 1 FROM public.model_activation_contracts a WHERE a.offering_id=o.id)
		AND NOT EXISTS (SELECT 1 FROM public.model_publication_reviews r WHERE r.offering_id=o.id)`, offeringID).
		Scan(&id, &p.BillingUnit, &p.PricingRule, &p.UpstreamReference, &p.VerifiedChannelScope)
	if err == nil {
		p.OfferingID = offeringID
	}
	return id, p, err
}

// CurrentPriceMarkup returns the operator-visible value and whether the
// billing conversion is pinned strongly enough for an in-place markup edit.
func CurrentPriceMarkup(c CurrentConfiguration) (string, bool) {
	var source PriceSource
	if strictJSON(c.UpstreamReference, &source) != nil || source.AICostBilling == nil {
		return "", false
	}
	markup := source.AICostBilling.MarkupPercent
	return markup, source.Provider == "aicost" && c.VerifiedChannelScope != "" && source.PriceMultiplier != "" &&
		aicostMarkupFactor(markup) != nil && len(source.AICostBilling.ChannelMarkups) == 0 && len(c.PricingRule) != 0
}

// OperatorPricePreview exposes normalized numbers only, never the stored
// supplier expression or catalog receipt. Both values are before markup.
type OperatorPricePreview struct {
	UpstreamRates *pricing.Rule              `json:"upstream_rates,omitempty"`
	TieredSample  *PublicTieredPriceEstimate `json:"tiered_sample,omitempty"`
	PointsPerYuan string                     `json:"points_per_yuan"`
}

func CurrentOperatorPricePreview(c CurrentConfiguration) *OperatorPricePreview {
	if _, ok := CurrentPriceMarkup(c); !ok {
		return nil
	}
	var source PriceSource
	if strictJSON(c.UpstreamReference, &source) != nil || source.LedgerOnly || VideoUpscaleResolution(source.ModelID) != "" {
		return nil
	}
	if source.CatalogActualOnly != nil {
		return nil // Do not resurrect the old estimate from execution evidence.
	}
	billing := *source.AICostBilling
	preview := &OperatorPricePreview{PointsPerYuan: AICostPointsPerYuan}
	if c.BillingUnit == string(pricing.Tiered) {
		billing.MarkupPercent, billing.PointsPerUSD = "0", "1"
		source.AICostBilling = &billing
		raw, err := json.Marshal(map[string]any{"scope": c.VerifiedChannelScope, "reference": source})
		if err == nil {
			preview.TieredSample = publicTieredPriceEstimate(publicModelRow{tieredSource: raw, priceVersionRule: c.PricingRule, upstreamModel: source.ModelID, constraints: c.ExecutionConstraints})
		}
		if preview.TieredSample == nil {
			return nil
		}
		return preview
	}
	price, err := currentAICostReferencePricing(source, pricing.Unit(c.BillingUnit))
	if err != nil || string(price.Unit()) != c.BillingUnit {
		return nil
	}
	if source.CatalogPriceBasis != nil {
		// Preserve unknown token dimensions in the preview for the same reason
		// the publication rule preserves them; absence is not free.
		rule, err := price.pricingRuleForEstimate("1", big.NewRat(1, 1), true)
		if err != nil {
			return nil
		}
		preview.UpstreamRates = &rule
		return preview
	}
	rule, err := price.pricingRuleForEstimate("1", big.NewRat(1, 1), false)
	if err != nil {
		return nil
	}
	preview.UpstreamRates = &rule
	return preview
}

// UpdateCurrentPriceMarkup uses the immutable evidence already pinned to the
// model. Neither the provider nor the optional catalog is consulted.
func UpdateCurrentPriceMarkup(c CurrentConfiguration, markup string) (CurrentConfiguration, error) {
	if _, ok := CurrentPriceMarkup(c); !ok {
		return CurrentConfiguration{}, ErrPriceDraftConflict
	}
	if aicostMarkupFactor(markup) == nil {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	var source PriceSource
	if strictJSON(c.UpstreamReference, &source) != nil {
		return CurrentConfiguration{}, ErrCatalogStorage
	}
	billing := *source.AICostBilling
	billing.MarkupPercent = aicostUSDDecimal(aicostCatalogDecimal(markup))
	return repriceCurrentAICost(c, source, billing)
}

// HasLegacyAICostConversion reports whether this stored price uses an old factor.
func HasLegacyAICostConversion(c CurrentConfiguration) bool {
	var source PriceSource
	return strictJSON(c.UpstreamReference, &source) == nil && source.Provider == "aicost" &&
		source.AICostBilling != nil && source.AICostBilling.PointsPerUSD != AICostPointsPerYuan
}

// NormalizeCurrentAICostPrice rebuilds a mutable current price from its pinned
// quote basis and original markup, replacing only the old FX conversion.
// Callers must prepare and save the new publication projection in a transaction.
func NormalizeCurrentAICostPrice(c CurrentConfiguration) (CurrentConfiguration, bool, error) {
	var source PriceSource
	if len(c.UpstreamReference) == 0 {
		return c, false, nil
	}
	if strictJSON(c.UpstreamReference, &source) != nil {
		return CurrentConfiguration{}, false, ErrCatalogStorage
	}
	if source.Provider != "aicost" || source.AICostBilling == nil || source.AICostBilling.PointsPerUSD == AICostPointsPerYuan {
		return c, false, nil
	}
	if c.VerifiedChannelScope == "" || source.PriceMultiplier == "" {
		return CurrentConfiguration{}, false, ErrPriceDraftConflict
	}
	next, err := repriceCurrentAICost(c, source, *source.AICostBilling)
	return next, err == nil, err
}

func repriceCurrentAICost(c CurrentConfiguration, source PriceSource, billing AICostBilling) (CurrentConfiguration, error) {
	var rule pricing.Rule
	if strictJSON(c.PricingRule, &rule) != nil || string(rule.Unit) != c.BillingUnit {
		return CurrentConfiguration{}, ErrCatalogStorage
	}
	billing.PointsPerUSD = AICostPointsPerYuan
	factor, err := billing.MarkupMultiplier(source.Group, source.PriceMultiplier)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	source.AICostBilling = &billing
	if source.CatalogActualOnly != nil {
		if !source.UsesActualCatalogBilling() {
			return CurrentConfiguration{}, ErrPriceDraftConflict
		}
		c.UpstreamReference, err = json.Marshal(source)
		return c, err
	}
	price, err := currentAICostReferencePricing(source, rule.Unit)
	if err != nil {
		// Deliberately unpriced media is display-only. It can still record
		// the operator's intended markup without inventing an executable rate.
		var spec aicostModelSpec
		if source.CatalogPriceBasis != nil || rule != (pricing.Rule{Unit: pricing.Tiered}) || json.Unmarshal(source.Specification, &spec) != nil || spec.BillingSource != "operator-unpriced-media" {
			return CurrentConfiguration{}, ErrPriceDraftConflict
		}
	} else if price.Unit() != rule.Unit {
		return CurrentConfiguration{}, ErrPriceDraftConflict
	} else if price.Unit() != pricing.Tiered {
		rule, err = price.pricingRuleForEstimate(AICostPointsPerYuan, factor, true)
		if err != nil {
			return CurrentConfiguration{}, ErrCatalogInput
		}
	}
	c.PricingRule, err = json.Marshal(rule)
	if err == nil {
		c.UpstreamReference, err = json.Marshal(source)
	}
	if err != nil {
		return CurrentConfiguration{}, ErrCatalogStorage
	}
	return c, nil
}

func currentAICostReferencePricing(source PriceSource, unit pricing.Unit) (AICostUSDPricing, error) {
	if source.CatalogPriceBasis != nil {
		return source.CatalogPriceBasis.pricing(source.ModelID, unit)
	}
	return DecodeAICostDispatchPricing(source.Specification, source.Group, source.AICostBilling.QuotaPerUSD, source.LedgerOnly)
}
