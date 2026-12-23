package models

import "ai-drama-studio-server/internal/pricing"

const (
	BillingProviderLedger = "provider_ledger"
	BillingResponseUsage  = "response_usage"
)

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
