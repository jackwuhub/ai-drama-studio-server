package models

import "ai-drama-studio-server/internal/pricing"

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
