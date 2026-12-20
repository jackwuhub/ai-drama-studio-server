package models

import (
	"encoding/json"
	"slices"
)

func ValidUpscaleFPS(n int) bool { return n == 30 || n == 60 || n == 120 || n == 240 }

func ValidUpscaleFPSChoices(choices []int) bool {
	if len(choices) == 0 || len(choices) > 4 {
		return false
	}
	for i, n := range choices {
		if !ValidUpscaleFPS(n) || slices.Contains(choices[:i], n) {
			return false
		}
	}
	return true
}

func freezeUpscaleFPS(frozen map[string]json.RawMessage, public map[string]any, raw []byte) bool {
	var t struct {
		Capabilities []struct {
			Parameters []struct {
				Name, Type                      string
				Default, Minimum, Maximum, Step json.RawMessage
				Options                         []string
				Allowed                         []int `json:"allowed_values"`
			}
			Inputs    []VideoUploadInput
			Transport string `json:"media_input_transport"`
		}
	}
	if json.Unmarshal(raw, &t) != nil || len(t.Capabilities) != 1 {
		return false
	}
	c := t.Capabilities[0]
	// Preserve the established mandatory MP4/MOV source and URL transport.
	// The source slot is not editable by this FPS-specific projection.
	if c.Transport != "" && c.Transport != "url" || len(c.Inputs) != 1 {
		return false
	}
	source := c.Inputs[0]
	if source.Name != "videos" || source.MaxCount != 1 || !source.Required || source.MaxBytes != 80_000_000 ||
		len(source.MIMETypes) != 2 || !slices.Contains(source.MIMETypes, "video/mp4") || !slices.Contains(source.MIMETypes, "video/quicktime") {
		return false
	}
	var resolution string
	if json.Unmarshal(frozen["video_upscale"], &resolution) != nil {
		return false
	}
	var choices []int
	var seenResolution bool
	for _, f := range c.Parameters {
		if len(f.Minimum)+len(f.Maximum)+len(f.Step) > 0 {
			return false
		}
		switch f.Name {
		case "resolution":
			if seenResolution || f.Type != "enum" || len(f.Options) != 1 || f.Options[0] != resolution || len(f.Allowed) != 0 {
				return false
			}
			if len(f.Default) > 0 {
				var value string
				if json.Unmarshal(f.Default, &value) != nil || value != resolution {
					return false
				}
			}
			seenResolution = true
		case "fps":
			if choices != nil || f.Type != "integer" || len(f.Options) != 0 || !ValidUpscaleFPSChoices(f.Allowed) {
				return false
			}
			if len(f.Default) > 0 {
				var value int
				if json.Unmarshal(f.Default, &value) != nil || value != 30 || !slices.Contains(f.Allowed, value) {
					return false
				}
			}
			choices = f.Allowed
		default:
			return false
		}
	}
	if choices == nil {
		return false
	}
	frozen["platform_upscale_fps"], _ = json.Marshal(choices)
	setting := map[string]any{"values": choices}
	if slices.Contains(choices, 30) {
		setting["default"] = 30
	} else {
		setting["required"] = true
	}
	public["fps"] = setting
	return true
}
