package textstream

import (
	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstream"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Native uses the matching upstream protocol without projecting content blocks
// or choices. The caller must lock the model/endpoint and own billing.
func (c *Client) Native(ctx context.Context, body []byte, anthropic, stream bool, emit func([]byte) error) (Result, error) {
	if stream && !anthropic {
		return c.Stream(ctx, body, emit)
	}
	path := chatPath
	if anthropic {
		path = messagesPath
	}
	return c.nativePost(ctx, body, path, stream, emit)
}

func (c *Client) nativePost(ctx context.Context, body []byte, path string, stream bool, emit func([]byte) error) (Result, error) {
	var result Result
	if c == nil || c.http == nil || c.token == "" {
		return result, ErrCredential
	}
	var input struct {
		Model    string            `json:"model"`
		Stream   *bool             `json:"stream"`
		Messages []json.RawMessage `json:"messages"`
	}
	if emit == nil || len(body) > maxRequestBytes || !utf8.Valid(body) || json.Unmarshal(body, &input) != nil ||
		input.Model == "" || len(input.Model) > 200 || input.Stream == nil || *input.Stream != stream ||
		(path != responsesPath && len(input.Messages) == 0) {
		return result, ErrRequest
	}
	return c.postText(ctx, body, path, stream, path == messagesPath, emit, func(r io.Reader, emit func([]byte) error) (*Usage, int, error) {
		if path == responsesPath {
			return nativeResponseEvents(r, emit)
		}
		return nativeMessagesEvents(r, emit)
	}, func(payload []byte) (*Usage, error) {
		if path == responsesPath {
			return responseUsage(payload, "")
		}
		return nativeJSONUsage(payload, path == messagesPath)
	})
}

func (c *Client) postText(ctx context.Context, body []byte, path string, stream, anthropic bool, emit func([]byte) error,
	parseStream func(io.Reader, func([]byte) error) (*Usage, int, error), parseJSON func([]byte) (*Usage, error)) (_ Result, finalErr error) {
	var result Result
	if c == nil || c.http == nil || c.token == "" {
		return result, ErrCredential
	}
	accept := "application/json"
	if stream {
		accept = "text/event-stream"
	}
	body, err := mappedTextRequest(ctx, path, body)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return result, ErrRequest
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	if anthropic {
		req.Header.Set("Anthropic-Version", anthropicVersion)
	}
	resp, diagnostic, err := c.doText(req, stream)
	if err != nil {
		result.Diagnostic = diagnostic
		return result, transportFailure(err)
	}
	defer resp.Body.Close()
	defer func() {
		if errors.Is(finalErr, ErrResponse) {
			upstream.MarkIncompleteResponse(resp.Body)
		}
	}()
	result.RequestID = upstream.CaptureLedgerRequestID(ctx, resp.Header.Values(upstream.LedgerRequestIDHeader))
	if resp.StatusCode != http.StatusOK {
		result.HTTPStatus = resp.StatusCode
		if (path == responsesPath || strings.HasPrefix(path, "/v1beta/models/")) && isUnimplementedConversion(resp) {
			result.Diagnostic = "protocol_conversion_not_implemented"
			return result, ErrProtocolConversion
		}
		return result, ErrStatus
	}
	if !strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), accept) || resp.ContentLength > maxResponseBytes {
		return result, ErrResponse
	}
	if stream {
		result.Usage, result.Frames, err = parseStream(mappedTextStream(ctx, path, resp.Body), emit)
	} else {
		var payload []byte
		payload, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		if err != nil || len(payload) > maxResponseBytes {
			return result, ErrResponse
		}
		if m, ok := channelmap.From(ctx); ok {
			payload, err = mappedTextJSON(m, path, payload)
			if err != nil {
				return result, err
			}
		}
		result.Usage, err = parseJSON(payload)
		if err == nil {
			if emit(payload) != nil {
				return result, ErrDelivery
			}
			result.Frames = 1
		}
	}
	result.Complete = err == nil
	return result, err
}

// Recognize only the observed AICost error envelope. Never relay its message,
// infer billing from the error, or change how other HTTP failures are handled.
func isUnimplementedConversion(resp *http.Response) bool {
	const limit = 4096
	if resp.StatusCode != http.StatusInternalServerError || resp.ContentLength > limit ||
		!strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "application/json") {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var failure struct {
		Error struct {
			Code    string `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &failure) != nil ||
		failure.Error.Code != "convert_request_failed" || failure.Error.Type != "new_api_error" {
		return false
	}
	message := strings.TrimSpace(failure.Error.Message)
	return message == "not implemented" || strings.HasPrefix(message, "not implemented (request id: ")
}

func nativeJSONUsage(payload []byte, anthropic bool) (*Usage, error) {
	var value struct {
		Object  string            `json:"object"`
		Type    string            `json:"type"`
		Role    string            `json:"role"`
		Choices []json.RawMessage `json:"choices"`
		Content []json.RawMessage `json:"content"`
		Usage   json.RawMessage   `json:"usage"`
		Error   json.RawMessage   `json:"error"`
	}
	if !utf8.Valid(payload) || json.Unmarshal(payload, &value) != nil || len(value.Error) != 0 && string(value.Error) != "null" {
		return nil, ErrResponse
	}
	if !anthropic {
		if value.Object != "chat.completion" || len(value.Choices) == 0 {
			return nil, ErrResponse
		}
		_, usage, err := parseFrame(append([]byte("data: "), bytes.TrimSpace(bytes.ReplaceAll(payload, []byte{'\n'}, []byte{' '}))...))
		return usage, err
	}
	if value.Type != "message" || value.Role != "assistant" || value.Content == nil {
		return nil, ErrResponse
	}
	var counters messagesCounters
	var state messagesStream
	if value.Usage == nil {
		return nil, nil
	}
	_ = json.Unmarshal(value.Usage, &counters)
	state.mergeUsage(counters, true)
	return state.usage()
}

// nativeMessagesEvents validates envelope order and authoritative counters but
// leaves text, tool, thinking and other content/delta blocks in native form.
func nativeMessagesEvents(body io.Reader, emit func([]byte) error) (*Usage, int, error) {
	reader := bufio.NewReader(io.LimitReader(body, maxResponseBytes+1))
	var state messagesStream
	var started, delta, stopped bool
	var nextIndex, frames, total int
	var open bool
	var frame []byte
	for {
		line, err := reader.ReadBytes('\n')
		total += len(line)
		if total > maxResponseBytes || len(frame)+len(line) > maxFrameBytes || stopped && len(line) > 0 {
			return nil, frames, ErrResponse
		}
		frame = append(frame, line...)
		if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
			kind, raw, valid := nativeEvent(frame)
			if !valid {
				return nil, frames, ErrResponse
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
					Type string `json:"type"`
				} `json:"content_block"`
				Delta struct {
					Type       string `json:"type"`
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage messagesCounters `json:"usage"`
			}
			if raw != nil {
				if !utf8.Valid(raw) || json.Unmarshal(raw, &payload) != nil || payload.Type != kind {
					return nil, frames, ErrResponse
				}
				index := payload.Index != nil && *payload.Index == nextIndex
				valid = false
				switch kind {
				case "ping":
					valid = true
				case "message_start":
					valid = !started && payload.Message.Role == "assistant" && len(payload.Message.Content) == 0 && requestIDPattern.MatchString(payload.Message.ID)
					state.mergeUsage(payload.Message.Usage, false)
					started = valid
				case "content_block_start":
					valid = started && !open && !delta && index && payload.Block.Type != ""
					open = valid
				case "content_block_delta":
					valid = open && index && payload.Delta.Type != ""
				case "content_block_stop":
					valid = open && index
					open = false
					nextIndex++
				case "message_delta":
					valid = started && !open
					state.mergeUsage(payload.Usage, true)
					if payload.Delta.StopReason != "" {
						if state.reason != "" && state.reason != payload.Delta.StopReason {
							valid = false
						}
						state.reason = payload.Delta.StopReason
					}
					delta = true
				case "message_stop":
					valid = started && delta && state.reason != ""
					stopped = valid
				}
				if !valid {
					return nil, frames, ErrResponse
				}
			}
			if emit(frame) != nil {
				return nil, frames, ErrDelivery
			}
			frames++
			frame = nil
		}
		if err != nil {
			if err != io.EOF || len(frame) != 0 || !stopped {
				return nil, frames, ErrResponse
			}
			usage, usageErr := state.usage()
			return usage, frames, usageErr
		}
	}
}

func nativeEvent(frame []byte) (kind string, raw []byte, valid bool) {
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		field, value, _ := bytes.Cut(bytes.TrimSuffix(line, []byte{'\r'}), []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			if kind != "" || len(value) == 0 {
				return "", nil, false
			}
			kind = string(value)
		case "data":
			if raw != nil {
				raw = append(raw, '\n')
			}
			raw = append(raw, value...)
		}
	}
	return kind, raw, (kind == "") == (raw == nil)
}
