package generation

import (
	"encoding/json"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstreammedia"
)

// Read only known settings from the contract-bound request, not the quote:
// a billing alias can be absent, materialized, or semantically different.
// Count reference inputs before transient URLs are created; never copy the
// reference contents, filenames, or locations into the snapshot.
func mediaRequestSettings(capability string, body map[string]json.RawMessage, contract dispatchContract, hasDecodedReference, rawVideo bool, files []upstreammedia.VideoUpload) jobs.MediaRequestSettings {
	str := func(field string) string {
		var s string
		if len(body[field]) <= 32 {
			_ = json.Unmarshal(body[field], &s)
		}
		return s
	}
	count := func(field string) uint64 {
		var n uint64
		_ = json.Unmarshal(body[field], &n)
		return n
	}
	settings := jobs.MediaRequestSettings{RequestedAspectRatio: str("aspect_ratio")}
	if capability == "image_generation" || capability == "image_edit" {
		if hasDecodedReference {
			settings.ReferenceImageCount = 1
		}
		if contract.ImageWireProtocol == "gemini_generate_content" {
			settings.RequestedImageSize, settings.RequestedAspectRatio = upstreammedia.DefaultGeminiImageSize, upstreammedia.DefaultGeminiImageAspectRatio
			if size := str("size"); size != "" {
				settings.RequestedImageSize = size
			}
			if ratio := str("aspect_ratio"); ratio != "" {
				settings.RequestedAspectRatio = ratio
			}
			return settings.Sanitized(capability)
		}
		settings.RequestedImageSize, settings.RequestedQuality = str("size"), str("quality")
		if settings.RequestedImageSize == "" {
			settings.RequestedImageSize = str("resolution")
		}
		settings.RequestedImageFormat, settings.RequestedImageCount = str("output_format"), count("n")
		return settings.Sanitized(capability)
	}
	if capability != "video_generation" {
		return jobs.MediaRequestSettings{}
	}
	settings.RequestedResolution = str("resolution")
	if settings.RequestedResolution == "" {
		settings.RequestedResolution = str("size")
	}
	if contract.VideoUpscale != "" {
		settings.RequestedFPS = count("fps")
	} else if body["duration"] != nil {
		settings.RequestedSeconds = count("duration")
	} else {
		settings.RequestedSeconds = count("seconds")
	}
	if !rawVideo {
		if hasDecodedReference {
			settings.ReferenceImageCount = 1
		}
		return settings.Sanitized(capability)
	}
	add := func(field string, n uint64) {
		kind, _ := models.VideoMaterialSlot(field)
		switch kind {
		case "image":
			settings.ReferenceImageCount += n
		case "video":
			settings.ReferenceVideoCount += n
		case "audio":
			settings.ReferenceAudioCount += n
		}
	}
	for field := range body {
		kind, list := models.VideoMaterialSlot(field)
		if kind == "" {
			continue
		}
		if !list {
			add(field, 1) // these fields were already validated as nonempty single sources
		} else {
			var values []json.RawMessage
			if json.Unmarshal(body[field], &values) == nil {
				add(field, uint64(len(values)))
			}
		}
	}
	for _, file := range files {
		add(file.Field, 1)
	}
	return settings.Sanitized(capability)
}
