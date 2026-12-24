package models

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	xiaoModePromptLimit        = regexp.MustCompile(`(纯文生视频|纯首帧|首尾帧图生视频)\s*(?:[（(][^（）()；;]*?提示词\s*≤\s*([0-9,]+)\s*字[）)]|\s*≤\s*([0-9,]+)\s*字)`)
	xiaoResolutionRatio        = regexp.MustCompile(`(?i)([0-9]{3,4}p)\s*仅支持\s*([0-9]+:[0-9]+(?:\s*/\s*[0-9]+:[0-9]+)*)`)
	xiaoResolutionDuration     = regexp.MustCompile(`(?i)([0-9]{3,4}p(?:\s*/\s*[0-9]{3,4}p)*)\s*上限\s*([0-9]+)\s*秒`)
	xiaoPromptRange            = regexp.MustCompile(`提示词\s*([0-9,]+)\s*[-–]\s*([0-9,]+)\s*字`)
	xiaoDurationWithSettlement = regexp.MustCompile(`^(?:支持\s*)?([0-9]+)\s*[-–]\s*([0-9]+)\s*整数秒（默认\s*([0-9]+)\s*秒，按实际成片秒数结算）$`)
)

// These are explicit claims in the supported-mode section. Negative clauses
// are separated before positive matching so a negated mode cannot be enabled.
func parseXiaoxiaoVideoConditions(result *XiaoxiaoParameterEvidence, description string) {
	for _, line := range strings.Split(description, "\n") {
		header, body, ok := strings.Cut(strings.TrimSpace(line), "：")
		if !ok {
			continue
		}
		header = strings.TrimSpace(strings.TrimPrefix(header, "•"))
		if header != "支持模式" && header != "规格参数" && header != "素材上限" {
			continue
		}
		source := "description." + header
		if header == "规格参数" {
			for _, clause := range xiaoxiaoDescriptionClauses(body) {
				if m := xiaoDurationWithSettlement.FindStringSubmatch(strings.TrimSuffix(clause, "。")); len(m) != 0 {
					result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "duration_seconds", Minimum: xiaoDescriptionNumber(m[1]), Maximum: xiaoDescriptionNumber(m[2]), Default: xiaoDescriptionNumber(m[3]), Source: source, Text: clause})
				}
			}
		}
		if header == "支持模式" {
			for _, clause := range strings.FieldsFunc(body, func(r rune) bool { return r == '；' || r == ';' || r == '。' }) {
				positive, negative, hasNegative := strings.Cut(clause, "不支持")
				if !hasNegative {
					positive, negative, hasNegative = strings.Cut(clause, "仅支持")
					if hasNegative {
						positive, negative = negative, ""
						hasNegative = false
					}
				}
				claims := []struct {
					name  string
					words []string
				}{
					{"text_to_video", []string{"文生视频", "纯文生"}},
					{"first_frame", []string{"首帧", "首尾帧"}},
					{"last_frame", []string{"首尾帧"}},
					{"multimodal_reference", []string{"多模态参考", "多模态音视频参考", "全能参考"}},
					{"reference_image", []string{"参考图"}}, {"reference_video", []string{"参考视频"}},
					{"reference_audio", []string{"参考音频"}},
				}
				for _, claim := range claims {
					for _, word := range claim.words {
						if strings.Contains(positive, word) && !strings.Contains(positive, "不可与") {
							result.CapabilityClaims = append(result.CapabilityClaims, XiaoxiaoCapabilityClaim{claim.name, true, source, clause})
							break
						}
						if hasNegative && strings.Contains(negative, word) {
							result.CapabilityClaims = append(result.CapabilityClaims, XiaoxiaoCapabilityClaim{claim.name, false, source, clause})
							break
						}
					}
				}
			}
		}
		if (strings.Contains(body, "支持仅参考音频") || strings.Contains(body, "支持仅音频")) && !strings.Contains(body, "不支持仅") {
			result.CapabilityClaims = append(result.CapabilityClaims, XiaoxiaoCapabilityClaim{"reference_audio_only", true, source, body})
		}
		for _, match := range xiaoModePromptLimit.FindAllStringSubmatch(body, -1) {
			mode := map[string]string{"纯文生视频": "text_to_video", "纯首帧": "first_frame_only", "首尾帧图生视频": "start_end_frames"}[match[1]]
			result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "prompt", Mode: mode,
				Maximum: xiaoDescriptionNumber(match[2] + match[3]), Source: source, Text: match[0]})
		}
		for _, match := range xiaoResolutionRatio.FindAllStringSubmatch(body, -1) {
			options := strings.Split(strings.ReplaceAll(match[2], " ", ""), "/")
			result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "aspect_ratio", Resolutions: []string{strings.ToLower(match[1])}, Options: options, Source: source, Text: match[0]})
		}
		for _, match := range xiaoResolutionDuration.FindAllStringSubmatch(body, -1) {
			res := strings.Split(strings.ToLower(strings.ReplaceAll(match[1], " ", "")), "/")
			result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "duration_seconds", Resolutions: res, Maximum: xiaoDescriptionNumber(match[2]), Source: source, Text: match[0]})
		}
		if match := xiaoPromptRange.FindStringSubmatch(body); len(match) != 0 {
			result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "prompt", Minimum: xiaoDescriptionNumber(match[1]), Maximum: xiaoDescriptionNumber(match[2]), Source: source, Text: match[0]})
		}
		if strings.Contains(body, "首尾帧不可与参考素材混用") {
			result.Conditions = append(result.Conditions, XiaoxiaoParameterCondition{Field: "media", Mode: "start_end_frames", Excludes: []string{"reference_image", "reference_video", "reference_audio"}, Source: source, Text: "首尾帧不可与参考素材混用"})
		}
	}
	// An explicit prohibition wins over a generic material-limit sentence.
	denied := map[string]bool{}
	for _, claim := range result.CapabilityClaims {
		if !claim.Supported {
			denied[claim.Name] = true
		}
	}
	if denied["multimodal_reference"] {
		denied["reference_image"], denied["reference_video"], denied["reference_audio"] = true, true, true
	}
	result.Media = filterXiaoxiaoDeniedMedia(result.Media, denied)
}

func filterXiaoxiaoDeniedMedia(media []XiaoxiaoParameterMedia, denied map[string]bool) []XiaoxiaoParameterMedia {
	filtered := media[:0]
	for _, item := range media {
		if item.Role == "reference" && denied["reference_"+item.Kind] {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func xiaoDescriptionNumber(raw string) *float64 {
	n, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
	if err != nil || n < 0 || n > 1000000 {
		return nil
	}
	return &n
}
