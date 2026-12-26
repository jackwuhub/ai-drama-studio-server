package models

import "ai-drama-studio-server/internal/pricing"

const (
	BillingProviderLedger    = "provider_ledger"
	BillingResponseUsage     = "response_usage"
	BillingXiaoxiaoStatement = "xiaoxiao_statement"
)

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
