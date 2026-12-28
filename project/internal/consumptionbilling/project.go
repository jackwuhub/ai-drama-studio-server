// Package consumptionbilling projects immutable pricing evidence into a
// user-facing explanation. It never returns supplier rates or markup.
package consumptionbilling

import (
	"encoding/json"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
)

var decimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$`)
var resolution = regexp.MustCompile(`^[0-9]{2,4}p$`)

func number(s string) (*big.Rat, bool) {
	if !decimal.MatchString(s) {
		return nil, false
	}
	n, ok := new(big.Rat).SetString(s)
	return n, ok && n.Sign() >= 0
}

// The published platform conversion is one base point per CNY. Keep the
// decimal product intact for display; settlement rounds at the posting boundary.
func markedRate(rate, percent string) (string, bool) {
	r, ok := number(rate)
	p, pok := number(percent)
	if !ok || !pok || p.Cmp(big.NewRat(10000, 1)) > 0 {
		return "", false
	}
	r.Mul(r, new(big.Rat).Add(big.NewRat(1, 1), new(big.Rat).Quo(p, big.NewRat(100, 1))))
	s := strings.TrimRight(strings.TrimRight(r.FloatString(20), "0"), ".")
	return s, true
}

func Project(e wallet.BillingEvidence, kind string) *wallet.ConsumptionBilling {
	var rule pricing.Rule
	var source models.PriceSource
	ruleOK := json.Unmarshal(e.Rule, &rule) == nil
	sourceOK := json.Unmarshal(e.Source, &source) == nil
	var usage struct {
		Requests *uint64 `json:"requests"`
		Images   *uint64 `json:"images"`
		Seconds  *uint64 `json:"seconds"`
		Input    *uint64 `json:"uncached_input"`
		Output   *uint64 `json:"output"`
		Read     *uint64 `json:"cache_read"`
		Write    *uint64 `json:"cache_write"`
	}
	var observed struct {
		Input             *uint64 `json:"input_tokens"`
		Output            *uint64 `json:"output_tokens"`
		Seconds           float64 `json:"actual_seconds"`
		Resolution        string  `json:"result_resolution"`
		Unavailable       bool    `json:"usage_unavailable"`
		OperatorConfirmed bool    `json:"operator_confirmed"`
	}
	_ = json.Unmarshal(e.Usage, &usage)
	_ = json.Unmarshal(e.Observed, &observed)
	d := &wallet.ConsumptionBilling{Mode: "—", Usage: []wallet.BillingQuantity{}, Tiers: []wallet.BillingTier{}}
	if ruleOK {
		switch rule.Unit {
		case pricing.Request:
			d.Mode = "按次计费"
		case pricing.Image:
			d.Mode = "按张计费"
		case pricing.Second:
			d.Mode = "按秒计费"
		case pricing.Token:
			d.Mode = "按 Token 计费"
		case pricing.Tiered:
			d.Mode = "动态计费"
		}
	}
	add := func(label string, n *uint64) {
		if n != nil && *n <= 1<<53-1 {
			d.Usage = append(d.Usage, wallet.BillingQuantity{Label: label, Value: strconv.FormatUint(*n, 10)})
		}
	}
	switch kind {
	case "text":
		if observed.Unavailable || observed.OperatorConfirmed {
			usage.Read, usage.Write = nil, nil
		} else if observed.Input == nil && usage.Input != nil && *usage.Input <= 1<<53-1 &&
			(usage.Read == nil || *usage.Read <= 1<<53-1) && (usage.Write == nil || *usage.Write <= 1<<53-1) {
			total := *usage.Input
			if usage.Read != nil {
				total += *usage.Read
			}
			if usage.Write != nil {
				total += *usage.Write
			}
			observed.Input = &total
		}
		if observed.Output == nil && !observed.Unavailable && !observed.OperatorConfirmed {
			observed.Output = usage.Output
		}
		add("输入 Token", observed.Input)
		add("输出 Token", observed.Output)
		add("缓存读取 Token", usage.Read)
		add("缓存写入 Token", usage.Write)
	case "video_generation":
		res := strings.ToLower(e.ConfirmedTier)
		if res == "" {
			res = strings.ToLower(observed.Resolution)
		}
		if resolution.MatchString(res) {
			d.Usage = append(d.Usage, wallet.BillingQuantity{Label: "分辨率", Value: res})
		}
		if usage.Seconds != nil && *usage.Seconds > 0 {
			add("计费秒数", usage.Seconds)
		} else if observed.Seconds > 0 && observed.Seconds <= 86400 {
			d.Usage = append(d.Usage, wallet.BillingQuantity{Label: "视频时长（秒）", Value: strconv.FormatFloat(observed.Seconds, 'f', -1, 64)})
		}
		if usage.Requests != nil && *usage.Requests > 0 {
			add("调用次数", usage.Requests)
		}
	default:
		if usage.Images != nil && *usage.Images > 0 {
			add("图片数量", usage.Images)
		}
		if usage.Requests != nil && *usage.Requests > 0 {
			add("调用次数", usage.Requests)
		}
	}
	percent, statement := source.XiaoxiaoStatementPercent()
	addRate := func(t *wallet.BillingTier, label, value, unit string, applyMarkup bool) {
		if applyMarkup {
			var ok bool
			value, ok = markedRate(value, percent)
			if !ok {
				return
			}
		} else if _, ok := number(value); !ok {
			return
		}
		t.Rates = append(t.Rates, wallet.BillingRate{Label: label, Points: value, Unit: unit})
	}
	// Platform-owned additive rules already contain public point rates.
	// Their scalar rate is the base, with options resolved from the frozen request.
	if ruleOK && rule.AdditivePrices != nil {
		if _, err := pricing.SelectMediaRule(rule, []byte(`{}`)); err != nil {
			return d
		}
		projectAdditive(d, rule, e.Parameters, addRate)
		return d
	}
	if statement && kind == "video_generation" && len(source.XiaoxiaoCatalogVideoTariffs) > 0 {
		d.Mode = "组合计费"
		keys := make([]string, 0, len(source.XiaoxiaoCatalogVideoTariffs))
		for k := range source.XiaoxiaoCatalogVideoTariffs {
			if resolution.MatchString(k) {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			return len(keys[i]) < len(keys[j]) || len(keys[i]) == len(keys[j]) && keys[i] < keys[j]
		})
		hit := strings.ToLower(e.ConfirmedTier)
		if hit == "" {
			hit = strings.ToLower(observed.Resolution)
		}
		for _, k := range keys {
			tariff := source.XiaoxiaoCatalogVideoTariffs[k]
			if !tariff.Valid() {
				continue
			}
			t := wallet.BillingTier{Label: k, Matched: k == hit}
			if tariff.Unit == pricing.Second {
				addRate(&t, "输出视频", tariff.Base, "秒", true)
			} else {
				addRate(&t, "生成请求", tariff.Base, "次", true)
			}
			if tariff.RequestFee != "" {
				addRate(&t, "固定费用", tariff.RequestFee, "次", true)
			}
			if tariff.ReferencePerSecond != "" {
				addRate(&t, "参考视频", tariff.ReferencePerSecond, "秒", true)
			}
			if len(t.Rates) > 0 {
				d.Tiers = append(d.Tiers, t)
				if t.Matched {
					d.MatchedTier = k
				}
			}
		}
		return d
	}
	if statement && kind == "video_generation" && len(source.XiaoxiaoCatalogVideoRates) > 0 {
		d.Mode = "动态计费"
		keys := make([]string, 0, len(source.XiaoxiaoCatalogVideoRates))
		for k := range source.XiaoxiaoCatalogVideoRates {
			if resolution.MatchString(strings.ToLower(k)) {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			return len(keys[i]) < len(keys[j]) || len(keys[i]) == len(keys[j]) && keys[i] < keys[j]
		})
		hit := strings.ToLower(e.ConfirmedTier)
		if hit == "" {
			hit = strings.ToLower(observed.Resolution)
		}
		for _, k := range keys {
			t := wallet.BillingTier{Label: strings.ToLower(k), Matched: strings.EqualFold(k, hit)}
			addRate(&t, "视频", source.XiaoxiaoCatalogVideoRates[k], "秒", true)
			if len(t.Rates) > 0 {
				d.Tiers = append(d.Tiers, t)
				if t.Matched {
					d.MatchedTier = t.Label
				}
			}
		}
		return d
	}
	if statement && kind == "text" && source.XiaoxiaoCatalogTokenTiers != nil {
		d.Mode = "动态计费"
		tiers := source.XiaoxiaoCatalogTokenTiers
		for _, entry := range []struct {
			label string
			tier  models.XiaoxiaoTokenTier
			long  bool
		}{
			{"标准档", tiers.Base, false}, {"长上下文档", tiers.Long, true},
		} {
			t := wallet.BillingTier{Label: entry.label}
			if tiers.InputThreshold > 0 {
				operator := "≤"
				if entry.long {
					operator = ">"
				}
				t.Condition = "输入 Token " + operator + " " + strconv.FormatUint(tiers.InputThreshold, 10)
			}
			if observed.Input != nil && tiers.InputThreshold > 0 {
				t.Matched = (*observed.Input > tiers.InputThreshold) == entry.long
			}
			addRate(&t, "输入", entry.tier.Input, "百万 Token", true)
			addRate(&t, "输出", entry.tier.Output, "百万 Token", true)
			addRate(&t, "缓存读取", entry.tier.CacheRead, "百万 Token", true)
			addRate(&t, "缓存写入", entry.tier.CacheWrite, "百万 Token", true)
			if len(t.Rates) > 0 {
				d.Tiers = append(d.Tiers, t)
				if t.Matched {
					d.MatchedTier = t.Label
				}
			}
		}
		return d
	}
	// A per-second statement scalar can be a reservation ceiling. Without a
	// resolution schedule it cannot explain the charged video tier. Published
	// token and per-request/image rules can still be shown as reference rates.
	if !sourceOK || !ruleOK || rule.IsTiered() ||
		(source.BillingMode == models.BillingXiaoxiaoStatement &&
			(!statement || rule.Unit == pricing.Second)) {
		return d
	}
	if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
		return d
	}
	t := wallet.BillingTier{Label: "平台费率"}
	switch rule.Unit {
	case pricing.Request:
		addRate(&t, "调用", rule.PerRequest, "次", false)
	case pricing.Image:
		addRate(&t, "图片", rule.PerImage, "张", false)
	case pricing.Second:
		addRate(&t, "视频", rule.PerSecond, "秒", false)
	case pricing.Token:
		if rule.IsFourRateMillionToken() {
			for _, part := range []struct{ label, value string }{{"未缓存输入", rule.Per1000000UncachedInput}, {"输出", rule.Per1000000Output}, {"缓存读取", rule.Per1000000CacheRead}, {"缓存写入", rule.Per1000000CacheWrite}} {
				addRate(&t, part.label, part.value, "百万 Token", false)
			}
		} else if rule.IsTwoRateToken() {
			addRate(&t, "输入（含缓存）", rule.Per1000000Input, "百万 Token", false)
			addRate(&t, "输出", rule.Per1000000Output, "百万 Token", false)
		} else {
			rule = rule.MillionTokenRates()
			for _, part := range []struct{ label, value string }{{"未缓存输入", rule.Per1000000UncachedInput}, {"输出", rule.Per1000000Output}, {"缓存读取", rule.Per1000000CacheRead}, {"缓存写入", rule.Per1000000CacheWrite}} {
				addRate(&t, part.label, part.value, "百万 Token", false)
			}
		}
	}
	if len(t.Rates) > 0 {
		d.Tiers = append(d.Tiers, t)
	}
	return d
}
