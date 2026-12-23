// Package textstream is an internal, server-credential-only AICost text SSE
// transport. It does not authenticate end users, reserve/settle a wallet, or
// expose an HTTP handler. Callers must validate the published model, request
// fields, ownership and reservation before invoking either stream method.
package textstream

import (
	"ai-drama-studio-server/internal/upstream"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"ai-drama-studio-server/internal/requestlimit"
)

const (
	DefaultTokenEnv  = "AICOST_API_KEY"
	trustedOrigin    = "https://www.aicost.me"
	chatPath         = "/v1/chat/completions"
	maxRequestBytes  = requestlimit.GenerationBytes
	maxResponseBytes = 8 << 20
	maxFrameBytes    = 256 << 10
	requestTimeout   = 120 * time.Second
)

var (
	ErrCredential         = errors.New("textstream credential unavailable or invalid")
	ErrRequest            = errors.New("textstream request invalid or too large")
	ErrTransport          = errors.New("textstream upstream transport failed")
	ErrStatus             = errors.New("textstream upstream status unsuccessful")
	ErrProtocolConversion = errors.New("textstream upstream protocol conversion not implemented")
	ErrResponse           = errors.New("textstream upstream stream invalid, incomplete or too large")
	ErrTerminalResponse   = errors.New("textstream upstream confirmed terminal error")
	ErrDelivery           = errors.New("textstream downstream delivery failed")
)

// Usage is only collected from an upstream usage event, never estimated from
// delivered characters. A completed stream without Usage still needs review.
type Usage struct {
	PromptTokens     int64           `json:"prompt_tokens"`
	CompletionTokens int64           `json:"completion_tokens"`
	TotalTokens      int64           `json:"total_tokens"`
	Raw              json.RawMessage `json:"-"`
}

// Result is conservative: Complete means the protocol's terminal event was
// recognized, the upstream body ended normally, and delivery succeeded. A caller must
// additionally require Usage != nil and its model-specific billing validation
// before settlement. Every error and incomplete delivery leaves Complete false.
// RequestID identifies the AICost ledger entry even when delivery fails.
type Result struct {
	Complete    bool
	Usage       *Usage
	Frames      int
	RequestID   string
	Diagnostic  string // fixed internal code; never contains response text
	HTTPStatus  int    // unsuccessful HTTP status, never body or headers
	FailureCode string // allowlisted provider error code only
}

var requestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

func (c *Client) String() string   { return "textstream.Client(redacted)" }
func (c *Client) GoString() string { return c.String() }

// NewFromEnv reads a server-side token. Neither the origin nor Authorization
// header can be supplied by a client request. Empty name uses AICOST_API_KEY.
func NewFromEnv(name string) (*Client, error) {
	if name == "" {
		name = DefaultTokenEnv
	}
	return NewClient(os.Getenv(name))
}

// NewClient uses a server-configured token with the fixed production origin.
func NewClient(token string, wrap ...func(http.RoundTripper) http.RoundTripper) (*Client, error) {
	c, err := newClient(trustedOrigin, token)
	if err == nil && len(wrap) > 0 {
		c.http.Transport = wrap[0](c.http.Transport)
	}
	return c, err
}

// newClient permits a different origin solely for same-package httptest tests.
func newClient(origin, token string) (*Client, error) {
	if token == "" || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\x00") {
		return nil, ErrCredential
	}
	for _, r := range token {
		if r <= 0x20 || r == 0x7f {
			return nil, ErrCredential
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	// Some reasoning models take longer than 15 seconds to send headers.
	// The total request still has the separate 120-second deadline.
	transport.ResponseHeaderTimeout = 45 * time.Second
	return &Client{endpoint: origin, token: token, http: &http.Client{
		Timeout: requestTimeout, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Stream posts a server-assembled OpenAI-compatible JSON request to one fixed
// upstream path. emit gets each original, complete SSE frame verbatim in
// order. Its byte slice is only valid during the call; copy if retaining it.
// The transport may reconnect once before submission, never after uncertainty.
func (c *Client) Stream(ctx context.Context, body []byte, emit func([]byte) error) (Result, error) {
	var unknown Result
	if c == nil || c.http == nil || c.token == "" {
		return unknown, ErrCredential
	}
	if emit == nil || len(body) == 0 || len(body) > maxRequestBytes || !json.Valid(body) {
		return unknown, ErrRequest
	}
	var request struct {
		Model    string            `json:"model"`
		Stream   bool              `json:"stream"`
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &request) != nil || request.Model == "" || len(request.Model) > 200 || !request.Stream || len(request.Messages) == 0 {
		return unknown, ErrRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+chatPath, bytes.NewReader(body))
	if err != nil {
		return unknown, ErrRequest
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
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
		unknown.HTTPStatus = resp.StatusCode
		return unknown, ErrStatus
	}
	if !strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "text/event-stream") {
		return unknown, ErrResponse
	}
	if resp.ContentLength > maxResponseBytes {
		return unknown, ErrResponse
	}
	reader := bufio.NewReader(io.LimitReader(resp.Body, maxResponseBytes+1))
	var frame []byte
	var total int64
	var usage *Usage
	var done bool
	var frames int
	for {
		line, readErr := reader.ReadBytes('\n')
		total += int64(len(line))
		if total > maxResponseBytes || len(frame)+len(line) > maxFrameBytes {
			return unknown, ErrResponse
		}
		if len(line) > 0 {
			frame = append(frame, line...)
			if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
				if done {
					return unknown, ErrResponse
				}
				isDone, eventUsage, parseErr := parseFrame(frame)
				if parseErr != nil {
					if code := terminalChatError(frame); code != "" {
						unknown.FailureCode, unknown.Frames = code, frames
						return unknown, ErrTerminalResponse
					}
					return unknown, ErrResponse
				}
				if eventUsage != nil {
					if usage != nil {
						return unknown, ErrResponse
					}
					usage = eventUsage
				}
				if err := emit(frame); err != nil {
					return unknown, ErrDelivery
				}
				frames++
				done = isDone
				frame = nil
			}
		}
		if readErr != nil {
			if readErr != io.EOF || len(frame) != 0 || !done {
				return unknown, ErrResponse
			}
			return Result{Complete: true, Usage: usage, Frames: frames, RequestID: unknown.RequestID}, nil
		}
	}
}

func terminalChatError(frame []byte) string {
	var data []byte
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("data:")) {
			data = append(data, bytes.TrimSpace(line[5:])...)
			data = append(data, '\n')
		}
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return ""
	}
	switch payload.Error.Code {
	case "content_policy_violation", "content_filter", "invalid_request_error", "invalid_parameter", "model_not_found", "insufficient_quota", "rate_limit_exceeded":
		return payload.Error.Code
	}
	return ""
}

func parseFrame(frame []byte) (bool, *Usage, error) {
	var data []byte
	var event string
	for _, raw := range bytes.Split(frame, []byte{'\n'}) {
		line := bytes.TrimSuffix(raw, []byte{'\r'})
		if bytes.HasPrefix(line, []byte("event:")) {
			event = strings.TrimSpace(string(line[6:]))
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(line[5:], []byte{' '})...)
		}
	}
	if event == "error" || event == "result" {
		return false, nil, ErrResponse
	}
	if len(data) == 0 {
		return false, nil, nil
	} // comments and heartbeats
	if bytes.Equal(data, []byte("[DONE]")) {
		return true, nil, nil
	}
	if !json.Valid(data) {
		return false, nil, ErrResponse
	}
	var payload struct {
		Error json.RawMessage `json:"error"`
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(data, &payload) != nil || len(payload.Error) > 0 && string(payload.Error) != "null" {
		return false, nil, ErrResponse
	}
	if len(payload.Usage) == 0 || string(payload.Usage) == "null" {
		return false, nil, nil
	}
	var counts struct {
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
		Total      *int64 `json:"total_tokens"`
	}
	if json.Unmarshal(payload.Usage, &counts) != nil || counts.Prompt == nil || counts.Completion == nil || counts.Total == nil ||
		*counts.Prompt < 0 || *counts.Completion < 0 || *counts.Total < 0 || *counts.Prompt > *counts.Total || *counts.Completion > *counts.Total {
		return false, nil, ErrResponse
	}
	return false, &Usage{
		PromptTokens: *counts.Prompt, CompletionTokens: *counts.Completion, TotalTokens: *counts.Total,
		Raw: payload.Usage,
	}, nil
}
