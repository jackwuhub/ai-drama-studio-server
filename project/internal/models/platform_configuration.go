package models

import (
	"encoding/json"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/pricing"
)

const AICostPlatformManualPrice = "platform_manual"

// PlatformPriceTerms keeps only route identity in the price record. Rates are
// supplied by the operator and never derived from a supplier specification.
func PlatformPriceTerms(current CurrentConfiguration, rule pricing.Rule, snapshot, model string) (CurrentConfiguration, error) {
	rule = rule.NormalizeTokenPrices()
	if validateListingRule(rule) != nil || !validCatalogUUID(snapshot) || model == "" {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	var previous PriceSource
	_ = json.Unmarshal(current.UpstreamReference, &previous)
	source := PriceSource{Provider: previous.Provider, SnapshotID: snapshot, CatalogVersion: "platform-owned-v1",
		ModelID: model, Group: previous.Group, BillingMode: previous.BillingMode, PriceMultiplier: previous.PriceMultiplier, LedgerOnly: previous.LedgerOnly,
		AICostBilling: previous.AICostBilling, XiaoxiaoStatementMarkup: previous.XiaoxiaoStatementMarkup,
		PlatformConfiguredSettlement: previous.PlatformConfiguredSettlement,
		PlatformReferenceRule:        previous.PlatformReferenceRule, PlatformMarkupPercent: previous.PlatformMarkupPercent}
	if source.Provider == "" {
		source.Provider = "platform"
	}
	if source.BillingMode == "" && source.PriceMultiplier == "" {
		source.BillingMode = BillingResponseUsage
	}
	if source.BillingMode == BillingXiaoxiaoStatement {
		source.PlatformConfiguredSettlement = true
		if source.PlatformMarkupPercent == "" {
			source.PlatformMarkupPercent = source.XiaoxiaoStatementMarkup
		}
	}
	source.Specification, _ = json.Marshal(map[string]string{"model_name": model})
	current.BillingUnit = string(rule.Unit)
	current.PricingRule, _ = json.Marshal(rule)
	current.UpstreamReference, _ = json.Marshal(source)
	current.VerifiedChannelScope = ""
	return current, nil
}

// PlatformReferencePriceTerms applies the operator's percentage to the
// manually entered upstream reference tariff. No catalog quote is consulted.
func PlatformReferencePriceTerms(current CurrentConfiguration, base pricing.Rule, markup, snapshot, model, scope string) (CurrentConfiguration, error) {
	base = base.NormalizeTokenPrices()
	percent, ok := normalizeXiaoxiaoMarkup(markup)
	if !ok {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	sale, ok := xiaoxiaoFollowRule(base, percent)
	if !ok {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	source := PriceSource{Provider: "platform", BillingMode: BillingResponseUsage,
		PlatformReferenceRule: &base, PlatformMarkupPercent: percent}
	if scope == XiaoxiaoCatalogScope {
		source.Provider = xiaoxiaoPriceProvider
		source.BillingMode = BillingXiaoxiaoStatement
		source.XiaoxiaoStatementMarkup = percent
		source.PlatformConfiguredSettlement = true
	} else if scope == AICostCatalogScope {
		// Keep the operator's reference and markup for provisional pricing and
		// later statement settlement, without binding a supplier group or quote.
		source.Provider = "aicost"
	}
	current.UpstreamReference, _ = json.Marshal(source)
	return PlatformPriceTerms(current, sale, snapshot, model)
}

func PlatformPriceMarkup(raw []byte) (string, bool) {
	var source PriceSource
	if json.Unmarshal(raw, &source) != nil {
		return "", false
	}
	markup := source.PlatformMarkupPercent
	if markup == "" && source.BillingMode == BillingXiaoxiaoStatement {
		markup = source.XiaoxiaoStatementMarkup
	}
	percent, ok := normalizeXiaoxiaoMarkup(markup)
	return percent, ok
}

func platformOwnedSpecification(raw []byte) bool {
	var spec struct {
		Mapping *channelmap.Config `json:"channel_mapping"`
		Owned   bool               `json:"platform_owned"`
	}
	return json.Unmarshal(raw, &spec) == nil && spec.Owned
}

// validatePlatformMediaTotal accepts a zero base when configured additions
// produce a valid price. Zero totals are permitted.
func validatePlatformMediaTotal(capability string, rule pricing.Rule) bool {
	if capability != "image_generation" && capability != "image_edit" && capability != "video_generation" {
		return true
	}
	var usage pricing.Usage
	switch rule.Unit {
	case pricing.Request:
		usage.Requests = 1
	case pricing.Image:
		usage.Images = 1
	case pricing.Second:
		usage.Seconds = 1
	default:
		return false
	}
	amount, err := pricing.Calculate(rule, usage)
	return err == nil && amount.Sign() >= 0
}

// preparePlatformExecution compiles only the saved platform specification.
// Credentials and the selected wire are resolved separately at dispatch.
func preparePlatformExecution(c activationCandidate, current, next CurrentConfiguration, source PriceSource) (preparedActivation, error) {
	var empty preparedActivation
	var rule pricing.Rule
	var spec struct {
		Mapping      *channelmap.Config `json:"channel_mapping"`
		Capabilities []struct {
			ID, Adapter string
			Transport   string `json:"media_input_transport"`
		} `json:"capabilities"`
	}
	if strictJSON(next.PricingRule, &rule) != nil || validateListingRule(rule) != nil ||
		json.Unmarshal(next.Specification, &spec) != nil || len(spec.Capabilities) == 0 {
		return empty, ErrActivationConfiguration
	}
	contract := map[string]json.RawMessage{}
	// Existing ledger-percentage contracts still need the frozen settlement
	// conversion. It is never used to populate editable model parameters.
	if source.PriceMultiplier != "" && len(current.ExecutionConstraints) > 0 {
		var previous map[string]json.RawMessage
		if json.Unmarshal(current.ExecutionConstraints, &previous) != nil {
			return empty, ErrActivationConfiguration
		}
		if billing := previous["aicost_billing"]; len(billing) > 0 {
			contract["aicost_billing"] = billing
		}
	}
	contract["platform_owned"] = json.RawMessage(`true`)
	if spec.Mapping != nil {
		if spec.Mapping.Validate() != nil {
			return empty, ErrActivationConfiguration
		}
		contract["channel_mapping"], _ = json.Marshal(spec.Mapping)
	}
	contract["response_billing_unit"], _ = json.Marshal(rule.Unit)
	endpoint := c.Capability
	label := ""
	maximum := ""
	params := map[string]any{}
	usage := pricing.Usage{}
	switch c.Capability {
	case "text":
		endpoint = "chat"
		if rule.Unit != pricing.Token && rule.Unit != pricing.Request && rule.Unit != pricing.Tiered {
			return empty, ErrActivationConfiguration
		}
		// The platform's selected output limit is compiled below.
		contract["platform_text_unlimited_output"] = json.RawMessage(`true`)
		label = publicTokenRateRule(rule)
		if rule.Unit == pricing.Request {
			label = rule.PerRequest + " 积分 / 次"
			if c.Scope == AICostCatalogScope {
				usage.Requests = 1
			}
		}
		params["stream"] = true
	case "image_generation", "image_edit":
		if rule.Unit != pricing.Request && rule.Unit != pricing.Image {
			return empty, ErrActivationConfiguration
		}
		if rule.Unit == pricing.Image {
			label, usage.Images = rule.PerImage+" 积分 / 张", 16
		} else {
			label, usage.Requests = rule.PerRequest+" 积分 / 次", 1
		}
		if c.Scope == AICostCatalogScope {
			params["prompt"] = map[string]any{"required": true}
			if spec.Capabilities[0].Adapter == "gemini_image" {
				contract["image_wire_protocol"] = json.RawMessage(`"gemini_generate_content"`)
			}
		}
		contract["platform_image_sync_only"] = json.RawMessage(`true`)
		contract["quote_contract"] = json.RawMessage(`{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}`)
		if rule.Unit == pricing.Image {
			contract["quote_contract"] = json.RawMessage(`{"fixed_maximum":1,"platform_maximum":16,"parameters":{"count":{"minimum":1,"maximum":1,"default":"1"}}}`)
		}
	case "video_generation":
		if rule.Unit != pricing.Second && rule.Unit != pricing.Request {
			return empty, ErrActivationConfiguration
		}
		if rule.Unit == pricing.Second {
			label = rule.PerSecond + " 积分 / 秒"
			usage.Seconds = 120
		} else {
			label = rule.PerRequest + " 积分 / 次"
			usage.Requests = 1
		}
		// A duration may be omitted from the saved template. Keep a bounded
		// internal reservation ceiling in that case. Explicit durations are
		// compiled from the operator's settings below.
		if rule.Unit == pricing.Second {
			contract["quote_contract"] = json.RawMessage(`{"fixed_maximum":120,"platform_maximum":120,"parameters":{}}`)
		} else {
			contract["quote_contract"] = json.RawMessage(`{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}`)
		}
		contract["platform_video_prompt"] = json.RawMessage(`"required"`)
	default:
		return empty, ErrActivationConfiguration
	}
	if rule.AdditivePrices != nil {
		for _, dimension := range rule.AdditivePrices.Dimensions {
			if pricing.IsMaterialPresencePrice(dimension.Field) && c.Capability != "video_generation" {
				return empty, ErrActivationConfiguration
			}
		}
	}
	if pricing.HasReferenceVideoSeconds(rule) {
		if c.Capability != "video_generation" {
			return empty, ErrActivationConfiguration
		}
		// Synthetic, server-measured input duration. It is never a public request parameter.
		contract["platform_reference_video_seconds"] = json.RawMessage(`true`)
	}
	if c.Capability != "text" || c.Scope == AICostCatalogScope && rule.Unit == pricing.Request {
		amount, err := pricing.Calculate(rule, usage)
		if err != nil || amount.Sign() < 0 || !validPoints(amount.String()) {
			return empty, ErrActivationConfiguration
		}
		maximum = amount.String()
		if c.Scope == XiaoxiaoCatalogScope {
			hosts, err := XiaoxiaoResultHosts()
			if err != nil {
				return empty, err
			}
			contract["result_hosts"], _ = json.Marshal(hosts)
		}
	}
	raw, _ := json.Marshal(contract)
	public, _ := json.Marshal(params)
	p := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		ID:         c.OfferingID,
		Capability: c.Capability, Endpoint: endpoint, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
		Constraints: raw, MaxPoints: maximum, Price: pricing.Version{ID: c.OfferingID, OfferingID: c.OfferingID, Rule: rule},
	}}, params: public, publicRule: label}
	version := next.Revision + 1
	switch c.Capability {
	case "text":
		frozen, err := freezeTextConfiguration(raw, version, next.Specification)
		if err != nil {
			return empty, err
		}
		p.Activation.Constraints = frozen
	case "image_generation", "image_edit":
		if err := freezeMediaConfigurationWithOperatorOptions(&p, version, next.Specification, true); err != nil {
			return empty, err
		}
	case "video_generation":
		// URL is the default transport for platform-managed video inputs.
		var document map[string]json.RawMessage
		var capabilities []map[string]json.RawMessage
		if json.Unmarshal(next.Specification, &document) != nil || json.Unmarshal(document["capabilities"], &capabilities) != nil || len(capabilities) != 1 {
			return empty, ErrActivationConfiguration
		}
		document["capabilities"], _ = json.Marshal(capabilities)
		specification, _ := json.Marshal(document)
		if err := freezeConfiguredVideo(&p, version, specification, true); err != nil {
			return empty, err
		}
	}
	if rule.AdditivePrices != nil {
		var constraints, quote, parameters map[string]json.RawMessage
		if json.Unmarshal(p.Activation.Constraints, &constraints) != nil ||
			json.Unmarshal(constraints["quote_contract"], &quote) != nil ||
			json.Unmarshal(quote["parameters"], &parameters) != nil {
			return empty, ErrActivationConfiguration
		}
		for _, dimension := range rule.AdditivePrices.Dimensions {
			if pricing.IsMaterialPresencePrice(dimension.Field) {
				parameters[dimension.Field] = json.RawMessage(`{"boolean":true,"optional":true}`)
			}
		}
		quote["parameters"], _ = json.Marshal(parameters)
		constraints["quote_contract"], _ = json.Marshal(quote)
		p.Activation.Constraints, _ = json.Marshal(constraints)
	}
	if pricing.HasReferenceVideoSeconds(rule) {
		var constraints, quote, parameters map[string]json.RawMessage
		if json.Unmarshal(p.Activation.Constraints, &constraints) != nil ||
			json.Unmarshal(constraints["quote_contract"], &quote) != nil ||
			json.Unmarshal(quote["parameters"], &parameters) != nil {
			return empty, ErrActivationConfiguration
		}
		parameters["reference_video_seconds"] = json.RawMessage(`{"minimum":1,"maximum":120,"optional":true}`)
		quote["parameters"], _ = json.Marshal(parameters)
		constraints["quote_contract"], _ = json.Marshal(quote)
		constraints["platform_reference_video_seconds"] = json.RawMessage(`true`)
		p.Activation.Constraints, _ = json.Marshal(constraints)
	}
	if _, err := activationValidationContract(p.Activation); err != nil {
		return empty, err
	}
	return p, nil
}
