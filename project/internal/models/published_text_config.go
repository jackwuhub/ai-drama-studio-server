package models

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"

	"ai-drama-studio-server/internal/textstream"
)

type textPublicationConfig struct {
	Required         bool            `json:"required"`
	Independent      bool            `json:"independent"`
	MediaIndependent bool            `json:"media_independent"`
	Version          int64           `json:"version"`
	Spec             json.RawMessage `json:"specification"`
	Existing         bool            `json:"existing"`
	ExistingVersion  string          `json:"existing_version"`
}

// applyIfCompatible is best-effort. The priced source contract remains the
// execution baseline when a saved template describes unsupported combinations.
func (c textPublicationConfig) applyIfCompatible(prepared *preparedActivation) bool {
	if c.Version == 0 || publicationOnly(prepared.Activation.Constraints) {
		return false
	}
	next := *prepared
	c.Required = false
	if err := c.apply(&next); err != nil {
		return false
	}
	*prepared = next
	return true
}

func (c textPublicationConfig) apply(prepared *preparedActivation) error {
	if c.Required && c.Version == 0 {
		return &ActivationBlocker{Reason: "请先保存可执行的模型能力配置，再上架。无需先通过连通性测试。"}
	}
	if prepared.Activation.Capability != "text" {
		if !c.MediaIndependent || c.Version == 0 {
			return nil
		}
		return freezeMediaConfiguration(prepared, c.Version, c.Spec)
	}
	if c.Existing && !c.Independent {
		want := ""
		if c.Version > 0 {
			want = strconv.FormatInt(c.Version, 10)
		}
		if c.ExistingVersion != want {
			return &ActivationBlocker{Reason: "该价格版本已绑定旧调用合同。请保存新的价格版本，再发布新的文本配置。"}
		}
	}
	if c.Version == 0 {
		return nil
	}
	frozen, err := freezeTextConfiguration(prepared.Activation.Constraints, c.Version, c.Spec)
	if err != nil {
		return err
	}
	if !textstream.ValidGeminiModel(prepared.Activation.UpstreamModel) {
		for _, route := range apiCapabilities("text", frozen) {
			if route.Protocol == "gemini_generate_content" {
				return &ActivationBlocker{Reason: "此上游模型标识不能安全用于 Gemini 请求路径。"}
			}
		}
	}
	prepared.Activation.Constraints = frozen
	return nil
}

// $1 is the offering and $2 the selected price. Keep the two reads in the
// same statement snapshot. Reused by readiness and the publication write.
const textPublicationConfigSQL = `SELECT jsonb_build_object(
	'required', COALESCE((SELECT (to_jsonb(cfg_offering)->>'requires_configuration_revision')::boolean
		FROM public.model_offerings cfg_offering WHERE cfg_offering.id=$1),false),
	'version', COALESCE(v.version,0), 'specification',v.specification,
	'independent', EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=44),
	'media_independent', EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=45),
	'existing', a.id IS NOT NULL, 'existing_version',COALESCE(a.constraints_json->>'platform_text_config_version',''))
	FROM (SELECT 1) seed LEFT JOIN LATERAL (
		SELECT version,specification FROM public.model_capability_template_versions
		WHERE offering_id=$1 ORDER BY version DESC LIMIT 1
	) v ON true LEFT JOIN LATERAL (SELECT id,constraints_json FROM public.model_activation_contracts
		WHERE price_version_id=$2 ORDER BY activated_at DESC,id DESC LIMIT 1) a ON true`

type TextImageInput struct {
	Name      string   `json:"name"`
	Required  bool     `json:"required"`
	MaxCount  uint     `json:"max_count"`
	MaxBytes  int      `json:"max_bytes"`
	MIMETypes []string `json:"mime_types"`
}

type TextTemperatureRule struct {
	Minimum  *float64 `json:"minimum,omitempty"`
	Maximum  *float64 `json:"maximum,omitempty"`
	Required bool     `json:"required,omitempty"`
	Default  *float64 `json:"default,omitempty"`
}

// MaxTextImageBytes bounds one decoded inline image, not the whole request.
const MaxTextImageBytes = 512 << 10

func (i TextImageInput) Valid() bool {
	if i.Name != "images" || i.MaxCount < 1 || i.MaxCount > 8 || i.MaxBytes < 1 || i.MaxBytes > MaxTextImageBytes || len(i.MIMETypes) < 1 || len(i.MIMETypes) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, m := range i.MIMETypes {
		if seen[m] || m != "image/png" && m != "image/jpeg" && m != "image/webp" {
			return false
		}
		seen[m] = true
	}
	return true
}

// freezeTextConfiguration projects the saved platform configuration onto the
// executable native adapters, independent of the upstream catalog's wire hints.
// New fields need a shared admission implementation before being enabled here.
func freezeTextConfiguration(frozen []byte, version int64, raw []byte) ([]byte, error) {
	var contract map[string]json.RawMessage
	var desired struct {
		SchemaVersion int `json:"schema_version"`
		Capabilities  []struct {
			ID         string `json:"id"`
			Adapter    string `json:"adapter"`
			Parameters []struct {
				Name          string            `json:"name"`
				Type          string            `json:"type"`
				Maximum       json.RawMessage   `json:"maximum"`
				Minimum       json.RawMessage   `json:"minimum"`
				Step          json.RawMessage   `json:"step"`
				Required      bool              `json:"required"`
				Default       json.RawMessage   `json:"default"`
				AllowedValues []json.RawMessage `json:"allowed_values"`
				Options       []string          `json:"options"`
			} `json:"parameters"`
			Inputs []TextImageInput  `json:"inputs"`
			Rules  []json.RawMessage `json:"rules"`
		} `json:"capabilities"`
	}
	unsupported := &ActivationBlocker{Reason: "当前文本配置支持原生协议、输出 Token、采样温度及 Chat / Responses 内联图片规则。请核对配置的类型和范围。"}
	if version <= 0 || json.Unmarshal(frozen, &contract) != nil || contract == nil || json.Unmarshal(raw, &desired) != nil || desired.SchemaVersion != 1 || len(desired.Capabilities) == 0 || len(desired.Capabilities) > 4 {
		return nil, unsupported
	}
	var capTokens uint64
	var unlimited bool
	_ = json.Unmarshal(contract["xiaoxiao_unlimited_text_output"], &unlimited)
	if platformOwnedSpecification(raw) {
		unlimited = true
	}
	if !unlimited && (json.Unmarshal(contract["activation_max_output_tokens"], &capTokens) != nil || capTokens == 0) {
		return nil, unsupported
	}
	type textRoute struct{ id, adapter, wire string }
	routes := [...]textRoute{
		{"text_chat", "openai_chat", "openai_chat"},
		{"text_claude", "claude_messages", "anthropic_messages"},
		{"text_responses", "openai_responses", "openai_responses"},
		{"text_gemini", "gemini_text", "gemini_generate_content"},
	}
	var selected [len(routes)]bool
	images := map[string]TextImageInput{}
	temperatures := map[string]TextTemperatureRule{}
	var common uint64
	var commonDefault uint64
	for index, c := range desired.Capabilities {
		i := slices.IndexFunc(routes[:], func(route textRoute) bool { return route.id == c.ID })
		if i < 0 || c.Adapter != routes[i].adapter || selected[i] || len(c.Inputs) > 1 || len(c.Rules) > 0 {
			return nil, unsupported
		}
		selected[i] = true
		wire := routes[i].wire
		if len(c.Inputs) > 0 {
			if (wire != "openai_chat" && wire != "openai_responses") || !c.Inputs[0].Valid() {
				return nil, unsupported
			}
			images[wire] = c.Inputs[0]
		}
		limit := capTokens
		var defaultTokens uint64
		seen := map[string]bool{}
		for _, f := range c.Parameters {
			if seen[f.Name] || f.Step != nil || len(f.AllowedValues) > 0 || len(f.Options) > 0 {
				return nil, unsupported
			}
			seen[f.Name] = true
			switch f.Name {
			case "prompt":
				if f.Type != "text" || f.Minimum != nil || f.Maximum != nil || len(f.Default) > 0 {
					return nil, unsupported
				}
			case "max_output_tokens":
				if f.Type != "integer" || f.Minimum != nil || f.Required {
					return nil, unsupported
				}
				if f.Maximum != nil {
					if json.Unmarshal(f.Maximum, &limit) != nil || limit == 0 || !unlimited && limit > capTokens || string(f.Maximum) == "null" {
						return nil, unsupported
					}
				}
				if len(f.Default) > 0 && (json.Unmarshal(f.Default, &defaultTokens) != nil || defaultTokens == 0 || limit != 0 && defaultTokens > limit) {
					return nil, unsupported
				}
			case "temperature":
				rule := TextTemperatureRule{Required: f.Required}
				if f.Type != "number" || !readTemperatureValue(f.Minimum, &rule.Minimum) || !readTemperatureValue(f.Maximum, &rule.Maximum) ||
					rule.Minimum != nil && rule.Maximum != nil && *rule.Minimum > *rule.Maximum {
					return nil, unsupported
				}
				var defaultValue *float64
				if !readTemperatureValue(f.Default, &defaultValue) || defaultValue != nil && !rule.Accepts(*defaultValue) {
					return nil, unsupported
				}
				rule.Default = defaultValue
				temperatures[wire] = rule
			default:
				return nil, unsupported
			}
		}
		if index != 0 && (common != limit || commonDefault != defaultTokens) {
			return nil, unsupported
		}
		common = limit
		commonDefault = defaultTokens
	}
	wires := make([]string, 0, len(desired.Capabilities))
	for i, route := range routes {
		if selected[i] {
			wires = append(wires, route.wire)
		}
	}
	delete(contract, "text_wire_protocol")
	delete(contract, "platform_text_images")
	delete(contract, "platform_text_temperature")
	delete(contract, "platform_text_default_output_tokens")
	contract["text_wire_protocols"], _ = json.Marshal(wires)
	if common != 0 {
		contract["activation_max_output_tokens"], _ = json.Marshal(common)
	} else {
		delete(contract, "activation_max_output_tokens")
	}
	if commonDefault != 0 {
		contract["platform_text_default_output_tokens"], _ = json.Marshal(commonDefault)
	}
	contract["platform_text_config_version"], _ = json.Marshal(version)
	if len(images) > 0 {
		contract["platform_text_images"], _ = json.Marshal(images)
	}
	if len(temperatures) > 0 {
		contract["platform_text_temperature"], _ = json.Marshal(temperatures)
	}
	return json.Marshal(contract)
}

func readTemperatureValue(raw json.RawMessage, dest **float64) bool {
	if raw == nil {
		return true
	}
	return json.Unmarshal(raw, dest) == nil && *dest != nil && !math.IsNaN(**dest) && !math.IsInf(**dest, 0)
}

func (r TextTemperatureRule) Accepts(value float64) bool {
	return (r.Minimum == nil || value >= *r.Minimum) && (r.Maximum == nil || value <= *r.Maximum)
}
