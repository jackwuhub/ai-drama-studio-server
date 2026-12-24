package models

import (
	"encoding/json"
	"math/big"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// Statement pricing changes the evidence used to charge, not what the platform
// can send. Only an exact row with the required wire fields can enable a route.
func xiaoxiaoCatalogStatementProtocol(model, category string, rawEndpoint, rawParams json.RawMessage, description string) string {
	if !xiao.ValidModelID(model) {
		return ""
	}
	var p map[string]string
	endpoint := xiaoxiaoEvidenceString(rawEndpoint)
	// Some catalog rows publish a precise OpenAI Chat endpoint and billing
	// declaration only in the description, with no parameter table. The
	// platform's existing plain non-streaming Chat contract is sufficient for
	// those rows; it does not enable any of the prose feature claims.
	if category == "chat" && endpoint == "/v1/chat/completions" && xiaoxiaoDescriptionOnlyChat(rawParams, description) {
		return "openai_chat"
	}
	if category == "video" {
		if _, ok := xiaoxiaoCatalogVideoContract(model, rawEndpoint, rawParams, description); ok {
			return "openai_videos"
		}
	}
	if json.Unmarshal(rawParams, &p) != nil || p["model"] != model {
		return ""
	}
	switch category {
	case "chat":
		if endpoint == "/v1/chat/completions" && p["messages"] == "必填" && slashChoice(p["stream"], "false") &&
			p["max_tokens"] == "整数" && p["temperature"] == "0-2" {
			return "openai_chat"
		}
	case "image":
		if (endpoint == "/v1/images/generations" || endpoint == "/v1/images/generations · /v1/images/edits" || endpoint == "/v1/images/edits") &&
			p["prompt"] == "必填" && (p["n"] == "1" || p["n"] == "1-4") && slashChoice(p["response_format"], "url") &&
			slashChoice(p["size"], xiao.DefaultImageSize) && !xiaoxiaoIncompatibleImage.MatchString(model+" "+description) && !xiaoxiaoMultiOutput.MatchString(description) {
			if endpoint == "/v1/images/edits" {
				return "openai_image_edit"
			}
			return "openai_images"
		}
	case "video":
		if model == xiao.LegacyVideoModel && endpoint == xiaoxiaoAsyncVideoEndpoint &&
			p["prompt"] == "必填" && slashChoice(p["resolution"], "480p") && p["seconds"] == "最长 30 秒" {
			return "openai_videos"
		}
	}
	return ""
}

func xiaoxiaoDescriptionOnlyChat(rawParams json.RawMessage, description string) bool {
	var p map[string]json.RawMessage
	if len(rawParams) != 0 && (json.Unmarshal(rawParams, &p) != nil || len(p) != 0) {
		return false
	}
	intro, _, _ := strings.Cut(description, "\n")
	return strings.HasSuffix(intro, "（POST /v1/chat/completions · 按 Token 计费）。") &&
		strings.Count(description, "/v1/") == 1 &&
		!strings.Contains(description, "仅支持流式") && !strings.Contains(description, "不支持非流式")
}

// XiaoxiaoStatementExecutionProtocol is independent of supplier tariff shape.
// An older, still-bound canonical row is accepted only if its own exact wire
// fields establish the same contract; descriptor-less pilots stay historical.
func XiaoxiaoStatementExecutionProtocol(model, capability string, raw json.RawMessage) string {
	var spec struct {
		Model       string          `json:"model_name"`
		Provider    string          `json:"catalog_provider"`
		Category    string          `json:"catalog_category"`
		Endpoint    json.RawMessage `json:"endpoint"`
		Parameters  json.RawMessage `json:"parameters"`
		Description string          `json:"description"`
	}
	if json.Unmarshal(raw, &spec) != nil || spec.Provider != xiaoxiaoPriceProvider || spec.Model != model {
		return ""
	}
	protocol := xiaoxiaoCatalogStatementProtocol(model, spec.Category, spec.Endpoint, spec.Parameters, spec.Description)
	var execution xiaoxiaoExecutionSpec
	if json.Unmarshal(raw, &execution) == nil && execution.Basis == xiaoxiaoExecutionImageBatch {
		if _, ok := execution.Parameters["model"]; ok && execution.Parameters["model"] == model {
			path := xiaoxiaoEvidenceString(execution.Endpoint)
			if capability == "image_generation" && (path == "/v1/images/generations" || path == "/v1/images/generations · /v1/images/edits") {
				return "openai_images"
			}
			if capability == "image_edit" && XiaoxiaoCatalogSupportsImageEdit(model, raw) {
				return "openai_image_edit"
			}
		}
	}
	if capability == "image_edit" && protocol == "openai_images" && XiaoxiaoCatalogSupportsImageEdit(model, raw) {
		return "openai_image_edit"
	}
	if OperatorRequestCapability(protocol) != capability {
		return ""
	}
	return protocol
}

func (source PriceSource) XiaoxiaoStatementPercent() (string, bool) {
	percent, ok := normalizeXiaoxiaoMarkup(source.XiaoxiaoStatementMarkup)
	return percent, ok && source.XiaoxiaoStatementMarkup == percent && source.Provider == xiaoxiaoPriceProvider &&
		source.BillingMode == BillingXiaoxiaoStatement && source.AICostBilling == nil && source.PriceMultiplier == "" && !source.LedgerOnly
}

// A designated base tier is one coherent pair, not the separate minimum of
// input and output over unrelated tiers. Missing or conflicting rates are not
// guessed. Image/480p prices show only a compatible, explicitly quoted unit.
func xiaoxiaoProvisionalRule(category string, rates []XiaoxiaoAdvertisedRate) *pricing.Rule {
	var rule pricing.Rule
	for _, rate := range rates {
		value, reason := xiaoxiaoEvidenceRate("¥"+rate.Rate+"/次", "次", 1)
		if reason != "" || strings.Contains(rate.Qualifier, "starred") || strings.Contains(rate.Qualifier, "description_only") {
			continue
		}
		switch category {
		case "chat":
			if rate.Tier != "base" || rate.Unit != "per_1m_tokens" {
				continue
			}
			rule.Unit = pricing.Token
			if rate.Dimension == "input" {
				rule.Per1000000Input = value
			} else if rate.Dimension == "output" {
				rule.Per1000000Output = value
			}
		case "image":
			if rate.Tier == "base" && (rate.Dimension == "generation" && rate.Unit == "per_request" ||
				rule.Unit == "" && rate.Dimension == "image_output" && rate.Unit == "per_image") {
				rule = pricing.Rule{Unit: pricing.Request, PerRequest: value}
			}
		case "video":
			if rate.Tier == "480p" && rate.Dimension == "generation" && rate.Unit == "per_second" {
				rule = pricing.Rule{Unit: pricing.Second, PerSecond: value}
			}
		}
	}
	if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
		return nil
	}
	return &rule
}

func xiaoxiaoStatementBase(capability string, spec []byte, item XiaoxiaoPriceEvidence) *pricing.Rule {
	if capability == "video_generation" && item.VideoContract != nil && item.Protocol == "openai_videos" &&
		item.ExecutionProtocol == item.Protocol && xiaoxiaoStoredRequestProtocol(spec) == item.Protocol && item.Reason == "" {
		tariffs := xiaoxiaoCompositeVideoTariffs(item)
		params, _, valid := xiaoxiaoVideoSelections(*item.VideoContract, xiaoxiaoVideoPricingFields(spec))
		if len(tariffs) > 0 && valid {
			rule, ok := xiaoxiaoCompositeReserveRule(tariffs, params["resolution"].Values, "0")
			if ok {
				return &rule
			}
		}
	}
	if capability == "video_generation" && xiaoxiaoVideoPriceHasMixedUnits(item.Components) {
		return nil
	}
	if capability == "video_generation" && item.VideoContract == nil {
		if base := configuredXiaoxiaoVideoBase(spec, item); base != nil {
			return base
		}
	}
	if capability == "video_generation" && item.VideoContract != nil {
		if _, highest, ok := xiaoxiaoStatementVideoRates(spec, item); ok {
			return &pricing.Rule{Unit: pricing.Second, PerSecond: highest}
		}
		return xiaoxiaoFixedVideoBase(spec, item)
	}
	if item.StatementProtocol == "" || item.StatementProtocol != item.Protocol || !xiaoxiaoStatementProtocolMatches(capability, spec, item) {
		return nil
	}
	unit := XiaoxiaoExecutionBillingUnit(capability)
	for _, rule := range []*pricing.Rule{item.BaseRule, item.ProvisionalBaseRule} {
		if rule != nil && rule.Unit == unit {
			return rule
		}
	}
	return nil
}

func xiaoxiaoStatementProtocolMatches(capability string, spec []byte, item XiaoxiaoPriceEvidence) bool {
	selected := xiaoxiaoStoredRequestProtocol(spec)
	return item.StatementProtocol != "" && (item.StatementProtocol == selected ||
		(capability == "image_generation" || capability == "image_edit") &&
			item.StatementProtocol == "openai_images" && selected == "openai_image_edit")
}

// A statement-backed video uses the highest eligible rate for the existing
// reservation calculation, and keeps each exact per-resolution directory
// quote separately. Neither is a settlement rate or a charge cap.
func xiaoxiaoStatementVideoRates(spec []byte, item XiaoxiaoPriceEvidence) (map[string]string, string, bool) {
	if item.VideoContract == nil || item.VideoContract.BillingUnit != pricing.Second || item.Protocol != "openai_videos" ||
		item.ExecutionProtocol != item.Protocol || item.Protocol != xiaoxiaoStoredRequestProtocol(spec) ||
		!xiaoxiaoHasExecutablePrice(item) ||
		(item.Basis != XiaoxiaoBasisVideoOutputSeconds && !(item.VideoContract.PromptOnly && item.Basis == XiaoxiaoBasisVideoOutputAndReferenceSeconds)) ||
		(len(item.ResolutionRates) < 2 && !item.VideoContract.PromptOnly) {
		return nil, "", false
	}
	params, _, ok := xiaoxiaoVideoSelections(*item.VideoContract, xiaoxiaoVideoPricingFields(spec))
	if !ok {
		return nil, "", false
	}
	rates := make(map[string]string)
	for _, resolution := range params["resolution"].Values {
		for _, row := range item.ResolutionRates {
			if row.Resolution == resolution {
				if _, duplicate := rates[resolution]; duplicate {
					return nil, "", false
				}
				rates[resolution] = row.PerSecond
			}
		}
	}
	highest, ok := xiaoxiaoHighestVideoRate(params["resolution"].Values, rates)
	return rates, highest, ok
}

func xiaoxiaoHighestVideoRate(resolutions []string, rates map[string]string) (string, bool) {
	var maxRate *big.Rat
	highest := ""
	if len(resolutions) != len(rates) || len(rates) == 0 {
		return "", false
	}
	for _, resolution := range resolutions {
		amount := rates[strings.ToLower(resolution)]
		if amount == "" {
			amount = rates[resolution]
		}
		if _, err := pricing.Calculate(pricing.Rule{Unit: pricing.Second, PerSecond: amount}, pricing.Usage{}); err != nil {
			return "", false
		}
		decimal, _ := new(big.Rat).SetString(amount)
		if maxRate == nil || decimal.Cmp(maxRate) > 0 {
			maxRate, highest = decimal, amount
		}
	}
	return highest, true
}

// The shared scalar quote/verification path stores six fractional digits.
// Round its provisional per-unit hold upwards so small fractions cannot make
// the hold smaller than the exact highest selected catalog tier.
func xiaoxiaoVideoReserveRule(highest, markup string) (pricing.Rule, bool) {
	if _, ok := normalizeXiaoxiaoMarkup(markup); !ok {
		return pricing.Rule{}, false
	}
	if _, err := pricing.Calculate(pricing.Rule{Unit: pricing.Second, PerSecond: highest}, pricing.Usage{}); err != nil {
		return pricing.Rule{}, false
	}
	amount, _ := new(big.Rat).SetString(highest)
	amount.Mul(amount, xiaoxiaoMarkupFactor(markup)).Mul(amount, big.NewRat(1_000_000, 1))
	units, remainder := new(big.Int), new(big.Int)
	units.QuoRem(amount.Num(), amount.Denom(), remainder)
	if remainder.Sign() != 0 {
		units.Add(units, big.NewInt(1))
	}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: strings.TrimRight(strings.TrimRight(new(big.Rat).SetFrac(units, big.NewInt(1_000_000)).FloatString(6), "0"), ".")}
	_, err := pricing.Calculate(rule, pricing.Usage{})
	return rule, err == nil
}

const xiaoxiaoStatementDisplay = "以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。"

func xiaoxiaoStatementPublicPrice(price PublicPrice, ruleJSON []byte) PublicPrice {
	price = publicCatalogPrice(price, ruleJSON)
	price.MaxPoints = ""
	price.Provisional = true
	price.Rule = xiaoxiaoStatementDisplay + strings.TrimSuffix(strings.TrimSuffix(price.Rule, "；按实际用量结算"), "；按实际用量结算。")
	return price
}

func xiaoxiaoStatementConstraints(raw []byte) bool {
	var c struct {
		Statement bool `json:"xiaoxiao_statement_billing"`
	}
	return json.Unmarshal(raw, &c) == nil && c.Statement
}
