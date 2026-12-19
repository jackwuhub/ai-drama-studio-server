package textstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"unicode/utf8"
)

var geminiModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)

// ValidGeminiModel excludes path/query delimiters even if a reviewed upstream ID
// is malformed. The model comes only from the frozen dispatch contract.
func ValidGeminiModel(id string) bool { return geminiModelPattern.MatchString(id) }

func (c *Client) Gemini(ctx context.Context, body []byte, stream bool, emit func([]byte) error) (Result, error) {
	var fields map[string]json.RawMessage
	var model string
	var flag *bool
	var contents []json.RawMessage
	if emit == nil || len(body) > maxRequestBytes || !utf8.Valid(body) || json.Unmarshal(body, &fields) != nil ||
		json.Unmarshal(fields["model"], &model) != nil || !ValidGeminiModel(model) ||
		json.Unmarshal(fields["stream"], &flag) != nil || flag == nil || *flag != stream ||
		json.Unmarshal(fields["contents"], &contents) != nil || len(contents) == 0 || len(contents) > 256 {
		return Result{}, ErrRequest
	}
	delete(fields, "model")
	delete(fields, "stream")
	payload, _ := json.Marshal(fields)
	path := "/v1beta/models/" + model + ":generateContent"
	if stream {
		path = "/v1beta/models/" + model + ":streamGenerateContent?alt=sse"
	}
	return c.postText(ctx, payload, path, stream, false, emit, nativeGeminiEvents, func(raw []byte) (*Usage, error) {
		var state geminiEvidence
		if err := state.consume(raw); err != nil {
			return nil, err
		}
		return state.complete()
	})
}

type geminiEvidence struct {
	finished map[int]bool
	blocked  bool
	usage    *Usage
}

func (s *geminiEvidence) consume(raw []byte) error {
	var data struct {
		Error          json.RawMessage `json:"error"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Candidates []struct {
			Index  int    `json:"index"`
			Finish string `json:"finishReason"`
		} `json:"candidates"`
		Usage *struct {
			Prompt    *int64 `json:"promptTokenCount"`
			Output    *int64 `json:"candidatesTokenCount"`
			Reasoning *int64 `json:"thoughtsTokenCount"`
			Total     *int64 `json:"totalTokenCount"`
			Cached    *int64 `json:"cachedContentTokenCount"`
		} `json:"usageMetadata"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &data) != nil || data.Error != nil && !bytes.Equal(data.Error, []byte("null")) ||
		(len(data.Candidates) == 0 && data.Usage == nil && data.PromptFeedback.BlockReason == "") {
		return ErrResponse
	}
	if data.PromptFeedback.BlockReason != "" && data.PromptFeedback.BlockReason != "BLOCK_REASON_UNSPECIFIED" {
		s.blocked = true
	}
	if s.finished == nil {
		s.finished = make(map[int]bool)
	}
	for _, candidate := range data.Candidates {
		if candidate.Index < 0 || candidate.Index >= 256 {
			return ErrResponse
		}
		finished := candidate.Finish != "" && candidate.Finish != "FINISH_REASON_UNSPECIFIED"
		s.finished[candidate.Index] = s.finished[candidate.Index] || finished
	}
	if data.Usage == nil {
		return nil
	}
	u := data.Usage
	if u.Prompt != nil && *u.Prompt < 0 || u.Output != nil && *u.Output < 0 || u.Total != nil && *u.Total < 0 ||
		u.Reasoning != nil && *u.Reasoning < 0 || u.Cached != nil && *u.Cached < 0 {
		return ErrResponse
	}
	if u.Prompt == nil || u.Total == nil {
		return nil // incomplete optional counters, still reconcile against ledger
	}
	if *u.Prompt > *u.Total || u.Cached != nil && *u.Cached > *u.Prompt {
		return ErrResponse
	}
	// Avoid assigning undisclosed tool-use tokens to outputs. The normalized
	// count is only used when upstream's listed counts reconcile exactly.
	remaining := *u.Total - *u.Prompt
	if u.Output != nil {
		if *u.Output > remaining {
			return ErrResponse
		}
		remaining -= *u.Output
	}
	if u.Reasoning != nil {
		if *u.Reasoning > remaining {
			return ErrResponse
		}
		remaining -= *u.Reasoning
	}
	if remaining != 0 {
		s.usage = nil
		return nil
	}
	s.usage = &Usage{PromptTokens: *u.Prompt, CompletionTokens: *u.Total - *u.Prompt, TotalTokens: *u.Total}
	details := map[string]int64{}
	if u.Cached != nil {
		details["cached_tokens"] = *u.Cached
	}
	s.usage.Raw, _ = json.Marshal(struct {
		*Usage
		Details map[string]int64 `json:"prompt_tokens_details,omitempty"`
	}{s.usage, details})
	return nil
}

func (s *geminiEvidence) complete() (*Usage, error) {
	if len(s.finished) == 0 && !s.blocked {
		return nil, ErrResponse
	}
	for _, finished := range s.finished {
		if !finished {
			return nil, ErrResponse
		}
	}
	return s.usage, nil
}

func nativeGeminiEvents(r io.Reader, emit func([]byte) error) (*Usage, int, error) {
	reader := bufio.NewReader(io.LimitReader(r, maxResponseBytes+1))
	var state geminiEvidence
	var frame []byte
	var n, size int
	for {
		line, err := reader.ReadBytes('\n')
		size += len(line)
		if size > maxResponseBytes || len(frame)+len(line) > maxFrameBytes {
			return nil, n, ErrResponse
		}
		frame = append(frame, line...)
		if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
			var data []byte
			var sawData bool
			for _, chunk := range bytes.Split(frame, []byte{'\n'}) {
				if value, ok := bytes.CutPrefix(bytes.TrimSuffix(chunk, []byte{'\r'}), []byte("data:")); ok {
					if sawData {
						data = append(data, '\n')
					}
					sawData = true
					data = append(data, bytes.TrimPrefix(value, []byte{' '})...)
				}
			}
			if sawData {
				if err := state.consume(data); err != nil {
					return nil, n, err
				}
				if emit(frame) != nil {
					return nil, n, ErrDelivery
				}
				n++
			}
			frame = nil
		}
		if err != nil {
			if err != io.EOF || len(frame) != 0 {
				return nil, n, ErrResponse
			}
			usage, err := state.complete()
			return usage, n, err
		}
	}
}
