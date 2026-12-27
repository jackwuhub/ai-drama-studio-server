package models

import (
	"encoding/json"
	"slices"

	"ai-drama-studio-server/internal/textstream"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// APICapability describes the platform endpoint, not a claim that a channel
// supports every optional field in the protocol. Native means protocol fields
// are relayed; translated endpoints support only the documented subset.
type APICapability struct {
	Protocol     string                      `json:"protocol"`
	Endpoint     string                      `json:"endpoint"`
	Mode         string                      `json:"mode"`
	Streaming    bool                        `json:"streaming"`
	ImageInput   bool                        `json:"image_input,omitempty"`
	Async        bool                        `json:"async"`
	MediaInputs  map[string]uint             `json:"media_inputs,omitempty"`
	VideoUploads map[string]VideoUploadInput `json:"video_uploads,omitempty"`
	ImageUpload  *VideoUploadInput           `json:"image_upload,omitempty"`
	VideoPrompt  string                      `json:"video_prompt,omitempty"`
	Temperature  *TextTemperatureRule        `json:"temperature,omitempty"`
}

func publicationOnly(frozen []byte) bool {
	var flags struct {
		Only bool `json:"publication_only"`
	}
	return json.Unmarshal(frozen, &flags) == nil && flags.Only
}

// Existing statement-priced configurations gain the narrow streaming upgrade
// without rewriting a saved configuration or advertising legacy exits.
func publishedAPICapabilities(capability, upstreamModel string, frozen []byte) []APICapability {
	api := apiCapabilities(capability, frozen)
	if capability == "text" {
		for i := range api {
			if api[i].Mode == "native" {
				switch api[i].Protocol {
				case "openai_chat", "openai_responses", "anthropic_messages", "gemini_generate_content":
					api[i].ImageInput = true
				}
			}
		}
	}
	var platform struct {
		Owned bool `json:"platform_owned"`
	}
	if json.Unmarshal(frozen, &platform) == nil && platform.Owned {
		return api
	}
	if capability == "text" && xiao.ChatStreamingModel(upstreamModel) && xiaoxiaoStatementConstraints(frozen) {
		for i := range api {
			if api[i].Protocol == "openai_chat" && api[i].Mode == "native" {
				api[i].Streaming = true
			}
		}
	}
	return api
}

// PublishedTextFeatures reports the executable capabilities of a saved text
// configuration. The operator editor uses the same routes as the public API.
func PublishedTextFeatures(upstreamModel string, frozen []byte) []APICapability {
	return publishedAPICapabilities("text", upstreamModel, frozen)
}

func apiCapabilities(capability string, frozen []byte) []APICapability {
	if publicationOnly(frozen) {
		return []APICapability{}
	}
	var contract struct {
		PlatformOwned  bool                        `json:"platform_owned"`
		TextWire       string                      `json:"text_wire_protocol"`
		TextWires      []string                    `json:"text_wire_protocols"`
		TextVersion    int64                       `json:"platform_text_config_version"`
		TextNonStream  bool                        `json:"platform_text_nonstream_only"`
		ImageWire      string                      `json:"image_wire_protocol"`
		Transport      string                      `json:"media_input_transport"`
		ImageModes     []string                    `json:"platform_image_modes"`
		ImageSyncOnly  bool                        `json:"platform_image_sync_only"`
		ImageUpload    *VideoUploadInput           `json:"platform_image_upload"`
		VideoReference bool                        `json:"video_reference_image"`
		VideoSources   map[string]uint             `json:"raw_video_sources"`
		VideoUploads   map[string]VideoUploadInput `json:"platform_video_uploads"`
		VideoUpscale   string                      `json:"video_upscale"`
		VideoPrompt    string                      `json:"platform_video_prompt"`
	}
	if len(frozen) != 0 && json.Unmarshal(frozen, &contract) != nil {
		return []APICapability{}
	}
	if contract.PlatformOwned {
		contract.TextNonStream = false
	}
	switch capability {
	case "text":
		chat := APICapability{Protocol: "openai_chat", Endpoint: "/v1/chat/completions", Mode: "native", Streaming: !contract.TextNonStream}
		messages := APICapability{Protocol: "anthropic_messages", Endpoint: "/v1/messages", Mode: "text_subset"}
		responses := APICapability{Protocol: "openai_responses", Endpoint: "/v1/responses", Mode: "native", Streaming: true}
		gemini := []APICapability{{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:generateContent", Mode: "native"},
			{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:streamGenerateContent?alt=sse", Mode: "native", Streaming: true}}
		if contract.TextVersion > 0 {
			messages.Mode, messages.Streaming = "native", true
			var out = []APICapability{}
			for _, route := range append([]APICapability{chat, messages, responses}, gemini...) {
				if slices.Contains(contract.TextWires, route.Protocol) {
					out = append(out, route)
				}
			}
			return out
		}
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
		if contract.ImageModes != nil {
			var routes []APICapability
			for _, mode := range contract.ImageModes {
				route := APICapability{Protocol: "openai_images", Endpoint: "/v1/images/generations", Mode: "adapted", Async: !contract.ImageSyncOnly}
				switch mode {
				case "image_generation":
				case "image_edit":
					slot := contract.ImageUpload
					if !ValidImageEditSlot(slot, true, contract.ImageWire == "" && contract.Transport != "url") {
						return nil
					}
					route.Endpoint, route.MediaInputs, route.ImageUpload = "/v1/images/edits", map[string]uint{"image": uint(slot.MaxCount)}, slot
				default:
					return nil
				}
				if contract.ImageWire == "gemini_generate_content" {
					route.Protocol, route.Endpoint, route.Async = contract.ImageWire, "/v1beta/models/{id}:generateContent", false
				} else if contract.ImageWire != "" {
					return nil
				}
				routes = append(routes, route)
			}
			return routes
		}
		endpoint := "/v1/images/generations"
		var inputs map[string]uint
		if capability == "image_edit" {
			endpoint = "/v1/images/edits"
			inputs = map[string]uint{"image": 1}
		}
		if slot := contract.ImageUpload; slot != nil && (capability != "image_edit" || !slot.Valid() || slot.Name != "image" || !slot.Required || slot.MaxBytes > MaxImageEditBytes) {
			return []APICapability{}
		}
		switch contract.ImageWire {
		case "gemini_generate_content":
			return []APICapability{{Protocol: "gemini_generate_content", Endpoint: "/v1beta/models/{id}:generateContent", Mode: "adapted", MediaInputs: inputs, ImageUpload: contract.ImageUpload}}
		case "":
			return []APICapability{{Protocol: "openai_images", Endpoint: endpoint, Mode: "adapted", Async: true, MediaInputs: inputs, ImageUpload: contract.ImageUpload}}
		default:
			return []APICapability{}
		}
	case "video_generation":
		if (contract.VideoUpscale == "720p" || contract.VideoUpscale == "1080p") && !contract.VideoReference && len(contract.VideoSources) == 1 && contract.VideoSources["videos"] == 1 {
			return []APICapability{{Protocol: "openai_videos", Endpoint: "/v1/videos", Mode: videoUpscaleMode, Async: true, MediaInputs: contract.VideoSources}}
		}
		if contract.VideoUpscale != "" {
			return []APICapability{}
		}
		inputs := make(map[string]uint)
		if contract.VideoReference {
			inputs["image"] = 1
			inputs["images"] = 1
		}
		maximum := map[string]uint{"image": 1, "images": 30, "videos": 10, "audios": 10, "reference_images": 30, "start_frame": 1, "end_frame": 1, "audio_reference": 3}
		for field, count := range contract.VideoSources {
			limit := maximum[field]
			if contract.VideoUploads != nil {
				limit = uint(ConfiguredVideoSlotCount(field))
			}
			if count == 0 || count > limit {
				return []APICapability{}
			}
			inputs[field] = count
		}
		if contract.VideoUploads == nil && inputs["reference_images"] == 0 {
			delete(inputs, "audio_reference") // This field requires reference_images.
		}
		if contract.VideoUploads != nil {
			if len(contract.VideoUploads) != len(inputs) {
				return []APICapability{}
			}
			for name, slot := range contract.VideoUploads {
				if !slot.ValidConfiguredVideo() || slot.Name != name || uint(slot.MaxCount) != inputs[name] {
					return []APICapability{}
				}
			}
		}
		return []APICapability{{Protocol: "openai_videos", Endpoint: "/v1/videos", Mode: "adapted", Async: true, MediaInputs: inputs, VideoUploads: contract.VideoUploads, VideoPrompt: contract.VideoPrompt}}
	default:
		return []APICapability{}
	}
}

func publishedVideoImageInput(routes []APICapability) bool {
	for _, route := range routes {
		if route.Endpoint != "/v1/videos" {
			continue
		}
		for field, count := range route.MediaInputs {
			if kind, _ := VideoMaterialSlot(field); kind == "image" && count > 0 {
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
	if spec.videoUpscaleWire() {
		set["openai_videos"] = true
	}
	out := make([]string, 0, len(set))
	for protocol := range set {
		out = append(out, protocol)
	}
	slices.Sort(out)
	return out
}
