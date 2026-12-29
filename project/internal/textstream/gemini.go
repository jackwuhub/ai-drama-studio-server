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
		json.Unmarshal(fields["contents"], &contents) != nil || len(contents) == 0 {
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
		Usage json.RawMessage `json:"usageMetadata"`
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
	var fields map[string]json.RawMessage
	if json.Unmarshal(data.Usage, &fields) != nil || fields == nil {
		return nil
	}
	prompt, output, reasoning := usageCounter(fields["promptTokenCount"]), usageCounter(fields["candidatesTokenCount"]), usageCounter(fields["thoughtsTokenCount"])
	reportedTotal := fields["totalTokenCount"]
	// An explicitly reported output is not replaced with the difference from
	// the total, which can include undisclosed tool-use tokens. Attribute
	// reasoning to output only when the complete disclosed counters agree.
	if total := usageCounter(reportedTotal); total != nil {
		if prompt != nil && *prompt > *total {
			prompt = nil
		}
		if output != nil && (*output > *total || prompt != nil && *output > *total-*prompt) {
			output = nil
		}
		if prompt != nil && reasoning != nil {
			remaining := *total - *prompt
			if output != nil {
				remaining -= *output
			}
			if *reasoning == remaining {
				n := *total - *prompt
				output = &n
			}
		}
	}
	s.usage = newUsage(prompt, output, nil)
	if s.usage == nil {
		return nil
	}
	details := map[string]json.RawMessage{}
	if cached := fields["cachedContentTokenCount"]; len(cached) != 0 {
		details["cached_tokens"] = cached
	}
	s.usage.Raw, _ = json.Marshal(struct {
		*Usage
		Details map[string]json.RawMessage `json:"prompt_tokens_details,omitempty"`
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
