package models

import (
	"encoding/json"
	"slices"
	"strconv"

	"ai-drama-studio-server/internal/pricing"
)

func configuredImageModes(raw []byte) []string {
	var c struct {
		Modes []string `json:"platform_image_modes"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	return c.Modes
}

// Image modes may share one offering. The immutable offering category is not
// itself a route restriction once the operator has explicitly saved modes.
func (a Activation) SupportsDispatchRoute(capability, endpoint string) bool {
	if a.CurrentConfiguration && (a.Capability == "image_generation" || a.Capability == "image_edit") &&
		(capability == "image_generation" || capability == "image_edit") && endpoint == capability {
		if modes := configuredImageModes(a.Constraints); modes != nil {
			return slices.Contains(modes, capability)
		}
	}
	return a.Capability == capability && a.Endpoint == endpoint
}

// Only narrow fields already recognized by the adapter and quote engine. Do
// not infer new billable combinations or rewrite the reservation ceiling.
func freezeMediaConfiguration(p *preparedActivation, version int64, raw []byte) error {
	return freezeMediaConfigurationWithOperatorOptions(p, version, raw, false)
}

func freezeMediaConfigurationWithOperatorOptions(p *preparedActivation, version int64, raw []byte, operatorOptions bool) error {
	block := &ActivationBlocker{Reason: "媒体配置无法全部映射到当前公开调用协议。"}
	var saved struct {
		SchemaVersion int `json:"schema_version"`
		Capabilities  []struct {
			ID, Adapter string
			Parameters  []struct {
				Name, Type                      string
				Required                        bool
				Options                         []string
				Default, Minimum, Maximum, Step json.RawMessage
				AllowedValues                   json.RawMessage `json:"allowed_values"`
			} `json:"parameters"`
			Inputs []VideoUploadInput
			Rules  []struct {
				Type   string
				Fields []string
				Pairs  [][]string
			}
			Transport string `json:"media_input_transport"`
		} `json:"capabilities"`
	}
	var frozen, quote map[string]json.RawMessage
	var params map[string]pricing.ParameterSpec
	var public map[string]any
	if version <= 0 || json.Unmarshal(raw, &saved) != nil || saved.SchemaVersion != 1 || len(saved.Capabilities) != 1 ||
		json.Unmarshal(p.Activation.Constraints, &frozen) != nil || frozen == nil ||
		json.Unmarshal(p.params, &public) != nil || public == nil {
		return block
	}
	c := saved.Capabilities[0]
	configuredImage := operatorOptions && (p.Activation.Capability == "image_generation" || p.Activation.Capability == "image_edit") &&
		(c.ID == "image_generation" || c.ID == "image_edit")
	if len(frozen["video_upscale"]) > 0 {
		// Existing upscale routes only: this is not evidence that ordinary
		// video adapters support a user-selectable frame rate.
		if c.ID != "video_upscale" || c.Adapter != "aicost_video" || len(c.Rules) != 0 ||
			!freezeUpscaleFPS(frozen, public, raw) {
			return block
		}
		frozen["platform_media_config_version"], _ = json.Marshal(version)
		p.Activation.Constraints, _ = json.Marshal(frozen)
		p.params, _ = json.Marshal(public)
		return nil
	}
	if json.Unmarshal(frozen["quote_contract"], &quote) != nil || quote == nil || json.Unmarshal(quote["parameters"], &params) != nil || params == nil {
		return block
	}
	adapter := "openai_image"
	if p.Activation.Capability == "video_generation" {
		adapter = "aicost_video"
	} else if len(frozen["image_wire_protocol"]) > 0 {
		adapter = "gemini_image"
	}
	imageEdit := p.Activation.Capability == "image_edit" && (c.ID == "image_edit" || c.ID == "image_generation" && len(c.Inputs) > 0)
	if c.ID != p.Activation.Capability && !imageEdit && !configuredImage || c.Adapter != adapter || len(c.Rules) > 8 ||
		c.ID != "video_generation" && !imageEdit && !configuredImage && (len(c.Inputs) > 0 || c.Transport != "") {
		return block
	}
	if configuredImage {
		var modes []string
		if len(c.Inputs) > 1 {
			return block
		}
		delete(frozen, "media_input_transport")
		delete(frozen, "platform_image_upload")
		if len(c.Inputs) == 0 || c.ID == "image_generation" && !c.Inputs[0].Required {
			modes = append(modes, "image_generation")
		}
		if len(c.Inputs) == 1 {
			input := c.Inputs[0]
			if input.MaxCount != 1 {
				return block
			}
			if input.Name != "images" {
				return block
			}
			modes = append(modes, "image_edit")
			input.Name, input.Required = "image", true // Required only on the edit route.
			if !ValidImageEditSlot(&input, true, adapter == "openai_image" && c.Transport != "url") {
				return block
			}
			frozen["platform_image_upload"], _ = json.Marshal(input)
			if adapter == "openai_image" && c.Transport == "url" {
				frozen["media_input_transport"] = json.RawMessage(`"url"`)
			}
		}
		frozen["platform_image_modes"], _ = json.Marshal(modes)
	} else if imageEdit && (len(c.Inputs) > 0 || c.Transport != "") {
		if len(c.Inputs) != 1 {
			return block
		}
		input := c.Inputs[0]
		if input.Name != "images" || input.MaxCount != 1 || !input.Valid() || input.MaxBytes > MaxImageEditBytes {
			return block
		}
		var originalTransport string
		if raw := frozen["media_input_transport"]; len(raw) > 0 && json.Unmarshal(raw, &originalTransport) != nil {
			return block
		}
		if c.Transport != "" && (adapter == "gemini_image" && c.Transport != "multipart" ||
			!operatorOptions && (adapter == "gemini_image" || c.Transport != originalTransport && !(originalTransport == "" && c.Transport == "multipart"))) {
			return block
		}
		input.Name, input.Required = "image", true // The image-edit endpoint always requires one source.
		frozen["platform_image_upload"], _ = json.Marshal(input)
	}
	if c.ID == "video_generation" && (len(c.Inputs) > 0 || c.Transport != "") && !freezeVideoUploads(frozen, c.Inputs, c.Transport) {
		return block
	}
	seen := map[string]bool{}
	for _, field := range c.Parameters {
		if seen[field.Name] || len(field.Step)+len(field.AllowedValues) > 0 {
			return block
		}
		seen[field.Name] = true
		if field.Name == "duration_seconds" && c.ID == "video_generation" {
			original, ok := params["count"]
			if !ok || field.Type != "integer" || len(field.Default) > 0 || len(field.Options) > 0 || original.Maximum < 5 {
				return block
			}
			lo, hi := max(original.Minimum, 5), original.Maximum
			if len(field.Minimum) > 0 && json.Unmarshal(field.Minimum, &lo) != nil || len(field.Maximum) > 0 && json.Unmarshal(field.Maximum, &hi) != nil ||
				lo < max(original.Minimum, 5) || hi > original.Maximum || hi > 15 || lo > hi {
				return block
			}
			params["count"] = pricing.ParameterSpec{Minimum: lo, Maximum: hi}
			public["count"] = map[string]any{"minimum": lo, "maximum": hi, "required": true}
			if p.Activation.Price.Rule.Unit == pricing.Second {
				quote["fixed_maximum"], _ = json.Marshal(hi) // Preserve the older, wider monetary ceiling.
			}
			continue
		}
		if field.Name == "prompt" && field.Type == "text" && len(field.Default) == 0 && len(field.Options) == 0 {
			continue
		}
		if operatorOptions && field.Name == "count" && field.Type == "integer" {
			if configuredImage && p.Activation.Price.Rule.Unit == pricing.Image {
				lo, hi := uint64(1), uint64(1)
				if len(field.Minimum) > 0 && json.Unmarshal(field.Minimum, &lo) != nil ||
					len(field.Maximum) > 0 && json.Unmarshal(field.Maximum, &hi) != nil ||
					lo < 1 || hi < lo || hi > 16 || len(field.Options)+len(field.Step)+len(field.AllowedValues) != 0 {
					return block
				}
				params["count"] = pricing.ParameterSpec{Minimum: lo, Maximum: hi, Default: strconv.FormatUint(lo, 10)}
				public["count"] = map[string]any{"minimum": lo, "maximum": hi, "default": lo, "required": false}
				quote["fixed_maximum"], _ = json.Marshal(hi)
				continue
			}
			// This adapter can account for exactly one image per request.
			one := func(value json.RawMessage) bool { return len(value) == 0 || string(value) == "1" }
			if !one(field.Minimum) || !one(field.Maximum) || !one(field.Default) || len(field.Options) > 0 {
				return block
			}
			continue
		}
		if len(field.Minimum)+len(field.Maximum) > 0 {
			return block
		}
		// Native Gemini uses an imageSize tier and aspectRatio, not OpenAI's
		// quality/output codec or moderation fields. Validate the wire shape,
		// not which values a particular upstream model accepts.
		if configuredImage && adapter == "gemini_image" && field.Name != "size" && field.Name != "resolution" && field.Name != "aspect_ratio" {
			return block
		}
		if configuredImage && adapter == "gemini_image" && field.Name == "resolution" && seen["size"] ||
			configuredImage && adapter == "gemini_image" && field.Name == "size" && seen["resolution"] {
			return &ActivationBlocker{Reason: "Gemini 图片的分辨率与旧尺寸字段映射到同一请求参数，请保留一项。"}
		}
		switch field.Name {
		case "size", "aspect_ratio", "resolution", "quality", "output_format":
		case "moderation":
			if c.ID != "image_generation" && !imageEdit {
				return block
			}
		default:
			return block
		}
		original, ok := params[field.Name]
		if (!operatorOptions && !ok) || field.Type != "enum" || len(field.Options) == 0 || len(field.Options) > 30 {
			return block
		}
		for i, option := range field.Options {
			if (!operatorOptions && !slices.Contains(original.Values, option)) || slices.Contains(field.Options[:i], option) {
				return block
			}
		}
		required := !operatorOptions || field.Required
		settings := map[string]any{"values": field.Options, "required": required}
		parameter := pricing.ParameterSpec{Values: field.Options, Optional: !required}
		if len(field.Default) > 0 {
			// Legacy catalog projections only materialize a frozen single choice.
			var value string
			if json.Unmarshal(field.Default, &value) != nil || !slices.Contains(field.Options, value) || !operatorOptions && len(field.Options) != 1 {
				return block
			}
			settings["default"] = value
			if operatorOptions {
				parameter.Default = value
				settings["required"] = false
			}
		}
		params[field.Name] = parameter
		public[field.Name] = settings
	}
	var rules []pricing.ParameterPairRule
	for _, rule := range c.Rules {
		if rule.Type != "allowed_pairs" || len(rule.Fields) != 2 || !seen[rule.Fields[0]] || !seen[rule.Fields[1]] {
			return block
		}
		compiled := pricing.ParameterPairRule{Fields: [2]string{rule.Fields[0], rule.Fields[1]}}
		for i, field := range compiled.Fields {
			if field == "duration_seconds" {
				compiled.Fields[i] = "count"
			}
		}
		for _, pair := range rule.Pairs {
			if len(pair) != 2 {
				return block
			}
			compiled.Pairs = append(compiled.Pairs, [2]string{pair[0], pair[1]})
		}
		if !compiled.Valid(params) {
			return block
		}
		rules = append(rules, compiled)
	}
	if len(rules) > 0 {
		quote["parameter_pairs"], _ = json.Marshal(rules)
	}
	quote["parameters"], _ = json.Marshal(params)
	frozen["quote_contract"], _ = json.Marshal(quote)
	frozen["platform_media_config_version"], _ = json.Marshal(version)
	next, _ := json.Marshal(frozen)
	validation := p.Activation
	validation.ID = validation.Price.ID
	validation.Constraints = next
	bounds, err := activationValidationContract(validation)
	if err != nil {
		return block
	}
	p.Activation.Constraints = next
	p.params, _ = json.Marshal(public)
	p.Validation = bounds
	return nil
}
