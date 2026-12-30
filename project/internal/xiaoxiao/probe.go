package xiaoxiao

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/textstream"
)

const (
	probeChatPath    = "/v1/chat/completions"
	maxProbeSSEBytes = 8 << 20
	maxProbeSSEFrame = 256 << 10
)

// Compare the entire usage object, including cache and billing details.
// Object key order is immaterial. Preserve JSON numbers without float rounding.
func sameChatUsage(a, b *textstream.Usage) bool {
	if a == nil || b == nil {
		return false
	}
	decode := func(raw []byte) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	left, leftErr := decode(a.Raw)
	right, rightErr := decode(b.Raw)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}

// Merge partial usage frames without discarding fields supplied by another
// frame. Conflicting values for the same field remain ambiguous for billing.
func mergePartialChatUsage(a, b *textstream.Usage) (*textstream.Usage, bool) {
	var merge func(json.RawMessage, json.RawMessage) (json.RawMessage, bool)
	merge = func(left, right json.RawMessage) (json.RawMessage, bool) {
		if len(left) == 0 || string(left) == "null" {
			return right, true
		}
		if len(right) == 0 || string(right) == "null" || bytes.Equal(left, right) {
			return left, true
		}
		var l, r map[string]json.RawMessage
		if json.Unmarshal(left, &l) != nil || json.Unmarshal(right, &r) != nil || l == nil || r == nil {
			return nil, false
		}
		for key, value := range r {
			combined, ok := merge(l[key], value)
			if !ok {
				return nil, false
			}
			l[key] = combined
		}
		raw, err := json.Marshal(l)
		return raw, err == nil
	}
	raw, ok := merge(a.Raw, b.Raw)
	if !ok {
		return nil, false
	}
	u := chatUsage(raw)
	return u, u != nil
}

// probeFields checks transport shape only. Unlike production generation, these
// operator diagnostics do not apply a published model's billing contract.
func probeFields(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if len(raw) > requestlimit.GenerationBytes || !probeJSONObject(raw) || json.Unmarshal(raw, &fields) != nil || !validModelID(stringField(fields["model"])) {
		return nil
	}
	return fields
}

func probeJSONObject(raw []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(raw), []byte{'{'}) && generationJSON(raw)
}

// ProbeChat posts to the OpenAI Chat endpoint for operator diagnostics only.
// It does not estimate tokens, retry a request, or use billing evidence as a
// condition for successful transport. Stream frames retain their wire bytes.
func (c *Client) ProbeChat(ctx context.Context, raw json.RawMessage, stream bool, emit func([]byte) error) (textstream.Result, error) {
	var result textstream.Result
	fields := probeFields(raw)
	var messages []json.RawMessage
	if ctx == nil || emit == nil || json.Unmarshal(fields["messages"], &messages) != nil || len(messages) == 0 {
		return result, textstream.ErrRequest
	}
	if err := ctx.Err(); err != nil {
		return result, errors.Join(textstream.ErrNotSent, err)
	}
	wantStream := json.RawMessage("false")
	if stream {
		wantStream = json.RawMessage("true")
	}
	rewrite := !bytes.Equal(fields["stream"], wantStream)
	for field := range fields {
		if field != "stream" && strings.EqualFold(field, "stream") || !stream && strings.EqualFold(field, "stream_options") {
			delete(fields, field)
			rewrite = true
		}
	}
	if rewrite {
		fields["stream"] = wantStream
		var err error
		raw, err = json.Marshal(fields)
		if err != nil || len(raw) > requestlimit.GenerationBytes {
			return result, textstream.ErrRequest
		}
	}
	if stream {
		return c.readChatSSE(ctx, raw, "", emit)
	}
	b, requestID, err := c.request(ctx, http.MethodPost, probeChatPath, raw)
	result.RequestID = requestID
	if err != nil {
		err = probeChatError(err, &result)
		return result, err
	}
	var output probeChatEnvelope
	if !probeJSONObject(b) || json.Unmarshal(b, &output) != nil {
		return result, textstream.ErrResponse
	}
	result.RequestID = responseID(ctx, requestID, output.RequestID)
	if len(output.Choices) == 0 || hasError(output.Error) {
		return result, textstream.ErrResponse
	}
	for _, choice := range output.Choices {
		var message struct{ Message map[string]json.RawMessage }
		if json.Unmarshal(choice, &message) != nil || message.Message == nil {
			return result, textstream.ErrResponse
		}
		var content *string
		if json.Unmarshal(message.Message["content"], &content) != nil || content == nil {
			return result, textstream.ErrResponse
		}
	}
	if emit(b) != nil {
		return result, textstream.ErrDelivery
	}
	result.Complete, result.Frames, result.Usage = true, 1, chatUsage(output.Usage)
	return result, nil
}

type probeChatEnvelope struct {
	RequestID string            `json:"request_id"`
	Choices   []json.RawMessage `json:"choices"`
	Usage     json.RawMessage   `json:"usage"`
	Error     json.RawMessage   `json:"error"`
}

func probeChatError(err error, result *textstream.Result) error {
	var status HTTPStatusError
	switch {
	case errors.As(err, &status):
		result.HTTPStatus = int(status)
		return textstream.ErrStatus
	case errors.Is(err, ErrCredential):
		return textstream.ErrCredential
	case errors.Is(err, ErrResponse):
		return textstream.ErrResponse
	default:
		return errors.Join(textstream.ErrTransport, err)
	}
}

// A nonempty model selects the strict production envelope checks. The diagnostic
// path also accepts transport fixtures and upstream aliases.
func (c *Client) readChatSSE(ctx context.Context, raw []byte, model string, emit func([]byte) error) (textstream.Result, error) {
	var result textstream.Result
	reject := func(stage string) (textstream.Result, error) {
		result.Diagnostic = stage
		return result, textstream.ErrResponse
	}
	if c == nil || c.http == nil || c.token == "" {
		return result, textstream.ErrCredential
	}
	path := probeChatPath
	var mapping channelmap.Config
	var mapped bool
	mapping, mapped = channelmap.From(ctx)
	if mapped {
		path = mapping.Route(path)
		var err error
		raw, err = mapping.RequestBody(raw)
		if err != nil {
			return result, textstream.ErrRequest
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return result, textstream.ErrRequest
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		result.Diagnostic = "transport"
		if ctx.Err() != nil {
			return result, errors.Join(textstream.ErrTransport, ctx.Err())
		}
		return result, textstream.ErrTransport
	}
	defer resp.Body.Close()
	result.RequestID = capturePanelRequestID(ctx, resp.Header)
	if resp.StatusCode != http.StatusOK {
		result.HTTPStatus = resp.StatusCode
		result.Diagnostic = "upstream_http_status"
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests && resp.ContentLength <= 64<<10 {
			if body, readErr := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1)); readErr == nil && len(body) <= 64<<10 && validUpstreamErrorBody(body) {
				result.ErrorBody = body
			}
		}
		return result, textstream.ErrStatus
	}
	contentType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || contentType != "text/event-stream" || resp.ContentLength > maxProbeSSEBytes {
		return reject("invalid_content_type_or_length")
	}
	reader := bufio.NewReaderSize(io.LimitReader(resp.Body, maxProbeSSEBytes+1), maxProbeSSEFrame)
	var frame, data []byte
	var usage *textstream.Usage
	var done, choiceSeen, usageAmbiguous, hasData bool
	choices := make(map[int]*productionChatChoice)
	var frames, total int
	for {
		line, readErr := reader.ReadSlice('\n')
		total += len(line)
		if total > maxProbeSSEBytes || len(frame)+len(line) > maxProbeSSEFrame {
			return reject("stream_size_limit")
		}
		if readErr != nil {
			if readErr == io.EOF && len(line) == 0 && len(frame) == 0 && done && choiceSeen {
				result.Complete, result.Frames, result.Usage = true, frames, usage
				return result, nil
			}
			if err := ctx.Err(); err != nil {
				return result, errors.Join(textstream.ErrTransport, err)
			}
			return reject("stream_incomplete")
		}
		frame = append(frame, line...)
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		if len(line) != 0 {
			name, value, _ := bytes.Cut(line, []byte{':'})
			value = bytes.TrimPrefix(value, []byte{' '})
			switch string(name) {
			case "event":
				if strings.TrimSpace(string(value)) == "error" {
					return reject("upstream_error_event")
				}
			case "data":
				if done {
					return reject("data_after_done")
				}
				if hasData {
					data = append(data, '\n')
				}
				data = append(data, value...)
				hasData = true
			}
			continue
		}
		if hasData && len(bytes.TrimSpace(data)) > 0 {
			if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
				if !choiceSeen || model != "" && !allProductionChoicesFinished(choices) {
					return reject("unfinished_choices")
				}
				done = true
			} else {
				if mapped {
					converted, mapErr := mapping.ResponseBodyWithFields(data, false, "object", "model", "choices", "usage", "request_id")
					if mapErr != nil {
						return reject("invalid_mapping_response")
					}
					if !bytes.Equal(converted, data) {
						frame = replaceSSEData(frame, converted)
						data = converted
					}
				}
				var output probeChatEnvelope
				if !probeJSONObject(data) || json.Unmarshal(data, &output) != nil || hasError(output.Error) {
					return reject("invalid_json_or_error_event")
				}
				if model != "" && !validProductionChatChunk(data, model, choices) {
					return reject("invalid_chunk_shape")
				}
				result.RequestID = responseID(ctx, result.RequestID, output.RequestID)
				if len(output.Choices) == 0 && !hasError(output.Usage) {
					return reject("empty_chunk")
				}
				for _, choice := range output.Choices {
					var chunk struct{ Delta map[string]json.RawMessage }
					if json.Unmarshal(choice, &chunk) != nil || chunk.Delta == nil {
						return reject("invalid_delta")
					}
				}
				choiceSeen = choiceSeen || len(output.Choices) > 0
				if hasError(output.Usage) {
					nextUsage := chatUsage(output.Usage)
					// Some upstreams repeat the same usage in the finish and final
					// frames. Keep identical evidence once, while rejecting conflicts.
					if nextUsage == nil || usageAmbiguous {
						usageAmbiguous, usage = true, nil
					} else if usage == nil {
						usage = nextUsage
					} else if !sameChatUsage(usage, nextUsage) {
						var ok bool
						usage, ok = mergePartialChatUsage(usage, nextUsage)
						usageAmbiguous = !ok
					}
				}
			}
		}
		if !done || hasData {
			if emit(frame) != nil {
				return result, textstream.ErrDelivery
			}
			frames++
			result.Frames = frames
		}
		frame, data, hasData = nil, data[:0], false
	}
}

// replaceSSEData preserves event metadata while replacing the JSON data.
func replaceSSEData(frame, data []byte) []byte {
	var out bytes.Buffer
	written := false
	for _, line := range bytes.SplitAfter(frame, []byte{'\n'}) {
		name, _, _ := bytes.Cut(bytes.TrimRight(line, "\r\n"), []byte{':'})
		if string(name) == "data" {
			if !written {
				out.WriteString("data: ")
				out.Write(data)
				out.WriteByte('\n')
				written = true
			}
			continue
		}
		out.Write(line)
	}
	return out.Bytes()
}

func validUpstreamErrorBody(body []byte) bool {
	var envelope map[string]json.RawMessage
	if !json.Valid(body) || json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return false
	}
	if envelope["error"] == nil && envelope["message"] == nil {
		return false
	}
	var errorObject map[string]json.RawMessage
	return envelope["error"] == nil || json.Unmarshal(envelope["error"], &errorObject) == nil && errorObject != nil
}

type productionChatChoice struct {
	finished bool
	callKind string
}

func allProductionChoicesFinished(choices map[int]*productionChatChoice) bool {
	if len(choices) == 0 {
		return false
	}
	for _, choice := range choices {
		if !choice.finished {
			return false
		}
	}
	return true
}

func validProductionChatChunk(data []byte, model string, choices map[int]*productionChatChoice) bool {
	var chunk struct {
		Object, Model string
		Usage         json.RawMessage
		Choices       []struct {
			Index  *int
			Delta  map[string]json.RawMessage
			Finish *string `json:"finish_reason"`
		}
	}
	if json.Unmarshal(data, &chunk) != nil || chunk.Object != "chat.completion.chunk" || chunk.Model != model || chunk.Choices == nil {
		return false
	}
	if len(chunk.Choices) == 0 {
		return allProductionChoicesFinished(choices) && hasError(chunk.Usage)
	}
	seen := make(map[int]bool)
	for _, v := range chunk.Choices {
		if v.Index == nil || *v.Index < 0 || seen[*v.Index] || v.Delta == nil || hasError(v.Delta["audio"]) {
			return false
		}
		seen[*v.Index] = true
		state := choices[*v.Index]
		if state == nil {
			state = &productionChatChoice{}
			choices[*v.Index] = state
		}
		if state.finished {
			return false
		}
		calls, valid := chatResponseCalls(v.Delta["tool_calls"], v.Delta["function_call"], true)
		if !valid || calls != "" && state.callKind != "" && calls != state.callKind {
			return false
		}
		if calls != "" {
			state.callKind = calls
		}
		if v.Finish != nil {
			if !validChatFinish(*v.Finish, state.callKind) {
				return false
			}
			state.finished = true
		}
	}
	return true
}
