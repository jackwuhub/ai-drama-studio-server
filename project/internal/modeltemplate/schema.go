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
	"strings"
	"unicode"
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
	ID         string       `json:"id"`
	Label      string       `json:"label"`
	Adapter    string       `json:"adapter"`
	Parameters []Field      `json:"parameters"`
	Inputs     []MediaInput `json:"inputs"`
	Rules      []Rule       `json:"rules"`
}
type Template struct {
	SchemaVersion int          `json:"schema_version"`
	ModelID       string       `json:"model_id"`
	Capabilities  []Capability `json:"capabilities"`
}
type PublicCapability struct {
	ID         string       `json:"id"`
	Label      string       `json:"label"`
	Parameters []Field      `json:"parameters"`
	Inputs     []MediaInput `json:"inputs"`
	Rules      []Rule       `json:"rules"`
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

func ResolveRoute(c Capability, model string) (Route, error) {
	if model == "" || len(model) > 200 || strings.TrimSpace(model) != model || strings.ContainsAny(model, "/\\?#\r\n\x00") || strings.ContainsFunc(model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return Route{}, invalid("model_id", "模型 ID 无效")
	}
	path := ""
	switch c.Adapter {
	case "openai_image":
		switch c.ID {
		case "image_generation":
			path = "/v1/images/generations"
		case "image_edit":
			path = "/v1/images/edits"
		}
	case "gemini_image":
		if c.ID == "image_generation" || c.ID == "image_edit" {
			path = "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
		}
	case "aicost_video":
		if c.ID == "video_generation" || c.ID == "video_upscale" {
			path = "/v1/videos"
		}
	}
	if path == "" {
		return Route{}, invalid("adapter", "能力与请求适配器不匹配")
	}
	return Route{"POST", path}, nil
}

func Validate(t Template) error {
	if _, err := ResolveRoute(Capability{ID: "image_generation", Adapter: "openai_image"}, t.ModelID); err != nil {
		return err
	}
	if t.SchemaVersion != SchemaVersion || len(t.Capabilities) > 8 {
		return invalid("schema_version", "模板版本或能力数量无效")
	}
	ids := map[string]bool{}
	for _, c := range t.Capabilities {
		if _, err := ResolveRoute(c, t.ModelID); err != nil {
			return err
		}
		if ids[c.ID] || !cleanLabel(c.Label) {
			return invalid("capabilities", "能力重复或名称无效")
		}
		ids[c.ID] = true
		if len(c.Parameters) > 24 || len(c.Inputs) > 8 || len(c.Rules) > 16 {
			return invalid(c.ID, "配置项过多")
		}
		names := map[string]bool{}
		for _, f := range c.Parameters {
			if !namePattern.MatchString(f.Name) || names[f.Name] || !cleanLabel(f.Label) {
				return invalid(c.ID, "参数名称重复或无效")
			}
			names[f.Name] = true
			if !allowedParameter(f.Name) {
				return invalid(f.Name, "该参数尚未接入通用协议")
			}
			if f.Name == "prompt" && (f.Type != "text" || !f.Required) {
				return invalid(f.Name, "提示词需要配置为必填文本")
			}
			if err := validateField(f); err != nil {
				return err
			}
		}
		for _, in := range c.Inputs {
			if !allowedInput(in.Name) || names[in.Name] || !cleanLabel(in.Label) || in.MaxCount < 1 || in.MaxCount > 100 || in.MaxBytes < 1 || in.MaxBytes > 1<<30 || len(in.MIMETypes) < 1 || len(in.MIMETypes) > 10 {
				return invalid(in.Name, "素材配置无效")
			}
			if c.ID == "image_generation" {
				return invalid(in.Name, "文生图请使用无参考素材模板；上传参考图请选择图片编辑能力")
			}
			if c.ID == "image_edit" && in.Name != "images" {
				return invalid(in.Name, "图片编辑仅接受图片素材")
			}
			if c.ID == "video_upscale" && (in.Name != "videos" || in.MaxCount != 1) {
				return invalid(in.Name, "视频超分需要单个源视频")
			}
			if (in.Name == "start_frame" || in.Name == "end_frame") && in.MaxCount != 1 {
				return invalid(in.Name, "首尾帧各只能一张")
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
		if c.ID == "image_edit" || c.ID == "video_upscale" {
			required := false
			for _, in := range c.Inputs {
				if in.Required && (c.ID == "image_edit" && in.Name == "images" || c.ID == "video_upscale" && in.Name == "videos") {
					required = true
				}
			}
			if !required {
				return invalid(c.ID, "此能力必须配置必填参考图片或源视频")
			}
		}
		if c.ID != "video_upscale" && !names["prompt"] {
			return invalid(c.ID, "生成能力需要提示词参数")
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
				options := map[string][]string{}
				for _, f := range c.Parameters {
					if f.Type == "enum" {
						options[f.Name] = f.Options
					}
				}
				for _, pair := range rule.Pairs {
					if len(pair) != 2 {
						return invalid(c.ID, "联动选项必须成对")
					}
					for i, value := range pair {
						found := false
						for _, option := range options[rule.Fields[i]] {
							if value == option {
								found = true
							}
						}
						if !found {
							return invalid(c.ID, "联动选项须属于对应枚举参数")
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
func allowedParameter(s string) bool {
	switch s {
	case "prompt", "duration_seconds", "resolution", "aspect_ratio", "size", "count", "quality", "output_format", "fps":
		return true
	}
	return false
}
func allowedInput(s string) bool {
	switch s {
	case "images", "videos", "audios", "start_frame", "end_frame":
		return true
	}
	return false
}
func allowedMIME(name, mime string) bool {
	switch name {
	case "images", "start_frame", "end_frame":
		return mime == "image/png" || mime == "image/jpeg" || mime == "image/webp"
	case "videos":
		return mime == "video/mp4" || mime == "video/quicktime" || mime == "video/webm"
	case "audios":
		return mime == "audio/mpeg" || mime == "audio/wav" || mime == "audio/x-wav" || mime == "audio/mp4" || mime == "audio/ogg"
	}
	return false
}
func validateField(f Field) error {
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
func validateValue(f Field, raw json.RawMessage) error {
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
	if err := Validate(t); err != nil {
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
		route, _ := ResolveRoute(c, t.ModelID)
		return Validation{out, route}, nil
	}
	return Validation{}, invalid("capability", "模型未配置该能力")
}
func (t Template) Public() []PublicCapability {
	out := make([]PublicCapability, 0, len(t.Capabilities))
	for _, c := range t.Capabilities {
		out = append(out, PublicCapability{c.ID, c.Label, c.Parameters, c.Inputs, c.Rules})
	}
	return out
}
func (t Template) String() string {
	return fmt.Sprintf("modeltemplate(%s,%d capabilities)", t.ModelID, len(t.Capabilities))
}
