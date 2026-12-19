package generation

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

type bridgeChatMessage struct {
	role  string
	parts []string
}

// TextParameterError contains only server-authored field names and messages.
// Never expose arbitrary keys or values from a request in the error response.
type TextParameterError struct{ Param, Message string }

func (e *TextParameterError) Error() string { return e.Message }
func (e *TextParameterError) Unwrap() error { return ErrStoreInput }

func unsupportedBridgeField(key string) error {
	switch key {
	case "tools", "tool_choice", "parallel_tool_calls", "functions", "function_call":
		return &TextParameterError{key, "Tool calling is not supported by this model through the Chat text adapter. Remove the tool settings or use a compatible native endpoint."}
	case "response_format", "logprobs", "top_logprobs", "stop", "seed", "presence_penalty", "frequency_penalty", "reasoning_effort", "modalities", "audio":
		return &TextParameterError{key, "This field is not supported by the Chat text adapter. Remove it or use a compatible native endpoint."}
	default:
		return &TextParameterError{"", "An extra field is not supported by the Chat text adapter. Try model and messages first, then add supported options."}
	}
}

// Bridge input is an allowlist, not an upstream-shaped pass-through. Reject
// anything we cannot preserve before admission commits or an upstream POST.
func bridgeChatInput(body map[string]json.RawMessage, wire string, streaming bool) (map[string]json.RawMessage, error) {
	config := make(map[string]json.RawMessage)
	for key, raw := range body {
		switch key {
		case "model", "messages", "stream":
		case "max_tokens", "max_completion_tokens":
			var limit uint64
			if json.Unmarshal(raw, &limit) != nil || limit == 0 || config["maxOutputTokens"] != nil {
				return nil, &TextParameterError{key, "Specify one positive integer output token limit."}
			}
			config["maxOutputTokens"] = raw
		case "temperature", "top_p":
			var value *float64
			if json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || key == "temperature" && *value > 2 || key == "top_p" && *value > 1 {
				return nil, &TextParameterError{key, "Expected a number in range: temperature 0–2, top_p 0–1."}
			}
			if key == "top_p" {
				key = "topP"
			}
			config[key] = raw
		case "n":
			var n int
			if json.Unmarshal(raw, &n) != nil || n != 1 {
				return nil, &TextParameterError{"n", "The Chat text adapter supports exactly one choice; omit n or set n to 1."}
			}
		case "stream_options":
			options, valid := bridgeObject(raw)
			if !streaming || !valid {
				return nil, &TextParameterError{"stream_options", "stream_options requires stream=true and supports only include_usage."}
			}
			for key, value := range options {
				if key != "include_usage" || (!bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false"))) {
					return nil, &TextParameterError{"stream_options", "stream_options requires stream=true and supports only include_usage."}
				}
			}
		default:
			return nil, unsupportedBridgeField(key)
		}
	}
	var rawMessages []json.RawMessage
	if json.Unmarshal(body["messages"], &rawMessages) != nil || len(rawMessages) == 0 || len(rawMessages) > 256 {
		return nil, &TextParameterError{"messages", "Provide 1 to 256 text messages."}
	}
	messages := make([]bridgeChatMessage, 0, len(rawMessages))
	for _, raw := range rawMessages {
		message, valid := bridgeObject(raw)
		var role string
		if !valid || len(message) != 2 || json.Unmarshal(message["role"], &role) != nil {
			return nil, &TextParameterError{"messages", "Each message must contain only role and text content."}
		}
		switch role {
		case "system", "developer", "user", "assistant":
		default:
			return nil, &TextParameterError{"messages", "Supported roles are system, developer, user, and assistant; tool messages are not supported."}
		}
		parts, valid := bridgeChatParts(message["content"])
		if !valid {
			return nil, &TextParameterError{"messages", "Use nonempty text strings or text blocks; images, audio and tool content are not supported."}
		}
		messages = append(messages, bridgeChatMessage{role: role, parts: parts})
	}
	out := map[string]json.RawMessage{"model": body["model"], "stream": body["stream"]}
	switch wire {
	case wireOpenAIResponses:
		type part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		type message struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		}
		input := make([]message, 0, len(messages))
		for _, msg := range messages {
			entry := message{Role: msg.role}
			if msg.role == "assistant" {
				// The easy-input form supports assistant history as a string;
				// output_text blocks themselves belong to provider output items.
				entry.Content = strings.Join(msg.parts, "")
			} else {
				parts := make([]part, 0, len(msg.parts))
				for _, text := range msg.parts {
					parts = append(parts, part{Type: "input_text", Text: text})
				}
				entry.Content = parts
			}
			input = append(input, entry)
		}
		out["input"], _ = json.Marshal(input)
		out["store"] = json.RawMessage(`false`)
		for from, to := range map[string]string{"maxOutputTokens": "max_output_tokens", "temperature": "temperature", "topP": "top_p"} {
			if value := config[from]; value != nil {
				out[to] = value
			}
		}
	case wireGeminiText:
		type part struct {
			Text string `json:"text"`
		}
		type message struct {
			Role  string `json:"role,omitempty"`
			Parts []part `json:"parts"`
		}
		var contents []message
		var system message
		for _, msg := range messages {
			entry := message{Role: msg.role}
			for _, text := range msg.parts {
				entry.Parts = append(entry.Parts, part{Text: text})
			}
			switch msg.role {
			case "system", "developer":
				// Hoisting a mid-conversation instruction changes its context.
				if len(contents) > 0 {
					return nil, &TextParameterError{"messages", "For this model, system and developer messages must precede the conversation."}
				}
				system.Parts = append(system.Parts, entry.Parts...)
			case "assistant":
				entry.Role = "model"
				contents = append(contents, entry)
			case "user":
				contents = append(contents, entry)
			}
		}
		if len(contents) == 0 {
			return nil, &TextParameterError{"messages", "Provide a conversation message after any instructions."}
		}
		out["contents"], _ = json.Marshal(contents)
		if len(system.Parts) > 0 {
			out["systemInstruction"], _ = json.Marshal(system)
		}
		if len(config) > 0 {
			out["generationConfig"], _ = json.Marshal(config)
		}
	default:
		return nil, ErrAdmission
	}
	return out, nil
}

func bridgeChatParts(raw json.RawMessage) ([]string, bool) {
	var text *string
	if json.Unmarshal(raw, &text) == nil {
		if text == nil || *text == "" {
			return nil, false
		}
		return []string{*text}, true
	}
	var rawParts []json.RawMessage
	if json.Unmarshal(raw, &rawParts) != nil || len(rawParts) == 0 {
		return nil, false
	}
	parts := make([]string, 0, len(rawParts))
	for _, rawPart := range rawParts {
		part, valid := bridgeObject(rawPart)
		var kind, text string
		if !valid || len(part) != 2 || json.Unmarshal(part["type"], &kind) != nil || kind != "text" ||
			json.Unmarshal(part["text"], &text) != nil || text == "" {
			return nil, false
		}
		parts = append(parts, text)
	}
	return parts, true
}

// bridgeObject handles unique keys at each object boundary the bridge reads.
func bridgeObject(raw []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(raw) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		fields[key] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return fields, true
}
