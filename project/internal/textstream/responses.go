package textstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

const responsesPath = "/v1/responses"

// Responses submits exactly once to the stateless, private-credential path.
func (c *Client) Responses(ctx context.Context, body []byte, stream bool, emit func([]byte) error) (Result, error) {
	var flags struct {
		Store *bool `json:"store"`
	}
	if json.Unmarshal(body, &flags) != nil || flags.Store == nil || *flags.Store {
		return Result{}, ErrRequest
	}
	return c.nativePost(ctx, body, responsesPath, stream, emit)
}

func responseUsage(raw []byte, event string) (*Usage, error) {
	var response struct {
		Object string          `json:"object"`
		Status string          `json:"status"`
		Usage  json.RawMessage `json:"usage"`
		Error  json.RawMessage `json:"error"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &response) != nil || response.Object != "response" && (event == "" || response.Object != "") ||
		(response.Status != "completed" && response.Status != "incomplete") ||
		(event == "response.completed" && response.Status != "completed") || (event == "response.incomplete" && response.Status != "incomplete") ||
		(response.Error != nil && !bytes.Equal(response.Error, []byte("null"))) {
		return nil, ErrResponse
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(response.Usage, &fields) != nil || fields == nil {
		return nil, nil
	}
	u := newUsage(usageCounter(fields["input_tokens"]), usageCounter(fields["output_tokens"]), fields["total_tokens"])
	if u == nil {
		return nil, nil
	}
	u.Raw, _ = json.Marshal(struct {
		*Usage
		Details json.RawMessage `json:"prompt_tokens_details,omitempty"`
	}{u, fields["input_tokens_details"]})
	return u, nil
}

func nativeResponseEvents(body io.Reader, emit func([]byte) error) (*Usage, int, error) {
	reader := bufio.NewReader(io.LimitReader(body, maxResponseBytes+1))
	var frame []byte
	var total, frames int
	var terminal bool
	var usage *Usage
	for {
		line, err := reader.ReadBytes('\n')
		total += len(line)
		if total > maxResponseBytes || len(frame)+len(line) > maxFrameBytes {
			return nil, frames, ErrResponse
		}
		frame = append(frame, line...)
		if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
			kind, event, valid := responseEvent(frame)
			if !valid {
				return nil, frames, ErrResponse
			}
			if kind != "" {
				if terminal || kind == "error" || kind == "response.failed" || kind == "response.error" || kind == "response.cancelled" || kind == "response.canceled" {
					return nil, frames, ErrResponse
				}
				if responseMetadataEvent(kind) {
					// Observed AICost provider metadata is neither user output
					// nor completion evidence; do not forward it downstream.
					frame = nil
					continue
				}
				switch kind {
				case "response.completed", "response.incomplete", "response.done":
					var usageErr error
					usage, usageErr = responseUsage(event, kind)
					if usageErr != nil {
						return nil, frames, usageErr
					}
					terminal = true
				}
				if emit(frame) != nil {
					return nil, frames, ErrDelivery
				}
				frames++
			}
			frame = nil
		}
		if err != nil {
			if err != io.EOF || len(frame) != 0 || !terminal {
				return nil, frames, ErrResponse
			}
			return usage, frames, nil
		}
	}
}

func responseEvent(frame []byte) (kind string, response json.RawMessage, valid bool) {
	var raw []byte
	var hasData bool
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
			if hasData {
				raw = append(raw, '\n')
			}
			hasData = true
			raw = append(raw, value...)
		}
	}
	if !hasData && kind == "" {
		return "", nil, true
	}
	var event struct {
		Type     string          `json:"type"`
		Response json.RawMessage `json:"response"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &event) != nil || (kind != "" && kind != event.Type) || !validResponseEventType(event.Type) {
		return "", nil, false
	}
	return event.Type, event.Response, true
}

func validResponseEventType(event string) bool {
	if event == "error" || responseMetadataEvent(event) {
		return true
	}
	if !strings.HasPrefix(event, "response.") || len(event) <= 9 || len(event) > 160 {
		return false
	}
	for _, r := range event {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_') {
			return false
		}
	}
	return true
}

func responseMetadataEvent(kind string) bool {
	switch kind {
	case "codex.rate_limits", "codex.response.metadata", "response.metadata", "responsesapi.websocket_timing":
		return true
	default:
		return false
	}
}
