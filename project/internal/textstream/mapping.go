package textstream

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/channelmap"
)

func hasTextMapping(ctx context.Context) bool {
	_, ok := channelmap.From(ctx)
	return ok
}

func mappedTextRequest(ctx context.Context, path string, body []byte) ([]byte, error) {
	m, ok := channelmap.From(ctx)
	if !ok {
		return body, nil
	}
	if path == responsesPath && m.Request["store"] != "" && m.Request["store"] != "store" {
		return nil, ErrRequest // retain the stateless protocol contract
	}
	if m.SubmitPath != "" {
		protocolPath, _, _ := strings.Cut(path, "?")
		if m.SubmitPath != protocolPath {
			return nil, ErrRequest
		}
	}
	mapped, err := m.RequestBody(body)
	if err != nil || len(mapped) > maxRequestBytes {
		return nil, ErrRequest
	}
	return mapped, nil
}

func mappedTextJSON(m channelmap.Config, path string, payload []byte) ([]byte, error) {
	var native []string
	switch {
	case path == responsesPath:
		native = []string{"type", "response", "output", "output_index", "content_index", "item", "item_id", "part", "delta", "text", "sequence_number", "created_at", "incomplete_details", "previous_response_id"}
	case path == messagesPath:
		native = []string{"type", "role", "content", "message", "content_block", "index", "delta", "stop_reason", "stop_sequence"}
	case strings.HasPrefix(path, "/v1beta/models/"):
		native = []string{"candidates", "promptFeedback", "usageMetadata", "modelVersion", "responseId"}
	case path == chatPath:
		native = []string{"created", "service_tier", "system_fingerprint"}
	}
	if !utf8.Valid(payload) {
		return nil, ErrResponse
	}
	m.Statuses = nil // task status aliases never rewrite native text terminal evidence
	mapped, err := m.ResponseBodyWithFields(payload, false, native...)
	if err != nil || len(mapped) > maxResponseBytes {
		return nil, ErrResponse
	}
	return mapped, nil
}

func mappedTextStream(ctx context.Context, path string, r io.Reader) io.Reader {
	m, ok := channelmap.From(ctx)
	if !ok || len(m.Submit) == 0 {
		return r
	}
	return &mappedEventReader{source: bufio.NewReader(io.LimitReader(r, maxResponseBytes+1)), mapping: m, path: path}
}

// mappedEventReader maps only complete SSE data payloads, with separate bounds
// on original wire bytes and mapped bytes (checked by the protocol readers).
// No goroutine or buffering the entire response; comments/terminal markers
// and the event kind remain untouched.
type mappedEventReader struct {
	source  *bufio.Reader
	mapping channelmap.Config
	path    string
	read    int
	pending []byte
}

func (r *mappedEventReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		var frame []byte
		for {
			line, err := r.source.ReadSlice('\n')
			r.read += len(line)
			if r.read > maxResponseBytes || len(frame)+len(line) > maxFrameBytes {
				return 0, ErrResponse
			}
			if err != nil && err != bufio.ErrBufferFull {
				if err == io.EOF && (len(frame) != 0 || len(line) != 0) {
					return 0, ErrResponse // incomplete frame, not a clean EOF
				}
				return 0, err
			}
			frame = append(frame, line...)
			if err == nil && (bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n"))) {
				// Check that this is a blank *line*, not just the final
				// fragment of a long line returned by ReadSlice.
				before := len(frame) - len(line)
				if before == 0 || frame[before-1] == '\n' {
					break
				}
			}
		}
		var data, rest []byte
		for _, line := range bytes.SplitAfter(frame, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("data:")) {
				if data != nil {
					data = append(data, '\n')
				}
				value := bytes.TrimSuffix(bytes.TrimSuffix(line[5:], []byte("\n")), []byte("\r"))
				data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
			} else if len(bytes.TrimSpace(line)) != 0 {
				rest = append(rest, line...)
			}
		}
		r.pending = frame
		if len(data) != 0 && !bytes.Equal(data, []byte("[DONE]")) {
			mapped, err := mappedTextJSON(r.mapping, r.path, data)
			if err != nil {
				return 0, err
			}
			if !bytes.Equal(mapped, data) {
				r.pending = append(rest, "data: "...)
				r.pending = append(r.pending, mapped...)
				r.pending = append(r.pending, '\n', '\n')
			}
		}
	}
	n := copy(dst, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
