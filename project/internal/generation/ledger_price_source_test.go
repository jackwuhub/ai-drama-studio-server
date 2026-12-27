package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
)

func TestAICostLedgerTermsSurviveInvalidResponseTariff(t *testing.T) {
	_, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	ref := AICostCredentialReference("stub-token")
	var source map[string]any
	if err := json.Unmarshal(cfg.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	source["platform_reference_rule"] = "invalid response tariff"
	raw, _ := json.Marshal(source)
	terms := decodeAICostTerms(ref, "test-model", raw, json.RawMessage(`{"unit":"request","per_request":"999"}`))
	if terms == nil || !terms.ProvisionalBlocked || terms.Markup != "25" {
		t.Fatal("original bill terms lost")
	}
	if _, ok := aicostProvisionalPoints(dispatchRecord{Capability: "text"}, *terms, observedGeneration{Usage: pricing.Usage{Requests: 1}}); ok {
		t.Fatal("invalid response tariff charged")
	}
	source["platform_markup_percent"] = "invalid"
	raw, _ = json.Marshal(source)
	if decodeAICostTerms(ref, "test-model", raw, cfg.PricingRule) != nil {
		t.Fatal("invalid markup accepted")
	}
}

func TestXiaoxiaoLedgerTermsDoNotRequireMatchingResponseTariff(t *testing.T) {
	base := pricing.Rule{Unit: pricing.Request, PerRequest: "2"}
	cfg, err := models.PlatformReferencePriceTerms(models.CurrentConfiguration{}, base, "25", testOffering, "test-model", models.XiaoxiaoCatalogScope)
	if err != nil {
		t.Fatal(err)
	}
	var source models.PriceSource
	if err := json.Unmarshal(cfg.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	source.Provider, source.BillingMode, source.XiaoxiaoStatementMarkup = "platform", models.BillingResponseUsage, ""
	constraints := json.RawMessage(`{"platform_owned":true}`)
	wrong := pricing.Rule{Unit: pricing.Request, PerRequest: "999"}
	if _, ok := statementSettlementSource(models.XiaoxiaoCatalogScope, constraints, source, wrong); ok {
		t.Fatal("mismatched response tariff accepted")
	}
	ledger, ok := statementLedgerSource(models.XiaoxiaoCatalogScope, constraints, source)
	if markup, valid := ledger.XiaoxiaoStatementPercent(); !ok || !valid || markup != "25" {
		t.Fatal("original statement terms lost")
	}
	if _, ok := statementLedgerSource(models.XiaoxiaoCatalogScope, json.RawMessage(`{}`), source); ok {
		t.Fatal("unowned source accepted")
	}
}
