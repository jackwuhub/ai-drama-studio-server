package generation

import (
	"encoding/json"

	"ai-drama-studio-server/internal/models"
)

// Decode only settlement identity and frozen markup if unrelated response
// pricing fields cannot be decoded. Such a source cannot price a response.
func ledgerPriceSource(raw json.RawMessage) (models.PriceSource, bool, bool) {
	var source models.PriceSource
	if json.Unmarshal(raw, &source) == nil {
		return source, true, true
	}
	var frozen struct {
		Provider                     string                `json:"provider"`
		ModelID                      string                `json:"model_id"`
		Group                        string                `json:"group"`
		BillingMode                  string                `json:"billing_mode"`
		PriceMultiplier              string                `json:"price_multiplier"`
		AICostBilling                *models.AICostBilling `json:"aicost_billing"`
		LedgerOnly                   bool                  `json:"ledger_only"`
		XiaoxiaoStatementMarkup      string                `json:"xiaoxiao_statement_markup_percent"`
		PlatformMarkupPercent        string                `json:"platform_markup_percent"`
		PlatformConfiguredSettlement bool                  `json:"platform_configured_settlement"`
	}
	if json.Unmarshal(raw, &frozen) != nil {
		return models.PriceSource{}, false, false
	}
	return models.PriceSource{Provider: frozen.Provider, ModelID: frozen.ModelID, Group: frozen.Group,
		BillingMode: frozen.BillingMode, PriceMultiplier: frozen.PriceMultiplier, AICostBilling: frozen.AICostBilling,
		LedgerOnly: frozen.LedgerOnly, XiaoxiaoStatementMarkup: frozen.XiaoxiaoStatementMarkup,
		PlatformMarkupPercent: frozen.PlatformMarkupPercent, PlatformConfiguredSettlement: frozen.PlatformConfiguredSettlement}, false, true
}
