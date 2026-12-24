package contract

import (
	"encoding/json"
	"strings"
)

// ValidChatRequest validates platform-owned controls and the message
// envelope without filtering ordinary native upstream parameters.
func ValidChatRequest(body map[string]json.RawMessage) bool {
	return validChatRequest(body, false)
}

func ChatStreamingModel(model string) bool { return model == "gpt-6.2-sol" }

func ValidStreamingChatRequest(body map[string]json.RawMessage) bool {
	return validChatRequest(body, true)
}

func validChatRequest(body map[string]json.RawMessage, stream bool) bool {
	var model string
	var messages []map[string]json.RawMessage
	wantStream := "false"
	if stream {
		wantStream = "true"
	}
	if json.Unmarshal(body["model"], &model) != nil || !ValidModelID(model) || string(body["stream"]) != wantStream || stream && !ChatStreamingModel(model) ||
		json.Unmarshal(body["messages"], &messages) != nil || len(messages) == 0 {
		return false
	}
	hasLimit := false
	for name, raw := range body {
		switch key := strings.ToLower(name); key {
		case "model", "messages", "stream":
			if key != name {
				return false
			}
		case "stream_options":
			var options map[string]json.RawMessage
			if key != name || !stream || json.Unmarshal(raw, &options) != nil || string(options["include_usage"]) != "true" {
				return false
			}
			for option := range options {
				if option != "include_usage" && strings.EqualFold(option, "include_usage") {
					return false
				}
			}
		case "max_tokens", "max_completion_tokens":
			var n uint64
			if key != name || hasLimit || json.Unmarshal(raw, &n) != nil || n == 0 || n > MaxTextOutputTokens {
				return false
			}
			hasLimit = true
		case "temperature":
			var value *float64
			if key != name || json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > 2 {
				return false
			}
		case "n":
			if key != name || string(raw) != "1" {
				return false
			}
		case "store":
			if key != name || string(raw) != "false" {
				return false
			}
		case "service_tier":
			return false // The caller must not select a different upstream billing tier.
		case "audio":
			return false // This Chat transport does not admit audio resources.
		case "tools":
			if key != name || !validChatToolEnvelope(raw) {
				return false
			}
		default:
			if ReservedForwardField(name) {
				return false
			}
		}
	}
	for _, message := range messages {
		var role string
		if json.Unmarshal(message["role"], &role) != nil || (role != "system" && role != "user" && role != "assistant" && role != "developer" && role != "tool" && role != "function") {
			return false
		}
		for name := range message {
			key := strings.ToLower(name)
			if ReservedForwardField(key) || key == "audio" || name != key && (key == "content" || key == "role") {
				return false
			}
		}
		content := message["content"]
		if role == "assistant" && (len(content) == 0 || string(content) == "null") &&
			(len(message["tool_calls"]) > 0 || len(message["function_call"]) > 0) {
			continue
		}
		if !validChatContent(content) {
			return false
		}
	}
	return true
}

func validChatToolEnvelope(raw json.RawMessage) bool {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return false
	}
	for _, tool := range tools {
		for key := range tool {
			if ReservedForwardField(key) {
				return false
			}
		}
		// These tool kinds let the upstream act on provider-hosted resources.
		// Function schemas and future non-hosted tool options remain opaque.
		for key, value := range tool {
			if !strings.EqualFold(key, "type") {
				continue
			}
			var kind string
			_ = json.Unmarshal(value, &kind)
			switch strings.ToLower(kind) {
			case "file_search", "code_interpreter", "mcp":
				return false
			}
		}
	}
	return true
}

func validChatContent(raw json.RawMessage) bool {
	var text *string
	if json.Unmarshal(raw, &text) == nil {
		return text != nil && !strings.ContainsRune(*text, 0)
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return false
	}
	for _, block := range blocks {
		var kind string
		if len(block) != 2 || json.Unmarshal(block["type"], &kind) != nil {
			return false
		}
		switch kind {
		case "text":
			text = nil
			if json.Unmarshal(block["text"], &text) != nil || text == nil || strings.ContainsRune(*text, 0) {
				return false
			}
		case "image_url":
			var image map[string]json.RawMessage
			var uri string
			if json.Unmarshal(block["image_url"], &image) != nil || json.Unmarshal(image["url"], &uri) != nil {
				return false
			}
			for key := range image {
				if key != "url" && key != "detail" {
					return false
				}
			}
			if detail := strings.TrimSpace(string(image["detail"])); detail != "" && detail != "null" && detail[0] != '"' {
				return false
			}
			if detail := strings.TrimSpace(string(image["detail"])); detail != "" && detail != "null" {
				var value string
				if json.Unmarshal([]byte(detail), &value) != nil {
					return false
				}
			}
			mime, encoded, ok := inlineImageDataURI(uri)
			if !ok || !validInlineImage(mime, encoded, 512<<10) {
				return false
			}
		default:
			return false // No unvalidated attachment transport on this route.
		}
	}
	return true
}
