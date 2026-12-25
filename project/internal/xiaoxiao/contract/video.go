package contract

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
)

const LegacyVideoModel = "h3-video"

type VideoDurationBounds struct {
	Minimum uint64 `json:"minimum"`
	Maximum uint64 `json:"maximum"`
}

// VideoContract is a frozen single-output, prompt-only /v1/videos contract.
// The catalog layer proves the exact supplier row; Valid checks only the
// shape and runtime-supported subset, never catalog eligibility.
type VideoContract struct {
	Flexible                bool                           `json:"flexible,omitempty"`
	AudioControl            bool                           `json:"audio_control,omitempty"`
	PromptOnly              bool                           `json:"prompt_only,omitempty"`
	FramesOnly              bool                           `json:"frames_only,omitempty"`
	Model                   string                         `json:"model"`
	BillingUnit             pricing.Unit                   `json:"billing_unit"`
	Resolutions             map[string]VideoDurationBounds `json:"resolutions"`
	AspectRatios            []string                       `json:"aspect_ratios"`
	ResolutionAspectRatios  map[string][]string            `json:"resolution_aspect_ratios,omitempty"`
	DefaultResolution       string                         `json:"default_resolution,omitempty"`
	DefaultSeconds          uint64                         `json:"default_seconds,omitempty"`
	DefaultAspectRatio      string                         `json:"default_aspect_ratio,omitempty"`
	PromptMaxRunes          int                            `json:"prompt_max_runes"`
	ReferenceImages         int                            `json:"reference_images,omitempty"`
	ReferenceVideos         int                            `json:"reference_videos,omitempty"`
	ReferenceAudios         int                            `json:"reference_audios,omitempty"`
	ReferenceVideoMinMillis uint64                         `json:"reference_video_min_millis,omitempty"`
	ReferenceVideoMaxMillis uint64                         `json:"reference_video_max_millis,omitempty"`
	ReferenceAudioMinMillis uint64                         `json:"reference_audio_min_millis,omitempty"`
	ReferenceAudioMaxMillis uint64                         `json:"reference_audio_max_millis,omitempty"`
}

type VideoSettings struct {
	Seconds     uint64 `json:"seconds"`
	Resolution  string `json:"resolution"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
}

func LegacyVideoContract() VideoContract {
	return VideoContract{Model: LegacyVideoModel, BillingUnit: pricing.Second,
		Resolutions:  map[string]VideoDurationBounds{VideoResolution: {MinVideoSeconds, MaxVideoSeconds}},
		AspectRatios: []string{"16:9", "9:16", "21:9", "4:3", "1:1", "3:4"}, DefaultResolution: VideoResolution,
		DefaultAspectRatio: DefaultVideoRatio, PromptMaxRunes: MaxVideoPromptChars}
}

func (c VideoContract) Equal(other VideoContract) bool {
	return c.PromptOnly == other.PromptOnly && c.FramesOnly == other.FramesOnly && c.Model == other.Model && c.BillingUnit == other.BillingUnit && c.DefaultResolution == other.DefaultResolution &&
		c.DefaultSeconds == other.DefaultSeconds && c.DefaultAspectRatio == other.DefaultAspectRatio && c.PromptMaxRunes == other.PromptMaxRunes &&
		maps.Equal(c.Resolutions, other.Resolutions) && slices.Equal(c.AspectRatios, other.AspectRatios) && maps.EqualFunc(c.ResolutionAspectRatios, other.ResolutionAspectRatios, slices.Equal[[]string])
}

func (c VideoContract) Valid() bool {
	if !ValidModelID(c.Model) || (c.BillingUnit != pricing.Request && c.BillingUnit != pricing.Second) ||
		c.PromptMaxRunes < 1 || c.PromptMaxRunes > 25000 || len(c.Resolutions) < 1 || len(c.Resolutions) > 8 ||
		len(c.AspectRatios) < 1 || len(c.AspectRatios) > 8 {
		return false
	}
	if c.PromptOnly && c.FramesOnly {
		return false
	}
	if c.Model == LegacyVideoModel && !c.PromptOnly && !c.FramesOnly {
		return c.Equal(LegacyVideoContract())
	}
	for resolution, bounds := range c.Resolutions {
		if resolutionPixels(resolution) == 0 || bounds.Minimum == 0 || bounds.Maximum < bounds.Minimum || bounds.Maximum > 120 ||
			c.DefaultSeconds != 0 && (c.DefaultSeconds < bounds.Minimum || c.DefaultSeconds > bounds.Maximum) {
			return false
		}
	}
	for i, ratio := range c.AspectRatios {
		if ratio != "auto" && !ValidVideoAspect(ratio) || slices.Contains(c.AspectRatios[:i], ratio) {
			return false
		}
	}
	for resolution, ratios := range c.ResolutionAspectRatios {
		if c.Resolutions[resolution].Minimum == 0 || len(ratios) == 0 || c.DefaultAspectRatio != "" && !slices.Contains(ratios, c.DefaultAspectRatio) {
			return false
		}
		for i, ratio := range ratios {
			if !slices.Contains(c.AspectRatios, ratio) || slices.Contains(ratios[:i], ratio) {
				return false
			}
		}
	}
	return (c.DefaultAspectRatio == "" || slices.Contains(c.AspectRatios, c.DefaultAspectRatio)) &&
		(c.DefaultResolution == "" || c.Resolutions[c.DefaultResolution].Minimum != 0)
}

func (c VideoContract) OptionsValid(seconds uint64, resolution, aspect string) bool {
	bounds, ok := c.Resolutions[resolution]
	return ok && seconds >= bounds.Minimum && seconds <= bounds.Maximum && c.AspectAllowed(resolution, aspect)
}

func (c VideoContract) AspectAllowed(resolution, aspect string) bool {
	if aspect == "" {
		return true
	}
	if ratios, ok := c.ResolutionAspectRatios[resolution]; ok {
		return slices.Contains(ratios, aspect)
	}
	return slices.Contains(c.AspectRatios, aspect)
}

// Settings accepts the duration aliases used at the provider boundary. It
// does not inspect other fields; Normalize checks the native dispatch payload.
func (c VideoContract) Settings(fields map[string]json.RawMessage) (VideoSettings, bool) {
	seconds, duration := fields["seconds"], fields["duration"]
	if seconds == nil {
		seconds = duration
	} else if duration != nil {
		return VideoSettings{}, false
	}
	s := VideoSettings{Seconds: c.DefaultSeconds, Resolution: c.DefaultResolution, AspectRatio: c.DefaultAspectRatio}
	var rawSecs uint64
	if seconds != nil {
		if json.Unmarshal(seconds, &rawSecs) != nil || rawSecs == 0 {
			return s, false
		}
		s.Seconds = rawSecs
	}
	for key, ptr := range map[string]*string{"resolution": &s.Resolution, "aspect_ratio": &s.AspectRatio} {
		if raw := fields[key]; raw != nil {
			*ptr = ""
			if json.Unmarshal(raw, ptr) != nil || *ptr == "" {
				return s, false
			}
		}
	}
	if c.Flexible {
		return s, s.Seconds > 0 && s.Seconds <= 9007199254740991 && s.Resolution != "" && len(s.Resolution) <= 256 && len(s.AspectRatio) <= 256
	}
	if _, restricted := c.ResolutionAspectRatios[s.Resolution]; restricted && s.AspectRatio == "" {
		return s, false
	}
	return s, c.OptionsValid(s.Seconds, s.Resolution, s.AspectRatio)
}

// Normalize returns an independent supplier payload, preserving ordinary
// extensions and canonicalizing the platform's known billing dimensions.
func (c VideoContract) Normalize(fields map[string]json.RawMessage) (map[string]json.RawMessage, VideoSettings, bool) {
	var model, prompt string
	if !c.Valid() || json.Unmarshal(fields["model"], &model) != nil || model != c.Model ||
		json.Unmarshal(fields["prompt"], &prompt) != nil || !utf8.ValidString(prompt) ||
		strings.TrimSpace(prompt) == "" || strings.ContainsRune(prompt, 0) || !c.Flexible && utf8.RuneCountInString(prompt) > c.PromptMaxRunes {
		return nil, VideoSettings{}, false
	}
	for name := range fields {
		switch name {
		case "model", "prompt", "seconds", "duration", "resolution", "aspect_ratio":
		case "audio":
			if !c.AudioControl || string(fields[name]) != "true" && string(fields[name]) != "false" {
				return nil, VideoSettings{}, false
			}
		default:
			if c.Flexible && flexibleVideoMaterial(name, fields[name]) {
				continue
			}
			if c.FramesOnly && (name == "start_frame" || name == "end_frame") {
				var value string
				if json.Unmarshal(fields[name], &value) != nil || strings.TrimSpace(value) == "" {
					return nil, VideoSettings{}, false
				}
				continue
			}
			if c.PromptOnly || c.FramesOnly || strings.EqualFold(name, "background") || !validMediaForwardField(name, fields[name]) {
				return nil, VideoSettings{}, false
			}
		}
	}
	if c.FramesOnly && !c.Flexible && fields["start_frame"] == nil {
		return nil, VideoSettings{}, false
	}
	s, ok := c.Settings(fields)
	if !ok {
		return nil, s, false
	}
	out := maps.Clone(fields)
	delete(out, "duration")
	out["seconds"], _ = json.Marshal(s.Seconds)
	out["resolution"], _ = json.Marshal(s.Resolution)
	if s.AspectRatio != "" {
		out["aspect_ratio"], _ = json.Marshal(s.AspectRatio)
	}
	return out, s, true
}

// Material URLs are staged and checked at admission before reaching this adapter.
func flexibleVideoMaterial(name string, raw json.RawMessage) bool {
	list := false
	switch name {
	case "image", "start_frame", "end_frame", "image_url", "input_reference", "first_frame_image", "image_reference", "video", "input_video", "video_url", "audio_url":
	case "images", "reference_images", "image_urls", "reference_image_urls", "style_references", "element_references", "videos", "video_urls", "reference_video_urls", "reference_videos", "video_references", "audios", "audio_reference", "audio_references", "audio_urls", "reference_audio_urls", "reference_audios":
		list = true
	default:
		return false
	}
	var values []string
	if list {
		if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
			return false
		}
	} else {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		values = []string{value}
	}
	for _, value := range values {
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return false
		}
	}
	return true
}

func resolutionPixels(value string) int {
	if value == "4k" || value == "2k" {
		return 1
	}
	raw, ok := strings.CutSuffix(value, "p")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 144 || n > 4320 || strconv.Itoa(n) != raw {
		return 0
	}
	return n
}

// VideoRequestSeconds validates the single-output, text-only H3 video wire
// contract and returns the accepted duration under either supported spelling.
// Callers still enforce any narrower published options and quote constraints.
func VideoRequestSeconds(fields map[string]json.RawMessage) (json.RawMessage, bool) {
	out, _, ok := LegacyVideoContract().Normalize(fields)
	return out["seconds"], ok
}
