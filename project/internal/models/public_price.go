package models

import (
	"encoding/json"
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

func publicStatementCatalogPrice(price PublicPrice, row publicModelRow) PublicPrice {
	price = xiaoxiaoStatementPublicPrice(price, row.priceVersionRule)
	var schedule struct {
		Rates   json.RawMessage `json:"xiaoxiao_video_quote_rates"`
		Tariffs json.RawMessage `json:"xiaoxiao_video_tariffs"`
	}
	if row.capability == "video_generation" && json.Unmarshal(row.constraints, &schedule) == nil && len(schedule.Tariffs) != 0 {
		price.Rule = xiaoxiaoStatementDisplay + TieredPublicRule
		var pinned pricing.Rule
		if strictJSON(row.priceVersionRule, &pinned) != nil || hasDuplicateJSONKeys(row.priceVersionRule) {
			return price
		}
		contract, err := activationQuoteContract(Activation{ID: row.offeringID, Capability: row.capability, MaxPoints: row.maxPoints,
			Constraints: row.constraints, Price: pricing.Version{ID: row.offeringID, OfferingID: row.offeringID, Rule: pinned}})
		if err != nil || len(contract.CatalogVideoTariffs) == 0 {
			return price
		}
		var lines []string
		for _, res := range contract.AllowedParameters["resolution"].Values {
			t := contract.CatalogVideoTariffs[res]
			base, _ := new(big.Rat).SetString(t.Base)
			factor := xiaoxiaoMarkupFactor(contract.CatalogQuoteMarkup)
			format := func(n *big.Rat) string {
				return strings.TrimRight(strings.TrimRight(n.Mul(n, factor).FloatString(14), "0"), ".")
			}
			unit := "次"
			if t.Unit == pricing.Second {
				unit = "秒"
			}
			line := res + " " + format(base) + " 积分/" + unit
			if t.RequestFee != "" {
				fee, _ := new(big.Rat).SetString(t.RequestFee)
				line += " + " + format(fee) + " 积分/次"
			}
			if t.ReferencePerSecond != "" {
				fee, _ := new(big.Rat).SetString(t.ReferencePerSecond)
				line += " + " + format(fee) + " 积分/参考视频秒"
			}
			lines = append(lines, line)
		}
		price.Rule = xiaoxiaoStatementDisplay + strings.Join(lines, "；")
		return price
	}
	if row.capability != "video_generation" || json.Unmarshal(row.constraints, &schedule) != nil || len(schedule.Rates) == 0 {
		return price
	}
	// For a resolution schedule the scalar rule is its highest-tier reserve,
	// not a catalog rate. Never display it, even if the schedule is invalid.
	price.Rule = xiaoxiaoStatementDisplay + TieredPublicRule
	var pinned pricing.Rule
	if price.Unit != string(pricing.Second) || publicationOnly(row.constraints) || reviewedVideoReference(row.constraints) ||
		strictJSON(row.priceVersionRule, &pinned) != nil || hasDuplicateJSONKeys(row.priceVersionRule) {
		return price
	}
	contract, err := activationQuoteContract(Activation{ID: row.offeringID, Capability: row.capability, MaxPoints: row.maxPoints,
		Constraints: row.constraints, Price: pricing.Version{ID: row.offeringID, OfferingID: row.offeringID, Rule: pinned}})
	if err != nil || len(contract.CatalogVideoQuoteRates) == 0 {
		return price
	}
	var lowest *big.Rat
	for _, resolution := range contract.AllowedParameters["resolution"].Values {
		rate, _ := new(big.Rat).SetString(contract.CatalogVideoQuoteRates[resolution]) // validated by activationQuoteContract
		if lowest == nil || rate.Cmp(lowest) < 0 {
			lowest = rate
		}
	}
	// Six fractional places in the rate and eight in the markup factor.
	// Keep the exact display product; the hold and quote round separately.
	points := strings.TrimRight(strings.TrimRight(lowest.Mul(lowest, xiaoxiaoMarkupFactor(contract.CatalogQuoteMarkup)).FloatString(14), "0"), ".")
	price.Rule = xiaoxiaoStatementDisplay + "最低 " + points + " 积分 / 秒；目录估算按所选分辨率和时长计算。"
	return price
}

func publicTokenRateRule(rule pricing.Rule) string {
	if rule.Per1000000Input != "" || rule.Per1000000Output != "" {
		if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
			return TieredPublicRule
		}
		return "每 100 万 Token 参考积分：输入（含缓存） " + rule.Per1000000Input + "，输出 " + rule.Per1000000Output + "；按实际用量结算"
	}
	parts := make([]string, 0, 4)
	for _, dim := range []struct{ label, value string }{
		{"未缓存输入", rule.Per1000UncachedInput}, {"输出", rule.Per1000Output},
		{"缓存读取", rule.Per1000CacheRead}, {"缓存写入", rule.Per1000CacheWrite},
	} {
		if !validPoints(dim.value) {
			continue // Missing or invalid rate is unknown, not zero.
		}
		rate, _ := new(big.Rat).SetString(dim.value) // validPoints accepts only decimals.
		rate.Mul(rate, big.NewRat(1000, 1))
		exact := strings.TrimRight(strings.TrimRight(rate.FloatString(6), "0"), ".")
		parts = append(parts, dim.label+" "+exact)
	}
	if len(parts) == 0 {
		return TieredPublicRule
	}
	return "每 100 万 Token 参考积分：" + strings.Join(parts, "，") + "；按实际用量结算"
}
