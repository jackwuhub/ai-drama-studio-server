package models

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// XiaoxiaoTokenTiers retains the complete corroborated schedule in CNY per
// million tokens. The threshold applies to total input, including cache reads.
type XiaoxiaoTokenTiers struct {
	InputThreshold uint64            `json:"input_threshold"`
	Base           XiaoxiaoTokenTier `json:"base"`
	Long           XiaoxiaoTokenTier `json:"long_context"`
}

type XiaoxiaoTokenTier struct {
	Input      string `json:"input"`
	Output     string `json:"output"`
	CacheRead  string `json:"cache_read,omitempty"`
	CacheWrite string `json:"cache_write,omitempty"`
}

var xiaoxiaoTokenBoundary = regexp.MustCompile(`(?i)(≤|<=|>)\s*([1-9][0-9]{0,8})(K|M)?\s*(?:tokens?\s*)?(?:自动切换)?(标准档|长上下文档)`)

func xiaoxiaoTokenTiers(description string, evidence XiaoxiaoPriceEvidence) *XiaoxiaoTokenTiers {
	var boundary uint64
	var base, long bool
	for _, m := range xiaoxiaoTokenBoundary.FindAllStringSubmatch(description, -1) {
		n, err := strconv.ParseUint(m[2], 10, 64)
		if err != nil {
			return nil
		}
		factor := uint64(1)
		switch strings.ToUpper(m[3]) {
		case "K":
			factor = 1000
		case "M":
			factor = 1000000
		}
		if n > math.MaxUint64/factor {
			return nil
		}
		n *= factor
		if boundary != 0 && boundary != n {
			return nil
		}
		boundary = n
		if m[4] == "标准档" && (m[1] == "≤" || m[1] == "<=") {
			base = true
		} else if m[4] == "长上下文档" && m[1] == ">" {
			long = true
		} else {
			return nil
		}
	}
	if !base || !long || boundary == 0 {
		return nil
	}
	tiers := &XiaoxiaoTokenTiers{InputThreshold: boundary}
	seen := map[string]bool{}
	for _, r := range evidence.CatalogRates {
		if r.Unit != "per_1m_tokens" || r.Qualifier != "" || r.Rate == "" {
			return nil
		}
		var tier *XiaoxiaoTokenTier
		switch r.Tier {
		case "base":
			tier = &tiers.Base
		case "long_context":
			tier = &tiers.Long
		default:
			return nil
		}
		key := r.Tier + ":" + r.Dimension
		if seen[key] {
			return nil
		}
		seen[key] = true
		switch r.Dimension {
		case "input":
			tier.Input = r.Rate
		case "output":
			tier.Output = r.Rate
		case "cache_read":
			tier.CacheRead = r.Rate
		case "cache_write":
			tier.CacheWrite = r.Rate
		default:
			return nil
		}
	}
	if tiers.Base.Input == "" || tiers.Base.Output == "" || tiers.Long.Input == "" || tiers.Long.Output == "" ||
		(tiers.Base.CacheRead == "") != (tiers.Long.CacheRead == "") || (tiers.Base.CacheWrite == "") != (tiers.Long.CacheWrite == "") {
		return nil
	}
	return tiers
}
