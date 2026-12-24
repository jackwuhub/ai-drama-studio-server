package models

import (
	"encoding/json"
	"maps"
	"math/big"
	"strings"

	"ai-drama-studio-server/internal/pricing"
)

// Build the runtime contract from the saved operator configuration. Supplier
// descriptions provide price evidence, and do not override selected inputs.
func prepareConfiguredXiaoxiaoVideo(c activationCandidate, next CurrentConfiguration, source PriceSource, rule pricing.Rule) (preparedActivation, error) {
	var empty preparedActivation
	percent, valid := source.XiaoxiaoStatementPercent()
	if !valid || source.Provider != xiaoxiaoPriceProvider || c.Scope != XiaoxiaoCatalogScope ||
		source.ModelID != c.UpstreamModel || rule.Unit != pricing.Second || len(source.XiaoxiaoCatalogVideoRates) == 0 {
		return empty, ErrActivationConfiguration
	}
	highest, validRates := xiaoxiaoHighestVideoRate(collectXiaoxiaoRateKeys(source.XiaoxiaoCatalogVideoRates), source.XiaoxiaoCatalogVideoRates)
	expected, validRule := xiaoxiaoVideoReserveRule(highest, percent)
	if !validRates || !validRule || !equalXiaoxiaoRules(expected, rule) {
		return empty, ErrActivationConfiguration
	}
	var template map[string]json.RawMessage
	if json.Unmarshal(next.Specification, &template) != nil || xiaoxiaoStoredRequestProtocol(next.Specification) != "openai_videos" {
		return empty, ErrActivationConfiguration
	}
	var caps []map[string]json.RawMessage
	if json.Unmarshal(template["capabilities"], &caps) != nil || len(caps) != 1 {
		return empty, ErrActivationConfiguration
	}
	// The supplier receives short-lived platform-hosted URLs for uploads.
	caps = append([]map[string]json.RawMessage(nil), caps...)
	caps[0] = maps.Clone(caps[0])
	caps[0]["media_input_transport"] = json.RawMessage(`"url"`)
	template["capabilities"], _ = json.Marshal(caps)
	spec, _ := json.Marshal(template)
	hosts, err := XiaoxiaoResultHosts()
	if err != nil {
		return empty, err
	}
	var selected struct {
		Capabilities []struct{ Parameters []xiaoxiaoParameter } `json:"capabilities"`
	}
	if json.Unmarshal(next.Specification, &selected) != nil || len(selected.Capabilities) != 1 {
		return empty, ErrActivationConfiguration
	}
	quoteRates := make(map[string]string)
	for _, field := range selected.Capabilities[0].Parameters {
		if field.Name == "resolution" {
			for _, value := range field.Options {
				quoteRates[value] = source.XiaoxiaoCatalogVideoRates[strings.ToLower(value)]
			}
		}
	}
	constraints, _ := json.Marshal(map[string]any{
		"xiaoxiao_statement_billing": true, "result_hosts": hosts,
		"xiaoxiao_configured_video": true, "xiaoxiao_flexible_video": true,
		"quote_contract": map[string]any{"fixed_maximum": 120, "platform_maximum": 120,
			"request_seconds": true, "parameters": map[string]any{}},
		"xiaoxiao_video_quote_rates": xiaoxiaoVideoQuoteRates{Rates: quoteRates, Markup: percent},
	})
	maximum, err := pricing.Calculate(rule, pricing.Usage{Seconds: 120})
	if err != nil || !validPoints(maximum.String()) {
		return empty, ErrActivationConfiguration
	}
	p := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: c.Capability, Endpoint: c.Capability, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
		Constraints: constraints, MaxPoints: maximum.String(), Price: pricing.Version{ID: c.PriceID, OfferingID: c.OfferingID, Rule: rule},
	}}}
	if err := freezeConfiguredVideo(&p, next.Revision+1, spec, true); err != nil {
		return empty, err
	}
	if len(p.params) == 0 {
		return empty, ErrActivationConfiguration
	}
	p.publicRule = xiaoxiaoStatementDisplay + "按上游实际账单结算；预占使用配置档位最高价。"
	return p, nil
}

func collectXiaoxiaoRateKeys(rates map[string]string) []string {
	keys := make([]string, 0, len(rates))
	for key := range rates {
		keys = append(keys, key)
	}
	return keys
}

// A saved operator template defines the callable options even when the
// supplier prose cannot establish a prompt-only video contract. Prices must
// still have an explicit per-second rate for every selected resolution.
func xiaoxiaoConfiguredVideoRates(spec []byte, item XiaoxiaoPriceEvidence) (map[string]string, string, bool) {
	if xiaoxiaoVideoPriceHasMixedUnits(item.Components) {
		return nil, "", false
	}
	var template struct {
		Protocol     string `json:"operator_request_protocol"`
		Capabilities []struct {
			ID         string              `json:"id"`
			Adapter    string              `json:"adapter"`
			Parameters []xiaoxiaoParameter `json:"parameters"`
		} `json:"capabilities"`
	}
	// The saved video adapter selects the wire protocol. Catalog rates still
	// need explicit generation/second evidence for each configured resolution.
	if json.Unmarshal(spec, &template) != nil ||
		template.Protocol != "openai_videos" || len(template.Capabilities) != 1 ||
		template.Capabilities[0].ID != "video_generation" || template.Capabilities[0].Adapter != "aicost_video" {
		return nil, "", false
	}
	var options []string
	for _, field := range template.Capabilities[0].Parameters {
		if field.Name == "resolution" && field.Type == "enum" {
			options = field.Options
		}
	}
	rates := make(map[string]string)
	for _, option := range options {
		var best *big.Rat
		for _, row := range item.CatalogRates {
			if !strings.EqualFold(row.Tier, option) || row.Dimension != "generation" || row.Unit != "per_second" {
				continue
			}
			n, ok := new(big.Rat).SetString(row.Rate)
			if !ok || n.Sign() < 0 {
				continue
			}
			if best == nil || n.Cmp(best) > 0 {
				best, rates[strings.ToLower(option)] = n, row.Rate
			}
		}
		if best == nil {
			return nil, "", false
		}
	}
	highest, ok := xiaoxiaoHighestVideoRate(options, rates)
	return rates, highest, ok
}

func configuredXiaoxiaoVideoBase(spec []byte, item XiaoxiaoPriceEvidence) *pricing.Rule {
	_, highest, ok := xiaoxiaoConfiguredVideoRates(spec, item)
	if !ok {
		return nil
	}
	return &pricing.Rule{Unit: pricing.Second, PerSecond: highest}
}
