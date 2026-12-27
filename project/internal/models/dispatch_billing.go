package models

import "ai-drama-studio-server/internal/pricing"

const (
	BillingProviderLedger    = "provider_ledger"
	BillingResponseUsage     = "response_usage"
	BillingXiaoxiaoStatement = "xiaoxiao_statement"
)

// WithXiaoxiaoAdmissionTerms resolves the saved terms for a new Xiaoxiao job.
// Some platform prices retained response_usage even after the operator had
// saved a reference tariff and percentage. They can use statement settlement
// only when those exact terms reproduce the entire immutable sale tariff.
// The caller must not write the returned source back to the price version.
func (source PriceSource) WithXiaoxiaoAdmissionTerms(sale pricing.Rule, platformOwned bool) (PriceSource, bool) {
	if source.BillingMode == BillingXiaoxiaoStatement {
		_, ok := source.XiaoxiaoStatementPercent()
		return source, ok
	}
	if !platformOwned || source.BillingMode != BillingResponseUsage || source.PlatformReferenceRule == nil ||
		source.Provider != xiaoxiaoPriceProvider && source.Provider != "platform" || source.XiaoxiaoStatementMarkup != "" {
		return PriceSource{}, false
	}
	markup, ok := normalizeXiaoxiaoMarkup(source.PlatformMarkupPercent)
	if !ok || markup != source.PlatformMarkupPercent {
		return PriceSource{}, false
	}
	expected, ok := xiaoxiaoFollowRule(*source.PlatformReferenceRule, markup)
	if !ok || !equalXiaoxiaoRules(expected, sale) {
		return PriceSource{}, false
	}
	source.Provider = xiaoxiaoPriceProvider
	source.BillingMode = BillingXiaoxiaoStatement
	source.XiaoxiaoStatementMarkup = markup
	source.PlatformConfiguredSettlement = true
	_, ok = source.XiaoxiaoStatementPercent()
	return source, ok
}

// SupportsResponseBilling permits only dimensions this gateway can verify.
// Tiered expressions and per-image pricing are not inferred from a result ID.
func SupportsResponseBilling(capability string, unit pricing.Unit) bool {
	return unit == pricing.Request && (capability == "text" || capability == "image_generation" || capability == "image_edit" || capability == "video_generation") ||
		capability == "text" && unit == pricing.Token || capability == "video_generation" && unit == pricing.Second ||
		(capability == "image_generation" || capability == "image_edit") && unit == pricing.Image
}

// SupportsDispatchBilling is the billing matrix used at publication and dispatch.
func SupportsDispatchBilling(capability string, unit pricing.Unit, ledgerPriced bool) bool {
	switch capability {
	case "text":
		return unit == pricing.Token || ledgerPriced && (unit == pricing.Request || unit == pricing.Tiered)
	case "image_generation", "image_edit":
		return unit == pricing.Request || unit == pricing.Image
	case "video_generation":
		return unit == pricing.Request || ledgerPriced && unit == pricing.Second
	default:
		return false
	}
}
