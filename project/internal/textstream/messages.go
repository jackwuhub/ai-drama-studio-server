package textstream

import (
	"ai-drama-studio-server/internal/upstream"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	messagesPath     = "/v1/messages"
	anthropicVersion = "2023-06-01"
)

// ValidateMessages checks the server-assembled request without dispatching it.
func ValidateMessages(body []byte) error {
	_, _, err := assembleMessages(body)
	return err
}

type messagesText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type messagesTurn struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func assembleMessages(body []byte) ([]byte, string, error) {
	if len(body) == 0 || len(body) > maxRequestBytes || !utf8.Valid(body) {
		return nil, "", ErrRequest
	}
	fields, ok := requestObject(body, "model", "messages", "stream", "stream_options", "max_tokens", "max_completion_tokens", "stop")
	if !ok {
		return nil, "", ErrRequest
	}
	var req struct {
		Model         string         `json:"model"`
		Stream        bool           `json:"stream"`
		MaxTokens     int64          `json:"max_tokens"`
		System        any            `json:"system,omitempty"`
		Messages      []messagesTurn `json:"messages"`
		StopSequences []string       `json:"stop_sequences,omitempty"`
	}
	if json.Unmarshal(fields["model"], &req.Model) != nil || strings.TrimSpace(req.Model) == "" || len(req.Model) > 200 ||
		json.Unmarshal(fields["stream"], &req.Stream) != nil || !req.Stream {
		return nil, "", ErrRequest
	}
	limit, alias := fields["max_tokens"], fields["max_completion_tokens"]
	if limit == nil {
		limit = alias
	} else if alias != nil {
		return nil, "", ErrRequest
	}
	if json.Unmarshal(limit, &req.MaxTokens) != nil || req.MaxTokens <= 0 {
		return nil, "", ErrRequest
	}
	if raw := fields["stream_options"]; raw != nil {
		options, ok := requestObject(raw, "include_usage")
		var includeUsage *bool
		if !ok || json.Unmarshal(options["include_usage"], &includeUsage) != nil || includeUsage == nil {
			return nil, "", ErrRequest
		}
	}
	if raw := fields["stop"]; raw != nil {
		if stop, ok := requestText(raw); ok {
			req.StopSequences = []string{stop}
		} else if json.Unmarshal(raw, &req.StopSequences) != nil || len(req.StopSequences) == 0 || len(req.StopSequences) > 4 {
			return nil, "", ErrRequest
		}
		for _, stop := range req.StopSequences {
			if stop == "" {
				return nil, "", ErrRequest
			}
		}
	}
	var turns []json.RawMessage
	if json.Unmarshal(fields["messages"], &turns) != nil || len(turns) == 0 {
		return nil, "", ErrRequest
	}
	var system []messagesText
	for _, raw := range turns {
		fields, ok := requestObject(raw, "role", "content")
		role, validRole := requestText(fields["role"])
		if !ok || !validRole {
			return nil, "", ErrRequest
		}
		content, ok := requestContent(fields["content"])
		if !ok {
			return nil, "", ErrRequest
		}
		switch role {
		case "system":
			// Moving a late system turn to the top would change its ordering.
			if len(req.Messages) != 0 {
				return nil, "", ErrRequest
			}
			if text, ok := content.(string); ok {
				system = append(system, messagesText{Type: "text", Text: text})
			} else {
				system = append(system, content.([]messagesText)...)
			}
		case "user", "assistant":
			req.Messages = append(req.Messages, messagesTurn{Role: role, Content: content})
		default:
			return nil, "", ErrRequest
		}
	}
	if len(req.Messages) == 0 {
		return nil, "", ErrRequest
	}
	if len(system) == 1 {
		req.System = system[0].Text
	} else if len(system) > 1 {
		req.System = system
	}
	payload, err := json.Marshal(req)
	if err != nil || len(payload) > maxRequestBytes {
		return nil, "", ErrRequest
	}
	return payload, req.Model, nil
}

// requestObject enforces the exact allowlist, including rejecting duplicate
// names and alternate capitalization rather than forwarding ambiguous input.
func requestObject(raw []byte, allowed ...string) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for decoder.More() {
		tok, err := decoder.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil, false
		}
		for _, allowedName := range allowed {
			if name == allowedName {
				var value json.RawMessage
				if decoder.Decode(&value) != nil {
					return nil, false
				}
				fields[name] = value
				break
			}
		}
		if fields[name] == nil {
			return nil, false
		}
	}
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	_, err := decoder.Token()
	return fields, err == io.EOF
}

func requestText(raw json.RawMessage) (string, bool) {
	var text *string
	if json.Unmarshal(raw, &text) != nil || text == nil {
		return "", false
	}
	return *text, true
}

func requestContent(raw json.RawMessage) (any, bool) {
	if text, ok := requestText(raw); ok {
		return text, text != ""
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return nil, false
	}
	content := make([]messagesText, 0, len(blocks))
	for _, block := range blocks {
		fields, ok := requestObject(block, "type", "text")
		kind, _ := requestText(fields["type"])
		text, validText := requestText(fields["text"])
		if !ok || kind != "text" || !validText || text == "" {
			return nil, false
		}
		content = append(content, messagesText{Type: kind, Text: text})
	}
	return content, true
}

// StreamMessages posts one text-only request to the native AICost Claude
// endpoint and emits its synthesized OpenAI-compatible chat completion SSE.
// Only a complete message_stop followed by clean EOF can emit [DONE].
func (c *Client) StreamMessages(ctx context.Context, body []byte, emit func([]byte) error) (Result, error) {
	var unknown Result
	if c == nil || c.http == nil || c.token == "" {
		return unknown, ErrCredential
	}
	if emit == nil {
		return unknown, ErrRequest
	}
	payload, model, err := assembleMessages(body)
	if err != nil {
		return unknown, err
	}
	payload, err = mappedTextRequest(ctx, messagesPath, payload)
	if err != nil {
		return unknown, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+messagesPath, bytes.NewReader(payload))
	if err != nil {
		return unknown, ErrRequest
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Anthropic-Version", anthropicVersion)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, diagnostic, err := c.doText(req, true)
	if err != nil {
		unknown.Diagnostic = diagnostic
		return unknown, transportFailure(err)
	}
	defer resp.Body.Close()
	unknown.RequestID = upstream.CaptureLedgerRequestID(ctx, resp.Header.Values(upstream.LedgerRequestIDHeader))
	if resp.StatusCode != http.StatusOK {
		unknown.Diagnostic = "messages_http_status"
		unknown.HTTPStatus = resp.StatusCode
		return unknown, ErrStatus
	}
	if !strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "text/event-stream") ||
		resp.ContentLength > maxResponseBytes {
		unknown.Diagnostic = "messages_unexpected_response_format"
		return unknown, ErrResponse
	}
	s := messagesStream{model: model, emit: emit}
	usage, err := s.read(mappedTextStream(ctx, messagesPath, resp.Body))
	if err != nil {
		unknown.Frames = s.frames
		unknown.Diagnostic = s.diagnostic
		return unknown, err
	}
	return Result{Complete: true, Usage: usage, Frames: s.frames, RequestID: unknown.RequestID}, nil
}

type messagesCounters struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
}

// Billing metadata is optional and decoded independently of message content.
func (u *messagesCounters) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	*u = messagesCounters{
		Input: usageCounter(fields["input_tokens"]), Output: usageCounter(fields["output_tokens"]),
		CacheWrite: usageCounter(fields["cache_creation_input_tokens"]), CacheRead: usageCounter(fields["cache_read_input_tokens"]),
	}
	return nil
}

type messagesStream struct {
	model, id, reason, finish      string
	started, open, deltas, stopped bool
	blockType                      string
	diagnostic                     string
	nextBlock, frames              int
	counters                       messagesCounters
	usageConflicts                 [4]bool
	finalOutput                    *int64
	emit                           func([]byte) error
}

func (s *messagesStream) read(body io.Reader) (*Usage, error) {
	reader := bufio.NewReader(io.LimitReader(body, maxResponseBytes+1))
	var frame []byte
	var total int
	for {
		line, readErr := reader.ReadBytes('\n')
		total += len(line)
		if total > maxResponseBytes || len(frame)+len(line) > maxFrameBytes {
			s.diagnostic = "messages_size_limit"
			return nil, ErrResponse
		}
		if len(line) > 0 {
			frame = append(frame, line...)
			if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
				if s.stopped {
					if !messagesTrailingKeepalive(frame) {
						s.diagnostic = "messages_data_after_stop"
						return nil, ErrResponse
					}
				} else if err := s.consume(frame); err != nil {
					if s.diagnostic == "" {
						s.diagnostic = "messages_invalid_event"
					}
					return nil, err
				}
				frame = frame[:0]
			}
		}
		if readErr != nil {
			if readErr != io.EOF || len(frame) != 0 || !s.stopped {
				s.diagnostic = "messages_incomplete_stream"
				return nil, ErrResponse
			}
			break
		}
	}
	usage, err := s.usage()
	if err != nil {
		s.diagnostic = "messages_invalid_usage"
		return nil, err
	}
	if err := s.chunk(nil, s.finish, nil); err != nil {
		return nil, err
	}
	if usage != nil && !usage.PromptMissing && !usage.CompletionMissing {
		if err := s.chunk(nil, "", usage.Raw); err != nil {
			return nil, err
		}
	}
	if err := s.deliver([]byte("data: [DONE]\n\n")); err != nil {
		return nil, err
	}
	return usage, nil
}

func messagesTrailingKeepalive(frame []byte) bool {
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) != 0 && line[0] != ':' {
			return false
		}
	}
	return true
}

func (s *messagesStream) consume(frame []byte) error {
	var event string
	var data []byte
	var hasData bool
	for _, raw := range bytes.Split(frame, []byte{'\n'}) {
		line := bytes.TrimSuffix(raw, []byte{'\r'})
		field, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			if event != "" || len(value) == 0 {
				return ErrResponse
			}
			event = string(value)
		case "data":
			if hasData {
				data = append(data, '\n')
			}
			hasData = true
			data = append(data, value...)
		}
	}
	if !hasData && event == "" {
		return nil // SSE comments / keepalives.
	}
	var payload struct {
		Type    string `json:"type"`
		Index   *int   `json:"index"`
		Message struct {
			ID      string            `json:"id"`
			Role    string            `json:"role"`
			Content []json.RawMessage `json:"content"`
			Usage   messagesCounters  `json:"usage"`
		} `json:"message"`
		Block struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		} `json:"content_block"`
		Delta struct {
			Type       string  `json:"type"`
			Text       *string `json:"text"`
			StopReason string  `json:"stop_reason"`
		} `json:"delta"`
		Usage messagesCounters `json:"usage"`
		Error json.RawMessage  `json:"error"`
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &payload) != nil || event != "" && event != payload.Type ||
		len(payload.Error) > 0 && !bytes.Equal(payload.Error, []byte("null")) {
		return ErrResponse
	}
	indexMatches := payload.Index != nil && *payload.Index == s.nextBlock
	switch payload.Type {
	case "ping":
		return nil
	case "message_start":
		if s.started || !requestIDPattern.MatchString(payload.Message.ID) || payload.Message.Role != "assistant" ||
			len(payload.Message.Content) != 0 {
			return ErrResponse
		}
		s.mergeUsage(payload.Message.Usage, false)
		s.started, s.id = true, payload.Message.ID
		return s.chunk(map[string]string{"role": "assistant"}, "", nil)
	case "content_block_start":
		if !s.started || s.open || s.deltas || !indexMatches {
			return ErrResponse
		}
		switch payload.Block.Type {
		case "text":
			if payload.Block.Text == nil {
				return ErrResponse
			}
		case "thinking", "redacted_thinking":
			// Chat output is text-only; private reasoning is never projected.
		default:
			return ErrResponse
		}
		s.blockType = payload.Block.Type
		s.open = true
		if s.blockType != "text" {
			return nil
		}
		return s.text(*payload.Block.Text)
	case "content_block_delta":
		if !s.open || !indexMatches {
			return ErrResponse
		}
		if s.blockType == "thinking" && (payload.Delta.Type == "thinking_delta" || payload.Delta.Type == "signature_delta") && payload.Delta.Text == nil {
			return nil
		}
		if s.blockType != "text" || payload.Delta.Type != "text_delta" || payload.Delta.Text == nil {
			return ErrResponse
		}
		return s.text(*payload.Delta.Text)
	case "content_block_stop":
		if !s.open || !indexMatches {
			return ErrResponse
		}
		s.open = false
		s.blockType = ""
		s.nextBlock++
		return nil
	case "message_delta":
		if !s.started || s.open {
			return ErrResponse
		}
		s.mergeUsage(payload.Usage, true)
		s.deltas = true
		reason := payload.Delta.StopReason
		if reason == "" { // A cumulative usage update need not end the message.
			return nil
		}
		if s.reason != "" && s.reason != reason {
			return ErrResponse
		}
		switch reason {
		case "end_turn", "stop_sequence":
			s.finish = "stop"
		case "max_tokens":
			s.finish = "length"
		case "refusal":
			s.finish = "content_filter"
		default:
			s.diagnostic = "messages_unsupported_stop_reason"
			return ErrResponse
		}
		s.reason = reason
		return nil
	case "message_stop":
		if !s.started || s.open || s.finish == "" {
			return ErrResponse
		}
		s.stopped = true
		return nil
	default: // Includes error events and unsupported future payloads.
		return ErrResponse
	}
}

func (s *messagesStream) mergeUsage(usage messagesCounters, delta bool) {
	for i, field := range []struct {
		saved **int64
		got   *int64
	}{
		{&s.counters.Input, usage.Input}, {&s.counters.CacheWrite, usage.CacheWrite}, {&s.counters.CacheRead, usage.CacheRead},
	} {
		if s.usageConflicts[i] {
			continue
		}
		if n := field.got; n != nil {
			if *n < 0 || *field.saved != nil && **field.saved != *n {
				s.usageConflicts[i], *field.saved = true, nil
				continue
			}
			*field.saved = n
		}
	}
	if n := usage.Output; n != nil && !s.usageConflicts[3] {
		if *n < 0 || s.counters.Output != nil && *n < *s.counters.Output {
			s.usageConflicts[3], s.counters.Output = true, nil
		} else {
			s.counters.Output = n
		}
	}
	if delta && !s.usageConflicts[3] {
		s.finalOutput = usage.Output
	}
	if s.usageConflicts[3] {
		s.finalOutput = nil
	}
}

func (s *messagesStream) usage() (*Usage, error) {
	var aggregate *int64
	if s.counters.Input != nil && !s.usageConflicts[1] && !s.usageConflicts[2] {
		n := *s.counters.Input
		aggregate = &n
	}
	details := make(map[string]int64, 2)
	for name, count := range map[string]*int64{"cached_tokens": s.counters.CacheRead, "cache_write_tokens": s.counters.CacheWrite} {
		if count != nil {
			if aggregate != nil {
				if *count > math.MaxInt64-*aggregate {
					aggregate = nil
				} else {
					*aggregate += *count
				}
			}
			details[name] = *count
		}
	}
	if aggregate == nil && s.counters.Input == nil && s.finalOutput == nil && len(details) == 0 {
		return nil, nil
	}
	u := newUsage(aggregate, s.finalOutput, nil)
	if u == nil {
		return nil, nil
	}
	u.UncachedPrompt = s.counters.Input
	u.Raw, _ = json.Marshal(struct {
		*Usage
		Details map[string]int64 `json:"prompt_tokens_details,omitempty"`
	}{u, details})
	return u, nil
}

func (s *messagesStream) text(text string) error {
	if text == "" {
		return nil
	}
	return s.chunk(map[string]string{"content": text}, "", nil)
}

func (s *messagesStream) chunk(delta map[string]string, finish string, usage json.RawMessage) error {
	type choice struct {
		Index  int               `json:"index"`
		Delta  map[string]string `json:"delta"`
		Finish *string           `json:"finish_reason"`
	}
	packet := struct {
		ID      string          `json:"id"`
		Object  string          `json:"object"`
		Model   string          `json:"model"`
		Choices []choice        `json:"choices"`
		Usage   json.RawMessage `json:"usage,omitempty"`
	}{s.id, "chat.completion.chunk", s.model, []choice{}, usage}
	if usage == nil {
		if delta == nil {
			delta = map[string]string{}
		}
		ch := choice{Delta: delta}
		if finish != "" {
			ch.Finish = &finish
		}
		packet.Choices = append(packet.Choices, ch)
	}
	raw, _ := json.Marshal(packet)
	frame := append(append([]byte("data: "), raw...), '\n', '\n')
	return s.deliver(frame)
}

func (s *messagesStream) deliver(frame []byte) error {
	if err := s.emit(frame); err != nil {
		return ErrDelivery
	}
	s.frames++
	return nil
}
