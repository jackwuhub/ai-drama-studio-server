package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"ai-drama-studio-server/internal/textstream"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

var ErrProtocolStreaming = errors.New("streaming unavailable for this protocol translation")
var ErrModelStreamingUnavailable = errors.New("streaming unavailable for this model")

func validateXiaoxiaoProductionChat(model string, protocol TextProtocol, wire textProtocolDispatch, statement bool, body map[string]json.RawMessage) error {
	if protocol != TextOpenAI || !wire.nativeChat {
		return ErrAdmission
	}
	if wire.streaming {
		if !statement || !xiao.ChatStreamingModel(model) {
			return ErrModelStreamingUnavailable
		}
		if !xiao.ValidStreamingChatRequest(body) {
			return ErrStoreInput
		}
		return nil
	}
	if !xiao.ValidChatRequest(body) {
		return ErrAdmission
	}
	return nil
}

type TextProtocol string

const (
	TextOpenAI    TextProtocol = "openai"
	TextAnthropic TextProtocol = "anthropic"
	TextResponses TextProtocol = "responses"
	TextGemini    TextProtocol = "gemini"

	wireOpenAIResponses = "openai_responses"
	wireGeminiText      = "gemini_generate_content"
	wireOpenAIChat      = "openai_chat"
	wireAnthropic       = "anthropic_messages"
)

func validTextProtocol(p TextProtocol) bool {
	return p == TextOpenAI || p == TextAnthropic || p == TextResponses || p == TextGemini
}

func validTextWire(w string) bool {
	return w == wireAnthropic || w == wireOpenAIResponses || w == wireGeminiText
}

// Choose an evidenced native wire first. Chat preserves its legacy Messages
// fallback ahead of the Responses and Gemini text-only bridges. The empty
// protocol is the app Chat route and does not use the new bridges.
func (c dispatchContract) textWire(protocol TextProtocol) (string, error) {
	if c.PlatformTextVersion > 0 {
		var wire string
		switch protocol {
		case "", TextOpenAI:
			wire = wireOpenAIChat
		case TextAnthropic:
			wire = wireAnthropic
		case TextResponses:
			wire = wireOpenAIResponses
		case TextGemini:
			wire = wireGeminiText
		}
		if wire == "" || !slices.Contains(c.TextWireProtocols, wire) {
			return "", ErrAdmission
		}
		if wire == wireOpenAIChat {
			return "", nil
		}
		return wire, nil
	}
	if c.TextWireProtocols == nil {
		if (c.TextWireProtocol == wireOpenAIResponses && protocol != TextOpenAI && protocol != TextResponses) ||
			(c.TextWireProtocol == wireGeminiText && protocol != TextOpenAI && protocol != TextGemini) ||
			(protocol == TextResponses && c.TextWireProtocol != wireOpenAIResponses) ||
			(protocol == TextGemini && c.TextWireProtocol != wireGeminiText) {
			return "", ErrAdmission
		}
		return c.TextWireProtocol, nil
	}
	has := func(w string) bool { return slices.Contains(c.TextWireProtocols, w) }
	switch protocol {
	case TextResponses:
		if has(wireOpenAIResponses) {
			return wireOpenAIResponses, nil
		}
	case TextGemini:
		if has(wireGeminiText) {
			return wireGeminiText, nil
		}
	case TextAnthropic:
		if has(wireAnthropic) {
			return wireAnthropic, nil
		}
		if has(wireOpenAIChat) {
			return "", nil
		}
	case "", TextOpenAI:
		if has(wireOpenAIChat) {
			return "", nil
		}
		if has(wireAnthropic) {
			return wireAnthropic, nil
		}
		if protocol == TextOpenAI {
			if has(wireOpenAIResponses) {
				return wireOpenAIResponses, nil
			}
			if has(wireGeminiText) {
				return wireGeminiText, nil
			}
		}
	}
	return "", ErrAdmission
}

type textDispatchStream func(context.Context, []byte, func([]byte) error) (textstream.Result, error)

type textProtocolDispatch struct {
	nativeAnthropic bool
	nativeChat      bool
	nativeResponses bool
	nativeGemini    bool
	streaming       bool
	chatBridge      string
}

func (w textProtocolDispatch) stream(c TextUpstream, fallback textDispatchStream) textDispatchStream {
	if w.chatBridge == wireOpenAIResponses {
		return bridgeChatOutput(c.Responses, w.chatBridge, w.streaming)
	}
	if w.chatBridge == wireGeminiText {
		return bridgeChatOutput(c.Gemini, w.chatBridge, w.streaming)
	}
	if w.nativeGemini {
		return func(ctx context.Context, payload []byte, emit func([]byte) error) (textstream.Result, error) {
			return c.Gemini(ctx, payload, w.streaming, emit)
		}
	}
	if w.nativeResponses {
		return func(ctx context.Context, payload []byte, emit func([]byte) error) (textstream.Result, error) {
			return c.Responses(ctx, payload, w.streaming, emit)
		}
	}
	if !w.nativeAnthropic && !w.nativeChat {
		return fallback
	}
	return func(ctx context.Context, payload []byte, emit func([]byte) error) (textstream.Result, error) {
		return c.Native(ctx, payload, w.nativeAnthropic, w.streaming, emit)
	}
}

// prepareTextProtocol cannot choose the upstream family. That is frozen in the
// published dispatch contract, independently of the route chosen by the caller.
func prepareTextProtocol(protocol TextProtocol, upstream string, body map[string]json.RawMessage) (textProtocolDispatch, map[string]json.RawMessage, error) {
	var w textProtocolDispatch
	if raw := body["stream"]; !bytes.Equal(raw, []byte("false")) && !bytes.Equal(raw, []byte("true")) {
		return w, nil, ErrStoreInput
	}
	w.streaming = bytes.Equal(body["stream"], []byte("true"))
	if protocol == TextOpenAI && (upstream == wireOpenAIResponses || upstream == wireGeminiText) {
		w.chatBridge = upstream
		converted, err := bridgeChatInput(body, upstream, w.streaming)
		return w, converted, err
	}
	if protocol == TextGemini || upstream == wireGeminiText {
		if protocol != TextGemini || upstream != wireGeminiText {
			return w, nil, ErrAdmission
		}
		w.nativeGemini = true
		return w, body, nil
	}
	if protocol == TextResponses || upstream == wireOpenAIResponses {
		if protocol != TextResponses || upstream != wireOpenAIResponses {
			return w, nil, ErrAdmission
		}
		w.nativeResponses = true
		body["store"] = json.RawMessage(`false`)
		return w, body, nil
	}
	if protocol == TextAnthropic && upstream == "anthropic_messages" {
		w.nativeAnthropic = true
		return w, body, nil
	}
	if protocol == TextOpenAI && upstream == "" {
		w.nativeChat = true
		if w.streaming {
			options := make(map[string]json.RawMessage)
			if raw := body["stream_options"]; raw != nil && (json.Unmarshal(raw, &options) != nil || options == nil) {
				return w, nil, ErrStoreInput
			}
			options["include_usage"] = json.RawMessage(`true`)
			body["stream_options"], _ = json.Marshal(options)
		}
		return w, body, nil
	}
	if protocol == TextAnthropic {
		// Chat does not disclose final prompt counters until the terminal
		// usage chunk; native Anthropic streaming requires them at message_start.
		if w.streaming {
			return w, nil, ErrProtocolStreaming
		}
		converted, err := anthropicToChat(body)
		return w, converted, err
	}
	if raw := body["stream_options"]; raw != nil {
		var options map[string]json.RawMessage
		if json.Unmarshal(raw, &options) != nil || len(options) != 0 && (len(options) != 1 || options["include_usage"] == nil) {
			return w, nil, ErrStoreInput
		}
	}
	body["stream"] = json.RawMessage(`true`)
	body["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	if raw := body["n"]; bytes.Equal(raw, []byte("1")) {
		delete(body, "n") // exactly one choice is the only meaningful translation
	}
	for key := range body {
		switch key {
		case "model", "messages", "stream", "stream_options", "max_tokens", "max_completion_tokens", "stop":
		case "n":
			return w, nil, &TextParameterError{"n", "The Chat text adapter supports exactly one choice; omit n or set n to 1."}
		case "temperature", "top_p":
			return w, nil, &TextParameterError{key, "Sampling parameters are not supported by this model through the Chat text adapter. Omit this field."}
		default:
			return w, nil, unsupportedBridgeField(key)
		}
	}
	// The existing strict Claude adapter validates the cross-protocol subset.
	return w, body, nil
}

func anthropicToChat(body map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	for key := range body {
		switch key {
		case "model", "messages", "system", "stream", "max_tokens", "stop_sequences":
		default:
			return nil, ErrStoreInput
		}
	}
	var messages []json.RawMessage
	if json.Unmarshal(body["messages"], &messages) != nil {
		return nil, ErrStoreInput
	}
	if raw := body["system"]; raw != nil {
		system, _ := json.Marshal(map[string]any{"role": "system", "content": raw})
		messages = append([]json.RawMessage{system}, messages...)
	}
	out := map[string]json.RawMessage{
		"model": body["model"], "max_tokens": body["max_tokens"], "stream": json.RawMessage(`true`),
		"stream_options": json.RawMessage(`{"include_usage":true}`),
	}
	if stop := body["stop_sequences"]; stop != nil {
		out["stop"] = stop
	}
	out["messages"], _ = json.Marshal(messages)
	// Reuse the common text-only allowlist, including text-block validation.
	probe, _ := json.Marshal(out)
	if textstream.ValidateMessages(probe) != nil {
		return nil, ErrStoreInput
	}
	return out, nil
}
