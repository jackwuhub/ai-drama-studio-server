package models

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const xiaoxiaoAsyncVideoEndpoint = "POST /v1/videos · GET /v1/videos/{id}"

var (
	videoResolutionToken = `[1-9][0-9]{2,3}[pP]`
	videoDurationGroup   = regexp.MustCompile(`^(` + videoResolutionToken + `(?: / ` + videoResolutionToken + `)*) 支持 ([1-9][0-9]?)–([1-9][0-9]?) 整数秒$`)
	videoFixedResBounds  = regexp.MustCompile(`^固定 (` + videoResolutionToken + `) 输出；支持 ([1-9][0-9]?)–([1-9][0-9]?) (?:连续)?整数秒$`)
	videoCommonBounds    = regexp.MustCompile(`^清晰度 (` + videoResolutionToken + `(?: / ` + videoResolutionToken + `)*)；时长 ([1-9][0-9]?)–([1-9][0-9]?) 整数秒$`)
	videoSupplierDefault = regexp.MustCompile(`（默认 (?:([1-9][0-9]{2,3}[pP])、)?([1-9][0-9]?) 秒）$`)
	videoPromptLimit     = regexp.MustCompile(`提示词(?:最长 | ≤| 1–) *([1-9][0-9,]{0,6}) *字`)
	videoExplicitAspect  = regexp.MustCompile(`^(?:auto|[1-9][0-9]?:[1-9][0-9]?)$`)
	videoReferenceCount  = regexp.MustCompile(`参考图\s*[≤不超过最多]*\s*([1-9][0-9]{0,2})\s*张`)
	videoReferenceVideo  = regexp.MustCompile(`参考视频\s*[≤不超过最多]*\s*([1-9][0-9]{0,2})\s*段(?:（单段\s*([0-9]+(?:\.[0-9]+)?)\s*[–-]\s*([0-9]+(?:\.[0-9]+)?)\s*秒）)?`)
	videoReferenceAudio  = regexp.MustCompile(`参考音频\s*[≤不超过最多]*\s*([1-9][0-9]{0,2})\s*段(?:（单段\s*([0-9]+(?:\.[0-9]+)?)\s*[–-]\s*([0-9]+(?:\.[0-9]+)?)\s*秒）)?`)
	videoTextMode        = regexp.MustCompile(`(?m)^• (?:支持模式：文生(?:视频)?(?:[、，（]|\n|$)|全模态参考：支持文生与)`)
	videoFlatClaim       = regexp.MustCompile(`一口价 [¥￥][0-9.]+/(?:次|条)(?:[，。；、）)]|$)`)
	videoOutputClaim     = regexp.MustCompile(`按输出秒数 (?:[¥￥][0-9.]+/秒(?:[，。；、]|$)|按分辨率计费(?:[，。；、]|$))`)
)

// XiaoxiaoVideoExecutionContract re-derives the supported prompt-only request
// from the exact bound catalog row, never from an editable spec or a stored
// projection. Only specific, fully understood specification clauses establish
// a contract. Generic media descriptions and a bare POST path do not.
func XiaoxiaoVideoExecutionContract(model string, raw json.RawMessage) (xiao.VideoContract, bool) {
	var spec struct {
		Model       string          `json:"model_name"`
		Provider    string          `json:"catalog_provider"`
		Category    string          `json:"catalog_category"`
		Endpoint    json.RawMessage `json:"endpoint"`
		Parameters  json.RawMessage `json:"parameters"`
		Description string          `json:"description"`
	}
	if json.Unmarshal(raw, &spec) != nil || spec.Provider != xiaoxiaoPriceProvider || spec.Model != model || spec.Category != "video" {
		return xiao.VideoContract{}, false
	}
	return xiaoxiaoCatalogVideoContract(model, spec.Endpoint, spec.Parameters, spec.Description)
}

func xiaoxiaoCatalogVideoContract(id string, endpoint, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	if c, ok := xiaoxiaoReviewedVideoContract(id, endpoint, rawParams, description); ok {
		return c, true
	}
	if c, ok := xiaoxiaoCompositeVideoContract(id, endpoint, rawParams, description); ok {
		return c, true
	}
	return xiaoxiaoGenericPromptVideoContract(id, endpoint, rawParams, description)
}

func xiaoxiaoReviewedVideoContract(id string, endpoint, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	if c, ok := xiaoxiaoSDStableVideoContract(id, xiaoxiaoEvidenceString(endpoint), rawParams, description); ok {
		return c, true
	}
	if c, ok := xiaoxiaoReviewedFixedVideo(id, xiaoxiaoEvidenceString(endpoint), rawParams, description); ok {
		return c, true
	}
	var zero xiao.VideoContract
	if c, ok := xiaoxiaoReviewedConfiguredReferenceVideo(id, xiaoxiaoEvidenceString(endpoint), rawParams, description); ok {
		return c, true
	}
	first, _, _ := strings.Cut(description, "\n")
	endpointName := xiaoxiaoEvidenceString(endpoint)
	if !xiao.ValidModelID(id) || endpointName != xiaoxiaoAsyncVideoEndpoint || !videoTextMode.MatchString(description) ||
		!strings.Contains(first, "（POST /v1/videos · ") || strings.Count(description, "/v1/") != 1 {
		return zero, false
	}
	var params map[string]string
	if len(rawParams) != 0 && (json.Unmarshal(rawParams, &params) != nil || len(params) != 0 && (params["model"] != id || params["prompt"] != "必填")) {
		return zero, false
	}
	if id == "h3-video-flex" || id == "h3-video-prism" {
		return xiaoxiaoH3VariantVideoContract(id, params, first, description)
	}
	if !strings.HasPrefix(first, id+" ") {
		return zero, false
	}
	// These description grammars establish scalar values without a table.
	// Do not privilege prose over a second, potentially contradictory source.
	// Add a reviewed cross-check before onboarding a row with scalar columns.
	for _, name := range []string{"seconds", "duration", "duration_seconds", "resolution", "size", "aspect_ratio", "ratio"} {
		if _, exists := params[name]; exists {
			return zero, false
		}
	}
	unit := pricing.Unit("")
	switch {
	case videoFlatClaim.MatchString(first) && !xiaoxiaoVideoBasis.MatchString(description) && !xiaoxiaoVariable.MatchString(description):
		unit = pricing.Request
	case videoOutputClaim.MatchString(first) && !xiaoxiaoVideoBasis.MatchString(description) && !xiaoxiaoDurationTiers.MatchString(description):
		unit = pricing.Second
	default:
		return zero, false
	}
	c := xiao.VideoContract{Model: id, BillingUnit: unit, Resolutions: map[string]xiao.VideoDurationBounds{}}
	found := false
	for _, line := range strings.Split(description, "\n") {
		spec, ok := strings.CutPrefix(line, "• 清晰度与时长：")
		if !ok {
			spec, ok = strings.CutPrefix(line, "• 规格参数：")
		}
		if !ok {
			continue
		}
		if found {
			return zero, false
		}
		found = true
		clauses, aspect, ok := strings.Cut(strings.TrimSuffix(spec, "。"), "；画幅")
		if !ok {
			return zero, false
		}
		for value := range strings.SplitSeq(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(aspect), "支持 ")), " / ") {
			if !videoExplicitAspect.MatchString(value) {
				return zero, false
			}
			c.AspectRatios = append(c.AspectRatios, value)
		}
		if d := videoSupplierDefault.FindStringSubmatch(clauses); d != nil {
			c.DefaultResolution, c.DefaultSeconds = strings.ToLower(d[1]), videoUint(d[2])
			clauses = strings.TrimSuffix(clauses, d[0])
		}
		var groups [][]string
		if match := videoFixedResBounds.FindStringSubmatch(clauses); match != nil {
			groups = [][]string{match}
		} else if match := videoCommonBounds.FindStringSubmatch(clauses); match != nil {
			groups = [][]string{match}
		} else {
			for group := range strings.SplitSeq(clauses, "，") {
				match := videoDurationGroup.FindStringSubmatch(group)
				if match == nil {
					return zero, false
				}
				groups = append(groups, match)
			}
		}
		for _, match := range groups {
			for value := range strings.SplitSeq(strings.ToLower(match[1]), " / ") {
				if _, duplicate := c.Resolutions[value]; duplicate {
					return zero, false
				}
				c.Resolutions[value] = xiao.VideoDurationBounds{Minimum: videoUint(match[2]), Maximum: videoUint(match[3])}
			}
		}
	}
	if len(c.Resolutions) == 1 && c.DefaultResolution == "" {
		for only := range c.Resolutions {
			c.DefaultResolution = only
		}
	}
	if matches := videoPromptLimit.FindAllStringSubmatch(description, -1); len(matches) == 1 {
		c.PromptMaxRunes = int(videoUint(strings.ReplaceAll(matches[0][1], ",", "")))
	}
	return c, found && c.Valid()
}

// The SD catalog's generic resolution parameter also lists 1080p, while
// this exact offering specifies and prices only 480p and 720p. Keep the
// two documented, priced tiers. Reference video is explicitly free.
func xiaoxiaoSDStableVideoContract(id, endpoint string, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	var zero xiao.VideoContract
	if id != "sd2.0满血稳定版" || endpoint != xiaoxiaoAsyncVideoEndpoint ||
		!strings.HasPrefix(description, "SD2.0 满血稳定版 · 全模态视频生成（POST /v1/videos · 按秒计费，参考视频不另收费）。\n") ||
		!strings.Contains(description, "\n• 规格参数：清晰度 480p / 720p；时长 5–15 秒（整数秒）；画幅 16:9 / 4:3 / 1:1 / 3:4 / 9:16。\n") {
		return zero, false
	}
	var p map[string]string
	if json.Unmarshal(rawParams, &p) != nil || p["model"] != id || p["prompt"] != "必填" ||
		p["resolution"] != "480p / 720p / 1080p" || p["seconds"] != "按模型支持" || p["image"] != "首帧图 URL（可选）" || len(p) != 5 {
		return zero, false
	}
	c := xiao.VideoContract{
		Model: id, BillingUnit: pricing.Second, PromptMaxRunes: xiao.MaxVideoPromptChars,
		Resolutions: map[string]xiao.VideoDurationBounds{
			"480p": {Minimum: 5, Maximum: 15}, "720p": {Minimum: 5, Maximum: 15},
		},
		AspectRatios: []string{"16:9", "4:3", "1:1", "3:4", "9:16"},
	}
	return c, c.Valid()
}

// This profile is limited to the exact same-basis routes whose catalog rows
// explicitly confirm that reference video duration is charged at the output
// second rate. It proves route/options and conservative media bounds only;
// arbitrary upstream feature prose never enables it.
func xiaoxiaoReviewedConfiguredReferenceVideo(id, endpoint string, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	var zero xiao.VideoContract
	first, rest, _ := strings.Cut(description, "\n")
	intro := map[string]string{
		"happywan-seconds":   "HappyWan 按秒版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。",
		"seedance-2.0":       "Seedance 2.0 标准全模态版（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"seedance-2.0-fast":  "Seedance 2.0 Fast 高速视频生成（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"seedance-2.0-mini":  "Seedance 2.0 Mini 视频生成（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"seedance-2.5":       "Seedance 2.5 原生过人脸旗舰版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。",
		"seedance-2.5-flash": "Seedance 2.5 Flash 长镜头极速版（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"seedance-2.5-std":   "Seedance 2.5 标准按秒版（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"seedance-2.6":       "Seedance 2.6 原生过人脸旗舰版（POST /v1/videos · 按秒计费，参考视频秒数同价计入）。",
		"seedance-2.6-std":   "Seedance 2.6 标准按秒版（POST /v1/videos · 按秒计费，参考视频秒数计入）。",
		"pixverse-v7":        "PixVerse V7 全模态超长视频版（POST /v1/videos · 按秒分档计费，参考视频同价，未传不加收）。",
	}[id]
	if intro == "" || first != intro || endpoint != "/v1/videos" && !(id == "pixverse-v7" && endpoint == xiaoxiaoAsyncVideoEndpoint) ||
		strings.Count(description, "/v1/") != 1 || strings.Contains(description, "参考视频另计") || strings.Contains(description, "参考视频另行计费") {
		return zero, false
	}
	if id == "pixverse-v7" {
		// PixVerse has its own exact historical parser for the same-price suffix.
		return zero, false
	}

	var params map[string]string
	if json.Unmarshal(rawParams, &params) != nil || params["model"] != id {
		return zero, false
	}

	// Parse only a single generic, resolution-group duration clause and an
	// explicit media limit line. No inference from parameter aliases.
	var c xiao.VideoContract
	c = xiao.VideoContract{Model: id, BillingUnit: pricing.Second, Resolutions: map[string]xiao.VideoDurationBounds{}}
	foundSpec, foundMedia := false, false
	for line := range strings.SplitSeq(rest, "\n") {
		if spec, ok := strings.CutPrefix(line, "• 规格参数："); ok {
			if foundSpec {
				return zero, false
			}
			foundSpec = true
			parts := strings.Split(strings.TrimSuffix(spec, "。"), "；")
			if len(parts) < 2 || len(parts) > 3 {
				return zero, false
			}
			resolutions := strings.TrimSpace(parts[0])
			resolutions = strings.TrimSuffix(resolutions, " 清晰度")
			for value := range strings.SplitSeq(resolutions, " / ") {
				value = strings.ToLower(strings.TrimSpace(value))
				if !videoResolutionTokenPattern.MatchString(value) && value != "2k" && value != "4k" {
					return zero, false
				}
				if _, dup := c.Resolutions[value]; dup {
					return zero, false
				}
				c.Resolutions[value] = xiao.VideoDurationBounds{}
			}
			duration := strings.TrimSpace(parts[1])
			duration = strings.TrimPrefix(duration, "时长 ")
			bounds := regexp.MustCompile(`^([1-9][0-9]?)–([1-9][0-9]?) 秒$`).FindStringSubmatch(duration)
			if bounds == nil {
				bounds = regexp.MustCompile(`^([1-9][0-9]?)–([1-9][0-9]?) 整数秒$`).FindStringSubmatch(duration)
			}
			if bounds == nil {
				return zero, false
			}
			minimum, maximum := videoUint(bounds[1]), videoUint(bounds[2])
			if minimum == 0 || maximum < minimum {
				return zero, false
			}
			for resolution := range c.Resolutions {
				c.Resolutions[resolution] = xiao.VideoDurationBounds{Minimum: minimum, Maximum: maximum}
			}
			if len(parts) == 3 {
				aspect := strings.TrimSpace(strings.TrimPrefix(parts[2], "画幅 "))
				aspect = strings.TrimPrefix(aspect, "比例 ")
				aspect = strings.TrimPrefix(aspect, "（")
				aspect = strings.TrimSuffix(aspect, "）")
				aspect = strings.TrimPrefix(aspect, "API 另支持 ")
				for ratio := range strings.SplitSeq(aspect, " / ") {
					ratio = strings.TrimSpace(ratio)
					if ratio == "adaptive" {
						ratio = "auto"
					}
					if !videoExplicitAspect.MatchString(ratio) {
						return zero, false
					}
					c.AspectRatios = append(c.AspectRatios, ratio)
				}
			}
		}
		if line, ok := strings.CutPrefix(line, "• 素材上限："); ok {
			if foundMedia {
				return zero, false
			}
			foundMedia = true
			if strings.Contains(line, "参考图") {
				match := videoReferenceCount.FindStringSubmatch(line)
				if match == nil {
					return zero, false
				}
				c.ReferenceImages = int(videoUint(match[1]))
			}
			if strings.Contains(line, "参考视频") {
				match := videoReferenceVideo.FindStringSubmatch(line)
				if match == nil {
					return zero, false
				}
				c.ReferenceVideos = int(videoUint(match[1]))
				if match[2] != "" {
					minimum, ok1 := videoMillis(match[2])
					maximum, ok2 := videoMillis(match[3])
					if !ok1 || !ok2 || maximum < minimum {
						return zero, false
					}
					c.ReferenceVideoMinMillis, c.ReferenceVideoMaxMillis = minimum, maximum
				}
			}
			if strings.Contains(line, "参考音频") {
				match := videoReferenceAudio.FindStringSubmatch(line)
				if match == nil {
					return zero, false
				}
				c.ReferenceAudios = int(videoUint(match[1]))
				if match[2] != "" {
					minimum, ok1 := videoMillis(match[2])
					maximum, ok2 := videoMillis(match[3])
					if !ok1 || !ok2 || maximum < minimum {
						return zero, false
					}
					c.ReferenceAudioMinMillis, c.ReferenceAudioMaxMillis = minimum, maximum
				}
			}
		}
	}
	if !foundSpec || len(c.Resolutions) == 0 || !foundMedia || c.ReferenceVideos == 0 || c.ReferenceAudios == 0 || c.ReferenceImages == 0 {
		return zero, false
	}
	if len(c.AspectRatios) == 0 {
		c.AspectRatios = []string{"auto", "16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}
	}
	if len(c.Resolutions) == 1 {
		for only := range c.Resolutions {
			c.DefaultResolution = only
		}
	}
	if matches := videoPromptLimit.FindAllStringSubmatch(description, -1); len(matches) == 1 {
		c.PromptMaxRunes = int(videoUint(strings.ReplaceAll(matches[0][1], ",", "")))
	}
	if c.PromptMaxRunes == 0 {
		c.PromptMaxRunes = 8000
	}
	if params["prompt"] != "必填" || !c.Valid() {
		return zero, false
	}
	return c, true
}

var videoResolutionTokenPattern = regexp.MustCompile(`^[1-9][0-9]{2,3}[pP]$`)

func videoMillis(seconds string) (uint64, bool) {
	whole, fraction, _ := strings.Cut(seconds, ".")
	value, err := strconv.ParseUint(whole, 10, 32)
	if err != nil {
		return 0, false
	}
	ms := value * 1000
	if fraction != "" {
		fraction = (fraction + "000")[:3]
		fractionValue, err := strconv.ParseUint(fraction, 10, 32)
		if err != nil {
			return 0, false
		}
		ms += fractionValue
	}
	return ms, true
}

// The supplier's public video guide documents the shared POST/GET pair.
// These narrow profiles require each exact row to corroborate text-only
// operation, timing, output tier, and fixed billing before publishing it.
func xiaoxiaoReviewedFixedVideo(id, endpoint string, rawParams json.RawMessage, description string) (xiao.VideoContract, bool) {
	c := xiao.VideoContract{Model: id, BillingUnit: pricing.Request}
	var resolution, spec string
	var minimum, maximum uint64
	var params map[string]string
	if len(rawParams) != 0 && json.Unmarshal(rawParams, &params) != nil {
		return c, false
	}
	if strings.Count(description, "/v1/") != 1 || !strings.Contains(description, "POST /v1/videos") ||
		xiaoxiaoVideoBasis.MatchString(description) || xiaoxiaoDurationTiers.MatchString(description) ||
		strings.Contains(description, "不支持纯文生") || strings.Contains(description, "不支持文生") || strings.Contains(description, "仅支持图生") {
		return c, false
	}
	switch id {
	case "magi-2":
		if endpoint != "/v1/videos" || len(params) != 0 || !strings.Contains(description, "全模态参考：支持文生与全模态参考") || !strings.Contains(description, "提示词 ≤20000 字。") {
			return c, false
		}
		spec = "• 清晰度与时长：固定原生 1080P；4–28 连续整数秒（默认 5 秒）；画幅 auto / 16:9 / 9:16 / 1:1 / 4:3 / 3:4。"
		resolution, minimum, maximum, c.DefaultSeconds, c.PromptMaxRunes = "1080p", 4, 28, 5, 20000
		c.AspectRatios = []string{"auto", "16:9", "9:16", "1:1", "4:3", "3:4"}
	case "kling-4.5-1080p":
		if endpoint != "/v1/videos" || len(params) != 0 || !strings.Contains(description, "支持模式：文生视频（0 图）") || !strings.Contains(description, "提示词最长 45,000 字；") {
			return c, false
		}
		spec = "• 清晰度与时长：固定 1080P 输出；支持 3–45 连续整数秒（默认 45 秒）；画幅支持 auto（默认 16:9）/ 16:9 / 9:16。"
		resolution, minimum, maximum, c.DefaultSeconds, c.PromptMaxRunes = "1080p", 3, 45, 45, 25000
		c.AspectRatios, c.DefaultAspectRatio = []string{"auto", "16:9", "9:16"}, "16:9"
	case "seedance2.0-cn", "seedance2.0-fast-cn":
		if endpoint != xiaoxiaoAsyncVideoEndpoint || len(params) != 5 || params["model"] != id || params["prompt"] != "必填" ||
			params["resolution"] != "480p / 720p / 1080p" || params["seconds"] != "按模型支持" || params["image"] != "首帧图 URL（可选）" ||
			!strings.Contains(description, "支持文生视频、图生视频与多图参考") || videoPromptLimit.MatchString(description) {
			return c, false
		}
		// The exact-model guide and the description explicitly agree on 720p.
		// The broad parameter table is not grounds to offer 480p or 1080p.
		spec = "• 规格参数：清晰度 720p；时长 5–15 秒（默认 5 秒）；全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9 / adaptive）。"
		resolution, minimum, maximum, c.DefaultSeconds, c.PromptMaxRunes = "720p", 5, 15, 5, 8000
		c.AspectRatios = []string{"16:9", "9:16", "4:3", "3:4", "1:1", "21:9"}
	default:
		return c, false
	}
	if !strings.Contains(description, "\n"+spec+"\n") || !videoFlatClaim.MatchString(description) {
		return c, false
	}
	c.Resolutions = map[string]xiao.VideoDurationBounds{resolution: {Minimum: minimum, Maximum: maximum}}
	c.DefaultResolution = resolution
	return c, c.Valid()
}

// Only the exact prompt-only H3 variant contract is shared here. It does not
// create a mapping for reference media or the incompatible frames variant.
func xiaoxiaoH3VariantVideoContract(id string, params map[string]string, first, description string) (xiao.VideoContract, bool) {
	var c xiao.VideoContract
	const spec = "• 规格参数：清晰度 480p / 720p / 768p / 960p / 1080p；时长 4–30 整数秒；画幅 16:9 / 9:16 / 21:9 / 4:3 / 1:1 / 3:4"
	const restrictions = "；支持 seed / generate_audio / mute_reference_video（720p 仅 16:9/9:16，960p/1080p 上限 15 秒）"
	const limits = "• 素材上限：提示词 ≤8000 字；"
	intro := "H3 灵活调度版（POST /v1/videos · 弹性队列按秒计费）。"
	if id == "h3-video-prism" {
		intro = "H3 多参考增强版（POST /v1/videos · 按秒分档计费）。"
	}
	refreshed := strings.Contains(description, "\n"+spec+restrictions+"。\n")
	if first != intro || params["model"] != id || params["prompt"] != "必填" || params["seconds"] != "最长 30 秒" ||
		params["resolution"] != "480p / 720p / 768p / 960p / 1080p" || strings.Count(description, "• 规格参数：") != 1 ||
		(!refreshed && !strings.Contains(description, "\n"+spec+"。\n")) || !strings.Contains(description, "\n"+limits) ||
		strings.Contains(description, "不支持纯文生") || strings.Contains(description, "仅支持图生") || xiaoxiaoVideoBasis.MatchString(description) {
		return c, false
	}
	for _, name := range []string{"duration", "duration_seconds", "size", "aspect_ratio", "ratio"} {
		if _, exists := params[name]; exists {
			return c, false
		}
	}
	c = xiao.VideoContract{Model: id, BillingUnit: pricing.Second, Resolutions: map[string]xiao.VideoDurationBounds{},
		AspectRatios: []string{"16:9", "9:16", "21:9", "4:3", "1:1", "3:4"}, PromptMaxRunes: 8000}
	for _, name := range []string{"480p", "720p", "768p", "960p", "1080p"} {
		c.Resolutions[name] = xiao.VideoDurationBounds{Minimum: 4, Maximum: 30}
	}
	if refreshed {
		c.Resolutions["960p"] = xiao.VideoDurationBounds{Minimum: 4, Maximum: 15}
		c.Resolutions["1080p"] = xiao.VideoDurationBounds{Minimum: 4, Maximum: 15}
		c.ResolutionAspectRatios = map[string][]string{"720p": {"16:9", "9:16"}}
	}
	return c, c.Valid()
}

func videoUint(s string) uint64 {
	v, _ := strconv.ParseUint(s, 10, 64)
	return v
}
