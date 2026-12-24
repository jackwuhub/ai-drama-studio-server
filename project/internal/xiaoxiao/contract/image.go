package contract

import (
	"bytes"
	"encoding/json"
	"strconv"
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
	return NormalizeImageRequest(fields, generation, 1)
}

// NormalizeImageRequest permits a reviewed request count for request-priced
// image batches. The response count need not equal the requested count.
func NormalizeImageRequest(fields map[string]json.RawMessage, generation bool, maximum int) (map[string]json.RawMessage, bool) {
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
	count := 1
	if n, ok := fields["n"]; ok {
		var err error
		count, err = strconv.Atoi(string(n))
		if err != nil || count < 1 || count > maximum || strconv.Itoa(count) != string(n) {
			return nil, false
		}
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
	normalized["n"] = json.RawMessage(strconv.Itoa(count))
	normalized["size"], _ = json.Marshal(size)
	return normalized, true
}
