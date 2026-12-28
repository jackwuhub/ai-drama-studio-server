package wallet

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var mediaPixelSize = regexp.MustCompile(`^([1-9][0-9]{0,4})x([1-9][0-9]{0,4})$`)
var mediaAspectRatio = regexp.MustCompile(`^(16:9|9:16|1:1|4:3|3:4|21:9|2:3|3:2|4:5|5:4)$`)
var mediaResolution = regexp.MustCompile(`^(360p|480p|540p|720p|768p|1080p|1440p|2160p|1k|2k|4k|auto)$`)

func safeMediaSize(value string) string {
	value = strings.ToLower(value)
	parts := mediaPixelSize.FindStringSubmatch(value)
	if len(parts) != 3 {
		return ""
	}
	for _, part := range parts[1:] {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || n > 65536 {
			return ""
		}
	}
	return value
}

// Prefer the saved request snapshot. Older records may only have validated
// parameters. A legacy video count of 1 can be a billing unit.
func (v *Consumption) setMediaParameters(snapshot, validated []byte) {
	image := v.Type == "image" || v.Type == "image_generation" || v.Type == "image_edit"
	video := v.Type == "video" || v.Type == "video_generation"
	if !image && !video {
		return
	}
	var p MediaParameters
	var size, resolution, ratio string
	var seconds uint64
	if len(snapshot) > 0 && string(snapshot) != "null" {
		var s struct {
			Size       string `json:"requested_image_size"`
			Resolution string `json:"requested_resolution"`
			Ratio      string `json:"requested_aspect_ratio"`
			Seconds    uint64 `json:"requested_seconds"`
		}
		if json.Unmarshal(snapshot, &s) != nil {
			return
		}
		size, resolution, ratio, seconds = s.Size, s.Resolution, s.Ratio, s.Seconds
		// Some contracts store a pixel size and a resolution independently.
		// The request snapshot has a single size slot for each media type.
		if size != "" || resolution != "" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(validated, &fields) == nil {
				var savedSize, savedResolution string
				_ = json.Unmarshal(fields["size"], &savedSize)
				_ = json.Unmarshal(fields["resolution"], &savedResolution)
				if image {
					resolution = savedResolution
				} else if video {
					size = savedSize
				}
			}
		}
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(validated, &fields) != nil {
			return
		}
		readString := func(key string) string {
			var value string
			_ = json.Unmarshal(fields[key], &value)
			return value
		}
		size, resolution, ratio = readString("size"), readString("resolution"), readString("aspect_ratio")
		if video {
			for _, key := range []string{"duration", "seconds", "duration_seconds", "count"} {
				if json.Unmarshal(fields[key], &seconds) == nil && seconds > 0 {
					if key == "count" && seconds == 1 {
						seconds = 0
					}
					break
				}
			}
		}
	}
	size, resolution, ratio = strings.ToLower(size), strings.ToLower(resolution), strings.ToLower(ratio)
	if image {
		if s := safeMediaSize(size); s != "" {
			p.Size = s
		} else if mediaResolution.MatchString(size) {
			p.Resolution = size
		}
		if p.Resolution == "" {
			if s := safeMediaSize(resolution); s != "" && p.Size == "" {
				p.Size = s
			} else if mediaResolution.MatchString(resolution) {
				p.Resolution = resolution
			}
		}
	} else {
		for _, value := range []string{resolution, size} {
			if p.Resolution == "" && mediaResolution.MatchString(value) {
				p.Resolution = value
			}
			if p.Size == "" {
				p.Size = safeMediaSize(value)
			}
		}
		if seconds <= 60 {
			p.Seconds = seconds
		}
	}
	if mediaAspectRatio.MatchString(ratio) {
		p.AspectRatio = ratio
	}
	if p != (MediaParameters{}) {
		v.MediaParameters = &p
	}
}
