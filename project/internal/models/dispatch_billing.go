package models

import (
	"math/big"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

const (
	BillingProviderLedger = "provider_ledger"
	BillingResponseUsage  = "response_usage"
)

// Opt into response billing only while creating a fresh immutable catalog-backed
// image price. An explicit choice, older price or unverified media is unchanged.
func defaultNewCatalogResponseBilling(source *PriceSource, capability string, rule pricing.Rule) {
	if source.Provider != "aicost" || source.BillingMode != "" || source.CatalogVersion == "" ||
		source.CatalogVersion == manualCatalogVersion || source.LedgerOnly || source.CatalogActualOnly != nil ||
		source.AICostBilling == nil || source.AICostBilling.QuotaPerUSD == 0 || rule.Unit != pricing.Request ||
		(capability != "image_generation" && capability != "image_edit") {
		return
	}
	conversion, ok := new(big.Rat).SetString(source.AICostBilling.PointsPerUSD)
	if !ok || conversion.Cmp(big.NewRat(1, 1)) != 0 {
		return
	}
	if charge, err := pricing.Calculate(rule, pricing.Usage{Requests: 1}); err == nil && charge.Sign() > 0 {
		source.BillingMode = BillingResponseUsage
	}
}

// supportsVerifiedActualCatalogBilling permits only already pinned provider
// ledger contracts. A missing catalog estimate never enables ledger billing.
func (s PriceSource) supportsVerifiedActualCatalogBilling() bool {
	if s.Provider != "aicost" || (s.BillingMode != "" && s.BillingMode != BillingProviderLedger) ||
		s.PriceMultiplier == "" || s.AICostBilling == nil || s.AICostBilling.QuotaPerUSD == 0 ||
		s.AICostBilling.Group == "" || s.AICostBilling.Group != s.Group || s.Group == "auto" || s.LedgerOnly {
		return false
	}
	_, err := s.AICostBilling.MarkupMultiplier(s.Group, s.PriceMultiplier)
	return err == nil
}

// AICostCatalogActualBasis records an accepted explicit withdrawal separately
// from the original execution terms. It never supplies settlement amounts.
type AICostCatalogActualBasis struct {
	ReceiptID      string    `json:"receipt_id"`
	Scope          string    `json:"scope"`
	Group          string    `json:"group"`
	ModelID        string    `json:"model_id"`
	CatalogVersion string    `json:"catalog_version"`
	ObservedAt     time.Time `json:"observed_at"`
}

func (s PriceSource) UsesActualCatalogBilling() bool {
	b := s.CatalogActualOnly
	return b != nil && s.CatalogPriceBasis == nil && s.supportsVerifiedActualCatalogBilling() &&
		validCatalogUUID(b.ReceiptID) && validIdentifier(b.Scope, 120) && validIdentifier(b.ModelID, 200) &&
		b.Group == s.Group && b.ModelID == s.ModelID && !b.ObservedAt.IsZero() &&
		validIdentifier(b.CatalogVersion, 256) && b.CatalogVersion != manualCatalogVersion
}

// SupportsResponseBilling permits only dimensions this gateway can verify.
// Tiered expressions and per-image pricing are not inferred from a result ID.
func SupportsResponseBilling(capability string, unit pricing.Unit) bool {
	return unit == pricing.Request && (capability == "text" || capability == "image_generation" || capability == "image_edit" || capability == "video_generation") ||
		capability == "text" && unit == pricing.Token
}

// SupportsDispatchBilling is the billing matrix used at publication and dispatch.
func SupportsDispatchBilling(capability string, unit pricing.Unit, ledgerPriced bool) bool {
	switch capability {
	case "text":
		return unit == pricing.Token || ledgerPriced && (unit == pricing.Request || unit == pricing.Tiered)
	case "image_generation", "image_edit":
		return unit == pricing.Request
	case "video_generation":
		return unit == pricing.Request || ledgerPriced && unit == pricing.Second
	default:
		return false
	}
}
