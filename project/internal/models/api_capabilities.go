package models

import (
	"encoding/json"
	"slices"

	"ai-drama-studio-server/internal/textstream"
)

// APICapability describes the platform endpoint, not a claim that a channel
// supports every optional field in the protocol. Native means protocol fields
// are relayed; translated endpoints support only the documented subset.
type APICapability struct {
	Protocol    string          `json:"protocol"`
	Endpoint    string          `json:"endpoint"`
	Mode        string          `json:"mode"`
	Streaming   bool            `json:"streaming"`
	Async       bool            `json:"async"`
	MediaInputs map[string]uint `json:"media_inputs,omitempty"`
}

func apiCapabilities(capability string, frozen []byte) []APICapability {
	var contract struct {
		TextWire       string          `json:"text_wire_protocol"`
		TextWires      []string        `json:"text_wire_protocols"`
		ImageWire      string          `json:"image_wire_protocol"`
		VideoReference bool            `json:"video_reference_image"`
		VideoSources   map[string]uint `json:"raw_video_sources"`
	}
	if len(frozen) != 0 && json.Unmarshal(frozen, &contract) != nil {
		return []APICapability{}
	}
	switch capability {
	case "text":
		chat := APICapability{Protocol: "openai_chat", Endpoint: "/v1/chat/completions", Mode: "native", Streaming: true}
		messages := APICapability{Protocol: "anthropic_messages", Endpoint: "/v1/messages", Mode: "text_subset"}
		responses := APICapability{Protocol: "openai_responses", Endpoint: "/v1/responses", Mode: "native", Streaming: true}
		gemini := []APICapability{{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:generateContent", Mode: "native"},
			{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:streamGenerateContent?alt=sse", Mode: "native", Streaming: true}}
		if contract.TextWires != nil {
			api := []APICapability{}
			hasChat := slices.Contains(contract.TextWires, "openai_chat")
			hasMessages := slices.Contains(contract.TextWires, "anthropic_messages")
			hasBridge := slices.Contains(contract.TextWires, responses.Protocol) || slices.Contains(contract.TextWires, gemini[0].Protocol)
			if hasChat || hasMessages || hasBridge {
				if !hasChat {
					chat.Mode = "text_subset"
				}
				if hasMessages {
					messages.Mode, messages.Streaming = "native", true
				}
				api = append(api, chat)
				if hasChat || hasMessages {
					api = append(api, messages)
				}
			}
			if slices.Contains(contract.TextWires, responses.Protocol) {
				api = append(api, responses)
			}
			if slices.Contains(contract.TextWires, gemini[0].Protocol) {
				api = append(api, gemini...)
			}
			return api
		}
		switch contract.TextWire {
		case "openai_responses":
			chat.Mode = "text_subset"
			return []APICapability{chat, responses}
		case "gemini_generate_content":
			chat.Mode = "text_subset"
			return append([]APICapability{chat}, gemini...)
		case "anthropic_messages":
			chat.Mode, messages.Mode = messages.Mode, chat.Mode
			messages.Streaming = true
		case "":
		default:
			return []APICapability{}
		}
		return []APICapability{chat, messages}
	case "image_generation", "image_edit":
		endpoint := "/v1/images/generations"
		var inputs map[string]uint
		if capability == "image_edit" {
			endpoint = "/v1/images/edits"
			inputs = map[string]uint{"image": 1}
		}
		switch contract.ImageWire {
		case "gemini_generate_content":
			return []APICapability{{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:generateContent", Mode: "adapted", MediaInputs: inputs}}
		case "":
			return []APICapability{{Protocol: "openai_images", Endpoint: endpoint, Mode: "adapted", Async: true, MediaInputs: inputs}}
		default:
			return []APICapability{}
		}
	case "video_generation":
		inputs := make(map[string]uint)
		if contract.VideoReference {
			inputs["image"] = 1
			inputs["images"] = 1
		}
		for _, field := range []string{"image", "images", "videos", "audios", "reference_images", "start_frame", "end_frame", "audio_reference"} {
			if count := contract.VideoSources[field]; count > 0 {
				inputs[field] = count
			}
		}
		return []APICapability{{Protocol: "openai_videos", Endpoint: "/v1/videos", Mode: "adapted", Async: true, MediaInputs: inputs}}
	default:
		return []APICapability{}
	}
}

func publishedVideoImageInput(routes []APICapability) bool {
	for _, route := range routes {
		if route.Endpoint != "/v1/videos" {
			continue
		}
		for _, field := range []string{"image", "images", "reference_images", "start_frame", "end_frame"} {
			if route.MediaInputs[field] > 0 {
				return true
			}
		}
	}
	return false
}

func (spec aicostModelSpec) supportsResponses() bool {
	return spec.catalogType() == "language" && slices.Contains(spec.EndpointTypes, "openai-response")
}

func (spec aicostModelSpec) supportsGeminiText() bool {
	return spec.catalogType() == "language" && textstream.ValidGeminiModel(spec.ID) && slices.Contains(spec.EndpointTypes, "gemini")
}

func (spec aicostModelSpec) supportsNativeTextWire(wire string) bool {
	switch wire {
	case "openai_responses":
		return spec.supportsResponses()
	case "gemini_generate_content":
		return spec.supportsGeminiText()
	default:
		return false
	}
}

func (spec aicostModelSpec) nativeTextWires() []string {
	if spec.catalogType() != "language" {
		return nil
	}
	var wires []string
	for _, pair := range [][2]string{{"openai", "openai_chat"}, {"anthropic", "anthropic_messages"}, {"openai-response", "openai_responses"}, {"gemini", "gemini_generate_content"}} {
		if slices.Contains(spec.EndpointTypes, pair[0]) && (pair[0] != "gemini" || textstream.ValidGeminiModel(spec.ID)) {
			wires = append(wires, pair[1])
		}
	}
	return wires
}

func (spec aicostModelSpec) advertisedProtocols() []string {
	set := make(map[string]bool)
	for _, tag := range spec.EndpointTypes {
		switch tag {
		case "openai":
			if spec.catalogType() == "language" {
				set["openai_chat"] = true
			}
		case "openai-response":
			set["openai_responses"] = true
		case "anthropic":
			set["anthropic_messages"] = true
		case "gemini":
			set["gemini_generate_content"] = true
		case "image-generation", "image-edit":
			set["openai_images"] = true
		case "openai-video":
			set["openai_videos"] = true
		}
	}
	if spec.documentedOpenAIImageWire() {
		set["openai_images"] = true
	}
	out := make([]string, 0, len(set))
	for protocol := range set {
		out = append(out, protocol)
	}
	slices.Sort(out)
	return out
}
