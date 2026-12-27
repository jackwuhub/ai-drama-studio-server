package models

import (
	"encoding/json"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
)

// projectPublicCapabilities is applied at the public read boundary, not to
// publication/review eligibility. The input comes from an activation or the
// current approved review. No editable template, source payload, or draft is
// used. Known parameter names still need a safe, structured value.
func projectPublicCapabilities(item *PublicModel, frozen []byte, upscale bool) {
	parameters := make(map[string]any)
	q, quoteErr := parseQuoteContract(frozen, item.OfferingID, pricing.Unit(item.Price.Unit), item.Price.MaxPoints)
	if quoteErr == nil && item.Capability == "video_generation" {
		q = normalizeVideoDurationShortcuts(q)
	}
	if quoteErr == nil && q.FlexibleVideo && item.Capability == "video_generation" {
		item.FlexibleVideo = true
		q.ParameterPairs = nil
	}
	var videoConfig struct {
		Prompt        string `json:"platform_video_prompt"`
		ImageSyncOnly bool   `json:"platform_image_sync_only"`
		ImageBatchMax int    `json:"xiaoxiao_image_batch_max"`
	}
	_ = json.Unmarshal(frozen, &videoConfig)
	if modes := configuredImageModes(frozen); (item.Capability == "image_generation" || item.Capability == "image_edit") && modes != nil {
		item.Modes = []string{}
		for _, route := range item.API {
			if route.MediaInputs["image"] > 0 {
				item.Modes = append(item.Modes, "image_to_image")
			} else {
				item.Modes = append(item.Modes, "text_to_image")
			}
		}
	}
	if item.Capability == "video_generation" && !upscale && quoteErr == nil && videoConfig.Prompt == "" {
		if count, ok := q.AllowedParameters["count"]; ok && len(count.Values) == 0 &&
			(count.Maximum < videoduration.MinimumSeconds || count.Minimum > videoduration.MaximumSeconds) {
			// A published offering is still discoverable, but no duration can
			// satisfy both the raw wire and this immutable reservation rule.
			item.API = []APICapability{}
		}
	}
	var names []string
	switch item.Capability {
	case "text":
		var limits struct {
			Output             uint64                         `json:"activation_max_output_tokens"`
			Default            uint64                         `json:"platform_text_default_output_tokens"`
			Version            int64                          `json:"platform_text_config_version"`
			NonStreamingOnly   bool                           `json:"platform_text_nonstream_only"`
			Unlimited          bool                           `json:"xiaoxiao_unlimited_text_output"`
			PlatformUnlimited  bool                           `json:"platform_text_unlimited_output"`
			Temperature        map[string]TextTemperatureRule `json:"platform_text_temperature"`
			TemperatureDefault *float64                       `json:"xiaoxiao_text_temperature_default"`
		}
		if len(item.API) > 0 && json.Unmarshal(frozen, &limits) == nil && limits.Output <= 1<<53-1 {
			for i := range item.API {
				route := &item.API[i]
				if rule, ok := limits.Temperature[route.Protocol]; ok && route.Mode == "native" {
					if route.Protocol == "openai_chat" && rule.Default == nil && limits.TemperatureDefault != nil && rule.Accepts(*limits.TemperatureDefault) {
						rule.Default = limits.TemperatureDefault
					}
					route.Temperature = &rule
				}
			}
			unlimited := limits.Unlimited || limits.PlatformUnlimited || limits.NonStreamingOnly
			if !unlimited {
				item.MaxOutputTokens = limits.Output
			}
			if !unlimited && limits.Version > 0 && limits.Default > 0 && limits.Default <= limits.Output {
				parameters["max_output_tokens"] = map[string]any{"maximum": limits.Output, "default": limits.Default}
			}
			if rule, ok := limits.Temperature["openai_chat"]; limits.NonStreamingOnly && ok {
				low, high := 0.0, 2.0
				if rule.Minimum != nil {
					low = *rule.Minimum
				}
				if rule.Maximum != nil {
					high = *rule.Maximum
				}
				if low >= 0 && high <= 2 && low <= high {
					spec := map[string]any{"minimum": low, "maximum": high, "required": rule.Required && limits.TemperatureDefault == nil}
					if d := limits.TemperatureDefault; d != nil && rule.Accepts(*d) && *d >= 0 && *d <= 2 {
						spec["default"] = *d
					}
					parameters["temperature"] = spec
				}
			}
		}
		// Preserve the existing model-level flag as a summary of actual routes,
		// not as a promise that every advertised protocol can stream.
		if len(item.API) > 0 {
			parameters["stream"] = slices.ContainsFunc(item.API, func(route APICapability) bool { return route.Streaming })
			parameters["image_input"] = slices.ContainsFunc(item.API, func(route APICapability) bool { return route.ImageInput })
		}
	case "image_generation", "image_edit":
		names = []string{"prompt", "size", "aspect_ratio", "resolution", "quality", "output_format", "moderation", "n"}
	case "video_generation":
		if upscale {
			names = []string{"resolution", "fps", "videos"}
		} else {
			names = []string{"prompt", "seconds", "duration", "size", "resolution", "aspect_ratio", "quality", "reference_mode", "audio"}
			if publishedVideoImageInput(item.API) {
				parameters["reference_image"] = true
			}
		}
	}
	if len(item.API) > 0 {
		for _, name := range names {
			raw := item.Parameters[name]
			// Historical video activations store the pricing dimension as count.
			// The public video wire uses seconds. Never advertise count as an input.
			if item.Capability == "video_generation" && !upscale && name == "seconds" && raw == nil && item.Parameters["duration"] == nil {
				raw = item.Parameters["count"]
			}
			if value := publicParameterValueForConfiguration(name, raw, item.Capability == "video_generation" && videoConfig.Prompt != ""); value != nil {
				parameters[name] = value
			}
		}
	}
	if item.Capability == "video_generation" && !upscale {
		item.Modes = publishedVideoModes(item.API)
	}
	if item.Capability != "text" && !upscale {
		// Optional settings must be recognized by the executable quote too.
		// Use its earlier-approved public names only; do not copy arbitrary
		// properties from the raw quote or introduce a newly visible field.
		for name := range parameters {
			if name == "prompt" || name == "reference_image" {
				continue
			}
			if name == "resolution" && len(item.API) == 1 && item.API[0].Protocol == "gemini_generate_content" && item.Capability != "video_generation" {
				if resolution, ok := parameters[name].(string); !ok || resolution != "1024x1024" {
					delete(parameters, name)
				}
				continue
			}
			quoteName := name
			if name == "seconds" || name == "duration" {
				quoteName = "count"
			}
			spec, found := q.AllowedParameters[quoteName]
			if quoteErr != nil || !found || !publicValueMatchesQuote(name, parameters[name], spec) {
				delete(parameters, name)
			} else if structure, ok := parameters[name].(map[string]any); ok && !videoConfig.ImageSyncOnly && (item.Capability != "video_generation" || item.API[0].VideoPrompt == "") {
				if name == "count" || name == "seconds" || name == "duration" || spec.Maximum == 0 && len(spec.Values) > 1 || spec.Maximum != 0 && spec.Minimum != spec.Maximum {
					structure["required"] = true
				}
				// Quote materialization supplies only single-value defaults; a
				// reviewed multi-option default is not honored by dispatch.
				if len(spec.Values) > 1 {
					delete(structure, "default")
				}
			} else if values, ok := parameters[name].([]any); ok && len(values) > 1 {
				parameters[name] = map[string]any{"values": values, "required": true}
			}
		}
	}
	if quoteErr == nil && len(item.API) > 0 && videoConfig.ImageBatchMax > 1 && videoConfig.ImageBatchMax <= 16 &&
		(item.Capability == "image_generation" || item.Capability == "image_edit") {
		if n, ok := q.AllowedParameters["n"]; ok && n.Minimum == 1 && n.Maximum == uint64(videoConfig.ImageBatchMax) {
			parameters["n"] = map[string]any{"minimum": 1, "maximum": videoConfig.ImageBatchMax, "default": 1}
		}
	}
	if item.Capability == "video_generation" && !upscale && quoteErr == nil {
		if count, ok := q.AllowedParameters["count"]; ok {
			for _, name := range []string{"seconds", "duration"} {
				if spec, ok := parameters[name].(map[string]any); ok && count.Maximum > 0 {
					delete(spec, "step")
					if len(count.Shortcuts) > 0 {
						values := make([]any, len(count.Shortcuts))
						for i, n := range count.Shortcuts {
							values[i] = float64(n)
						}
						spec["values"] = values
					}
				}
			}
		}
	}
	item.Parameters = parameters
	if quoteErr == nil && len(item.API) > 0 {
		for _, rule := range q.ParameterPairs {
			if item.Capability == "video_generation" && !upscale {
				for i, field := range rule.Fields {
					if field == "count" {
						rule.Fields[i] = "seconds"
						if parameters["seconds"] == nil && parameters["duration"] != nil {
							rule.Fields[i] = "duration"
						}
					}
				}
			}
			if parameters[rule.Fields[0]] != nil && parameters[rule.Fields[1]] != nil {
				item.ParameterPairs = append(item.ParameterPairs, rule)
			}
		}
	}
}

func publishedVideoModes(routes []APICapability) []string {
	if len(routes) == 0 {
		return []string{}
	}
	route := routes[0]
	modes := PublicModes("video_generation", publishedVideoImageInput(routes))
	if route.VideoPrompt == "disabled" {
		modes = slices.DeleteFunc(modes, func(mode string) bool { return mode == "text_to_video" })
	}
	hasKind := func(kind string) bool {
		for name, count := range route.MediaInputs {
			if k, _ := VideoMaterialSlot(name); k == kind && count > 0 {
				return true
			}
		}
		return false
	}
	if hasKind("video") {
		modes = append(modes, "video_to_video")
	}
	if hasKind("audio") {
		modes = append(modes, "reference_to_video")
	}
	for name, slot := range route.VideoUploads {
		if !slot.Required {
			continue
		}
		modes = slices.DeleteFunc(modes, func(mode string) bool {
			kind, _ := VideoMaterialSlot(name)
			return mode == "text_to_video" || mode == "image_to_video" && (kind == "video" || kind == "audio") ||
				(mode == "video_to_video" || mode == "reference_to_video") && (name == "start_frame" || name == "end_frame")
		})
	}
	return modes
}

func validPublicDuration(value float64) bool {
	return float64(int(value)) == value && videoduration.Valid(int(value))
}

func publicValueMatchesQuote(name string, raw any, spec pricing.ParameterSpec) bool {
	if name == "audio" {
		v, ok := raw.(map[string]any)
		return ok && v["type"] == "boolean" && spec.Boolean
	}
	var values []any
	switch value := raw.(type) {
	case map[string]any:
		if minimum, ok := value["minimum"].(float64); ok {
			maximum, _ := value["maximum"].(float64)
			return len(spec.Values) == 0 && float64(max(uint64(1), spec.Minimum)) == minimum && float64(spec.Maximum) == maximum
		}
		values, _ = value["values"].([]any)
	case []any:
		values = value
	default:
		values = []any{value}
	}
	if name == "n" || name == "count" || name == "duration" || name == "seconds" {
		if name == "seconds" || name == "duration" {
			if len(spec.Values) != 0 || spec.Maximum == 0 {
				return false
			}
			for _, value := range values {
				n, ok := value.(float64)
				if !ok || n < 1 || n != float64(uint64(n)) || !spec.AcceptsNumber(uint64(n)) {
					return false
				}
			}
			return len(values) > 0
		}
		return len(values) == 1 && len(spec.Values) == 0 && spec.Maximum != 0 && spec.Maximum == max(uint64(1), spec.Minimum) && values[0] == float64(spec.Maximum)
	}
	if len(values) == 0 || len(values) != len(spec.Values) {
		return false
	}
	for _, choice := range spec.Values {
		if !slices.Contains(values, any(choice)) {
			return false
		}
	}
	return true
}

func publicParameterValue(name string, raw any) any {
	return publicParameterValueForConfiguration(name, raw, false)
}

func publicParameterValueForConfiguration(name string, raw any, configuredVideo bool) any {
	if name == "audio" {
		if value, ok := raw.(map[string]any); ok && configuredVideo && value["type"] == "boolean" {
			out := map[string]any{"type": "boolean"}
			for _, field := range []string{"required", "default"} {
				if v, ok := value[field].(bool); ok {
					out[field] = v
				}
			}
			return out
		}
		return nil
	}
	if name == "prompt" {
		if value, ok := raw.(string); ok && value == "text" {
			return value
		}
		return nil
	}
	duration := slices.Contains([]string{"count", "seconds", "duration"}, name)
	validNumber := func(value float64) bool {
		switch name {
		case "fps":
			return value == 30 || value == 60 || value == 120 || value == 240
		case "n", "videos":
			return value == 1
		default:
			if configuredVideo {
				return duration && value >= 1 && value <= 1<<53-1 && float64(uint64(value)) == value
			}
			return duration && validPublicDuration(value)
		}
	}
	validChoice := func(raw any) bool {
		switch value := raw.(type) {
		case float64:
			return validNumber(value)
		case string:
			return !duration && name != "n" && name != "fps" && name != "videos" && value == strings.TrimSpace(value) && validPublicText(value, 64, true) && !hasSupplierCopy(value)
		default:
			return false
		}
	}
	validChoices := func(values []any) bool {
		return len(values) > 0 && len(values) <= 30 && !slices.ContainsFunc(values, func(choice any) bool { return !validChoice(choice) })
	}
	switch value := raw.(type) {
	case []any:
		if !duration && validChoices(value) {
			return value
		}
	case map[string]any:
		if gatewayOnly, _ := value["gateway_only"].(bool); gatewayOnly {
			return nil
		}
		spec := make(map[string]any)
		if values, ok := value["values"].([]any); !duration && ok && validChoices(values) {
			spec["values"] = values
			if choice := value["default"]; validChoice(choice) && slices.Contains(values, choice) {
				spec["default"] = choice
			}
		} else if minimum, mok := value["minimum"].(float64); mok {
			if maximum, ok := value["maximum"].(float64); ok && minimum <= maximum && validNumber(minimum) && validNumber(maximum) {
				spec["minimum"], spec["maximum"] = minimum, maximum
				if duration {
					if values, ok := value["values"].([]any); ok && validChoices(values) && !slices.ContainsFunc(values, func(n any) bool {
						x, ok := n.(float64)
						return !ok || x < minimum || x > maximum
					}) {
						spec["values"] = values
					}
					if n, ok := value["step"].(float64); ok && n >= 1 && (n <= 15 || configuredVideo && n <= 1<<53-1) && n == float64(uint64(n)) {
						spec["step"] = n
					}
					if n, ok := value["default"].(float64); ok && n >= minimum && n <= maximum && validNumber(n) {
						spec["default"] = n
					}
				}
			}
		}
		if len(spec) > 0 {
			if required, ok := value["required"].(bool); ok {
				spec["required"] = required
			}
			if name == "videos" {
				if format, _ := value["format"].(string); format == "MP4 / MOV" {
					spec["format"] = format
				}
				if transport, _ := value["transport"].(string); transport == "multipart" {
					spec["transport"] = transport
				}
			}
			return spec
		}
	default:
		if validChoice(raw) {
			return raw
		}
	}
	return nil
}
