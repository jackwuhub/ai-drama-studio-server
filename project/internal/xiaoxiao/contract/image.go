package contract

import (
	"bytes"
	"encoding/json"
	"strings"
)

// ValidImageQuality token-checks the supported wire enum. It does not prove that
// a particular model or published configuration accepts the value.
func ValidImageQuality(value string) bool {
	switch value {
	case "standard", "medium", "high", "low", "auto", "hd":
		return true
	default:
		return false
	}
}

// NormalizeSingleImageRequest retains ordinary extensions while enforcing the
// synchronous single-output contract. The caller binds configured quality.
func NormalizeSingleImageRequest(fields map[string]json.RawMessage, generation bool) (map[string]json.RawMessage, bool) {
	var model, prompt, size, format string
	if json.Unmarshal(fields["model"], &model) != nil || !ValidModelID(model) ||
		json.Unmarshal(fields["prompt"], &prompt) != nil || strings.TrimSpace(prompt) == "" || strings.ContainsRune(prompt, 0) {
		return nil, false
	}
	for name := range fields {
		switch name {
		case "model", "prompt", "n", "size", "response_format":
		case "quality":
			var quality string
			if !generation || json.Unmarshal(fields[name], &quality) != nil || !ValidImageQuality(quality) {
				return nil, false
			}
		case "background":
			// Native image background is a string option, never an execution flag.
			if !bytes.HasPrefix(bytes.TrimSpace(fields[name]), []byte(`"`)) || !validMediaForwardField(name, fields[name]) {
				return nil, false
			}
		default:
			if strings.EqualFold(name, "background") || !validMediaForwardField(name, fields[name]) {
				return nil, false
			}
		}
	}
	if n, ok := fields["n"]; ok && string(n) != "1" {
		return nil, false
	}
	if raw, ok := fields["size"]; ok {
		if json.Unmarshal(raw, &size) != nil {
			return nil, false
		}
	} else {
		size = DefaultImageSize
	}
	if w, _ := ImageDimensions(size); w == 0 {
		return nil, false
	}
	if raw, ok := fields["response_format"]; ok && (json.Unmarshal(raw, &format) != nil || format != "url" && format != "b64_json") {
		return nil, false
	}
	normalized := make(map[string]json.RawMessage, len(fields)+2)
	for name, value := range fields {
		normalized[name] = value
	}
	normalized["n"] = json.RawMessage(`1`)
	normalized["size"], _ = json.Marshal(size)
	return normalized, true
}
