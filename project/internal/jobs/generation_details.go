package jobs

import (
	"strconv"
	"strings"
)

// GenerationDetails is a closed, user-safe projection. Request settings and
// observed output are deliberately separate: a requested value proves nothing
// about the resulting asset. No raw request, result, or billing blobs are exposed.
type GenerationDetails struct {
	InputTokens         *uint64    `json:"input_tokens,omitempty"`
	OutputTokens        *uint64    `json:"output_tokens,omitempty"`
	RequestedSeconds    *uint64    `json:"requested_seconds,omitempty"`
	ActualSeconds       *float64   `json:"actual_seconds,omitempty"`
	RequestedImageSize  string     `json:"requested_image_size,omitempty"`
	RequestedResolution string     `json:"requested_resolution,omitempty"`
	ImageSize           *PixelSize `json:"image_size,omitempty"`
	VideoResolution     *PixelSize `json:"video_resolution,omitempty"`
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
	if w, h, ok := strings.Cut(v, "x"); ok && safePixelSize(w, h) != nil {
		return v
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

// Values are extracted by fixed key and JSON type in SQL; missing or invalid
// values stay absent. In historical text records all-zero billing counters
// can mean the provider never supplied usage, so require positive evidence
// before falling back to those counters. New observations can attest real zeros.
type detailEvidence struct {
	input, output, uncached, historicalOutput, cacheRead, cacheWrite                   string
	requestedSize, requestedResolution, width, height, requestedSeconds, actualSeconds string
}

func (v *detailEvidence) scanTargets() []any {
	return []any{&v.input, &v.output, &v.uncached, &v.historicalOutput, &v.cacheRead, &v.cacheWrite,
		&v.requestedSize, &v.requestedResolution, &v.width, &v.height, &v.requestedSeconds, &v.actualSeconds}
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
		d.RequestedImageSize = requestedDimension(v.requestedSize, false)
		if d.RequestedImageSize == "" {
			d.RequestedImageSize = requestedDimension(v.requestedResolution, false)
		}
		d.ImageSize = safePixelSize(v.width, v.height)
	case "video_generation":
		if n, ok := safeInteger(v.requestedSeconds, maxExactInteger); ok && n > 0 {
			d.RequestedSeconds = &n
		}
		if actual, err := strconv.ParseFloat(v.actualSeconds, 64); err == nil && actual > 0 && actual <= 60 {
			d.ActualSeconds = &actual
		}
		d.RequestedResolution = requestedDimension(v.requestedResolution, true)
		if d.RequestedResolution == "" {
			d.RequestedResolution = requestedDimension(v.requestedSize, true)
		}
		d.VideoResolution = safePixelSize(v.width, v.height)
	}
	if d == (GenerationDetails{}) {
		return nil
	}
	return &d
}
