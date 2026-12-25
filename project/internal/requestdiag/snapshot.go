// Package requestdiag projects generation requests into bounded diagnostic
// records. It never records prompt text, credentials, or media content.
package requestdiag

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var atom = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/+-]{0,79}$`)
var field = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)
var numberString = regexp.MustCompile(`^-?[0-9]{1,16}(\.[0-9]{1,12})?$`)

var numericFields = map[string]bool{
	"seconds": true, "duration": true, "count": true, "n": true, "fps": true,
	"seed": true, "temperature": true, "top_p": true, "max_tokens": true,
	"max_output_tokens": true, "max_completion_tokens": true, "guidance_scale": true,
	"strength": true, "output_compression": true,
}

var enums = map[string]bool{
	"model": true, "size": true, "resolution": true, "aspect_ratio": true,
	"quality": true, "output_format": true, "response_format": true,
	"reasoning_effort": true, "service_tier": true, "mode": true,
	"role": true, "type": true, "detail": true, "image_size": true,
	"aspectRatio": true, "imageSize": true, "resolution_mode": true,
	"style": true, "moderation": true, "background": true, "voice": true,
	"language": true, "effort": true, "input_fidelity": true, "reference_mode": true,
}

func safeAtom(s string) bool {
	lower := strings.ToLower(s)
	return atom.MatchString(s) && !strings.Contains(s, "/") &&
		!strings.HasPrefix(lower, "sk-") && !strings.HasPrefix(lower, "sk_") &&
		!strings.HasPrefix(lower, "bearer") && !strings.Contains(s, "://")
}

func sensitiveKey(k string) bool {
	s := strings.ToLower(k)
	switch k {
	case "image_size", "input_fidelity", "imageConfig", "videoConfig", "image_config", "video_config":
		return false
	}
	for _, part := range []string{"key", "token", "secret", "password", "authorization", "credential", "cookie", "url", "prompt", "content", "message", "image", "audio", "video", "file", "input", "skill", "tool", "system", "instruction", "text", "part", "reference"} {
		if strings.Contains(s, part) {
			// Output limits and token budgets are safe numeric settings.
			return !(s == "max_tokens" || s == "max_completion_tokens" || s == "max_output_tokens" || s == "input_tokens" || s == "output_tokens" || s == "thinking_budget" || s == "budget_tokens")
		}
	}
	return false
}

func shape(v any, depth int) any {
	if depth > 8 {
		return "[omitted]"
	}
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return map[string]any{"type": "string", "bytes": len(x)}
	case []any:
		if len(x) == 0 {
			return []any{}
		}
		// Message and content types are useful for protocol diagnosis.
		out := make([]any, 0, min(len(x), 16))
		for _, item := range x[:min(len(x), 16)] {
			out = append(out, shape(item, depth+1))
		}
		if len(x) > 16 {
			return map[string]any{"count": len(x), "first": out}
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for _, k := range []string{"role", "type"} {
			if s, ok := x[k].(string); ok && safeAtom(s) {
				out[k] = s
			}
		}
		out["field_count"] = len(x)
		if content, ok := x["content"]; ok {
			out["content"] = shape(content, depth+1)
		}
		return out
	default:
		return map[string]any{"type": "scalar"}
	}
}

func project(v any, key string, depth int) any {
	if depth > 8 {
		return "[omitted]"
	}
	if key == "audio" || key == "generate_audio" || key == "include_audio" {
		if enabled, ok := v.(bool); ok {
			return enabled
		}
	}
	if sensitiveKey(key) {
		if key == "imageConfig" || key == "videoConfig" {
			// These objects contain generation settings, not image bytes.
			if _, ok := v.(map[string]any); ok {
				return project(v, "generationConfig", depth+1)
			}
		}
		return shape(v, depth+1)
	}
	switch x := v.(type) {
	case json.Number, bool, nil:
		return x
	case string:
		if numericFields[key] && numberString.MatchString(x) {
			return x // Multipart form values retain their wire type.
		}
		if enums[key] && safeAtom(x) {
			return x
		}
		return shape(x, depth+1)
	case map[string]any:
		out := map[string]any{}
		if len(x) > 64 {
			return map[string]any{"field_count": len(x)}
		}
		for k, item := range x {
			if field.MatchString(k) && safeAtom(k) {
				out[k] = project(item, k, depth+1)
			}
		}
		return out
	case []any:
		if len(x) > 16 {
			return map[string]any{"count": len(x)}
		}
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, project(item, key, depth+1))
		}
		return out
	default:
		return "[omitted]"
	}
}

// Snapshot preserves ordinary numeric and boolean settings and safe enum
// values. Free text and media are represented by their structure and size.
func Snapshot(raw []byte) string {
	if len(raw) == 0 {
		return `{"body":"empty"}`
	}
	// Avoid decoding large inline images or long prompts into Go strings.
	// Keep the surrounding JSON so ordinary settings remain available.
	if len(raw) > 1<<20 {
		var ok bool
		raw, ok = compactLongStrings(raw)
		if !ok {
			return `{"body":"diagnostic_size_limit"}`
		}
	}
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&object) != nil || object == nil {
		b, _ := json.Marshal(map[string]any{"body": "invalid_json", "bytes": len(raw)})
		return string(b)
	}
	b, _ := json.Marshal(project(object, "", 0))
	if len(b) > 8192 {
		return `{"body":"diagnostic_size_limit"}`
	}
	return string(b)
}

func compactLongStrings(raw []byte) ([]byte, bool) {
	out := make([]byte, 0, min(len(raw), 1<<20))
	for i := 0; i < len(raw); {
		if raw[i] != '"' {
			out = append(out, raw[i])
			i++
		} else {
			start := i
			i++
			for i < len(raw) {
				if raw[i] == '\\' {
					i += 2
				} else if raw[i] == '"' {
					i++
					break
				} else {
					i++
				}
			}
			if i > len(raw) {
				return nil, false
			}
			if i-start > 4096 {
				out = append(out, `"[omitted]"`...)
			} else {
				out = append(out, raw[start:i]...)
			}
		}
		if len(out) > 2<<20 {
			return nil, false
		}
	}
	return out, true
}

// ErrorSummary retains only protocol identifiers from an upstream error.
// Error messages may echo user content and are deliberately excluded.
func ErrorSummary(raw []byte) string {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return ""
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return ""
	}
	if nested := envelope["error"]; nested != nil {
		var detail map[string]json.RawMessage
		if json.Unmarshal(nested, &detail) != nil {
			return ""
		}
		envelope = detail
	}
	out := map[string]string{}
	for _, key := range []string{"type", "code", "param", "field"} {
		var value string
		if json.Unmarshal(envelope[key], &value) == nil && safeAtom(value) {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}
