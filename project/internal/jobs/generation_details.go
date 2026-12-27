package jobs

import (
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/requestlimit"
)

// GenerationDetails is a closed, user-safe projection. Request settings and
// observed output are deliberately separate: a requested value proves nothing
// about the resulting asset. No raw request, result, or billing blobs are exposed.
type GenerationDetails struct {
	InputTokens  *uint64           `json:"input_tokens,omitempty"`
	OutputTokens *uint64           `json:"output_tokens,omitempty"`
	Parameters   []DetailParameter `json:"parameters,omitempty"`
	MediaRequestSettings
	ActualSeconds   *float64   `json:"actual_seconds,omitempty"`
	ImageSize       *PixelSize `json:"image_size,omitempty"`
	VideoResolution *PixelSize `json:"video_resolution,omitempty"`
}

// DetailParameter contains only a configured field and its safe recorded value.
type DetailParameter struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// MediaRequestSettings is the allowlist for both the durable media snapshot
// and task detail responses. Values are checked at write and read boundaries.
// Zero means unknown/absent, not a recorded default or inferred asset count.
type MediaRequestSettings struct {
	RequestedSeconds     uint64 `json:"requested_seconds,omitempty"`
	RequestedImageSize   string `json:"requested_image_size,omitempty"`
	RequestedResolution  string `json:"requested_resolution,omitempty"`
	RequestedAspectRatio string `json:"requested_aspect_ratio,omitempty"`
	RequestedImageCount  uint64 `json:"requested_image_count,omitempty"`
	RequestedQuality     string `json:"requested_quality,omitempty"`
	RequestedImageFormat string `json:"requested_image_format,omitempty"`
	RequestedFPS         uint64 `json:"requested_fps,omitempty"`
	ReferenceImageCount  uint64 `json:"reference_image_count,omitempty"`
	ReferenceVideoCount  uint64 `json:"reference_video_count,omitempty"`
	ReferenceAudioCount  uint64 `json:"reference_audio_count,omitempty"`
}

type PixelSize struct {
	Width  uint32 `json:"width"`
	Height uint32 `json:"height"`
}

// Bound numbers to JSON's exact integer range in browsers and reject arbitrary
// strings, URLs, objects, and legacy placeholders rather than displaying them.
const maxExactInteger = 1<<53 - 1

func safeInteger(v string, upper uint64) (uint64, bool) {
	n, err := strconv.ParseUint(v, 10, 64)
	return n, err == nil && n <= upper
}

const maxDimension = 65536

func safePixelSize(w, h string) *PixelSize {
	width, wok := safeInteger(w, maxDimension)
	height, hok := safeInteger(h, maxDimension)
	if wok && hok && width > 0 && height > 0 {
		return &PixelSize{Width: uint32(width), Height: uint32(height)}
	}
	return nil
}

func requestedDimension(v string, video bool) string {
	v = strings.ToLower(v)
	if w, h, ok := strings.Cut(v, "x"); ok {
		if size := safePixelSize(w, h); size != nil {
			return strconv.FormatUint(uint64(size.Width), 10) + "x" + strconv.FormatUint(uint64(size.Height), 10)
		}
	}
	if video {
		switch v {
		case "360p", "480p", "540p", "720p", "768p", "1080p", "1440p", "2160p", "1k", "2k", "4k":
			return v
		}
	} else {
		switch v {
		case "auto", "1k", "2k", "4k":
			return v
		}
	}
	return ""
}

func requestChoice(v string, choices ...string) string {
	v = strings.ToLower(v)
	for _, choice := range choices {
		if v == choice {
			return choice
		}
	}
	return ""
}

func (v MediaRequestSettings) Sanitized(capability string) MediaRequestSettings {
	var out MediaRequestSettings
	switch capability {
	case "image_generation", "image_edit":
		out.RequestedImageSize = requestedDimension(v.RequestedImageSize, false)
		out.RequestedQuality = requestChoice(v.RequestedQuality, "auto", "low", "medium", "high", "standard", "hd")
		out.RequestedImageFormat = requestChoice(v.RequestedImageFormat, "png", "jpeg", "webp", "gif")
		if v.RequestedImageCount <= 30 {
			out.RequestedImageCount = v.RequestedImageCount
		}
		if capability == "image_edit" && v.ReferenceImageCount <= requestlimit.ImageEditReferences {
			out.ReferenceImageCount = v.ReferenceImageCount
		}
	case "video_generation":
		out.RequestedResolution = requestedDimension(v.RequestedResolution, true)
		if v.RequestedSeconds <= 60 {
			out.RequestedSeconds = v.RequestedSeconds
		}
		switch v.RequestedFPS {
		case 30, 60, 120, 240:
			out.RequestedFPS = v.RequestedFPS
		}
		if v.ReferenceImageCount <= 30 {
			out.ReferenceImageCount = v.ReferenceImageCount
		}
		if v.ReferenceVideoCount <= 10 {
			out.ReferenceVideoCount = v.ReferenceVideoCount
		}
		if v.ReferenceAudioCount <= 10 {
			out.ReferenceAudioCount = v.ReferenceAudioCount
		}
	default:
		return out
	}
	out.RequestedAspectRatio = requestChoice(v.RequestedAspectRatio,
		"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "2:3", "3:2", "4:5", "5:4")
	return out
}

// Values are extracted by fixed key and JSON type in SQL; missing or invalid
// values stay absent. In historical text records all-zero billing counters
// can mean the provider never supplied usage, so require positive evidence
// before falling back to those counters. New observations can attest real zeros.
type detailEvidence struct {
	input, output, uncached, historicalOutput, cacheRead, cacheWrite string
	mediaDetailEvidence
}

func (v *detailEvidence) scanTargets() []any {
	return append([]any{&v.input, &v.output, &v.uncached, &v.historicalOutput, &v.cacheRead, &v.cacheWrite}, v.mediaDetailEvidence.scanTargets()...)
}

type mediaDetailEvidence struct {
	requestedSize, requestedResolution, requestedAspectRatio, requestedSeconds string
	requestedImageCount, requestedQuality, requestedImageFormat, requestedFPS  string
	referenceImageCount, referenceVideoCount, referenceAudioCount              string
	width, height, actualSeconds                                               string
	currentSpecification, storedParameters                                     []byte
}

func (v *mediaDetailEvidence) scanTargets() []any {
	return []any{&v.requestedSize, &v.requestedResolution, &v.requestedAspectRatio, &v.requestedSeconds,
		&v.requestedImageCount, &v.requestedQuality, &v.requestedImageFormat, &v.requestedFPS,
		&v.referenceImageCount, &v.referenceVideoCount, &v.referenceAudioCount, &v.width, &v.height, &v.actualSeconds,
		&v.currentSpecification, &v.storedParameters}
}

func configuredGenerationDetails(capability string, evidence detailEvidence) *GenerationDetails {
	d := generationDetails(capability, evidence)
	parameters := projectConfiguredParameters(capability, evidence.currentSpecification, evidence.storedParameters, evidence.mediaDetailEvidence)
	if d == nil {
		if len(parameters) == 0 {
			return nil
		}
		d = &GenerationDetails{}
	}
	// Request settings are projected through the current model fields.
	// Observed output and token usage remain independent facts.
	fields := configuredOutputFields(capability, evidence.currentSpecification)
	settings := d.MediaRequestSettings
	d.MediaRequestSettings = MediaRequestSettings{}
	if fields["size"] || fields["resolution"] {
		d.RequestedImageSize, d.RequestedResolution = settings.RequestedImageSize, settings.RequestedResolution
	}
	if fields["duration_seconds"] || fields["duration"] || fields["seconds"] {
		d.RequestedSeconds = settings.RequestedSeconds
	}
	if fields["aspect_ratio"] {
		d.RequestedAspectRatio = settings.RequestedAspectRatio
	}
	if fields["n"] || fields["count"] {
		d.RequestedImageCount = settings.RequestedImageCount
	}
	if fields["quality"] {
		d.RequestedQuality = settings.RequestedQuality
	}
	if fields["output_format"] {
		d.RequestedImageFormat = settings.RequestedImageFormat
	}
	if fields["fps"] {
		d.RequestedFPS = settings.RequestedFPS
	}
	if len(parameters) > 0 {
		for _, p := range parameters {
			switch detailInputKind(p.Name) {
			case "image":
				d.ReferenceImageCount = settings.ReferenceImageCount
			case "video":
				d.ReferenceVideoCount = settings.ReferenceVideoCount
			case "audio":
				d.ReferenceAudioCount = settings.ReferenceAudioCount
			}
		}
	}
	d.Parameters = parameters
	if !fields["size"] && !fields["resolution"] {
		d.ImageSize, d.VideoResolution = nil, nil
	}
	if !fields["duration_seconds"] && !fields["duration"] && !fields["seconds"] {
		d.ActualSeconds = nil
	}
	if d.InputTokens == nil && d.OutputTokens == nil && len(d.Parameters) == 0 &&
		d.ActualSeconds == nil && d.ImageSize == nil && d.VideoResolution == nil {
		return nil
	}
	return d
}

func (v mediaDetailEvidence) requestSettings(capability string) MediaRequestSettings {
	parse := func(s string) uint64 {
		n, ok := safeInteger(s, 240)
		if !ok {
			return 0
		}
		return n
	}
	return MediaRequestSettings{
		RequestedImageSize: v.requestedSize, RequestedResolution: v.requestedResolution,
		RequestedAspectRatio: v.requestedAspectRatio, RequestedSeconds: parse(v.requestedSeconds),
		RequestedImageCount: parse(v.requestedImageCount), RequestedQuality: v.requestedQuality,
		RequestedImageFormat: v.requestedImageFormat, RequestedFPS: parse(v.requestedFPS),
		ReferenceImageCount: parse(v.referenceImageCount), ReferenceVideoCount: parse(v.referenceVideoCount),
		ReferenceAudioCount: parse(v.referenceAudioCount),
	}.Sanitized(capability)
}

func generationDetails(capability string, v detailEvidence) *GenerationDetails {
	var d GenerationDetails
	switch capability {
	case "text":
		input, iok := safeInteger(v.input, maxExactInteger)
		output, ook := safeInteger(v.output, maxExactInteger)
		if !iok || !ook || input+output > maxExactInteger {
			uncached, uok := safeInteger(v.uncached, maxExactInteger)
			output, ook = safeInteger(v.historicalOutput, maxExactInteger)
			read, rok := safeInteger(v.cacheRead, maxExactInteger)
			write, wok := safeInteger(v.cacheWrite, maxExactInteger)
			input = uncached + read + write
			if !(uok && ook && rok && wok) || input+output == 0 || input+output > maxExactInteger {
				return nil
			}
		}
		d.InputTokens, d.OutputTokens = &input, &output
	case "image_generation", "image_edit":
		d.MediaRequestSettings = v.requestSettings(capability)
		d.ImageSize = safePixelSize(v.width, v.height)
	case "video_generation":
		d.MediaRequestSettings = v.requestSettings(capability)
		if actual, err := strconv.ParseFloat(v.actualSeconds, 64); err == nil && actual > 0 && actual <= 60 {
			d.ActualSeconds = &actual
		}
		d.VideoResolution = safePixelSize(v.width, v.height)
	}
	if d.InputTokens == nil && d.OutputTokens == nil && len(d.Parameters) == 0 &&
		d.MediaRequestSettings == (MediaRequestSettings{}) && d.ActualSeconds == nil && d.ImageSize == nil && d.VideoResolution == nil {
		return nil
	}
	return &d
}
