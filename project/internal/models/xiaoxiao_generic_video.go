package models

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

var (
	genericVideoResolution = regexp.MustCompile(`(?i)[1-9][0-9]{2,3}p|[24]k`)
	genericVideoDuration   = regexp.MustCompile(`(?:时长\s*|支持\s*)?([1-9][0-9]{0,2})\s*[–—-]\s*([1-9][0-9]{0,2})(?:\s*(?:连续)?整数秒|\s*秒|\s*s)`)
	genericVideoAspect     = regexp.MustCompile(`(?:全画幅|画幅|比例)(?:支持|可选)?\s*[（(]?\s*((?:[1-9][0-9]?:[1-9][0-9]?|auto|adaptive)(?:\s*/\s*(?:[1-9][0-9]?:[1-9][0-9]?|auto|adaptive))*)`)
	genericVideoDefault    = regexp.MustCompile(`默认\s*([1-9][0-9]{0,2})(?:\s*秒|s)`)
	genericVideoRatioLimit = regexp.MustCompile(`(?i)([0-9]{3,4}p)\s*仅(?:支持)?\s*([0-9]+:[0-9]+(?:\s*/\s*[0-9]+:[0-9]+)*)`)
	genericVideoTimeLimit  = regexp.MustCompile(`(?i)([0-9]{3,4}p(?:\s*/\s*[0-9]{3,4}p)*)\s*上限\s*([0-9]+)\s*秒`)
	genericVideoExcluded   = regexp.MustCompile(`（不支持\s*(?:[0-9]{3,4}[pP]|adaptive)(?:\s*/\s*(?:[0-9]{3,4}[pP]|adaptive))*(?:，默认\s*[0-9]{3,4}[pP])?）`)
)

// A conservative prompt-only projection. Catalog prose supplies the supported
// options; the existing price and activation gates independently check units,
// selected resolutions and settlement evidence. No reference fields are enabled.
func xiaoxiaoGenericPromptVideoContract(id string, endpoint, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	var zero xiao.VideoContract
	path := xiaoxiaoEvidenceString(endpoint)
	frames := strings.Contains(description, "不支持纯文生") &&
		strings.Contains(description, "首帧") && strings.Contains(description, "first_frame / last_frame")
	if !xiao.ValidModelID(id) ||
		(path != "/v1/videos" && path != xiaoxiaoAsyncVideoEndpoint) ||
		!frames && (strings.Contains(description, "不支持纯文生") || strings.Contains(description, "不支持文生")) ||
		strings.Contains(description, "仅支持图生") || strings.Contains(description, "不支持文生视频") {
		return zero, false
	}
	var params map[string]string
	if len(rawParams) != 0 && json.Unmarshal(rawParams, &params) != nil {
		return zero, false
	}
	if model := params["model"]; model != "" && model != id {
		return zero, false
	}
	if prompt := params["prompt"]; prompt != "" && !strings.HasPrefix(prompt, "必填") {
		return zero, false
	}
	// The video endpoint's prompt is the platform's common text input. A
	// catalog material limit alone never authorizes forwarding material.
	optionalMedia := strings.Contains(description, "• 素材上限：") &&
		(strings.Contains(description, "参考视频秒数计入") || strings.Contains(description, "参考视频秒数同价计入") ||
			strings.Contains(description, "不传参考视频不收费"))
	if !frames && params["prompt"] == "" && !strings.Contains(description, "文生视频") &&
		!strings.Contains(description, "文生与") && !optionalMedia {
		return zero, false
	}
	// A required source image makes a text-only request invalid.
	for _, field := range []string{"image", "first_frame", "images", "reference_images"} {
		if value := params[field]; value != "" && strings.Contains(value, "必填") && !strings.Contains(value, "可选") {
			return zero, false
		}
	}
	unit := pricing.Unit("")
	claims := xiaoxiaoPriceClaim.FindAllStringSubmatch(description, -1)
	for _, claim := range claims {
		var candidate pricing.Unit
		switch claim[2] {
		case "秒", "秒起":
			candidate = pricing.Second
		case "次", "条":
			candidate = pricing.Request
		default:
			return zero, false
		}
		if unit != "" && unit != candidate {
			return zero, false
		}
		unit = candidate
	}
	if unit == "" {
		return zero, false
	}
	var spec string
	for _, line := range strings.Split(description, "\n") {
		value, ok := strings.CutPrefix(line, "• 规格参数：")
		if ok {
			if spec != "" {
				return zero, false
			}
			spec = value
		}
	}
	if spec == "" {
		spec = params["resolution"] + "；时长 " + params["seconds"] + "；画幅 " + params["aspect_ratio"] + params["ratio"]
	}
	spec = genericVideoExcluded.ReplaceAllString(spec, "")
	unrestricted := genericVideoRatioLimit.ReplaceAllString(spec, "")
	unrestricted = genericVideoTimeLimit.ReplaceAllString(unrestricted, "")
	for _, qualifier := range []string{"仅支持", "仅限", "上限", "分别计费", "不支持", "影响价格"} {
		if strings.Contains(unrestricted, qualifier) {
			return zero, false
		}
	}
	if len(genericVideoDuration.FindAllStringSubmatch(spec, -1)) > 1 {
		return zero, false
	}
	resSource := spec
	if _, after, ok := strings.Cut(spec, "；"); ok {
		resSource = spec[:len(spec)-len(after)-len("；")]
	}
	resSource = strings.SplitN(resSource, "（", 2)[0]
	if strings.Contains(resSource, "不支持") {
		return zero, false
	}
	labels := genericVideoResolution.FindAllString(resSource, -1)
	duration := genericVideoDuration.FindStringSubmatch(spec)
	if duration == nil {
		duration = genericVideoDuration.FindStringSubmatch(params["seconds"])
	}
	aspect := genericVideoAspect.FindStringSubmatch(spec)
	if aspect == nil {
		aspect = genericVideoAspect.FindStringSubmatch("比例 " + params["aspect_ratio"] + " " + params["ratio"])
	}
	if len(labels) == 0 || duration == nil || aspect == nil {
		return zero, false
	}
	minimum, maximum := videoUint(duration[1]), videoUint(duration[2])
	c := xiao.VideoContract{Model: id, BillingUnit: unit, PromptOnly: !frames, FramesOnly: frames,
		Resolutions: map[string]xiao.VideoDurationBounds{}, PromptMaxRunes: xiao.MaxVideoPromptChars}
	for _, match := range xiaoModePromptLimit.FindAllStringSubmatch(description, -1) {
		if !frames && match[1] == "纯文生视频" || frames && match[1] == "首尾帧图生视频" {
			limit := videoUint(strings.ReplaceAll(match[2]+match[3], ",", ""))
			if limit > 0 && limit < uint64(c.PromptMaxRunes) {
				c.PromptMaxRunes = int(limit)
			}
		}
	}
	if matches := videoPromptLimit.FindAllStringSubmatch(description, -1); len(matches) == 1 {
		limit := videoUint(strings.ReplaceAll(matches[0][1], ",", ""))
		if limit > 0 && limit < uint64(c.PromptMaxRunes) {
			c.PromptMaxRunes = int(limit)
		}
	}
	if maximum > 120 || maximum < minimum {
		return zero, false
	}
	for _, label := range labels {
		label = strings.ToLower(label)
		if _, exists := c.Resolutions[label]; exists {
			return zero, false
		}
		c.Resolutions[label] = xiao.VideoDurationBounds{Minimum: minimum, Maximum: maximum}
	}
	for _, match := range genericVideoRatioLimit.FindAllStringSubmatch(spec, -1) {
		res := strings.ToLower(match[1])
		if _, exists := c.Resolutions[res]; !exists {
			return zero, false
		}
		if c.ResolutionAspectRatios == nil {
			c.ResolutionAspectRatios = map[string][]string{}
		}
		for _, ratio := range strings.Split(match[2], "/") {
			c.ResolutionAspectRatios[res] = append(c.ResolutionAspectRatios[res], strings.TrimSpace(ratio))
		}
	}
	for _, match := range genericVideoTimeLimit.FindAllStringSubmatch(spec, -1) {
		limit := videoUint(match[2])
		for _, res := range strings.Split(match[1], "/") {
			res = strings.ToLower(strings.TrimSpace(res))
			bounds, exists := c.Resolutions[res]
			if !exists || limit < bounds.Minimum || limit > bounds.Maximum {
				return zero, false
			}
			bounds.Maximum = limit
			c.Resolutions[res] = bounds
		}
	}
	for _, ratio := range strings.Split(aspect[1], "/") {
		ratio = strings.TrimSpace(ratio)
		if ratio == "adaptive" {
			ratio = "auto"
		}
		if !slices.Contains(c.AspectRatios, ratio) {
			c.AspectRatios = append(c.AspectRatios, ratio)
		}
	}
	if match := genericVideoDefault.FindStringSubmatch(spec); match != nil {
		c.DefaultSeconds = videoUint(match[1])
	}
	if len(c.Resolutions) == 1 {
		for label := range c.Resolutions {
			c.DefaultResolution = label
		}
	}
	return c, c.Valid()
}
