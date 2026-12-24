package models

import (
	"math/big"
	"regexp"
	"sort"
	"strings"
)

// xiaoxiaoPreferredComparablePrices selects the lower text rate and the
// higher image or video rate within the same dimension and unit.
func xiaoxiaoPreferredComparablePrices(category, raw, description string) (string, string) {
	type key struct{ dimension, unit string }
	type quote struct {
		key
		amount string
	}
	parts := []string{raw}
	separator := ""
	var structured []quote
	add := func(dimension, price string) bool {
		m := xiaoxiaoPriceRate.FindStringSubmatch(strings.TrimSpace(price))
		if m == nil {
			return false
		}
		unit := m[3]
		if category == "chat" && unit == "1M" {
			unit = "M"
		}
		if category == "video" && unit == "条" {
			unit = "次"
		}
		structured = append(structured, quote{key{dimension, unit}, m[1] + m[2]})
		return true
	}
	if category == "video" {
		sep := ""
		if strings.Contains(raw, "|") {
			sep = "|"
		} else if strings.Contains(raw, "·") {
			sep = "·"
		}
		if sep != "" {
			var selected []string
			indices := make(map[string]int)
			for _, part := range strings.Split(raw, sep) {
				match := xiaoxiaoPriceVideo.FindStringSubmatch(strings.TrimSpace(part))
				if match == nil {
					return raw, description
				}
				key := strings.ToLower(match[1])
				if i, exists := indices[key]; exists {
					old := xiaoxiaoPriceVideo.FindStringSubmatch(strings.TrimSpace(selected[i]))
					av, ar := xiaoxiaoEvidenceRate(match[2], "秒", 1)
					bv, br := xiaoxiaoEvidenceRate(old[2], "秒", 1)
					a, ok := new(big.Rat).SetString(av)
					b, valid := new(big.Rat).SetString(bv)
					if ar != "" || br != "" || !ok || !valid {
						return raw, description
					}
					if a.Cmp(b) > 0 {
						selected[i] = strings.TrimSpace(part)
					}
				} else {
					indices[key] = len(selected)
					selected = append(selected, strings.TrimSpace(part))
				}
			}
			if len(selected) < len(strings.Split(raw, sep)) {
				raw = strings.Join(selected, " "+sep+" ")
			}
		}
	}
	switch category {
	case "chat":
		if strings.Contains(raw, "|") {
			return raw, description
		}
		separator = "·"
		parts = strings.Split(raw, separator)
		for _, part := range parts {
			m := xiaoxiaoPriceToken.FindStringSubmatch(strings.TrimSpace(part))
			if m == nil || !add(m[1], m[2]) {
				return raw, description
			}
		}
	case "video":
		if strings.ContainsAny(raw, "|·") || xiaoxiaoPriceVideo.MatchString(strings.TrimSpace(raw)) {
			if strings.Contains(raw, "|") {
				separator = "|"
			} else if strings.Contains(raw, "·") {
				separator = "·"
			}
			if separator != "" {
				parts = strings.Split(raw, separator)
			}
			for _, part := range parts {
				m := xiaoxiaoPriceVideo.FindStringSubmatch(strings.TrimSpace(part))
				if m == nil || !add(strings.ToLower(m[1]), m[2]) {
					return raw, description
				}
			}
		} else if !add("base", strings.TrimPrefix(raw, "一口价")) {
			return raw, description
		}
	case "image":
		if !add("base", strings.TrimPrefix(raw, "一口价")) {
			return raw, description
		}
	default:
		return raw, description
	}
	selectedRates := make(map[key]string)
	preferred := func(a, b string) bool {
		x, ok := new(big.Rat).SetString(a)
		y, otherOK := new(big.Rat).SetString(b)
		return ok && otherOK && (category == "chat" && x.Cmp(y) < 0 || (category == "image" || category == "video") && x.Cmp(y) > 0)
	}
	// Repeated structured entries for the same dimension and unit are
	// comparable too. Keep the preferred entry in the comparison copy.
	var unique []quote
	var uniqueParts []string
	positions := make(map[key]int)
	for i, q := range structured {
		if pos, exists := positions[q.key]; exists {
			if preferred(q.amount, unique[pos].amount) {
				unique[pos], uniqueParts[pos] = q, parts[i]
			}
			continue
		}
		positions[q.key] = len(unique)
		unique, uniqueParts = append(unique, q), append(uniqueParts, parts[i])
	}
	originalCount := len(parts)
	if len(uniqueParts) < originalCount {
		for i := range uniqueParts {
			uniqueParts[i] = strings.TrimSpace(uniqueParts[i])
		}
		if separator != "" {
			separator = " " + separator + " "
		}
	}
	structured, parts = unique, uniqueParts
	for _, q := range structured {
		selectedRates[q.key] = q.amount
	}
	type claim struct {
		key
		start, end int
		amount     string
	}
	var claims []claim
	collect := func(re *regexp.Regexp, dimensionGroup, amountGroup, unitGroup int) {
		for _, m := range re.FindAllStringSubmatchIndex(description, -1) {
			start, end := m[amountGroup*2], m[amountGroup*2+1]
			if start < 0 || !(strings.HasPrefix(description[start:end], "¥") || strings.HasPrefix(description[start:end], "￥")) {
				continue
			}
			dimension := "base"
			if dimensionGroup != 0 {
				dimension = strings.ToLower(description[m[dimensionGroup*2]:m[dimensionGroup*2+1]])
			}
			unit := description[m[unitGroup*2]:m[unitGroup*2+1]]
			if category == "video" && unit == "条" {
				unit = "次"
			}
			if category == "chat" && unit == "1M" {
				unit = "M"
			}
			amount := strings.TrimSpace(strings.TrimLeft(description[start:end], "¥￥"))
			k := key{dimension, unit}
			if current, ok := selectedRates[k]; ok {
				claims = append(claims, claim{k, start, end, amount})
				if preferred(amount, current) {
					selectedRates[k] = amount
				}
			}
		}
	}
	if category == "video" && (separator != "" || xiaoxiaoPriceVideo.MatchString(strings.TrimSpace(raw))) {
		description = xiaoxiaoVideoClaim.ReplaceAllStringFunc(description, func(text string) string {
			m := xiaoxiaoVideoClaim.FindStringSubmatch(text)
			if m == nil || !strings.Contains(m[1], "/") {
				return text
			}
			var expanded []string
			for label := range strings.SplitSeq(m[1], "/") {
				expanded = append(expanded, strings.TrimSpace(label)+" "+m[2]+"/"+m[3])
			}
			return strings.Join(expanded, " · ")
		})
	}
	switch category {
	case "chat":
		collect(xiaoxiaoTokenClaim, 1, 2, 3)
	case "video":
		if separator != "" || xiaoxiaoPriceVideo.MatchString(strings.TrimSpace(raw)) {
			collect(xiaoxiaoVideoClaim, 1, 2, 3)
		} else {
			collect(xiaoxiaoPriceClaim, 0, 1, 2)
		}
	case "image":
		collect(xiaoxiaoPriceClaim, 0, 1, 2)
	}
	if len(claims) == 0 {
		if len(parts) == originalCount || separator == "" {
			return raw, description
		}
		return strings.Join(parts, separator), description
	}
	// Rewrite the internal comparison copy on both sides, keeping all units,
	// labels and other text for the existing basis and ambiguity checks.
	sort.Slice(claims, func(i, j int) bool { return claims[i].start > claims[j].start })
	for _, c := range claims {
		description = description[:c.start] + "¥" + selectedRates[c.key] + description[c.end:]
	}
	for i, q := range structured {
		if q.amount != selectedRates[q.key] {
			if currency := strings.IndexAny(parts[i], "¥￥"); currency >= 0 {
				parts[i] = parts[i][:currency] + strings.Replace(parts[i][currency:], q.amount, selectedRates[q.key], 1)
			}
		}
	}
	if separator == "" {
		return parts[0], description
	}
	return strings.Join(parts, separator), description
}
