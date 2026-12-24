package models

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const XiaoxiaoParameterEvidenceVersion = 2

// XiaoxiaoParameterEvidence is directory evidence for an operator draft, not a
// wire contract. The raw description, endpoint and parameters are retained next
// to it in the immutable catalog row. In particular, an absent bound is unknown.
type XiaoxiaoParameterEvidence struct {
	Version             int                           `json:"version"`
	Endpoints           []XiaoxiaoParameterEndpoint   `json:"endpoints"`
	Modes               []string                      `json:"modes"`
	Parameters          []XiaoxiaoParameterField      `json:"parameters"`
	Limits              XiaoxiaoParameterLimits       `json:"limits"`
	Media               []XiaoxiaoParameterMedia      `json:"media"`
	Hints               []string                      `json:"hints"`
	DescriptionEvidence []XiaoxiaoDescriptionEvidence `json:"description_evidence,omitempty"`
	DraftExcludedFields []string                      `json:"draft_excluded_fields,omitempty"`
	Conditions          []XiaoxiaoParameterCondition  `json:"conditions,omitempty"`
	CapabilityClaims    []XiaoxiaoCapabilityClaim     `json:"capability_claims,omitempty"`
}

// Conditions preserve mode-specific restrictions without promoting them to
// global defaults or imposing them on an operator's saved configuration.
type XiaoxiaoParameterCondition struct {
	Field       string   `json:"field"`
	Mode        string   `json:"mode,omitempty"`
	Resolutions []string `json:"resolutions,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Default     *float64 `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
	Excludes    []string `json:"excludes,omitempty"`
	Source      string   `json:"source"`
	Text        string   `json:"text"`
}

type XiaoxiaoCapabilityClaim struct {
	Name      string `json:"name"`
	Supported bool   `json:"supported"`
	Source    string `json:"source"`
	Text      string `json:"text"`
}

// XiaoxiaoDescriptionEvidence is a display-only excerpt of an upstream claim.
// A specification or restriction can describe output, a particular mode, or
// transport rather than a global request field. It must not be used to enable
// a field or capability or to build checkout, validation or dispatch rules.
type XiaoxiaoDescriptionEvidence struct {
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

type XiaoxiaoParameterEndpoint struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type XiaoxiaoParameterField struct {
	Name          string          `json:"name"`
	Type          string          `json:"type"`
	Sources       []string        `json:"sources,omitempty"`
	Required      *bool           `json:"required,omitempty"`
	Options       []string        `json:"options,omitempty"`
	Examples      []string        `json:"examples,omitempty"`
	Default       json.RawMessage `json:"default,omitempty"`
	Minimum       *float64        `json:"minimum,omitempty"`
	Maximum       *float64        `json:"maximum,omitempty"`
	Step          *float64        `json:"step,omitempty"`
	AllowedValues []float64       `json:"allowed_values,omitempty"`
}

type XiaoxiaoParameterLimits struct {
	PromptMinChars  uint `json:"prompt_min_chars,omitempty"`
	PromptMaxChars  uint `json:"prompt_max_chars,omitempty"`
	MaxOutputTokens uint `json:"max_output_tokens,omitempty"`
	ContextTokens   uint `json:"context_tokens,omitempty"`
	MaxTotalMedia   uint `json:"max_total_media,omitempty"`
	MaxVideoAudio   uint `json:"max_video_audio,omitempty"`
}

type XiaoxiaoParameterMedia struct {
	Kind         string   `json:"kind"`
	Role         string   `json:"role,omitempty"`
	MaxCount     uint     `json:"max_count,omitempty"`
	MaxMB        uint     `json:"max_mb,omitempty"`
	MaxTotalMB   uint     `json:"max_total_mb,omitempty"`
	MinSeconds   *float64 `json:"min_seconds,omitempty"`
	MaxSeconds   *float64 `json:"max_seconds,omitempty"`
	TotalSeconds *float64 `json:"max_total_seconds,omitempty"`
	Formats      []string `json:"formats,omitempty"`
}

// ReadXiaoxiaoParameterEvidence does not reinterpret a stored evidence
// version. For snapshots written before v1, interpret only still-retained
// source fields; old snapshots did not retain the advertised endpoint.
func ReadXiaoxiaoParameterEvidence(raw json.RawMessage) (XiaoxiaoParameterEvidence, bool) {
	var row struct {
		Provider    string          `json:"catalog_provider"`
		Category    string          `json:"catalog_category"`
		ModelType   string          `json:"model_type"`
		Endpoint    json.RawMessage `json:"endpoint"`
		Description json.RawMessage `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Evidence    json.RawMessage `json:"parameter_evidence"`
	}
	if json.Unmarshal(raw, &row) != nil || row.Provider != "xiaoxiao" {
		return XiaoxiaoParameterEvidence{}, false
	}
	if len(row.Evidence) != 0 {
		var evidence XiaoxiaoParameterEvidence
		if json.Unmarshal(row.Evidence, &evidence) != nil || (evidence.Version != 1 && evidence.Version != XiaoxiaoParameterEvidenceVersion) {
			return XiaoxiaoParameterEvidence{}, false
		}
		// Reinterpret retained source fields for media drafts under the current
		// union policy. The stored receipt and its digest remain unchanged.
		if (row.Category == "image" || row.Category == "video") &&
			(len(row.Parameters) != 0 || len(row.Description) != 0) {
			return parseXiaoxiaoParameterEvidence(row.Category, row.Endpoint, xiaoxiaoEvidenceString(row.Description), row.Parameters), true
		}
		return evidence, true
	}
	if row.Category == "" {
		row.Category = row.ModelType
		if row.Category == "language" {
			row.Category = "chat"
		}
	}
	return parseXiaoxiaoParameterEvidence(row.Category, row.Endpoint, xiaoxiaoEvidenceString(row.Description), row.Parameters), true
}

// projectXiaoxiaoParameterEvidence adds a read-only fallback to old directory
// responses. Neither the stored receipt nor its SHA-256 is changed by projection.
func projectXiaoxiaoParameterEvidence(raw json.RawMessage) json.RawMessage {
	var marker struct {
		Provider string          `json:"catalog_provider"`
		Model    string          `json:"model_name"`
		Category string          `json:"catalog_category"`
		Evidence json.RawMessage `json:"parameter_evidence"`
	}
	if json.Unmarshal(raw, &marker) != nil || marker.Provider != "xiaoxiao" {
		return raw
	}
	video, hasVideo := XiaoxiaoVideoExecutionContract(marker.Model, raw)
	media := marker.Category == "image" || marker.Category == "video"
	if len(marker.Evidence) != 0 && !hasVideo && !media {
		return raw
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(raw, &row) != nil {
		return raw
	}
	if len(marker.Evidence) == 0 || media {
		if evidence, ok := ReadXiaoxiaoParameterEvidence(raw); ok {
			row["parameter_evidence"], _ = json.Marshal(evidence)
		}
	}
	if hasVideo {
		row["xiaoxiao_video_contract"], _ = json.Marshal(video)
	}
	projected, err := json.Marshal(row)
	if err != nil {
		return raw
	}
	return projected
}

func parseXiaoxiaoParameterEvidence(category string, rawEndpoint json.RawMessage, description string, rawParameters json.RawMessage) XiaoxiaoParameterEvidence {
	result := XiaoxiaoParameterEvidence{Version: XiaoxiaoParameterEvidenceVersion,
		Endpoints: []XiaoxiaoParameterEndpoint{}, Modes: []string{}, Parameters: []XiaoxiaoParameterField{},
		Media: []XiaoxiaoParameterMedia{}, Hints: []string{}}
	result.DescriptionEvidence = parseXiaoxiaoDescriptionEvidence(category, description)
	parseXiaoxiaoParameterEndpoints(&result, category, xiaoxiaoEvidenceString(rawEndpoint))
	var params map[string]json.RawMessage
	if len(rawParameters) != 0 && string(rawParameters) != "null" && json.Unmarshal(rawParameters, &params) != nil {
		result.Hints = append(result.Hints, "目录使用非结构化参数说明；请查阅原文。")
	} else if len(params) == 0 {
		result.Hints = append(result.Hints, "目录未提供结构化参数；仅参考端点和明确的型号说明。")
	}
	fields := map[string]XiaoxiaoParameterField{}
	conflicts := map[string]bool{}
	add := func(source string, f XiaoxiaoParameterField) {
		f.Sources = []string{source}
		if conflicts[f.Name] {
			return
		}
		if previous, ok := fields[f.Name]; ok {
			var compatible bool
			f, compatible = mergeXiaoxiaoParameter(previous, f)
			if !compatible {
				conflicts[f.Name] = true
				delete(fields, f.Name)
				return
			}
		}
		fields[f.Name] = f
	}
	// A recognized endpoint supplies a candidate input shape; it does not
	// establish model-specific requirements or otherwise expand the adapter.
	if slices.Contains(result.Endpoints, XiaoxiaoParameterEndpoint{Method: "POST", Path: "/v1/chat/completions"}) {
		add("endpoint", XiaoxiaoParameterField{Name: "messages", Type: "array"})
	}
	if slices.Contains(result.Modes, "image_generation") || slices.Contains(result.Modes, "image_edit") || slices.Contains(result.Modes, "video_generation") {
		add("endpoint", XiaoxiaoParameterField{Name: "prompt", Type: "text"})
	}
	for _, key := range []string{"messages", "prompt", "stream", "temperature", "top_p", "max_tokens", "tools", "size", "quality", "n", "response_format", "resolution", "seconds", "duration", "duration_seconds", "ratio", "aspect_ratio"} {
		if raw, ok := params[key]; ok {
			if field, ok := parseXiaoxiaoParameterField(category, key, xiaoxiaoEvidenceString(raw)); ok {
				add("parameters."+key, field)
			} else {
				result.Hints = append(result.Hints, "参数 "+key+" 仅保留原文；不能确认完整约束。")
			}
		}
	}
	if category == "video" {
		parseXiaoxiaoVideoSpecification(result.DescriptionEvidence, add, &result)
	}
	if category == "image" {
		for _, excerpt := range result.DescriptionEvidence {
			if excerpt.Source != "description.规格参数" && excerpt.Source != "description.参数" {
				continue
			}
			// Fixed output specifications describe the result. Keep them as
			// description evidence without overriding the parameter table.
			for _, item := range xiaoxiaoImageWireSpec.FindAllStringSubmatch(excerpt.Text, -1) {
				if field, ok := parseXiaoxiaoParameterField(category, item[1], item[2]); ok {
					add(excerpt.Source, field)
				} else if item[1] == "response_format" {
					if value := uniqueParameterCapture(xiaoxiaoResponseDefault, item[0]); value != "" {
						encoded, _ := json.Marshal(value)
						// A lone explicit default does not establish an enum. It
						// stays in the cited description unless options are known.
						if current, ok := fields["response_format"]; ok && len(current.Options) > 0 {
							add(excerpt.Source, XiaoxiaoParameterField{Name: "response_format", Type: "enum", Default: encoded})
						}
					}
				}
			}
		}
	}
	if category == "chat" {
		for _, excerpt := range result.DescriptionEvidence {
			if excerpt.Source != "description.规格参数" && excerpt.Source != "description.参数" {
				continue
			}
			for _, item := range xiaoxiaoChatWireSpec.FindAllStringSubmatch(excerpt.Text, -1) {
				if field, ok := parseXiaoxiaoParameterField(category, item[1], item[2]); ok {
					add(excerpt.Source, field)
				}
			}
		}
		stream, restricted := xiaoxiaoChatStreamEvidence(result.DescriptionEvidence)
		if restricted {
			if _, present := fields["stream"]; present {
				conflicts["stream"] = true
				delete(fields, "stream")
			}
		} else if stream != "" {
			add(stream, XiaoxiaoParameterField{Name: "stream", Type: "boolean"})
		}
	}
	result.Limits = parseXiaoxiaoParameterLimits(description, category)
	parseXiaoxiaoParameterMedia(&result, params, category, description)
	if category == "video" {
		parseXiaoxiaoVideoConditions(&result, description)
	}
	for _, property := range []string{"messages", "prompt", "stream", "temperature", "top_p", "max_tokens", "tools", "size", "quality", "n", "response_format", "resolution", "duration_seconds", "aspect_ratio"} {
		if field, ok := fields[property]; ok {
			result.Parameters = append(result.Parameters, field)
		} else if conflicts[property] {
			result.Hints = append(result.Hints, "参数 "+property+" 的目录来源互相冲突；请人工核实。")
		}
	}
	// A vague table entry can be completed by an explicit description.
	if _, ok := fields["duration_seconds"]; ok && !conflicts["duration_seconds"] {
		result.Hints = slices.DeleteFunc(result.Hints, func(h string) bool {
			return h == "参数 seconds 仅保留原文；不能确认完整约束。"
		})
	}
	return result
}

func parseXiaoxiaoParameterEndpoints(result *XiaoxiaoParameterEvidence, category, endpoint string) {
	for _, entry := range strings.Split(endpoint, "·") {
		words := strings.Fields(entry)
		method := "POST"
		if len(words) == 2 {
			method, words = words[0], words[1:]
		}
		if len(words) != 1 {
			continue
		}
		path := words[0]
		var mode string
		switch {
		case category == "chat" && method == "POST" && (path == "/v1/chat/completions" || path == "/v1/messages" || path == "/v1/responses"):
			mode = "text"
		case category == "image" && method == "POST" && path == "/v1/images/generations":
			mode = "image_generation"
		case category == "image" && method == "POST" && path == "/v1/images/edits":
			mode = "image_edit"
		case category == "video" && method == "POST" && path == "/v1/videos":
			mode = "video_generation"
		case category == "video" && method == "GET" && path == "/v1/videos/{id}":
			// Job lookup is evidence but not a generation mode.
		default:
			continue
		}
		if parsed := (XiaoxiaoParameterEndpoint{method, path}); !slices.Contains(result.Endpoints, parsed) {
			result.Endpoints = append(result.Endpoints, parsed)
		}
		if mode != "" && !slices.Contains(result.Modes, mode) {
			result.Modes = append(result.Modes, mode)
		}
	}
}

var (
	xiaoxiaoNumberRange    = regexp.MustCompile(`^([0-9]{1,7}(?:\.[0-9]{1,6})?)\s*[-–]\s*([0-9]{1,7}(?:\.[0-9]{1,6})?)$`)
	xiaoxiaoDurationRange  = regexp.MustCompile(`^(?:时长\s*|支持\s*)?([0-9]{1,3})\s*[-–]\s*([0-9]{1,3})\s*(?:连续)?(?:整数)?(?:秒|s)\s*(?:[（(](?:默认\s*([0-9]{1,3})\s*(?:秒|s)|整数秒)[）)])?$`)
	xiaoxiaoDurationMax    = regexp.MustCompile(`^最长\s*([0-9]{1,3})\s*秒$`)
	xiaoxiaoPromptRequired = regexp.MustCompile(`^必填(?:（[0-9]+\s*[-–]\s*[0-9]+\s*字(?:，纯首帧\s*≤\s*[0-9]+\s*字)?）)?$`)
	xiaoxiaoResolution     = regexp.MustCompile(`(?i)^(?:[0-9]{3,4}p|[1-9](?:\.[0-9])?k)$`)
	xiaoxiaoRatio          = regexp.MustCompile(`^(?:[1-9][0-9]?:[1-9][0-9]?|auto|adaptive)$`)
	xiaoxiaoSize           = regexp.MustCompile(`^(?:[0-9]{3,5}x[0-9]{3,5}|[1-9](?:\.[0-9])?K)$`)
	// These are explicitly named transport fields that can safely be compared
	// with the parameter map. A bare output aspect ratio is not a request-size enum.
	xiaoxiaoImageWireSpec     = regexp.MustCompile(`(?:^|(?:支持|、)\s*)(size|quality|n|response_format)（([^）]+)）`)
	xiaoxiaoChatWireSpec      = regexp.MustCompile(`(?:^|(?:支持|[、，；])\s*)(temperature|top_p|max_tokens)\s*[（(]([^）)]+)[）)]`)
	xiaoxiaoFixedImageSize    = regexp.MustCompile(`(?i)^固定\s*[1-9](?:\.[0-9])?K\s*(?:规格|分辨率|清晰度|输出)(?:[，。；、]|$)`)
	xiaoxiaoResponseDefault   = regexp.MustCompile(`response_format（默认\s*(url|b64_json)(?:，[^）]+)?）`)
	xiaoxiaoStreamClaim       = regexp.MustCompile(`(?:^|[，])支持(?:[^，、；。()（）]+、)*流式输出(?:[（、，；与]|$)`)
	xiaoxiaoFixedResolution   = regexp.MustCompile(`(?i)^(?:固定(?:原生)?\s*)?([0-9]{3,4}p)(?:\s*(?:输出|清晰度))?$`)
	xiaoxiaoConditionalVideo  = regexp.MustCompile(`(?i)^([0-9]{3,4}p(?:\s*/\s*[0-9]{3,4}p)*)\s*支持\s*[0-9]{1,3}[-–][0-9]{1,3}\s*整数秒，([0-9]{3,4}p)\s*支持\s*[0-9]{1,3}[-–][0-9]{1,3}\s*整数秒（默认\s*([0-9]{3,4}p)、[0-9]{1,3}\s*秒）$`)
	xiaoxiaoVideoDurationPart = regexp.MustCompile(`[0-9]{1,3}\s*[-–]\s*[0-9]{1,3}\s*整数秒`)
	xiaoxiaoAspectAdaptive    = regexp.MustCompile(`^(.*)（API 另支持 adaptive）$`)
	xiaoxiaoPromptMax         = regexp.MustCompile(`(?:^|[：；，])(?:提示词\s*(?:≤|最长\s*)|提示词\s*[0-9]+\s*[-–]\s*)([0-9,]{1,9})\s*字`)
	xiaoxiaoPromptMin         = regexp.MustCompile(`(?:^|[：；，])提示词\s*([0-9,]{1,9})\s*[-–]\s*[0-9,]{1,9}\s*字`)
	xiaoxiaoContextTokens     = regexp.MustCompile(`(?:^|[：；，])([0-9,]{1,9})(K?)\s*上下文(?:窗口)?(?:$|[，；。])`)
	xiaoxiaoOutputTokens      = regexp.MustCompile(`(?:^|[：；，])最大输出\s*([0-9,]{1,9})(K?)\s*tokens?\b`)
	xiaoxiaoMediaCount        = regexp.MustCompile(`(?:参考(?:图(?:片)?|视频|音频)\s*(?:≤|最多)\s*|最多\s*|\+\s*)([0-9]{1,3})\s*(?:张参考图(?:片)?|张(?:参考图(?:片)?)?(?:编辑|$|[（；。])|段参考(?:视频|音频))`)
	xiaoxiaoMediaTotal        = regexp.MustCompile(`(?:合计\s*(?:≤|最多)|共\s*≤)\s*([0-9]{1,3})\s*(?:[份项])?(?:[，；。 ）]|$)`)
	xiaoxiaoVideoAudioTotal   = regexp.MustCompile(`(?:参考视频|视频|视)\s*[+＋]\s*(?:参考音频|音频|音)\s*(?:≤|最多)\s*([0-9]{1,3})`)
	xiaoxiaoMediaMB           = regexp.MustCompile(`单张\s*≤\s*([0-9]{1,4})\s*MB`)
	xiaoxiaoMediaTotalMB      = regexp.MustCompile(`总计\s*≤\s*([0-9]{1,4})\s*MB`)
	xiaoxiaoMediaSeconds      = regexp.MustCompile(`^(?:单段\s*)?([0-9]{1,3}(?:\.[0-9])?)\s*[-–]\s*([0-9]{1,3}(?:\.[0-9])?)\s*(?:秒|s)$`)
	xiaoxiaoMediaSecondsMax   = regexp.MustCompile(`^单段\s*≤\s*([0-9]{1,3}(?:\.[0-9])?)\s*(?:秒|s)$`)
	xiaoxiaoMediaSecondsTotal = regexp.MustCompile(`^总(?:时长\s*)?\s*≤\s*([0-9]{1,3}(?:\.[0-9])?)\s*(?:秒|s)$`)
	xiaoxiaoMediaImageFormats = regexp.MustCompile(`多图参考（最多\s*([0-9]{1,3})\s*张\s*(JPG/PNG/WebP)，单张\s*≤\s*([0-9]{1,4})\s*MB）`)
)

func uniqueParameterCapture(re *regexp.Regexp, value string) string {
	var result string
	for _, found := range re.FindAllStringSubmatch(value, -1) {
		if result != "" && result != found[1] {
			return ""
		}
		result = found[1]
	}
	return result
}

func xiaoxiaoDescriptionSections(description string, headers ...string) []string {
	var result []string
	for _, line := range strings.Split(description, "\n") {
		name, text, ok := strings.Cut(strings.TrimSpace(line), "：")
		if ok && slices.Contains(headers, strings.TrimSpace(strings.TrimPrefix(name, "•"))) {
			result = append(result, strings.TrimSuffix(text, "。"))
		}
	}
	return result
}

func parseXiaoxiaoDescriptionEvidence(category, description string) []XiaoxiaoDescriptionEvidence {
	var evidence []XiaoxiaoDescriptionEvidence
	for _, line := range strings.Split(description, "\n") {
		header, text, ok := strings.Cut(strings.TrimSpace(line), "：")
		if !ok {
			continue
		}
		header, text = strings.TrimSpace(strings.TrimPrefix(header, "•")), strings.TrimSpace(text)
		switch header {
		case "核心能力", "支持模式", "规格参数", "参数", "清晰度与时长", "素材上限", "全模态参考", "提示词与保障", "防误审参数":
		default:
			continue // Use separate price evidence for billing sections.
		}
		for i, clause := range xiaoxiaoDescriptionClauses(text) {
			kind, name := "specification", ""
			switch header {
			case "核心能力", "支持模式", "全模态参考":
				kind = "capability"
			case "素材上限":
				kind = "restriction"
			case "提示词与保障":
				if !strings.HasPrefix(clause, "提示词") {
					continue
				}
			}
			switch {
			case strings.HasPrefix(clause, "提示词"):
				name = "prompt"
			case strings.HasPrefix(clause, "时长") || category == "video" && (xiaoxiaoDurationRange.MatchString(strings.TrimSuffix(clause, "。")) || xiaoxiaoConditionalVideo.MatchString(clause)):
				name = "duration_seconds"
			case strings.HasPrefix(clause, "画幅") || strings.HasPrefix(clause, "比例") || strings.HasPrefix(clause, "全画幅"):
				name = "aspect_ratio"
			case (header == "清晰度与时长" || header == "规格参数" && category == "video") && i == 0 || strings.HasPrefix(clause, "清晰度"):
				name = "resolution"
			case header == "防误审参数":
				name = "face_guard"
			case category == "chat" && (strings.Contains(clause, "工具调用") || strings.Contains(clause, "函数调用") || strings.Contains(clause, "复杂工具编排")):
				name = "tool_calling"
			case category == "chat" && strings.Contains(clause, "流式输出"):
				name = "stream"
			case category == "image" && strings.Contains(clause, "size（"):
				name = "size"
			}
			if strings.Contains(clause, "不支持") || strings.Contains(clause, "不可与") || strings.Contains(clause, "上限") || strings.Contains(clause, "≤") || strings.Contains(clause, "最长") {
				kind = "restriction"
			}
			evidence = append(evidence, XiaoxiaoDescriptionEvidence{Kind: kind, Name: name, Source: "description." + header, Text: clause})
		}
	}
	return evidence
}

// Split only on top-level semicolons. Keep conditions, examples, units and
// disjunctions attached to the text they qualify, not as separate allowed values.
func xiaoxiaoDescriptionClauses(text string) []string {
	var clauses []string
	start, depth := 0, 0
	add := func(end int) {
		if item := strings.TrimSpace(text[start:end]); item != "" {
			clauses = append(clauses, item)
		}
	}
	for i, ch := range text {
		switch ch {
		case '（', '(', '【', '[':
			depth++
		case '）', ')', '】', ']':
			if depth > 0 {
				depth--
			}
		case '；', ';':
			if depth == 0 {
				add(i)
				start = i + len(string(ch))
			}
		}
	}
	add(len(text))
	return clauses
}

func xiaoxiaoChatStreamEvidence(excerpts []XiaoxiaoDescriptionEvidence) (string, bool) {
	var source string
	for _, e := range excerpts {
		if e.Source != "description.核心能力" && e.Source != "description.规格参数" {
			continue
		}
		if strings.Contains(e.Text, "不支持流式") || strings.Contains(e.Text, "仅支持流式") {
			return "", true
		}
		if xiaoxiaoStreamClaim.MatchString(strings.TrimSuffix(e.Text, "。")) {
			source = e.Source
		}
	}
	return source, false
}

func parseXiaoxiaoVideoSpecification(excerpts []XiaoxiaoDescriptionEvidence, add func(string, XiaoxiaoParameterField), result *XiaoxiaoParameterEvidence) bool {
	conditionalDuration := false
	seen := map[string]bool{}
	for _, excerpt := range excerpts {
		if excerpt.Source != "description.清晰度与时长" && excerpt.Source != "description.规格参数" {
			continue
		}
		first := !seen[excerpt.Source]
		seen[excerpt.Source] = true
		clause := strings.TrimSuffix(excerpt.Text, "。")
		if m := xiaoDurationWithSettlement.FindStringSubmatch(clause); len(m) != 0 {
			if f, ok := xiaoxiaoParameterDuration(m[1] + "–" + m[2] + " 秒（默认 " + m[3] + " 秒）"); ok {
				add(excerpt.Source, f)
				continue
			}
		}
		if f, ok := xiaoxiaoParameterDuration(clause); ok {
			add(excerpt.Source, f)
			continue
		}
		conditional := xiaoxiaoConditionalVideo.MatchString(clause)
		if conditional {
			// The draft suggests the full range. Resolution-specific limits
			// remain available separately as conditions.
			for _, part := range xiaoxiaoVideoDurationPart.FindAllString(clause, -1) {
				if field, ok := xiaoxiaoParameterDuration(part); ok {
					add(excerpt.Source, field)
				}
			}
		}
		if !conditional && (strings.Contains(clause, "整数秒") || strings.HasPrefix(clause, "时长")) {
			// A branch may be tied to resolution or input mode. Do not turn
			// either branch into a globally allowed time interval.
			conditionalDuration = true
			result.Hints = append(result.Hints, "时长条件需人工核实："+clause)
		}
		if first {
			v := strings.TrimSpace(strings.TrimPrefix(clause, "清晰度"))
			if fixed := xiaoxiaoFixedResolution.FindStringSubmatch(v); len(fixed) != 0 {
				v = fixed[1]
			}
			if f, ok := parameterEnum(XiaoxiaoParameterField{Name: "resolution"}, v, xiaoxiaoResolution.MatchString); ok {
				add(excerpt.Source, f)
			} else if conditional := xiaoxiaoConditionalVideo.FindStringSubmatch(v); len(conditional) != 0 {
				// These tokens are exact, but their associated durations are
				// conditional, so the duration clause remains a hint.
				if f, ok := parameterEnum(XiaoxiaoParameterField{Name: "resolution"}, conditional[1]+" / "+conditional[2], xiaoxiaoResolution.MatchString); ok {
					f.Default, _ = json.Marshal(conditional[3])
					if validXiaoxiaoDraftField(f) {
						add(excerpt.Source, f)
					}
				}
			}
		}
		switch {
		case strings.HasPrefix(clause, "画幅"):
			clause = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(clause, "画幅"), "支持"))
			clause = strings.TrimSpace(strings.TrimPrefix(clause, "可选"))
		case strings.HasPrefix(clause, "比例"):
			clause = strings.TrimSpace(strings.TrimPrefix(clause, "比例"))
		case strings.HasPrefix(clause, "全画幅（") && strings.HasSuffix(clause, "）"):
			clause = strings.TrimSuffix(strings.TrimPrefix(clause, "全画幅（"), "）")
		default:
			continue
		}
		if extended := xiaoxiaoAspectAdaptive.FindStringSubmatch(clause); len(extended) != 0 {
			clause = extended[1] + " / adaptive"
		}
		// Explicit exclusions do not add an API option.
		if strings.HasSuffix(clause, "（不支持 adaptive）") {
			clause = strings.TrimSuffix(clause, "（不支持 adaptive）")
		}
		if f, ok := parameterEnum(XiaoxiaoParameterField{Name: "aspect_ratio"}, clause, xiaoxiaoRatio.MatchString); ok {
			add(excerpt.Source, f)
		} else {
			result.Hints = append(result.Hints, "画幅条件需人工核实："+clause)
		}
	}
	return conditionalDuration
}

func xiaoxiaoParameterUint(raw string) uint {
	value, err := strconv.ParseUint(strings.ReplaceAll(raw, ",", ""), 10, 32)
	if err != nil {
		return 0
	}
	return uint(value)
}

func xiaoxiaoTokenLimit(re *regexp.Regexp, value string) uint {
	var result uint
	for _, found := range re.FindAllStringSubmatch(value, -1) {
		amount := xiaoxiaoParameterUint(found[1])
		if found[2] == "K" {
			amount *= 1000
		}
		if result != 0 && result != amount {
			return 0
		}
		result = amount
	}
	return result
}

func parseXiaoxiaoParameterLimits(description, category string) XiaoxiaoParameterLimits {
	specification := strings.Join(xiaoxiaoDescriptionSections(description, "规格参数"), "；")
	if category == "chat" {
		return XiaoxiaoParameterLimits{ContextTokens: xiaoxiaoTokenLimit(xiaoxiaoContextTokens, specification), MaxOutputTokens: xiaoxiaoTokenLimit(xiaoxiaoOutputTokens, specification)}
	}
	media := strings.Join(xiaoxiaoDescriptionSections(description, "规格参数", "素材上限", "全模态参考", "提示词与保障"), "；")
	return XiaoxiaoParameterLimits{
		PromptMinChars: xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoPromptMin, media)),
		PromptMaxChars: xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoPromptMax, media)),
		MaxTotalMedia:  xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoMediaTotal, media)),
		MaxVideoAudio:  xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoVideoAudioTotal, media)),
	}
}

var xiaoxiaoMediaNames = []struct{ kind, names, units string }{
	{"image", `参考图(?:片)?|图`, `张`}, {"video", `参考视频|视频|视`, `段`}, {"audio", `参考音频|音频|音`, `段`},
}

var xiaoxiaoMediaExpressions = func() []*regexp.Regexp {
	var result []*regexp.Regexp
	for _, m := range xiaoxiaoMediaNames {
		// Each alternative has a distinct count group so range qualifiers can
		// be associated with the appropriate named medium rather than guessed.
		result = append(result, regexp.MustCompile(`(?:^|[；·+，、]|和|与)\s*(?:(?:`+m.names+`)\s*(?:≤|最多)\s*([0-9]{1,3})\s*`+m.units+`?|(?:最多\s*)?([0-9]{1,3})\s*`+m.units+`?\s*(?:`+m.names+`))(?:\s*（([^）]+)）)?`))
	}
	return result
}()

func parseXiaoxiaoParameterMedia(result *XiaoxiaoParameterEvidence, params map[string]json.RawMessage, category, description string) {
	if category == "image" {
		var count uint
		line := strings.Join(xiaoxiaoDescriptionSections(description, "核心能力"), "；")
		count = xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoMediaCount, line))
		if count == 0 && (strings.Contains(line, "与单张参考图编辑") || strings.Contains(line, "与单张参考图生图")) {
			count = 1
		}
		if count != 0 || xiaoxiaoEvidenceString(params["image (edits)"]) == "原图文件或参考图" {
			result.Media = append(result.Media, XiaoxiaoParameterMedia{Kind: "image", Role: "edit", MaxCount: count})
		}
		return
	}
	if category != "video" {
		return
	}
	if xiaoxiaoEvidenceString(params["image"]) == "首帧图 URL（可选）" {
		result.Media = append(result.Media, XiaoxiaoParameterMedia{Kind: "image", Role: "first_frame", MaxCount: 1})
	}
	media := strings.Join(xiaoxiaoDescriptionSections(description, "素材上限", "全模态参考", "支持模式"), "；")
	if m := xiaoxiaoMediaImageFormats.FindAllStringSubmatch(media, -1); len(m) == 1 {
		result.Media = append(result.Media, XiaoxiaoParameterMedia{Kind: "image", Role: "reference", MaxCount: xiaoxiaoParameterUint(m[0][1]),
			Formats: strings.Split(m[0][2], "/"), MaxMB: xiaoxiaoParameterUint(m[0][3])})
	}
	for i, expr := range xiaoxiaoMediaExpressions {
		var candidate XiaoxiaoParameterMedia
		for _, found := range expr.FindAllStringSubmatch(media, -1) {
			count := xiaoxiaoParameterUint(found[1] + found[2])
			candidate.Kind, candidate.Role = xiaoxiaoMediaNames[i].kind, "reference"
			if count > candidate.MaxCount {
				candidate.MaxCount = count
			}
			// Qualifier belongs to the immediately preceding medium. Shared
			// durations and less-than bounds remain in the original prose.
			if candidate.Kind == "image" {
				candidate.MaxMB = xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoMediaMB, found[3]))
				candidate.MaxTotalMB = xiaoxiaoParameterUint(uniqueParameterCapture(xiaoxiaoMediaTotalMB, found[3]))
			} else {
				for _, clause := range strings.FieldsFunc(found[3], func(r rune) bool { return r == '、' || r == '，' || r == ',' }) {
					clause = strings.TrimSpace(clause)
					if m := xiaoxiaoMediaSeconds.FindStringSubmatch(clause); len(m) != 0 && !strings.Contains(media, "音视频") {
						candidate.MinSeconds, candidate.MaxSeconds = parameterNumber(m[1]), parameterNumber(m[2])
					}
					if m := xiaoxiaoMediaSecondsMax.FindStringSubmatch(clause); len(m) != 0 {
						candidate.MaxSeconds = parameterNumber(m[1])
					}
					if m := xiaoxiaoMediaSecondsTotal.FindStringSubmatch(clause); len(m) != 0 {
						candidate.TotalSeconds = parameterNumber(m[1])
					}
				}
			}
		}
		if candidate.MaxCount > 0 {
			result.Media = append(result.Media, candidate)
		}
	}
}

func parseXiaoxiaoParameterField(category, key, value string) (XiaoxiaoParameterField, bool) {
	value = strings.TrimSpace(value)
	f := XiaoxiaoParameterField{Name: key}
	switch key {
	case "messages":
		f.Type, f.Required = "array", parameterPointer(true)
		return f, category == "chat" && value == "必填"
	case "prompt":
		f.Type, f.Required = "text", parameterPointer(true)
		return f, category != "chat" && xiaoxiaoPromptRequired.MatchString(value)
	case "stream":
		f.Type = "boolean"
		return f, category == "chat" && value == "true / false"
	case "max_tokens":
		f.Type = "integer"
		if category != "chat" {
			return f, false
		}
		if value == "整数" {
			return f, true
		}
		m := xiaoxiaoNumberRange.FindStringSubmatch(value)
		if len(m) == 0 || strings.Contains(value, ".") {
			return f, false
		}
		f.Minimum, f.Maximum = parameterNumber(m[1]), parameterNumber(m[2])
		return f, *f.Minimum >= 1 && *f.Minimum <= *f.Maximum
	case "tools":
		// The structured table names the wire field, but provides no shape.
		// A capability advert is not a JSON schema or an enablement decision.
		f.Type = "unspecified"
		return f, category == "chat" && value == "支持函数调用"
	case "temperature", "top_p", "n":
		f.Type = "number"
		if key == "n" {
			f.Type = "integer"
			if category != "image" || strings.Contains(value, ".") {
				return f, false
			}
		} else if category != "chat" {
			return f, false
		}
		m := xiaoxiaoNumberRange.FindStringSubmatch(value)
		if len(m) == 0 {
			return f, false
		}
		f.Minimum, f.Maximum = parameterNumber(m[1]), parameterNumber(m[2])
		return f, *f.Minimum <= *f.Maximum
	case "seconds", "duration", "duration_seconds":
		if category != "video" {
			return f, false
		}
		return xiaoxiaoParameterDuration(value)
	case "ratio", "aspect_ratio":
		if category != "video" {
			return f, false
		}
		if strings.HasPrefix(value, "全画幅（") && strings.HasSuffix(value, "）") {
			value = strings.TrimSuffix(strings.TrimPrefix(value, "全画幅（"), "）")
		}
		f.Name = "aspect_ratio"
		if strings.HasSuffix(value, "/ 自适应") {
			// A natural-language label is not an API enumeration. Do not treat
			// the prefix as a complete enum, or translate the missing wire token.
			f.Type, f.Examples = "enum", parameterOptions(strings.TrimSuffix(value, "/ 自适应"), xiaoxiaoRatio.MatchString)
			return f, len(f.Examples) > 0
		}
		return parameterEnum(f, value, xiaoxiaoRatio.MatchString)
	case "resolution":
		if category != "video" {
			return f, false
		}
		for _, suffix := range []string{"（原生直出）", "（固定）"} {
			value = strings.TrimSuffix(value, suffix)
		}
		return parameterEnum(f, value, xiaoxiaoResolution.MatchString)
	case "size":
		if category != "image" {
			return f, false
		}
		if strings.HasSuffix(value, " 等") {
			f.Type = "enum"
			for _, part := range strings.Split(strings.TrimSuffix(value, " 等"), "/") {
				if part = strings.TrimSpace(part); xiaoxiaoSize.MatchString(part) && !slices.Contains(f.Options, part) {
					f.Options = append(f.Options, part)
					f.Examples = append(f.Examples, part)
				}
			}
			return f, len(f.Options) > 0
		}
		return parameterEnum(f, value, xiaoxiaoSize.MatchString)
	case "quality":
		return parameterEnum(f, value, func(s string) bool { return category == "image" && xiao.ValidImageQuality(s) })
	case "response_format":
		return parameterEnum(f, value, func(s string) bool { return category == "image" && (s == "url" || s == "b64_json") })
	}
	return f, false
}

func parameterOptions(value string, valid func(string) bool) []string {
	var options []string
	for _, part := range strings.Split(value, "/") {
		v := strings.TrimSpace(part)
		if !valid(v) || slices.Contains(options, v) {
			return nil
		}
		options = append(options, v)
	}
	return options
}

func parameterEnum(f XiaoxiaoParameterField, value string, valid func(string) bool) (XiaoxiaoParameterField, bool) {
	f.Type, f.Options = "enum", parameterOptions(value, valid)
	return f, len(f.Options) != 0
}

func parameterPointer[T any](value T) *T { return &value }

func parameterNumber(value string) *float64 {
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || number < 0 {
		return nil
	}
	return &number
}

func xiaoxiaoParameterDuration(value string) (XiaoxiaoParameterField, bool) {
	f := XiaoxiaoParameterField{Name: "duration_seconds", Type: "integer"}
	if m := xiaoxiaoDurationRange.FindStringSubmatch(value); len(m) != 0 {
		f.Minimum, f.Maximum = parameterNumber(m[1]), parameterNumber(m[2])
		if m[3] != "" {
			f.Default = json.RawMessage(strconv.FormatFloat(*parameterNumber(m[3]), 'f', 0, 64))
		}
		return f, validXiaoxiaoDraftField(f)
	}
	if m := xiaoxiaoDurationMax.FindStringSubmatch(value); len(m) != 0 {
		f.Maximum = parameterNumber(m[1])
		return f, true
	}
	return f, false
}

func validXiaoxiaoDraftField(f XiaoxiaoParameterField) bool {
	if f.Minimum != nil && f.Maximum != nil && *f.Minimum > *f.Maximum {
		return false
	}
	if len(f.Default) == 0 {
		return true
	}
	if f.Type == "enum" {
		return len(f.Options) > 0 && slices.Contains(f.Options, xiaoxiaoEvidenceString(f.Default))
	}
	if def := parameterNumber(string(f.Default)); def != nil {
		return (f.Minimum == nil || *def >= *f.Minimum) && (f.Maximum == nil || *def <= *f.Maximum)
	}
	return false
}

func mergeXiaoxiaoParameter(a, b XiaoxiaoParameterField) (XiaoxiaoParameterField, bool) {
	if a.Type != b.Type {
		return a, false
	}
	// A table's upper bound and a narrower explicit specification can both
	// hold. Retain the complete interval when it fits under that bound.
	if a.Name == "duration_seconds" {
		maxOnly := func(f XiaoxiaoParameterField) bool {
			return f.Minimum == nil && f.Maximum != nil && f.Step == nil && len(f.AllowedValues) == 0 && len(f.Default) == 0
		}
		fits := func(bound, interval XiaoxiaoParameterField) bool {
			return maxOnly(bound) && interval.Minimum != nil && interval.Maximum != nil &&
				*interval.Minimum <= *interval.Maximum && *interval.Maximum <= *bound.Maximum
		}
		if fits(a, b) {
			b.Sources = append(a.Sources, b.Sources...)
			return b, true
		}
		if fits(b, a) {
			a.Sources = append(a.Sources, b.Sources...)
			return a, true
		}
	}
	mediaField := slices.Contains([]string{"size", "quality", "resolution", "aspect_ratio", "duration_seconds", "n", "response_format"}, a.Name)
	mergeRange := (a.Name == "temperature" || a.Name == "top_p" || a.Name == "max_tokens" || a.Name == "duration_seconds" || a.Name == "n") &&
		a.Minimum != nil && a.Maximum != nil && b.Minimum != nil && b.Maximum != nil && a.Step == nil && b.Step == nil &&
		(mediaField || (*a.Minimum <= *b.Maximum && *b.Minimum <= *a.Maximum)) &&
		(mediaField || len(a.Default) == 0 || len(b.Default) == 0 || string(a.Default) == string(b.Default))
	if mergeRange {
		a.Minimum = parameterPointer(min(*a.Minimum, *b.Minimum))
		a.Maximum = parameterPointer(max(*a.Maximum, *b.Maximum))
	}
	for _, pair := range [][2]*float64{{a.Minimum, b.Minimum}, {a.Maximum, b.Maximum}} {
		if !mergeRange && pair[0] != nil && pair[1] != nil && *pair[0] != *pair[1] {
			return a, false
		}
	}
	if a.Minimum == nil {
		a.Minimum = b.Minimum
	}
	if a.Maximum == nil {
		a.Maximum = b.Maximum
	}
	if a.Type == "enum" && mediaField {
		for _, option := range b.Options {
			if !slices.Contains(a.Options, option) {
				a.Options = append(a.Options, option)
			}
		}
		for _, example := range b.Examples {
			if !slices.Contains(a.Examples, example) {
				a.Examples = append(a.Examples, example)
			}
		}
	} else if len(a.Options) == 0 {
		a.Options = b.Options
	} else if len(b.Options) != 0 && !equalXiaoxiaoOptions(a.Name, a.Options, b.Options) {
		return a, false
	}
	if len(a.Examples) == 0 {
		a.Examples = b.Examples
	}
	if len(a.Default) == 0 {
		a.Default = b.Default
	} else if !mediaField && len(b.Default) != 0 && string(a.Default) != string(b.Default) {
		return a, false
	}
	if a.Required == nil {
		a.Required = b.Required
	} else if !mediaField && b.Required != nil && *a.Required != *b.Required {
		return a, false
	}
	for _, source := range b.Sources {
		if !slices.Contains(a.Sources, source) {
			a.Sources = append(a.Sources, source)
		}
	}
	return a, validXiaoxiaoDraftField(a)
}

func equalXiaoxiaoOptions(name string, a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.ContainsFunc(b, func(y string) bool {
			return x == y || name == "resolution" && strings.EqualFold(x, y)
		}) {
			return false
		}
	}
	return true
}
