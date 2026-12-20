package generation

import (
	"bytes"
	"encoding/json"
	"strings"
)

func validateResponsesInput(body map[string]json.RawMessage) error {
	for field, value := range body {
		switch semanticParameterName(field) {
		case "previousresponseid", "conversation", "prompt", "toolresources", "vectorstoreids", "fileids", "fileid":
			return ErrStoreInput
		case "background", "store":
			if field != "background" && field != "store" || !bytes.Equal(value, []byte("false")) {
				return ErrStoreInput
			}
		case "model", "stream", "tools", "input", "maxoutputtokens":
			if field != "model" && field != "stream" && field != "tools" && field != "input" && field != "max_output_tokens" {
				return ErrStoreInput
			}
		default:
			switch field {
			case "instructions", "reasoning", "tool_choice", "parallel_tool_calls", "text", "temperature", "top_p", "truncation", "include", "stream_options", "metadata", "service_tier", "safety_identifier", "prompt_cache_key", "prompt_cache_retention", "top_logprobs":
			default:
				if !validRawMediaExtension(field, value) {
					return ErrStoreInput
				}
			}
		}
	}
	if raw := body["store"]; raw != nil && !bytes.Equal(raw, []byte("false")) {
		return ErrStoreInput
	}
	if raw := body["stream"]; !bytes.Equal(raw, []byte("true")) && !bytes.Equal(raw, []byte("false")) {
		return ErrStoreInput
	}
	if raw := body["max_output_tokens"]; raw != nil {
		var value uint64
		if json.Unmarshal(raw, &value) != nil || value == 0 {
			return ErrStoreInput
		}
	}
	if raw := body["tools"]; raw != nil {
		var tools []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &tools) != nil || tools == nil {
			return ErrStoreInput
		}
		for _, tool := range tools {
			if tool.Type != "function" { // no upstream account storage/resources/hosted tools
				return ErrStoreInput
			}
		}
	}
	var text string
	if json.Unmarshal(body["input"], &text) == nil && text != "" {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(body["input"], &items) != nil || len(items) == 0 || len(items) > 256 {
		return ErrStoreInput
	}
	for _, raw := range items {
		var item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return ErrStoreInput
		}
		switch item.Type {
		case "", "message":
			if item.Role == "" || !statelessResponseContent(item.Content) {
				return ErrStoreInput
			}
		case "function_call", "function_call_output", "reasoning":
		default:
			return ErrStoreInput
		}
	}
	return nil
}

func semanticParameterName(key string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(key))
}

func statelessResponseContent(raw json.RawMessage) bool {
	var text *string
	if json.Unmarshal(raw, &text) == nil && text != nil {
		return true
	}
	var parts []struct {
		Type string          `json:"type"`
		File json.RawMessage `json:"file_id"`
	}
	if json.Unmarshal(raw, &parts) != nil || parts == nil {
		return false
	}
	for _, part := range parts {
		if part.File != nil && !bytes.Equal(part.File, []byte("null")) {
			return false
		}
		switch part.Type {
		case "input_text", "input_image", "input_file", "output_text", "refusal":
		default:
			return false
		}
	}
	return true
}

func applyResponsesLimit(body map[string]json.RawMessage, limit uint64) error {
	if limit == 0 {
		return ErrAdmission
	}
	if raw := body["max_output_tokens"]; raw != nil {
		var got uint64
		if json.Unmarshal(raw, &got) != nil || got == 0 || got > limit {
			return ErrStoreInput
		}
	} else {
		body["max_output_tokens"], _ = json.Marshal(limit)
	}
	return nil
}
