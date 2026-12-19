package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/textstream"
)

var ErrTextProtocolOutput = errors.New("upstream result cannot be projected into the requested text protocol")

type nativeTextDispatch func(context.Context, []byte, bool, func([]byte) error) (textstream.Result, error)

// Only the validated native transport may establish completion. A projection
// or delivery error must not stop it from reading the paid upstream response,
// and no Chat success terminal is emitted for truncated/malformed streams.
func bridgeChatOutput(native nativeTextDispatch, wire string, streaming bool) textDispatchStream {
	return func(ctx context.Context, payload []byte, emit func([]byte) error) (textstream.Result, error) {
		state := chatProjection{streaming: streaming, emit: emit}
		var projectionErr error
		result, err := native(ctx, payload, streaming, func(frame []byte) error {
			if projectionErr != nil {
				return nil
			}
			raw := frame
			if streaming {
				raw = bridgeEventData(frame)
				if raw == nil {
					return nil
				}
			}
			fields, valid := bridgeObject(raw)
			if !valid {
				projectionErr = ErrTextProtocolOutput
			} else if wire == wireOpenAIResponses {
				projectionErr = state.responses(fields)
			} else {
				projectionErr = state.gemini(fields)
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		if !result.Complete {
			return result, textstream.ErrResponse
		}
		if projectionErr != nil {
			return result, projectionErr
		}
		return result, state.complete(result.Usage)
	}
}

type chatProjection struct {
	streaming bool
	emit      func([]byte) error
	started   bool
	text      strings.Builder
	finish    string
	// Responses text deltas must arrive in output/content order, not interleave.
	seenDelta       bool
	lastOutputIndex int
	lastPartIndex   int
}

type bridgeChatChoice struct {
	Index   int             `json:"index"`
	Delta   *bridgeChatText `json:"delta,omitempty"`
	Message *bridgeChatText `json:"message,omitempty"`
	Finish  *string         `json:"finish_reason"`
}

type bridgeChatText struct {
	Role    string  `json:"role,omitempty"`
	Content *string `json:"content,omitempty"`
}

func (s *chatProjection) write(choices []bridgeChatChoice, usage json.RawMessage) error {
	object := "chat.completion"
	if s.streaming {
		object = "chat.completion.chunk"
		if usage == nil {
			// The HTTP adapter drops this field when include_usage is false.
			usage = json.RawMessage(`null`)
		}
	}
	raw, err := json.Marshal(struct {
		Object  string             `json:"object"`
		Choices []bridgeChatChoice `json:"choices"`
		Usage   json.RawMessage    `json:"usage,omitempty"`
	}{object, choices, usage})
	if err != nil {
		return ErrTextProtocolOutput
	}
	if s.streaming {
		raw = append(append([]byte("data: "), raw...), '\n', '\n')
	}
	if s.emit(raw) != nil {
		return ErrTextProtocolOutput
	}
	return nil
}

func (s *chatProjection) begin() error {
	if s.started {
		return nil
	}
	s.started = true
	return s.write([]bridgeChatChoice{{Delta: &bridgeChatText{Role: "assistant"}}}, nil)
}

func (s *chatProjection) appendText(text string) error {
	if text == "" {
		return nil
	}
	if len(text) > (8<<20)-s.text.Len() || s.finish != "" {
		return ErrTextProtocolOutput
	}
	s.text.WriteString(text)
	if !s.streaming {
		return nil
	}
	if err := s.begin(); err != nil {
		return err
	}
	return s.write([]bridgeChatChoice{{Delta: &bridgeChatText{Content: &text}}}, nil)
}

func (s *chatProjection) complete(usage *textstream.Usage) error {
	if s.finish == "" {
		return ErrTextProtocolOutput
	}
	var counters json.RawMessage
	if usage != nil {
		// Build usage from normalized counters, not a supplier-controlled object.
		if usage.PromptTokens < 0 || usage.CompletionTokens < 0 || usage.TotalTokens < usage.CompletionTokens ||
			usage.TotalTokens-usage.CompletionTokens != usage.PromptTokens {
			return ErrTextProtocolOutput
		}
		var detail struct {
			Prompt struct {
				Cached *int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		}
		if len(usage.Raw) > 0 && json.Unmarshal(usage.Raw, &detail) != nil {
			return ErrTextProtocolOutput
		}
		var prompt map[string]int64
		if cached := detail.Prompt.Cached; cached != nil {
			if *cached < 0 || *cached > usage.PromptTokens {
				return ErrTextProtocolOutput
			}
			prompt = map[string]int64{"cached_tokens": *cached}
		}
		counters, _ = json.Marshal(struct {
			*textstream.Usage
			Details map[string]int64 `json:"prompt_tokens_details,omitempty"`
		}{usage, prompt})
	}
	if !s.streaming {
		text := s.text.String()
		return s.write([]bridgeChatChoice{{Message: &bridgeChatText{Role: "assistant", Content: &text}, Finish: &s.finish}}, counters)
	}
	// Responses may provide text only in its terminal event. No live deltas
	// were emitted in that case, so send the verified snapshot once.
	terminalText := !s.started && s.text.Len() > 0
	if err := s.begin(); err != nil {
		return err
	}
	if terminalText {
		text := s.text.String()
		if err := s.write([]bridgeChatChoice{{Delta: &bridgeChatText{Content: &text}}}, nil); err != nil {
			return err
		}
	}
	if err := s.write([]bridgeChatChoice{{Delta: &bridgeChatText{}, Finish: &s.finish}}, nil); err != nil {
		return err
	}
	if counters != nil {
		if err := s.write([]bridgeChatChoice{}, counters); err != nil {
			return err
		}
	}
	if s.emit([]byte("data: [DONE]\n\n")) != nil {
		return ErrTextProtocolOutput
	}
	return nil
}

func (s *chatProjection) responses(fields map[string]json.RawMessage) error {
	if s.finish != "" {
		return ErrTextProtocolOutput
	}
	if !s.streaming {
		return s.responsesTerminal(fields)
	}
	var kind string
	if json.Unmarshal(fields["type"], &kind) != nil {
		return ErrTextProtocolOutput
	}
	switch kind {
	case "response.output_text.delta":
		var delta *string
		var outputIndex, partIndex *int
		if json.Unmarshal(fields["delta"], &delta) != nil || delta == nil ||
			json.Unmarshal(fields["output_index"], &outputIndex) != nil || outputIndex == nil || *outputIndex < 0 ||
			json.Unmarshal(fields["content_index"], &partIndex) != nil || partIndex == nil || *partIndex < 0 ||
			(s.seenDelta && (*outputIndex < s.lastOutputIndex || (*outputIndex == s.lastOutputIndex && *partIndex < s.lastPartIndex))) {
			return ErrTextProtocolOutput
		}
		s.seenDelta, s.lastOutputIndex, s.lastPartIndex = true, *outputIndex, *partIndex
		return s.appendText(*delta)
	case "response.completed", "response.incomplete", "response.done":
		fields, valid := bridgeObject(fields["response"])
		if !valid {
			return ErrTextProtocolOutput
		}
		return s.responsesTerminal(fields)
	case "response.output_item.added", "response.output_item.done":
		item, valid := bridgeObject(fields["item"])
		if !valid || (!bridgeStringIs(item["type"], "message") && !bridgeStringIs(item["type"], "reasoning")) ||
			(bridgeStringIs(item["type"], "message") && !bridgeStringIs(item["role"], "assistant")) {
			return ErrTextProtocolOutput
		}
	case "response.content_part.added", "response.content_part.done":
		part, valid := bridgeObject(fields["part"])
		if !valid || (!bridgeStringIs(part["type"], "output_text") && !bridgeStringIs(part["type"], "refusal")) {
			return ErrTextProtocolOutput
		}
	case "response.created", "response.in_progress", "response.output_text.done", "response.output_text.annotation.added",
		"response.refusal.delta", "response.refusal.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done":
		// Do not project private provider metadata, reasoning, or refusal text.
	default:
		return ErrTextProtocolOutput
	}
	return nil
}

func (s *chatProjection) responsesTerminal(fields map[string]json.RawMessage) error {
	var status string
	if json.Unmarshal(fields["status"], &status) != nil {
		return ErrTextProtocolOutput
	}
	finish := "stop"
	switch status {
	case "completed":
	case "incomplete":
		details, valid := bridgeObject(fields["incomplete_details"])
		if !valid {
			return ErrTextProtocolOutput
		}
		switch {
		case bridgeStringIs(details["reason"], "max_output_tokens"):
			finish = "length"
		case bridgeStringIs(details["reason"], "content_filter"):
			finish = "content_filter"
		default:
			return ErrTextProtocolOutput
		}
	default:
		return ErrTextProtocolOutput
	}
	var items []json.RawMessage
	if json.Unmarshal(fields["output"], &items) != nil || items == nil {
		return ErrTextProtocolOutput
	}
	// If there were live deltas, compare against the final snapshot. Otherwise
	// store the snapshot itself and emit it only after verified termination.
	var snapshot strings.Builder
	text := &snapshot
	if !s.seenDelta {
		text = &s.text
	}
	for _, raw := range items {
		item, valid := bridgeObject(raw)
		if !valid {
			return ErrTextProtocolOutput
		}
		if bridgeStringIs(item["type"], "reasoning") {
			continue
		}
		var parts []json.RawMessage
		if !bridgeStringIs(item["type"], "message") || !bridgeStringIs(item["role"], "assistant") ||
			json.Unmarshal(item["content"], &parts) != nil || parts == nil {
			return ErrTextProtocolOutput
		}
		for _, rawPart := range parts {
			part, valid := bridgeObject(rawPart)
			if !valid {
				return ErrTextProtocolOutput
			}
			switch {
			case bridgeStringIs(part["type"], "output_text"):
				var content *string
				if json.Unmarshal(part["text"], &content) != nil || content == nil || len(*content) > (8<<20)-text.Len() {
					return ErrTextProtocolOutput
				}
				text.WriteString(*content)
			case bridgeStringIs(part["type"], "refusal"):
				finish = "content_filter"
			default:
				return ErrTextProtocolOutput
			}
		}
	}
	if s.seenDelta && snapshot.String() != s.text.String() {
		return ErrTextProtocolOutput
	}
	s.finish = finish
	return nil
}

func (s *chatProjection) gemini(fields map[string]json.RawMessage) error {
	var candidates []json.RawMessage
	if raw := fields["candidates"]; raw != nil && (json.Unmarshal(raw, &candidates) != nil || candidates == nil) {
		return ErrTextProtocolOutput
	}
	if feedback, ok := fields["promptFeedback"]; ok {
		feedback, valid := bridgeObject(feedback)
		var reason string
		if !valid || (feedback["blockReason"] != nil && json.Unmarshal(feedback["blockReason"], &reason) != nil) {
			return ErrTextProtocolOutput
		}
		if reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
			if s.finish != "" || s.text.Len() > 0 || len(candidates) > 0 {
				return ErrTextProtocolOutput
			}
			s.finish = "content_filter"
		}
	}
	if len(candidates) == 0 {
		return nil // usage-only frame or a blocked prompt
	}
	if len(candidates) != 1 || s.finish != "" {
		return ErrTextProtocolOutput
	}
	candidate, valid := bridgeObject(candidates[0])
	if !valid {
		return ErrTextProtocolOutput
	}
	if raw := candidate["index"]; raw != nil && !bytes.Equal(raw, []byte("0")) {
		return ErrTextProtocolOutput
	}
	var finish string
	var reason string
	if raw := candidate["finishReason"]; raw != nil && json.Unmarshal(raw, &reason) != nil {
		return ErrTextProtocolOutput
	}
	switch reason {
	case "", "FINISH_REASON_UNSPECIFIED":
	case "STOP":
		finish = "stop"
	case "MAX_TOKENS":
		finish = "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "MODEL_ARMOR":
		finish = "content_filter"
	default:
		return ErrTextProtocolOutput
	}
	var text strings.Builder
	if raw := candidate["content"]; raw != nil {
		content, valid := bridgeObject(raw)
		var parts []json.RawMessage
		if !valid || (content["role"] != nil && !bridgeStringIs(content["role"], "model")) ||
			(content["parts"] != nil && (json.Unmarshal(content["parts"], &parts) != nil || parts == nil)) {
			return ErrTextProtocolOutput
		}
		for _, rawPart := range parts {
			part, valid := bridgeObject(rawPart)
			if !valid {
				return ErrTextProtocolOutput
			}
			for key := range part {
				if key != "text" && key != "thought" && key != "thoughtSignature" {
					return ErrTextProtocolOutput
				}
			}
			thought := bytes.Equal(part["thought"], []byte("true"))
			if part["thought"] != nil && !thought && !bytes.Equal(part["thought"], []byte("false")) {
				return ErrTextProtocolOutput
			}
			var value *string
			if part["text"] != nil && (json.Unmarshal(part["text"], &value) != nil || value == nil) {
				return ErrTextProtocolOutput
			}
			if value != nil && !thought {
				text.WriteString(*value)
			}
		}
	}
	if err := s.appendText(text.String()); err != nil {
		return err
	}
	s.finish = finish
	return nil
}

func bridgeStringIs(raw json.RawMessage, expected string) bool {
	var actual string
	return json.Unmarshal(raw, &actual) == nil && actual == expected
}

func bridgeEventData(frame []byte) []byte {
	var data []byte
	var seen bool
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		if value, ok := bytes.CutPrefix(bytes.TrimSuffix(line, []byte{'\r'}), []byte("data:")); ok {
			if seen {
				data = append(data, '\n')
			}
			seen = true
			data = append(data, bytes.TrimPrefix(value, []byte{' '})...)
		}
	}
	if seen && data == nil {
		return []byte{}
	}
	return data
}
