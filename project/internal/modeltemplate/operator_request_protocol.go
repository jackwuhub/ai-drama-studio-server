package modeltemplate

import (
	"encoding/json"
	"maps"
	"slices"

	"ai-drama-studio-server/internal/models"
)

// A single OpenAI image capability can cover generation, edits, or both. The
// editor's form intent is not inferred from the upstream directory or the URL.
func capabilityProtocols(c Capability) []string {
	switch c.Adapter {
	case "openai_chat", "openai_responses", "claude_messages", "gemini_text":
		for _, pair := range [][3]string{{"text_chat", "openai_chat", "openai_chat"}, {"text_responses", "openai_responses", "openai_responses"},
			{"text_claude", "claude_messages", "anthropic_messages"}, {"text_gemini", "gemini_text", "gemini_generate_content"}} {
			if c.ID == pair[0] && c.Adapter == pair[1] {
				return []string{pair[2]}
			}
		}
	case "openai_image", "gemini_image":
		generate, edit := "openai_images", "openai_image_edit"
		if c.Adapter == "gemini_image" {
			generate, edit = "gemini_image", "gemini_image_edit"
		}
		if c.ID == "image_edit" {
			for _, in := range c.Inputs {
				if in.Name == "images" {
					return []string{edit}
				}
			}
			return []string{generate}
		}
		if c.ID == "image_generation" {
			for _, in := range c.Inputs {
				if in.Name == "images" {
					if in.Required {
						return []string{edit}
					}
					return []string{generate, edit}
				}
			}
			return []string{generate}
		}
	case "aicost_video":
		switch c.ID {
		case "video_generation", "video_image_to_video", "video_to_video", "video_upscale":
			return []string{"openai_videos"}
		}
	}
	return nil
}

func templateProtocols(template Template) map[string]bool {
	protocols := make(map[string]bool)
	for _, capability := range template.Capabilities {
		for _, protocol := range capabilityProtocols(capability) {
			protocols[protocol] = true
		}
	}
	return protocols
}

func firstTextProtocol(template Template, preferred string) string {
	protocols := templateProtocols(template)
	if protocols[preferred] {
		return preferred
	}
	if keys := slices.Sorted(maps.Keys(protocols)); len(keys) > 0 {
		return keys[0]
	}
	return ""
}

func operatorCapabilityCategory(capability string) string {
	switch capability {
	case "image_generation", "image_edit":
		return "image"
	case "video_generation":
		return "video"
	case "text":
		return "text"
	}
	return "other"
}

func storedOperatorRequestProtocol(raw []byte) string {
	var document struct {
		Protocol string `json:"operator_request_protocol"`
	}
	if json.Unmarshal(raw, &document) == nil && models.OperatorRequestCapability(document.Protocol) != "" {
		return document.Protocol
	}
	return ""
}

func marshalOperatorTemplate(template Template, requestProtocol string) ([]byte, error) {
	template.PlatformOwned = true
	raw, err := json.Marshal(struct {
		Template
		Protocol string `json:"operator_request_protocol,omitempty"`
	}{Template: template, Protocol: requestProtocol})
	if err != nil {
		return nil, err
	}
	normalized, _, err := models.NormalizePlatformImageParameters(raw)
	return normalized, err
}

func validateSelectedRequestProtocol(template Template, protocol string) error {
	capability := models.OperatorRequestCapability(protocol)
	if capability == "" || len(template.Capabilities) == 0 {
		return invalid("request_protocol", "请选择并配置有效的请求接口")
	}
	if capability != "text" && len(template.Capabilities) != 1 {
		return invalid("request_protocol", "当前请求接口只允许一份对应的能力配置，请核对旧配置")
	}
	for _, c := range template.Capabilities {
		protocols := capabilityProtocols(c)
		if len(protocols) == 0 || capability == "text" && models.OperatorRequestCapability(protocols[0]) != "text" ||
			capability != "text" && !slices.Contains(protocols, protocol) {
			return invalid(c.ID, "该能力或素材规则与所选请求接口不兼容，请先调整")
		}
	}
	if !templateProtocols(template)[protocol] {
		return invalid("request_protocol", "配置中缺少所选的请求接口")
	}
	return nil
}

func prepareReaddTemplate(previous, submitted Template, selected string, removed []string) (Template, error) {
	old := templateProtocols(previous)
	kept := templateProtocols(submitted)
	drop := map[string]bool{}
	for _, protocol := range removed {
		if protocol == selected || !old[protocol] || kept[protocol] || drop[protocol] {
			return Template{}, invalid("removed_request_protocols", "移除列表与已保存或本次接口配置不一致")
		}
		drop[protocol] = true
	}
	if models.OperatorRequestCapability(selected) == "text" {
		for _, previousCapability := range previous.Capabilities {
			protocols := capabilityProtocols(previousCapability)
			if len(protocols) == 1 && models.OperatorRequestCapability(protocols[0]) == "text" && !kept[protocols[0]] && !drop[protocols[0]] {
				submitted.Capabilities = append(submitted.Capabilities, previousCapability)
			}
		}
	}
	for protocol := range old {
		if !templateProtocols(submitted)[protocol] && !drop[protocol] {
			return Template{}, invalid("removed_request_protocols", "请先核对并明确移除与新接口不兼容的旧配置")
		}
	}
	return submitted, validateSelectedRequestProtocol(submitted, selected)
}

func protectOperatorRequestProtocols(previous, submitted Template) error {
	if len(previous.Capabilities) == 1 && len(submitted.Capabilities) == 1 {
		old, next := previous.Capabilities[0], submitted.Capabilities[0]
		if old.Adapter == next.Adapter && (old.Adapter == "openai_image" || old.Adapter == "gemini_image") &&
			(old.ID == "image_generation" || old.ID == "image_edit") && (next.ID == "image_generation" || next.ID == "image_edit") {
			return nil // Reference-image settings determine the modes, not the previous endpoint set.
		}
	}
	if !maps.Equal(templateProtocols(previous), templateProtocols(submitted)) {
		return invalid("request_protocol", "请求接口不能在这里修改，请先下架，再从添加模型重新配置")
	}
	return nil
}

func requestProtocolsForView(template Template, raw []byte) (string, []string) {
	protocols := slices.Sorted(maps.Keys(templateProtocols(template)))
	primary := storedOperatorRequestProtocol(raw)
	if operatorCapabilityCategory(models.OperatorRequestCapability(primary)) == "image" && !slices.Contains(protocols, primary) {
		primary = "" // An inactive image route is not the current request protocol.
	}
	if primary == "" && len(protocols) == 1 {
		primary = protocols[0]
	}
	return primary, protocols
}
