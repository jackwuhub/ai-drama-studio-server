package models

import (
	"encoding/json"
	"slices"
)

type VideoUploadInput struct {
	Name      string   `json:"name"`
	Required  bool     `json:"required"`
	MaxCount  int      `json:"max_count"`
	MaxBytes  int      `json:"max_bytes"`
	MIMETypes []string `json:"mime_types"`
}

// Allow enough room for base64 expansion and ordinary metadata under the
// image request's existing 1 MiB JSON limit.
const MaxImageEditBytes = 764 << 10

// Configured arrays use the template's representable count, not the old
// catalog defaults. Scalar wire fields still represent exactly one file.
const MaxConfiguredVideoSlotCount = 100

func ConfiguredVideoSlotCount(name string) int {
	switch name {
	case "image", "start_frame", "end_frame":
		return 1
	case "images", "reference_images", "videos", "audios", "audio_reference":
		return MaxConfiguredVideoSlotCount
	}
	return 0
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
	maxKinds := len(kinds)
	if configured {
		limit = ConfiguredVideoSlotCount(i.Name)
		maxBytes = 1 << 30 // Model template storage range; actual request budgets apply on upload.
		maxKinds = 10
	}
	if len(kinds) == 0 || i.MaxCount < 1 || i.MaxCount > limit || i.MaxBytes < 1 || i.MaxBytes > maxBytes || len(i.MIMETypes) == 0 || len(i.MIMETypes) > maxKinds {
		return false
	}
	for k, m := range i.MIMETypes {
		if (!configured && !slices.Contains(kinds, m)) || m == "" || slices.Contains(i.MIMETypes[:k], m) {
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

// Catalog data may help spell the supplier field, but never grants or caps
// uploads when the operator has explicitly saved the platform configuration.
func freezeConfiguredVideoUploads(frozen map[string]json.RawMessage, inputs []VideoUploadInput, transport string) bool {
	var hints map[string]int
	if raw := frozen["raw_video_sources"]; len(raw) > 0 && json.Unmarshal(raw, &hints) != nil {
		return false
	}
	switch transport {
	case "", "multipart":
		delete(frozen, "media_input_transport")
	case "url":
		frozen["media_input_transport"] = json.RawMessage(`"url"`)
	default:
		return false
	}
	return writeVideoUploads(frozen, inputs, hints, false)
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
