package models

import (
	"encoding/json"
	"slices"

	"ai-drama-studio-server/internal/requestlimit"
)

type VideoUploadInput struct {
	Name      string   `json:"name"`
	Required  bool     `json:"required"`
	MaxCount  int      `json:"max_count"`
	MaxBytes  int      `json:"max_bytes"`
	MIMETypes []string `json:"mime_types"`
}

// MaxImageEditBytes is the independent size limit of a published image slot.
const MaxImageEditBytes = 764 << 10

// ValidImageEditSlot validates a frozen slot; URL and Gemini stay single-photo.
func ValidImageEditSlot(slot *VideoUploadInput, configured, multipartOpenAI bool) bool {
	if slot == nil || slot.Name != "image" || !slot.Required || slot.MaxCount < 1 {
		return false
	}
	if slot.MaxCount > 1 && (!configured || !multipartOpenAI || slot.MaxCount > requestlimit.ImageEditReferences) {
		return false
	}
	check := *slot
	check.MaxCount = 1
	return check.Valid() && (configured || slot.MaxBytes <= MaxImageEditBytes)
}

// Configured arrays use the template's representable count, not the old
// catalog defaults. Scalar wire fields still represent exactly one file.
const MaxConfiguredVideoSlotCount = 100

func ConfiguredVideoSlotCount(name string) int {
	kind, list := VideoMaterialSlot(name)
	if kind == "" {
		return 0
	}
	if !list {
		return 1
	}
	return MaxConfiguredVideoSlotCount
}

// VideoMaterialSlot classifies the exact AICost wire fields shared by template,
// raw ingress, validation, and signed temporary-file transport. `audio` is an
// output boolean at this gateway, never an implicit asset URL.
func VideoMaterialSlot(name string) (kind string, list bool) {
	switch name {
	case "image", "start_frame", "end_frame", "image_url", "input_reference", "first_frame_image", "image_reference":
		return "image", false
	case "images", "reference_images", "image_urls", "reference_image_urls", "style_references", "element_references":
		return "image", true
	case "video", "input_video", "video_url":
		return "video", false
	case "videos", "video_urls", "reference_video_urls", "reference_videos", "video_references":
		return "video", true
	case "audio_url":
		return "audio", false
	case "audios", "audio_reference", "audio_references", "audio_urls", "reference_audio_urls", "reference_audios":
		return "audio", true
	}
	return "", false
}

func IsVideoMaterial(name string) bool {
	kind, _ := VideoMaterialSlot(name)
	return kind != ""
}

// VideoMaterialPriceDimension groups wire slots by their platform pricing role.
func VideoMaterialPriceDimension(name string) string {
	switch name {
	case "image", "start_frame", "input_reference", "first_frame_image", "image_url":
		return "first_frame"
	case "end_frame":
		return "last_frame"
	case "images", "reference_images", "image_urls", "reference_image_urls", "style_references", "element_references", "image_reference":
		return "reference_image"
	case "audios", "audio_reference", "audio_url", "audio_urls", "reference_audio_urls", "reference_audios", "audio_references":
		return "reference_audio"
	}
	return ""
}

func (i VideoUploadInput) Valid() bool {
	return i.valid(false)
}

func (i VideoUploadInput) ValidConfiguredVideo() bool {
	return i.valid(true)
}

func (i VideoUploadInput) valid(configured bool) bool {
	var kinds []string
	limit := 1
	switch i.Name {
	case "videos":
		limit, kinds = 10, []string{"video/mp4"}
	case "images", "reference_images":
		limit, kinds = 30, []string{"image/png", "image/jpeg", "image/webp"}
	case "image", "start_frame", "end_frame":
		kinds = []string{"image/png", "image/jpeg", "image/webp"}
	case "audios":
		limit, kinds = 10, []string{"audio/mpeg", "audio/wav"}
	case "audio_reference":
		limit, kinds = 3, []string{"audio/mpeg", "audio/wav"}
	}
	maxBytes := 20 << 20
	if configured {
		kind, _ := VideoMaterialSlot(i.Name)
		switch kind {
		case "image":
			kinds = []string{"image/png", "image/jpeg", "image/webp"}
		case "video":
			kinds = []string{"video/mp4"}
		case "audio":
			kinds = []string{"audio/mpeg", "audio/wav"}
		}
		limit = ConfiguredVideoSlotCount(i.Name)
		maxBytes = 1 << 30 // Model template storage range; actual request budgets apply on upload.
	}
	if len(kinds) == 0 || i.MaxCount < 1 || i.MaxCount > limit || i.MaxBytes < 1 || i.MaxBytes > maxBytes || len(i.MIMETypes) == 0 || len(i.MIMETypes) > len(kinds) {
		return false
	}
	for k, m := range i.MIMETypes {
		if !slices.Contains(kinds, m) || slices.Contains(i.MIMETypes[:k], m) {
			return false
		}
	}
	return true
}

func freezeVideoUploads(frozen map[string]json.RawMessage, inputs []VideoUploadInput, transport string) bool {
	var sources map[string]int
	if raw := frozen["raw_video_sources"]; len(raw) > 0 && json.Unmarshal(raw, &sources) != nil {
		return false
	}
	var baseTransport string
	if raw := frozen["media_input_transport"]; len(raw) > 0 && json.Unmarshal(raw, &baseTransport) != nil {
		return false
	}
	if transport != "" && transport != baseTransport && !(transport == "multipart" && baseTransport == "") {
		return false
	}
	if sources == nil {
		sources = map[string]int{}
	}
	if string(frozen["video_reference_image"]) == "true" {
		if sources["image"] == 0 {
			sources["image"] = 1
		}
		if sources["images"] == 0 {
			sources["images"] = 1
		}
	}
	return writeVideoUploads(frozen, inputs, sources, true)
}

// Keep the exact field names and transport chosen by the operator.
func freezeConfiguredVideoUploads(frozen map[string]json.RawMessage, inputs []VideoUploadInput, transport string) bool {
	switch transport {
	case "", "multipart":
		delete(frozen, "media_input_transport")
	case "url":
		frozen["media_input_transport"] = json.RawMessage(`"url"`)
	default:
		return false
	}
	return writeVideoUploads(frozen, inputs, nil, false)
}

func writeVideoUploads(frozen map[string]json.RawMessage, inputs []VideoUploadInput, sources map[string]int, constrain bool) bool {
	selected := map[string]int{}
	byName := map[string]VideoUploadInput{}
	// The editor uses the generic image slot; for suppliers with only a
	// reference_images slot, normalize it upfront rather than enabling both.
	for _, input := range inputs {
		if input.Name == "images" && sources["images"] == 0 && sources["reference_images"] > 0 {
			input.Name = "reference_images"
		}
		if constrain && (!input.Valid() || input.MaxCount > sources[input.Name]) ||
			!constrain && !input.ValidConfiguredVideo() || selected[input.Name] > 0 {
			return false
		}
		selected[input.Name] = input.MaxCount
		byName[input.Name] = input
	}
	if constrain && !legacyVideoSlotCombination(selected, byName) {
		return false
	}
	frozen["platform_video_uploads"], _ = json.Marshal(byName)
	frozen["raw_video_sources"], _ = json.Marshal(selected)
	delete(frozen, "video_reference_image")
	delete(frozen, "video_image_field")
	return true
}

func legacyVideoSlotCombination(selected map[string]int, inputs map[string]VideoUploadInput) bool {
	if selected["audio_reference"] > 0 && selected["reference_images"] == 0 {
		return false
	}
	requiredImages, requiredAudios := 0, 0
	for _, name := range []string{"image", "images", "reference_images"} {
		if inputs[name].Required {
			requiredImages++
		}
	}
	for _, name := range []string{"audios", "audio_reference"} {
		if inputs[name].Required {
			requiredAudios++
		}
	}
	frames := inputs["start_frame"].Required || inputs["end_frame"].Required
	return requiredImages <= 1 && requiredAudios <= 1 && (!frames || requiredImages == 0 && requiredAudios == 0 && !inputs["videos"].Required)
}
