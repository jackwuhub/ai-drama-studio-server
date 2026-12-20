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
		Object string `json:"object"`
		Status string `json:"status"`
		Usage  *struct {
			Input   *int64 `json:"input_tokens"`
			Output  *int64 `json:"output_tokens"`
			Total   *int64 `json:"total_tokens"`
			Details struct {
				Cached *int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
		Error json.RawMessage `json:"error"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &response) != nil || response.Object != "response" && (event == "" || response.Object != "") ||
		(response.Status != "completed" && response.Status != "incomplete") ||
		(event == "response.completed" && response.Status != "completed") || (event == "response.incomplete" && response.Status != "incomplete") ||
		(response.Error != nil && !bytes.Equal(response.Error, []byte("null"))) {
		return nil, ErrResponse
	}
	u := response.Usage
	if u == nil { // Ledger-priced contracts can still reconcile by request ID.
		return nil, nil
	}
	if u.Input == nil || u.Output == nil || u.Total == nil || *u.Input < 0 || *u.Output < 0 || *u.Total < *u.Output || *u.Total-*u.Output != *u.Input {
		return nil, ErrResponse
	}
	usage := &Usage{PromptTokens: *u.Input, CompletionTokens: *u.Output, TotalTokens: *u.Total}
	details := map[string]int64{}
	if cached := u.Details.Cached; cached != nil {
		if *cached < 0 || *cached > *u.Input {
			return nil, ErrResponse
		}
		details["cached_tokens"] = *cached
	}
	usage.Raw, _ = json.Marshal(struct {
		*Usage
		Details map[string]int64 `json:"prompt_tokens_details,omitempty"`
	}{usage, details})
	return usage, nil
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
