package models

import (
	"regexp"
	"strings"
)

var (
	xiaoFixedPlusSecond      = regexp.MustCompile(`^[¥￥]([0-9]+(?:\.[0-9]+)?)/秒\s*\+\s*[¥￥]([0-9]+(?:\.[0-9]+)?)/次$`)
	xiaoRequestReferenceRate = regexp.MustCompile(`(?i)^([0-9]{3,4}p):\s*[¥￥]([0-9]+(?:\.[0-9]+)?)/(?:次|条)\s*\+\s*参考视频[¥￥]([0-9]+(?:\.[0-9]+)?)/秒$`)
)

// Extract only fully corroborated components. This is a preview of quantities
// and rates. It does not authorize billing or infer rounding of media duration.
func xiaoxiaoVideoPriceComponents(raw, description string) []XiaoxiaoPriceComponent {
	compact := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), "￥", "¥"))
	}
	prose := compact(description)
	if match := xiaoFixedPlusSecond.FindStringSubmatch(strings.TrimSpace(raw)); len(match) != 0 {
		if strings.Contains(prose, "¥"+match[1]+"/秒") && strings.Contains(prose, "¥"+match[2]+"/次") &&
			strings.Contains(prose, "按秒") && strings.Contains(prose, "+") {
			return []XiaoxiaoPriceComponent{{Quantity: "output_seconds", Unit: "second", Rate: match[1]}, {Quantity: "request", Unit: "request", Rate: match[2]}}
		}
		return nil
	}
	if !strings.Contains(prose, "参考视频") || !strings.Contains(prose, "不传参考视频不加收") {
		return nil
	}
	var out []XiaoxiaoPriceComponent
	seen := map[string]bool{}
	for part := range strings.SplitSeq(strings.ReplaceAll(raw, "·", "|"), "|") {
		match := xiaoRequestReferenceRate.FindStringSubmatch(strings.TrimSpace(part))
		if len(match) == 0 {
			return nil
		}
		resolution := strings.ToLower(match[1])
		if seen[resolution] || !strings.Contains(prose, resolution+"¥"+match[2]+"/条") && !strings.Contains(prose, resolution+"¥"+match[2]+"/次") ||
			!strings.Contains(prose, "参考视频¥"+match[3]+"/秒") {
			return nil
		}
		seen[resolution] = true
		out = append(out, XiaoxiaoPriceComponent{resolution, "request", "request", match[2]}, XiaoxiaoPriceComponent{resolution, "reference_video_seconds", "second", match[3]})
	}
	return out
}
