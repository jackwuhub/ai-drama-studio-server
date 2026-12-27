package models

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
)

// A current ordinary video template is the authority on platform inputs.
// Keep the source's billing policy and wire adapter, not its optional fields.
func freezeConfiguredVideo(p *preparedActivation, version int64, raw []byte, optionalSeconds bool) error {
	block := func(reason string) error { return &ActivationBlocker{Reason: reason} }
	var frozen, quote map[string]json.RawMessage
	if version < 1 || json.Unmarshal(p.Activation.Constraints, &frozen) != nil || frozen == nil {
		return block("无法读取视频执行配置。")
	}
	if len(frozen["video_upscale"]) > 0 {
		return freezeMediaConfiguration(p, version, raw)
	}
	var template struct {
		SchemaVersion int `json:"schema_version"`
		Capabilities  []struct {
			ID, Adapter string
			Transport   string `json:"media_input_transport"`
			Inputs      []VideoUploadInput
			Parameters  []struct {
				Name, Type             string
				Required               bool
				Options                []string
				Default                json.RawMessage
				Minimum, Maximum, Step *uint64
				Numbers                []uint64 `json:"allowed_values"`
			}
			Rules []struct {
				Type   string
				Fields []string
				Pairs  [][]string
			}
		}
	}
	if json.Unmarshal(raw, &template) != nil || template.SchemaVersion != 1 || len(template.Capabilities) != 1 ||
		json.Unmarshal(frozen["quote_contract"], &quote) != nil || quote == nil {
		return block("视频配置无法映射到平台调用协议。")
	}
	c := template.Capabilities[0]
	if (c.ID != "video_generation" && c.ID != "video_image_to_video" && c.ID != "video_to_video") || c.Adapter != "aicost_video" {
		return block("视频能力无法映射到当前调用协议。")
	}
	if !freezeConfiguredVideoUploads(frozen, c.Inputs, c.Transport) {
		return block("视频素材配置无法映射到当前调用协议，请检查素材字段是否重复、格式及传输方式。")
	}
	if len(c.Rules) > 8 {
		return block("视频参数联动规则最多可配置 8 条。")
	}
	public := map[string]any{}
	params := map[string]pricing.ParameterSpec{}
	secondsPriced := p.Activation.Price.Rule.Unit == pricing.Second
	if secondsPriced && optionalSeconds {
		quote["request_seconds"] = json.RawMessage(`true`)
		quote["optional_seconds"] = json.RawMessage(`true`)
	}
	prompt := "disabled"
	delete(frozen, "platform_video_prompt_default")
	// Platform configuration owns the accepted range and explicit pair rules.
	delete(frozen, "xiaoxiao_flexible_video")
	seen := map[string]string{}
	for _, field := range c.Parameters {
		if seen[field.Name] != "" {
			return block("视频参数重复：" + field.Name)
		}
		seen[field.Name] = field.Name
		spec := pricing.ParameterSpec{Optional: !field.Required && len(field.Default) == 0}
		switch field.Name {
		case "prompt":
			if field.Type != "text" || len(field.Options)+len(field.Numbers) > 0 || field.Minimum != nil || field.Maximum != nil || field.Step != nil {
				return block("提示词必须配置为文本。")
			}
			prompt = "optional"
			if field.Required {
				prompt = "required"
			}
			if len(field.Default) > 0 {
				var text string
				if json.Unmarshal(field.Default, &text) != nil || len(text) > 64<<10 || strings.ContainsRune(text, 0) || strings.TrimSpace(text) == "" {
					return block("提示词默认值无效。")
				}
				frozen["platform_video_prompt_default"] = field.Default
			}
			public["prompt"] = "text"
			continue
		case "duration_seconds":
			if field.Type != "integer" || len(field.Options) != 0 {
				return block("视频时长必须配置为整数。")
			}
			seen[field.Name] = "count"
			spec.Minimum, spec.Maximum = videoduration.MinimumSeconds, videoduration.MaximumSeconds
			if len(field.Numbers) > 0 {
				spec.Minimum, spec.Maximum = slices.Min(field.Numbers), slices.Max(field.Numbers)
			} else if field.Minimum != nil {
				spec.Minimum = *field.Minimum
			}
			if len(field.Numbers) == 0 && field.Maximum != nil {
				spec.Maximum = *field.Maximum
			}
			// Duration shortcuts and steps do not restrict integer seconds.
			if field.Step != nil && *field.Step == 0 {
				return block("视频时长步长无效。")
			}
			for i, n := range field.Numbers {
				if n == 0 || slices.Contains(field.Numbers[:i], n) {
					return block("视频时长快捷选项无效。")
				}
			}
			if spec.Minimum < 1 || spec.Maximum > 1<<53-1 || spec.Minimum > spec.Maximum {
				return block("视频时长须为可表示的正整数，且最小值不能大于最大值。")
			}
			if len(spec.Numbers) == 0 && spec.Step > 0 {
				spec.Maximum -= (spec.Maximum - spec.Minimum) % spec.Step
			}
			if !spec.AcceptsNumber(spec.Maximum) {
				return block("视频时长没有可用选项。")
			}
			if len(field.Default) > 0 {
				var n uint64
				if json.Unmarshal(field.Default, &n) != nil || !spec.AcceptsNumber(n) {
					return block("视频时长默认值不在允许范围内。")
				}
				spec.Default = strconv.FormatUint(n, 10)
			}
			if secondsPriced {
				if !optionalSeconds {
					spec.Optional = false
				}
				quote["fixed_maximum"], _ = json.Marshal(spec.Maximum)
				quote["platform_maximum"] = quote["fixed_maximum"]
				ceiling, err := pricing.Calculate(p.Activation.Price.Rule, pricing.Usage{Seconds: spec.Maximum})
				if err != nil || !validPoints(ceiling.String()) {
					return block("按配置时长计算的最高积分超出可表示范围。")
				}
				p.Activation.MaxPoints = ceiling.String()
			}
			projected := map[string]any{"minimum": spec.Minimum, "maximum": spec.Maximum, "required": !spec.Optional && spec.Default == ""}
			if len(field.Numbers) != 0 {
				spec.Shortcuts = field.Numbers
			} else if field.Step != nil {
				spec.Shortcuts = videoDurationStepShortcuts(spec.Minimum, spec.Maximum, *field.Step, field.Minimum == nil)
			}
			if len(spec.Shortcuts) != 0 {
				projected["values"] = spec.Shortcuts
			}
			if spec.Default != "" {
				projected["default"], _ = strconv.ParseUint(spec.Default, 10, 64)
			}
			public["count"], params["count"] = projected, spec
		case "audio":
			if field.Type != "boolean" || len(field.Options)+len(field.Numbers) > 0 || field.Minimum != nil || field.Maximum != nil || field.Step != nil {
				return block("音轨开关须为布尔值。")
			}
			spec.Boolean = true
			projected := map[string]any{"type": "boolean", "required": field.Required && len(field.Default) == 0}
			if len(field.Default) != 0 {
				if string(field.Default) != "true" && string(field.Default) != "false" {
					return block("音轨开关默认值须为布尔值。")
				}
				spec.Default = string(field.Default)
				projected["default"] = spec.Default == "true"
			}
			public[field.Name], params[field.Name] = projected, spec
		case "resolution", "aspect_ratio", "size", "quality", "reference_mode":
			// An optional free-text setting travels in the native API request,
			// independently of the numeric reservation inputs. Do not invent choices.
			if field.Type == "text" && !field.Required && len(field.Options)+len(field.Numbers)+len(field.Default) == 0 && field.Minimum == nil && field.Maximum == nil && field.Step == nil {
				continue
			}
			if field.Type != "enum" || len(field.Options) < 1 || len(field.Options) > 30 || field.Minimum != nil || field.Maximum != nil || field.Step != nil || len(field.Numbers) > 0 {
				return block("视频参数需要有效的选项：" + field.Name)
			}
			for i, option := range field.Options {
				if publicParameterValue(field.Name, option) == nil || slices.Contains(field.Options[:i], option) {
					return block("视频参数选项无效：" + field.Name)
				}
			}
			spec.Values = field.Options
			projected := map[string]any{"values": spec.Values, "required": field.Required && len(field.Default) == 0}
			if len(field.Default) > 0 {
				if json.Unmarshal(field.Default, &spec.Default) != nil || !slices.Contains(spec.Values, spec.Default) {
					return block("视频参数默认值无效：" + field.Name)
				}
				projected["default"] = spec.Default
			}
			public[field.Name], params[field.Name] = projected, spec
		default:
			return block("当前平台视频协议暂不支持参数：" + field.Name)
		}
	}
	if secondsPriced && seen["duration_seconds"] == "" {
		if !optionalSeconds {
			return block("旧版视频刷新工具需要已配置时长。")
		}
		var maxSeconds uint64
		if json.Unmarshal(quote["fixed_maximum"], &maxSeconds) != nil || maxSeconds == 0 {
			return block("缺少视频预占上限。")
		}
		// Keep an internal bound for callers that send a duration, without
		// requiring or advertising a duration field in the operator template.
		params["count"] = pricing.ParameterSpec{Minimum: 1, Maximum: maxSeconds, Optional: true}
	}
	var pairs []pricing.ParameterPairRule
	var presence []VideoPresenceRule
	for _, rule := range c.Rules {
		if rule.Type == "requires" || rule.Type == "exclusive" {
			if len(rule.Fields) != 2 || rule.Fields[0] == rule.Fields[1] || len(rule.Pairs) != 0 {
				return block("视频参数组合规则格式无效。")
			}
			compiled := VideoPresenceRule{Type: rule.Type}
			for i, name := range rule.Fields {
				wire := seen[name]
				if wire == "" {
					for _, input := range c.Inputs {
						if input.Name == name {
							wire = name
							break
						}
					}
				}
				if wire == "" {
					return block("视频组合规则只能引用已启用的字段。")
				}
				compiled.Fields[i] = wire
			}
			presence = append(presence, compiled)
			continue
		}
		if rule.Type != "allowed_pairs" || len(rule.Fields) != 2 {
			return block("当前公开视频接口不支持该组合规则。")
		}
		pair := pricing.ParameterPairRule{Fields: [2]string{seen[rule.Fields[0]], seen[rule.Fields[1]]}}
		for _, values := range rule.Pairs {
			if len(values) != 2 {
				return block("视频参数联动选项无效。")
			}
			pair.Pairs = append(pair.Pairs, [2]string{values[0], values[1]})
		}
		if !pair.Valid(params) {
			return block("视频参数联动选项与已启用参数不一致。")
		}
		pairs = append(pairs, pair)
	}
	delete(quote, "parameter_pairs")
	if len(pairs) > 0 {
		quote["parameter_pairs"], _ = json.Marshal(pairs)
	}
	if p.Activation.Price.Rule.MediaPrices != nil && slices.Contains(p.Activation.Price.Rule.MediaPrices.Fields, "reference_video") {
		if c.ID != "video_generation" || !slices.ContainsFunc(c.Inputs, func(i VideoUploadInput) bool { kind, _ := VideoMaterialSlot(i.Name); return kind == "video" }) {
			return block("参考视频分档需要启用参考视频素材。")
		}
		params["reference_video"] = pricing.ParameterSpec{Boolean: true, Optional: true}
	}
	if pricing.HasReferenceVideoSeconds(p.Activation.Price.Rule) &&
		!slices.ContainsFunc(c.Inputs, func(i VideoUploadInput) bool { kind, _ := VideoMaterialSlot(i.Name); return kind == "video" }) {
		return block("参考视频时长计价需要启用参考视频素材。")
	}
	quote["parameters"], _ = json.Marshal(params)
	frozen["quote_contract"], _ = json.Marshal(quote)
	frozen["platform_media_config_version"], _ = json.Marshal(version)
	frozen["platform_video_prompt"], _ = json.Marshal(prompt)
	delete(frozen, "platform_video_presence_rules")
	if len(presence) > 0 {
		frozen["platform_video_presence_rules"], _ = json.Marshal(presence)
	}
	next, _ := json.Marshal(frozen)
	validation := p.Activation
	validation.ID, validation.Constraints = validation.Price.ID, next
	bounds, err := activationValidationContract(validation)
	if err != nil || len(apiCapabilities("video_generation", next)) != 1 {
		return block("视频配置无法产生有效的调用或计费约束。")
	}
	p.Activation.Constraints, p.Validation = next, bounds
	p.params, _ = json.Marshal(public)
	return nil
}

// VideoPresenceRule projects operator-authored relationships, not upstream
// model assumptions. A boolean false still counts as a supplied parameter.
type VideoPresenceRule struct {
	Type   string    `json:"type"`
	Fields [2]string `json:"fields"`
}
