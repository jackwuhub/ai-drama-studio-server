package jobs

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type detailField struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Options []string `json:"options"`
}

type detailCapability struct {
	ID         string        `json:"id"`
	Parameters []detailField `json:"parameters"`
	Inputs     []detailField `json:"inputs"`
	FieldOrder []string      `json:"field_order"`
}

var detailFieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
var historicalEnumValue = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,32}$`)

func detailCapabilityMatches(capability, id string) bool {
	switch capability {
	case "text":
		return id == "text_chat" || id == "text_responses" || id == "text_claude" || id == "text_gemini"
	case "image_generation", "image_edit":
		return capability == id
	case "video_generation":
		return id == "video_generation" || id == "video_image_to_video" || id == "video_to_video" || id == "video_upscale"
	}
	return false
}

func configuredOutputFields(capability string, specification []byte) map[string]bool {
	var spec struct {
		Capabilities []detailCapability `json:"capabilities"`
	}
	fields := map[string]bool{}
	if json.Unmarshal(specification, &spec) != nil {
		return fields
	}
	for _, cap := range spec.Capabilities {
		if detailCapabilityMatches(capability, cap.ID) {
			for _, field := range cap.Parameters {
				fields[field.Name] = true
			}
		}
	}
	return fields
}

// projectConfiguredParameters uses current field definitions to label stored
// values. It never returns free text, media URLs, or entire request objects.
func projectConfiguredParameters(capability string, specification, parameters []byte, media mediaDetailEvidence) []DetailParameter {
	var spec struct {
		Capabilities []detailCapability `json:"capabilities"`
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(specification, &spec) != nil || json.Unmarshal(parameters, &values) != nil {
		return nil
	}
	var result []DetailParameter
	seenFields := map[string]bool{}
	for _, cap := range spec.Capabilities {
		if !detailCapabilityMatches(capability, cap.ID) {
			continue
		}
		fields := append(append([]detailField{}, cap.Parameters...), cap.Inputs...)
		if len(cap.FieldOrder) > 0 {
			ordered := make([]detailField, 0, len(fields))
			seen := map[string]bool{}
			for _, name := range cap.FieldOrder {
				for _, f := range fields {
					if f.Name == name && !seen[name] {
						ordered = append(ordered, f)
						seen[name] = true
						break
					}
				}
			}
			for _, f := range fields {
				if !seen[f.Name] {
					ordered = append(ordered, f)
					seen[f.Name] = true
				}
			}
			fields = ordered
		}
		inputKinds := map[string]int{}
		for _, f := range cap.Inputs {
			if kind := detailInputKind(f.Name); kind != "" {
				inputKinds[kind]++
			}
		}
		for _, f := range fields {
			if !detailFieldName.MatchString(f.Name) || f.Label == "" || len(f.Label) > 160 ||
				strings.ContainsFunc(f.Label, unicode.IsControl) || f.Name == "prompt" ||
				sensitiveDetailField(f.Name) || seenFields[f.Name] {
				continue
			}
			var value string
			// Only counts are exposed for configured media inputs.
			kind := detailInputKind(f.Name)
			if kind != "" && inputKinds[kind] == 1 {
				switch kind {
				case "image":
					if n := media.requestSettings(capability).ReferenceImageCount; n > 0 {
						value = strconv.FormatUint(n, 10)
					}
				case "video":
					if n := media.requestSettings(capability).ReferenceVideoCount; n > 0 {
						value = strconv.FormatUint(n, 10)
					}
				case "audio":
					if n := media.requestSettings(capability).ReferenceAudioCount; n > 0 {
						value = strconv.FormatUint(n, 10)
					}
				}
			}
			if value == "" {
				raw := values[f.Name]
				settings := media.requestSettings(capability)
				var recorded any
				switch f.Name {
				case "resolution", "size":
					if capability == "video_generation" && settings.RequestedResolution != "" {
						recorded = settings.RequestedResolution
					} else if settings.RequestedImageSize != "" {
						recorded = settings.RequestedImageSize
					}
				case "aspect_ratio":
					if settings.RequestedAspectRatio != "" {
						recorded = settings.RequestedAspectRatio
					}
				case "quality":
					if settings.RequestedQuality != "" {
						recorded = settings.RequestedQuality
					}
				case "output_format":
					if settings.RequestedImageFormat != "" {
						recorded = settings.RequestedImageFormat
					}
				case "fps":
					if settings.RequestedFPS > 0 {
						recorded = settings.RequestedFPS
					}
				}
				if recorded != nil {
					raw, _ = json.Marshal(recorded)
				}
				if capability == "video_generation" && (f.Name == "duration_seconds" || f.Name == "duration" || f.Name == "seconds") {
					if n := media.requestSettings(capability).RequestedSeconds; n > 0 {
						value = strconv.FormatUint(n, 10)
					}
				}
				if capability == "image_generation" || capability == "image_edit" {
					if f.Name == "n" || f.Name == "count" {
						if n := media.requestSettings(capability).RequestedImageCount; n > 0 {
							value = strconv.FormatUint(n, 10)
						}
					}
				}
				if value == "" {
					value = safeConfiguredValue(f, raw)
				}
			}
			if value != "" {
				result = append(result, DetailParameter{Name: f.Name, Label: f.Label, Value: value})
				seenFields[f.Name] = true
			}
		}
	}
	return result
}

func sensitiveDetailField(name string) bool {
	for _, part := range []string{"password", "secret", "credential", "authorization", "api_key", "access_token", "refresh_token", "url"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

func detailInputKind(name string) string {
	switch name {
	case "reference_images", "image_reference", "images", "image", "image_url", "image_urls", "reference_image_urls", "start_frame", "end_frame", "input_reference", "first_frame_image", "style_references", "element_references":
		return "image"
	case "reference_videos", "video_references", "videos", "video", "input_video", "video_url", "video_urls", "reference_video_urls":
		return "video"
	case "reference_audios", "audio_references", "audio_reference", "audios", "audio_url", "audio_urls", "reference_audio_urls":
		return "audio"
	}
	return ""
}

func safeConfiguredValue(f detailField, raw json.RawMessage) string {
	if len(raw) == 0 || len(raw) > 256 {
		return ""
	}
	switch f.Type {
	case "integer", "number":
		if raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
			return ""
		}
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return ""
		}
		v, err := n.Float64()
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) || math.Abs(v) > maxExactInteger {
			return ""
		}
		return n.String()
	case "boolean":
		var v bool
		if string(raw) != "true" && string(raw) != "false" || json.Unmarshal(raw, &v) != nil {
			return ""
		}
		if v {
			return "是"
		}
		return "否"
	case "enum":
		var v string
		if json.Unmarshal(raw, &v) != nil || len(v) > 80 || strings.ContainsAny(v, "/\\\r\n") || strings.ContainsFunc(v, unicode.IsControl) {
			return ""
		}
		for _, option := range f.Options {
			if strings.EqualFold(v, option) {
				return v
			}
		}
		// A historical value can outlive the current option list. Keep simple
		// values when the field still exists, without exposing URLs or free text.
		if historicalEnumValue.MatchString(v) {
			return v
		}
	}
	return ""
}
