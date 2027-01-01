package models

import (
	"math/big"
	"regexp"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
)

// Public catalogue copy may name a model's creator, but must not name a
// supplier or describe how the platform buys the service. Screen historical
// copy as a whole rather than trying to redact individual words in a formula.
var supplierCopyPattern = regexp.MustCompile(`(?i)a[\s_.-]*i[\s_.-]*c[\s_.-]*o[\s_.-]*s[\s_.-]*t|上游|供应商|渠道(?:价|倍率|账单|计费)|实际账单|\bupstream\b|\b(?:supplier|provider|channel)\s+(?:billing|invoic\w*|costs?|rates?|prices?)\b|\b(?:billing_expr|group_ratios|group_model_prices|quota_per_usd|points_per_usd)\b`)
var privatePriceCopyPattern = regexp.MustCompile(`(?i)价格|收费|计费|折扣|渠道|分组|\b(?:usd|cny)\b|[¥￥$]|\d\s*元|https?://`)

func hasSupplierCopy(value string) bool { return supplierCopyPattern.MatchString(value) }

func operatorPublicDescription(value string) (string, bool) {
	return NormalizeOperatorPublicDescription(value)
}

// NormalizeOperatorPublicDescription validates copy before any public write.
func NormalizeOperatorPublicDescription(value string) (string, bool) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
	return value, utf8.RuneCountInString(value) <= 1000 &&
		validPublicText(strings.ReplaceAll(value, "\n", " "), 4000, false) && !hasSupplierCopy(value)
}

// PublicModelDisplayName screens historical display copy for user views. It
// is never applied to contractual IDs or to operator-facing data.
func PublicModelDisplayName(name string) string {
	if !validPublicText(name, 256, true) || hasSupplierCopy(name) {
		return "平台模型"
	}
	return name
}

func publicCatalogCopy(name, description string) (string, string) {
	clauses := strings.FieldsFunc(description, func(r rune) bool {
		return strings.ContainsRune("\r\n。；;，,！!", r)
	})
	safe := make([]string, 0, len(clauses))
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if clause != "" && !hasSupplierCopy(clause) && !privatePriceCopyPattern.MatchString(clause) && validPublicText(clause, 4096, false) {
			safe = append(safe, clause)
		}
	}
	return PublicModelDisplayName(name), strings.Join(safe, "；")
}

// Omit a tainted parameter document rather than rewriting its contract values
// (for example the choices of an enum). This does not change Key eligibility.
func publicCatalogParameters(parameters map[string]any) map[string]any {
	if hasSupplierParameter(parameters) {
		return map[string]any{}
	}
	return parameters
}

func hasSupplierParameter(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if hasSupplierCopy(key) || hasSupplierParameter(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if hasSupplierParameter(item) {
				return true
			}
		}
	case string:
		return hasSupplierCopy(v)
	}
	return false
}

// Only pinned, published fixed platform rates are used here. Optional tiered
// estimates are projected separately; this never creates a tiered tariff.
func publicCatalogPrice(price PublicPrice, rawRule []byte) PublicPrice {
	price.Rule = TieredPublicRule
	if price.Unit == string(pricing.Tiered) {
		return price
	}
	var rule pricing.Rule
	if len(rawRule) > 128<<10 || strictJSON(rawRule, &rule) != nil || hasDuplicateJSONKeys(rawRule) || string(rule.Unit) != price.Unit {
		return price
	}
	price.MinPrice, price.MaxPrice = publicUnitPriceRange(rule)
	if rule.AdditivePrices != nil {
		low, high, err := pricing.AdditiveRange(rule)
		if err == nil {
			label := map[pricing.Unit]string{pricing.Request: "次", pricing.Image: "张", pricing.Second: "秒"}[rule.Unit]
			price.Rule = "约 " + low.String() + "–" + high.String() + " 积分 / " + label + "基础用量；按参数累计"
		}
		return price
	}
	if lowest := lowestMediaPrice(rule); lowest != "" {
		label := map[pricing.Unit]string{pricing.Request: "次", pricing.Image: "张", pricing.Second: "秒"}[rule.Unit]
		price.Rule = "约 " + lowest + " 积分 / " + label + " 起；按参数分档结算"
		return price
	}
	var rate, label string
	switch rule.Unit {
	case pricing.Token:
		price.Rule = publicTokenRateRule(rule)
	case pricing.Request:
		rate, label = rule.PerRequest, "次"
	case pricing.Image:
		rate, label = rule.PerImage, "张"
	case pricing.Second:
		rate, label = rule.PerSecond, "秒"
	}
	if validPoints(rate) {
		price.Rule = "约 " + rate + " 积分 / " + label + "；按实际用量结算"
	}
	return price
}

// publicUnitPriceRange describes the published platform tariff for one unit.
// Token tariffs with distinct input/output rates have no single unit price.
func publicUnitPriceRange(rule pricing.Rule) (string, string) {
	if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
		return "", ""
	}
	if rule.AdditivePrices != nil {
		low, high, err := pricing.AdditiveRange(rule)
		if err != nil {
			return "", ""
		}
		return low.String(), high.String()
	}
	if rule.MediaPrices != nil {
		rates := make([]string, 0, len(rule.MediaPrices.Rows)+1)
		for _, row := range rule.MediaPrices.Rows {
			rates = append(rates, row.Rate)
		}
		if rule.MediaPrices.DefaultRate != "" {
			rates = append(rates, rule.MediaPrices.DefaultRate)
		}
		var low, high *big.Rat
		var minRate, maxRate string
		for _, rate := range rates {
			n, ok := new(big.Rat).SetString(rate)
			if !ok {
				return "", ""
			}
			if low == nil || n.Cmp(low) < 0 {
				low, minRate = n, rate
			}
			if high == nil || n.Cmp(high) > 0 {
				high, maxRate = n, rate
			}
		}
		return minRate, maxRate
	}
	var rate string
	switch rule.Unit {
	case pricing.Request:
		rate = rule.PerRequest
	case pricing.Image:
		rate = rule.PerImage
	case pricing.Second:
		rate = rule.PerSecond
	case pricing.Token:
		input := rule.Per1000000UncachedInput
		if input == "" {
			input = rule.Per1000000Input
		}
		// Preserve distinct token rates in rule instead of presenting them as
		// a single price. Zero cache rates are still distinct rates.
		base, ok := new(big.Rat).SetString(input)
		if !ok {
			return "", ""
		}
		for _, value := range []string{rule.Per1000000Output, rule.Per1000000CacheRead, rule.Per1000000CacheWrite} {
			if value == "" {
				continue
			}
			n, ok := new(big.Rat).SetString(value)
			if !ok || n.Cmp(base) != 0 {
				return "", ""
			}
		}
		rate = input
	}
	return rate, rate
}

func lowestMediaPrice(rule pricing.Rule) string {
	if rule.MediaPrices == nil {
		return ""
	}
	if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
		return ""
	}
	var lowest *big.Rat
	var result string
	for _, row := range rule.MediaPrices.Rows {
		rate, ok := new(big.Rat).SetString(row.Rate)
		if ok && (lowest == nil || rate.Cmp(lowest) < 0) {
			lowest, result = rate, row.Rate
		}
	}
	return result
}

// Display only the saved platform price rule. Legacy catalog schedules in
// execution constraints must not supply a user-facing price.
func publicStatementCatalogPrice(price PublicPrice, row publicModelRow) PublicPrice {
	return xiaoxiaoStatementPublicPrice(price, row.priceVersionRule)
}

func publicTokenRateRule(rule pricing.Rule) string {
	if rule.IsFourRateMillionToken() {
		if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
			return TieredPublicRule
		}
		text := "每 100 万 Token 参考积分：未缓存输入 " + rule.Per1000000UncachedInput + "，输出 " + rule.Per1000000Output
		if rule.Per1000000CacheRead != "" {
			text += "，缓存读取 " + rule.Per1000000CacheRead
		}
		if rule.Per1000000CacheWrite != "" {
			text += "，缓存写入 " + rule.Per1000000CacheWrite
		}
		return text + "；按实际用量结算"
	}
	if rule.Per1000000Input != "" || rule.Per1000000Output != "" {
		if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
			return TieredPublicRule
		}
		return "每 100 万 Token 参考积分：未缓存输入 " + rule.Per1000000Input + "，输出 " + rule.Per1000000Output + "；按实际用量结算"
	}
	return TieredPublicRule
}
