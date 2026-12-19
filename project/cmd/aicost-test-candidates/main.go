// aicost-test-candidates is a local operator-only, read-only shortlist. It
// never submits a paid generation request or publishes upstream costs to users.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"sort"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)
var decimalNumber = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

type candidate struct {
	id, category, unit, price, simulation, check string
}

type catalogModel struct {
	Name             string                     `json:"model_name"`
	Type             string                     `json:"model_type"`
	Quota            *int                       `json:"quota_type"`
	Mode             string                     `json:"billing_mode"`
	Expr             json.RawMessage            `json:"billing_expr"`
	BasePrice        json.RawMessage            `json:"model_price"`
	ModelRatio       json.RawMessage            `json:"model_ratio"`
	CompletionRatio  json.RawMessage            `json:"completion_ratio"`
	GroupRatios      map[string]json.RawMessage `json:"group_ratios"`
	GroupModelPrices map[string]json.RawMessage `json:"group_model_prices"`
	EnabledGroups    []string                   `json:"enable_groups"`
	VideoBillingUnit string                     `json:"video_billing_unit"`
	CacheRatio       json.RawMessage            `json:"cache_ratio"`
	CreateCacheRatio json.RawMessage            `json:"create_cache_ratio"`
	ImageRatio       json.RawMessage            `json:"image_ratio"`
	AudioRatio       json.RawMessage            `json:"audio_ratio"`
	AudioOutputRatio json.RawMessage            `json:"audio_completion_ratio"`
}

// number preserves the original catalog number and refuses strings, exponent
// notation, negative values, nulls and unboundedly long values. No currency is
// inferred from a catalog value.
func number(raw json.RawMessage, positive bool) (string, bool) {
	s := string(raw)
	if len(s) > 60 || !decimalNumber.MatchString(s) {
		return "", false
	}
	r, ok := new(big.Rat).SetString(s)
	return s, ok && (!positive || r.Sign() > 0)
}

func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// These fixed quantities are hypothetical and do not establish a billable
// request shape or a conversion from upstream quota units to platform points.
func simulateFixed(price string, quantity int64) string {
	value, _ := new(big.Rat).SetString(price)
	return new(big.Rat).Mul(value, big.NewRat(quantity, 1)).FloatString(6)
}

func simulateToken(input, output, group string) string {
	in, _ := new(big.Rat).SetString(input)
	out, _ := new(big.Rat).SetString(output)
	groupRatio, _ := new(big.Rat).SetString(group)
	// 1000 input and 500 output tokens are illustrative only. The catalog
	// ratios have no verified quota-per-token denominator or currency.
	units := new(big.Rat).Add(new(big.Rat).Mul(in, big.NewRat(1000, 1)), new(big.Rat).Mul(new(big.Rat).Mul(in, out), big.NewRat(500, 1)))
	return units.Mul(units, groupRatio).FloatString(6)
}

func selectCandidate(m catalogModel, group string) (candidate, bool) {
	if !safeID.MatchString(m.Name) || (m.Type != "language" && m.Type != "image" && m.Type != "video") ||
		m.Quota == nil || m.Mode != "" || !absent(m.Expr) || group == "" {
		return candidate{}, false
	}
	// Never extrapolate a price from another group. Group names are private and
	// deliberately never stored in the output candidate.
	allowed := false
	for _, enabledGroup := range m.EnabledGroups {
		if enabledGroup == group {
			allowed = true
		}
	}
	if !allowed {
		return candidate{}, false
	}
	ratio, validRatio := number(m.GroupRatios[group], true)
	c := candidate{id: m.Name, category: m.Type, check: "核对令牌实际分组、专属折扣、规格/端点和消费日志；目录单位非币种"}
	switch *m.Quota {
	case 1:
		if !validRatio {
			if _, exists := m.GroupModelPrices[group]; !exists {
				return candidate{}, false
			}
		}
		if m.Type == "video" {
			if m.VideoBillingUnit != "request" && m.VideoBillingUnit != "second" {
				return candidate{}, false
			}
			c.unit = m.VideoBillingUnit
		} else if m.VideoBillingUnit == "" {
			c.unit = "request (待核实输出数量)"
		} else {
			return candidate{}, false
		}
		quantity := int64(1)
		label := "假设1次计费="
		if c.unit == "second" {
			quantity = 10
			label = "假设10秒计费="
		}
		if override, exists := m.GroupModelPrices[group]; exists {
			if value, ok := number(override, false); ok {
				c.price = "分组独立目录单价=" + value + " (不再乘倍率)"
				c.simulation = label + simulateFixed(value, quantity) + "目录数值"
			}
		} else if base, ok := number(m.BasePrice, true); ok {
			c.price = "目录基础单价=" + base + " × 分组倍率=" + ratio
			baseRat, _ := new(big.Rat).SetString(base)
			groupRat, _ := new(big.Rat).SetString(ratio)
			c.simulation = label + new(big.Rat).Mul(new(big.Rat).Mul(baseRat, groupRat), big.NewRat(quantity, 1)).FloatString(6) + "目录数值"
		}
	case 0:
		if !validRatio {
			return candidate{}, false
		}
		// The catalog supplies token ratios, not a direct monetary price.
		// Complex cached/multimodal token pricing needs manual interpretation.
		if m.Type != "language" || m.VideoBillingUnit != "" ||
			!absent(m.CacheRatio) || !absent(m.CreateCacheRatio) || !absent(m.ImageRatio) ||
			!absent(m.AudioRatio) || !absent(m.AudioOutputRatio) || len(m.GroupModelPrices) != 0 {
			return candidate{}, false
		}
		input, inputOK := number(m.ModelRatio, true)
		output, outputOK := number(m.CompletionRatio, true)
		if inputOK && outputOK {
			c.unit = "input/output token (倍率，非货币价格)"
			c.price = "输入倍率=" + input + " 输出相对倍率=" + output + " 分组倍率=" + ratio
			c.simulation = "假设输入1000、输出500 token：倍率加权量=" + simulateToken(input, output, ratio) + "（无已核实费用换算）"
		}
	}
	if c.price != "" {
		return c, true
	}
	return candidate{}, false
}

func shortlist(raw []byte, visible []string, group string) (map[string][]candidate, int, error) {
	snapshot, err := models.ImportAICostSnapshot(raw, "local-operator-review", time.Now())
	if err != nil {
		return nil, 0, err
	}
	allowed := make(map[string]bool, len(visible))
	for _, id := range visible {
		allowed[id] = true
	}
	result := map[string][]candidate{"language": {}, "image": {}, "video": {}}
	ids := make([]string, 0, len(snapshot.Models))
	for id := range snapshot.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !allowed[id] {
			continue
		}
		var m catalogModel
		if err := json.Unmarshal(snapshot.Models[id], &m); err != nil {
			continue
		}
		if c, ok := selectCandidate(m, group); ok && len(result[c.category]) < 3 {
			result[c.category] = append(result[c.category], c)
		}
	}
	return result, len(snapshot.Models), nil
}

func main() {
	group := os.Getenv("AICOST_GROUP") // explicit operator-selected token group; never printed
	if group == "" {
		fmt.Fprintln(os.Stderr, "operator group unavailable")
		os.Exit(1)
	}
	client, err := aicost.NewFromEnv("AICOST_TOKEN")
	if err != nil {
		fmt.Fprintln(os.Stderr, "AICost credential unavailable")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	visible, err := client.FetchModelIDs(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "model visibility query failed")
		os.Exit(1)
	}
	raw, err := client.FetchCatalog(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "price catalog query failed")
		os.Exit(1)
	}
	selected, total, err := shortlist(raw, visible, group)
	if err != nil {
		fmt.Fprintln(os.Stderr, "catalog validation failed")
		os.Exit(1)
	}
	fmt.Printf("本机运营只读候选：目录型号数=%d；候选按模型 ID 排序而非价格排序；下列模拟仅是假设用量的目录数值/倍率，不是实扣、币种或平台售价；未调用付费生成。\n", total)
	for _, category := range []string{"language", "image", "video"} {
		fmt.Printf("%s 候选数=%d\n", category, len(selected[category]))
		for _, c := range selected[category] {
			fmt.Printf("  %s | %s | %s | %s | %s\n", c.id, c.price, c.unit, c.simulation, c.check)
		}
	}
}
