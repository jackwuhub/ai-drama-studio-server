// Package modeltemplate defines the shared schema for operator forms,
// client capability discovery and generation validation.
package modeltemplate

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/models"
)

const SchemaVersion = 1

var ErrInvalid = errors.New("invalid capability template")
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

type Field struct {
	AllowedValues []float64       `json:"allowed_values,omitempty"`
	Name          string          `json:"name"`
	Label         string          `json:"label"`
	Type          string          `json:"type"`
	Required      bool            `json:"required"`
	Default       json.RawMessage `json:"default,omitempty"`
	Options       []string        `json:"options,omitempty"`
	Minimum       *float64        `json:"minimum,omitempty"`
	Maximum       *float64        `json:"maximum,omitempty"`
	Step          *float64        `json:"step,omitempty"`
}
type MediaInput struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Required  bool     `json:"required"`
	MaxCount  int      `json:"max_count"`
	MaxBytes  int64    `json:"max_bytes"`
	MIMETypes []string `json:"mime_types"`
}

// Rule refers to present fields or nonempty file groups.
type Rule struct {
	Type   string     `json:"type"`
	Fields []string   `json:"fields"`
	Pairs  [][]string `json:"pairs,omitempty"`
}
type Capability struct {
	ID                  string       `json:"id"`
	Label               string       `json:"label"`
	Adapter             string       `json:"adapter"`
	MediaInputTransport string       `json:"media_input_transport,omitempty"`
	Parameters          []Field      `json:"parameters"`
	Inputs              []MediaInput `json:"inputs"`
	Rules               []Rule       `json:"rules"`
	FieldOrder          []string     `json:"field_order,omitempty"`
}
type Template struct {
	SchemaVersion  int                `json:"schema_version"`
	PlatformOwned  bool               `json:"platform_owned,omitempty"`
	ChannelMapping *channelmap.Config `json:"channel_mapping,omitempty"`
	ModelID        string             `json:"model_id"`
	Capabilities   []Capability       `json:"capabilities"`
}
type PublicCapability struct {
	ID         string       `json:"id"`
	Label      string       `json:"label"`
	Parameters []Field      `json:"parameters"`
	Inputs     []MediaInput `json:"inputs"`
	Rules      []Rule       `json:"rules"`
	FieldOrder []string     `json:"field_order,omitempty"`
}
type Route struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (p *Problem) Error() string          { return p.Field + ": " + p.Message }
func (p *Problem) Unwrap() error          { return ErrInvalid }
func invalid(field, message string) error { return &Problem{field, message} }
func cleanLabel(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 160 && !strings.ContainsAny(s, "\x00\r\n")
}

func validateModelID(model string) error {
	if model == "" || len(model) > 200 || strings.TrimSpace(model) != model || strings.ContainsAny(model, "/\\?#\r\n\x00") || strings.ContainsFunc(model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return invalid("model_id", "模型 ID 无效")
	}
	return nil
}

func ResolveRoute(c Capability, model string) (Route, error) {
	if err := validateModelID(model); err != nil {
		return Route{}, err
	}
	path := ""
	switch c.Adapter {
	case "openai_chat":
		if c.ID == "text_chat" {
			path = "/v1/chat/completions"
		}
	case "openai_responses":
		if c.ID == "text_responses" {
			path = "/v1/responses"
		}
	case "claude_messages":
		if c.ID == "text_claude" {
			path = "/v1/messages"
		}
	case "gemini_text":
		if c.ID == "text_gemini" {
			path = "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
		}
	case "openai_image":
		switch c.ID {
		case "image_generation":
			path = "/v1/images/generations"
			for _, in := range c.Inputs {
				if in.Name == "images" && in.Required {
					path = "/v1/images/edits"
				}
			}
		case "image_edit":
			path = "/v1/images/edits"
		}
	case "gemini_image":
		if c.ID == "image_generation" || c.ID == "image_edit" {
			path = "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
		}
	case "aicost_video":
		if c.ID == "video_generation" || c.ID == "video_image_to_video" || c.ID == "video_to_video" || c.ID == "video_upscale" {
			path = "/v1/videos"
		}
	}
	if path == "" {
		return Route{}, invalid("adapter", "能力与请求适配器不匹配")
	}
	return Route{"POST", path}, nil
}

// ValidateModelType uses the server's catalog category, not a client label.
func ValidateModelType(t Template, modelType string) error {
	for _, c := range t.Capabilities {
		if !allowsCapability(modelType, t.ModelID, c.ID) {
			return invalid(c.ID, "该能力与当前模型分类不符，请移除后重试")
		}
	}
	return nil
}

// ValidateEditable rejects legacy fields and split modes in new saves while leaving
// historical drafts and their execution evidence readable.
func ValidateEditable(t Template) error {
	if err := Validate(t); err != nil {
		return err
	}
	for _, c := range t.Capabilities {
		switch c.ID {
		case "text_chat", "text_responses":
			if len(c.Inputs) != 0 {
				return invalid("images", "文本模型不再配置独立图片素材")
			}
		case "image_edit", "video_image_to_video", "video_to_video":
			return invalid(c.ID, "请将旧模式的参数与素材合并到图片生成或视频生成配置后，移除旧模式")
		}
	}
	return nil
}

// WithoutTextImageInputs projects legacy slots out of operator forms without
// modifying the stored template or the native text execution contract.
func (t Template) WithoutTextImageInputs() Template {
	var projected []Capability
	for i, c := range t.Capabilities {
		if (c.ID != "text_chat" && c.ID != "text_responses") || len(c.Inputs) == 0 {
			continue
		}
		if projected == nil {
			projected = slices.Clone(t.Capabilities)
		}
		c.Inputs = nil
		c.FieldOrder = slices.DeleteFunc(slices.Clone(c.FieldOrder), func(name string) bool { return name == "images" })
		c.Rules = slices.DeleteFunc(slices.Clone(c.Rules), func(rule Rule) bool { return slices.Contains(rule.Fields, "images") })
		projected[i] = c
	}
	if projected != nil {
		t.Capabilities = projected
	}
	return t
}

func allowsCapability(modelType, model, capability string) bool {
	switch modelType {
	case "text":
		return capability == "text_chat" || capability == "text_responses" || capability == "text_claude" || capability == "text_gemini"
	case "image":
		return capability == "image_generation" || capability == "image_edit"
	case "video":
		if models.VideoUpscaleResolution(model) != "" {
			return capability == "video_upscale"
		}
		return capability == "video_generation" || capability == "video_image_to_video" || capability == "video_to_video"
	}
	return false
}

func Validate(t Template) error {
	return validateTemplate(t, false)
}

// ValidateOperatorFields checks the editor's data, not whether the supplier or
// execution adapter can use the selected feature combination.
func ValidateOperatorFields(t Template) error {
	return validateTemplate(t, true)
}

func validateTemplate(t Template, editor bool) error {
	if t.ChannelMapping != nil && t.ChannelMapping.Validate() != nil {
		return invalid("channel_mapping", "渠道映射格式无效")
	}
	if err := validateModelID(t.ModelID); err != nil {
		return err
	}
	if t.SchemaVersion != SchemaVersion || len(t.Capabilities) > 8 {
		return invalid("schema_version", "模板版本或能力数量无效")
	}
	ids := map[string]bool{}
	for _, c := range t.Capabilities {
		if editor && (!namePattern.MatchString(c.ID) || !namePattern.MatchString(c.Adapter)) {
			return invalid("adapter", "能力或适配器标识无效")
		}
		if _, err := ResolveRoute(c, t.ModelID); err != nil && !editor {
			return err
		}
		if ids[c.ID] || !cleanLabel(c.Label) {
			return invalid("capabilities", "能力重复或名称无效")
		}
		ids[c.ID] = true
		maxInputs := 8
		if c.ID == "video_generation" {
			maxInputs = 32
		}
		if len(c.Parameters) > 24 || len(c.Inputs) > maxInputs || len(c.Rules) > 16 {
			return invalid(c.ID, "配置项过多")
		}
		if transport := c.MediaInputTransport; transport != "" {
			if (transport != "multipart" && transport != "url") || !editor && (len(c.Inputs) == 0 ||
				c.ID == "video_upscale" && transport != "url" ||
				(c.Adapter != "aicost_video" && (c.Adapter != "openai_image" || c.ID != "image_edit" && c.ID != "image_generation"))) {
				return invalid("media_input_transport", "该能力不支持所选素材传输方式")
			}
		}
		names := map[string]bool{}
		for _, f := range c.Parameters {
			if !namePattern.MatchString(f.Name) || names[f.Name] || !cleanLabel(f.Label) {
				return invalid(c.ID, "参数名称重复或无效")
			}
			names[f.Name] = true
			if !editor && !allowedParameter(c.ID, f.Name) {
				return invalid(f.Name, "该参数尚未接入通用协议")
			}
			if f.Name == "prompt" && f.Type != "text" {
				return invalid(f.Name, "提示词必须是文本")
			}
			if err := validateField(f); err != nil {
				return err
			}
		}
		for _, in := range c.Inputs {
			if !allowedInput(in.Name) || names[in.Name] || !cleanLabel(in.Label) || in.MaxCount < 1 || in.MaxCount > 100 || in.MaxBytes < 1 || in.MaxBytes > 1<<30 || len(in.MIMETypes) < 1 || len(in.MIMETypes) > 10 {
				return invalid(in.Name, "素材配置无效")
			}
			if !editor && !allowsCapabilityInput(c.ID, in.Name) {
				return invalid(in.Name, "此素材类型不适用于当前生成模板")
			}
			if !editor && c.ID == "video_upscale" && (in.Name != "videos" || in.MaxCount != 1) {
				return invalid(in.Name, "视频超分需要单个源视频")
			}
			if maxCount := models.ConfiguredVideoSlotCount(in.Name); maxCount == 1 && in.MaxCount != 1 {
				return invalid(in.Name, "此单值素材字段只能上传一个文件")
			}
			names[in.Name] = true
			seen := map[string]bool{}
			for _, mime := range in.MIMETypes {
				if !allowedMIME(in.Name, mime) || seen[mime] {
					return invalid(in.Name, "文件格式无效或重复")
				}
				seen[mime] = true
			}
		}
		switch c.ID {
		case "image_edit", "video_image_to_video", "video_to_video", "video_upscale":
			required := false
			for _, in := range c.Inputs {
				if in.Required {
					required = true
				}
			}
			if !editor && !required {
				return invalid(c.ID, "此能力必须配置必填参考图片或源视频")
			}
		}
		if len(c.FieldOrder) > 0 {
			ordered := map[string]bool{}
			if len(c.FieldOrder) != len(names) {
				return invalid("field_order", "字段顺序应包含表单中的全部字段")
			}
			for _, name := range c.FieldOrder {
				if !names[name] || ordered[name] {
					return invalid("field_order", "字段顺序包含重复或未配置的字段")
				}
				ordered[name] = true
			}
		}
		for _, rule := range c.Rules {
			if rule.Type != "exclusive" && rule.Type != "requires" && rule.Type != "allowed_pairs" {
				return invalid(c.ID, "不支持该组合规则")
			}
			if len(rule.Fields) != 2 || rule.Fields[0] == rule.Fields[1] || !names[rule.Fields[0]] || !names[rule.Fields[1]] {
				return invalid(c.ID, "组合规则需要两个存在且不同的字段")
			}
			if rule.Type == "allowed_pairs" {
				if len(rule.Pairs) == 0 || len(rule.Pairs) > 64 {
					return invalid(c.ID, "联动规则需要允许的参数组合")
				}
				options := map[string]Field{}
				for _, f := range c.Parameters {
					if f.Type == "enum" || f.Name == "duration_seconds" && f.Type == "integer" && (editor || strings.HasPrefix(c.ID, "video_")) {
						options[f.Name] = f
					}
				}
				for _, pair := range rule.Pairs {
					if len(pair) != 2 {
						return invalid(c.ID, "联动选项必须成对")
					}
					for i, value := range pair {
						field, ok := options[rule.Fields[i]]
						raw, _ := json.Marshal(value)
						if field.Type == "integer" {
							n, e := strconv.Atoi(value)
							if e != nil || n < 1 || strconv.Itoa(n) != value {
								return invalid(c.ID, "联动时长必须为正整数")
							}
							raw = json.RawMessage(value)
						}
						if !ok || validateValue(field, raw) != nil {
							return invalid(c.ID, "联动选项须属于对应参数的范围")
						}
					}
				}
			} else if len(rule.Pairs) > 0 {
				return invalid(c.ID, "此规则不接受联动选项")
			}
		}
	}
	if t.ModelID == "" {
		return invalid("model_id", "缺少模型 ID")
	}
	return nil
}
func allowsCapabilityInput(capability, input string) bool {
	switch capability {
	case "text_chat", "text_responses":
		return input == "images"
	case "image_generation", "image_edit":
		return input == "images"
	case "video_generation":
		return models.IsVideoMaterial(input)
	case "video_image_to_video":
		return input == "images" || input == "start_frame" || input == "end_frame"
	case "video_to_video", "video_upscale":
		return input == "videos"
	default:
		return false
	}
}

func allowedParameter(capability, s string) bool {
	if strings.HasPrefix(capability, "text_") {
		return s == "prompt" || s == "max_output_tokens" || s == "temperature" && capability != "text_responses"
	}
	if s == "moderation" {
		return capability == "image_generation" || capability == "image_edit"
	}
	if s == "reference_mode" || s == "audio" {
		return capability == "video_generation" || capability == "video_image_to_video" || capability == "video_to_video"
	}
	switch s {
	case "prompt", "duration_seconds", "resolution", "aspect_ratio", "size", "count", "quality", "output_format", "fps":
		return true
	}
	return false
}
func allowedInput(s string) bool {
	return models.IsVideoMaterial(s)
}
func allowedMIME(name, mime string) bool {
	kind, _ := models.VideoMaterialSlot(name)
	switch kind {
	case "image":
		return mime == "image/png" || mime == "image/jpeg" || mime == "image/webp"
	case "video":
		return mime == "video/mp4" || mime == "video/quicktime" || mime == "video/webm"
	case "audio":
		return mime == "audio/mpeg" || mime == "audio/wav" || mime == "audio/x-wav" || mime == "audio/mp4" || mime == "audio/ogg"
	}
	return false
}
func validateField(f Field) error {
	if f.Name == "duration_seconds" && f.Type == "integer" {
		seen := map[float64]bool{}
		if len(f.AllowedValues) > 64 {
			return invalid(f.Name, "时长快捷选项过多")
		}
		for _, n := range f.AllowedValues {
			if n < 1 || n > 1e9 || n != math.Trunc(n) || math.IsNaN(n) || seen[n] {
				return invalid(f.Name, "时长快捷选项无效或重复")
			}
			seen[n] = true
		}
	}
	f = effectiveField(f)
	switch f.Type {
	case "text", "boolean", "enum", "integer", "number":
	default:
		return invalid(f.Name, "参数类型无效")
	}
	numeric := f.Type == "integer" || f.Type == "number"
	if !numeric && (f.Minimum != nil || f.Maximum != nil || f.Step != nil) {
		return invalid(f.Name, "只有数值参数可以设置范围")
	}
	for _, n := range []*float64{f.Minimum, f.Maximum, f.Step} {
		if n != nil && (math.IsNaN(*n) || math.IsInf(*n, 0) || math.Abs(*n) > 1e9 || f.Type == "integer" && *n != math.Trunc(*n)) {
			return invalid(f.Name, "数值范围无效")
		}
	}
	if f.Minimum != nil && f.Maximum != nil && *f.Minimum > *f.Maximum || f.Step != nil && *f.Step <= 0 {
		return invalid(f.Name, "范围或步长无效")
	}
	if len(f.AllowedValues) > 64 || !numeric && len(f.AllowedValues) > 0 {
		return invalid(f.Name, "数值选项配置无效")
	}
	seenNumbers := map[float64]bool{}
	for _, value := range f.AllowedValues {
		if math.IsNaN(value) || math.IsInf(value, 0) || seenNumbers[value] {
			return invalid(f.Name, "数值选项无效或重复")
		}
		seenNumbers[value] = true
		copy := f
		copy.AllowedValues = nil
		raw, _ := json.Marshal(value)
		if err := validateValue(copy, raw); err != nil {
			return err
		}
	}
	if f.Type == "enum" {
		if len(f.Options) == 0 || len(f.Options) > 64 {
			return invalid(f.Name, "选项数量无效")
		}
		seen := map[string]bool{}
		for _, v := range f.Options {
			if len(v) == 0 || len(v) > 160 || strings.ContainsAny(v, "\x00\r\n") || seen[v] {
				return invalid(f.Name, "选项为空、重复或过长")
			}
			seen[v] = true
		}
	} else if len(f.Options) > 0 {
		return invalid(f.Name, "只有选项参数可以填写选项")
	}
	if len(f.Default) > 0 {
		if err := validateValue(f, f.Default); err != nil {
			return err
		}
	}
	return nil
}

// Duration choices are shortcuts. Their endpoints define the supported range.
func effectiveField(f Field) Field {
	if f.Name == "duration_seconds" && f.Type == "integer" {
		if len(f.AllowedValues) > 0 {
			lo, hi := slices.Min(f.AllowedValues), slices.Max(f.AllowedValues)
			f.Minimum, f.Maximum = &lo, &hi
			f.AllowedValues = nil
		}
		f.Step = nil
	}
	return f
}

func validateValue(f Field, raw json.RawMessage) error {
	f = effectiveField(f)
	var value any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return invalid(f.Name, "值无效")
	}
	switch f.Type {
	case "text":
		v, ok := value.(string)
		if !ok || len(v) > 64<<10 || strings.ContainsRune(v, 0) || f.Required && strings.TrimSpace(v) == "" {
			return invalid(f.Name, "文本无效")
		}
	case "enum":
		v, ok := value.(string)
		if !ok {
			return invalid(f.Name, "请选择有效选项")
		}
		found := false
		for _, opt := range f.Options {
			if opt == v {
				found = true
			}
		}
		if !found {
			return invalid(f.Name, "值不在允许选项内")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return invalid(f.Name, "需要布尔值")
		}
	case "integer", "number":
		v, ok := value.(float64)
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) || f.Type == "integer" && v != math.Trunc(v) {
			return invalid(f.Name, "需要有效数值")
		}
		if f.Minimum != nil && v < *f.Minimum || f.Maximum != nil && v > *f.Maximum {
			return invalid(f.Name, "数值超出范围")
		}
		if len(f.AllowedValues) > 0 {
			found := false
			for _, allowed := range f.AllowedValues {
				if v == allowed {
					found = true
				}
			}
			if !found {
				return invalid(f.Name, "数值不在允许选项内")
			}
		}
		if f.Step != nil {
			base := 0.0
			if f.Minimum != nil {
				base = *f.Minimum
			}
			n := (v - base) / *f.Step
			if math.Abs(n-math.Round(n)) > 1e-7 {
				return invalid(f.Name, "数值不符合步长")
			}
		}
	}
	return nil
}

type File struct {
	Field string `json:"field"`
	MIME  string `json:"mime"`
	Bytes int64  `json:"bytes"`
}
type Values struct {
	Capability string                     `json:"capability"`
	Parameters map[string]json.RawMessage `json:"parameters"`
	Files      []File                     `json:"files"`
}
type Validation struct {
	Parameters map[string]json.RawMessage `json:"parameters"`
	Route      Route                      `json:"route"`
}

func Check(t Template, values Values) (Validation, error) {
	return checkTemplateValues(t, values, Validate)
}

// CheckDiagnostic permits configured provider-specific fields only for a
// connectivity probe. Value, file and rule checks remain in effect.
func CheckDiagnostic(t Template, values Values) (Validation, error) {
	return checkTemplateValues(t, values, ValidateOperatorFields)
}

func checkTemplateValues(t Template, values Values, validate func(Template) error) (Validation, error) {
	if err := validate(t); err != nil {
		return Validation{}, err
	}
	for _, c := range t.Capabilities {
		if c.ID != values.Capability {
			continue
		}
		known := map[string]Field{}
		out := map[string]json.RawMessage{}
		present := map[string]bool{}
		for _, f := range c.Parameters {
			known[f.Name] = f
			raw, ok := values.Parameters[f.Name]
			if !ok && len(f.Default) > 0 {
				raw, ok = f.Default, true
			}
			if !ok {
				if f.Required {
					return Validation{}, invalid(f.Name, "必填参数缺失")
				}
				continue
			}
			if err := validateValue(f, raw); err != nil {
				return Validation{}, err
			}
			out[f.Name] = raw
			var decoded any
			_ = json.Unmarshal(raw, &decoded)
			present[f.Name] = decoded != false && decoded != ""
		}
		for k := range values.Parameters {
			if _, ok := known[k]; !ok {
				return Validation{}, invalid(k, "不支持的参数")
			}
		}
		inputs := map[string]MediaInput{}
		counts := map[string]int{}
		for _, in := range c.Inputs {
			inputs[in.Name] = in
		}
		for _, file := range values.Files {
			in, ok := inputs[file.Field]
			if !ok {
				return Validation{}, invalid(file.Field, "不支持此素材类型")
			}
			counts[file.Field]++
			present[file.Field] = true
			mimeOK := false
			for _, m := range in.MIMETypes {
				if m == file.MIME {
					mimeOK = true
				}
			}
			if counts[file.Field] > in.MaxCount || file.Bytes < 1 || file.Bytes > in.MaxBytes || !mimeOK {
				return Validation{}, invalid(file.Field, "素材数量、格式或大小不符合限制")
			}
		}
		for _, in := range c.Inputs {
			if in.Required && counts[in.Name] == 0 {
				return Validation{}, invalid(in.Name, "缺少必填素材")
			}
		}
		for _, r := range c.Rules {
			if r.Type == "allowed_pairs" && present[r.Fields[0]] && present[r.Fields[1]] {
				var first, second string
				_ = json.Unmarshal(out[r.Fields[0]], &first)
				_ = json.Unmarshal(out[r.Fields[1]], &second)
				if r.Fields[0] == "duration_seconds" {
					first = string(out[r.Fields[0]])
				}
				if r.Fields[1] == "duration_seconds" {
					second = string(out[r.Fields[1]])
				}
				matched := false
				for _, pair := range r.Pairs {
					if pair[0] == first && pair[1] == second {
						matched = true
					}
				}
				if !matched {
					return Validation{}, invalid(r.Fields[0], "参数组合不在允许列表内")
				}
			}
			a, b := present[r.Fields[0]], present[r.Fields[1]]
			if r.Type == "exclusive" && a && b || r.Type == "requires" && a && !b {
				return Validation{}, invalid(r.Fields[0], "素材或参数组合不符合配置规则")
			}
		}
		if c.ID == "image_generation" && counts["images"] > 0 {
			c.ID = "image_edit"
		}
		route, _ := ResolveRoute(c, t.ModelID)
		return Validation{out, route}, nil
	}
	return Validation{}, invalid("capability", "模型未配置该能力")
}
func (t Template) Public() []PublicCapability {
	t = t.WithoutTextImageInputs()
	out := make([]PublicCapability, 0, len(t.Capabilities))
	for _, c := range t.Capabilities {
		out = append(out, PublicCapability{c.ID, c.Label, c.Parameters, c.Inputs, c.Rules, c.FieldOrder})
	}
	return out
}
func (t Template) String() string {
	return fmt.Sprintf("modeltemplate(%s,%d capabilities)", t.ModelID, len(t.Capabilities))
}
