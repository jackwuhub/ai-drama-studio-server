// aicost-text-test is a deliberately opt-in, single-request paid text probe.
// Review the model's price before running it. Example (never run by tests):
// AICOST_PAID_TEST_RUN=1 AICOST_TEST_MODEL=<explicit-cheap-model> AICOST_TOKEN=<secret> go run ./cmd/aicost-text-test
// It does not read configuration files, print model output, or retry a POST.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	endpoint         = "https://www.aicost.me/v1/chat/completions"
	maxResponseBytes = 1 << 20
)

var errProbe = errors.New("AICost text probe failed (details redacted)")

func main() {
	if err := run(context.Background(), os.Getenv, nil, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, errProbe)
		os.Exit(1)
	}
}

// run accepts a transport solely so offline tests can intercept the fixed URL.
func run(ctx context.Context, getenv func(string) string, transport http.RoundTripper, output io.Writer) error {
	if getenv("AICOST_PAID_TEST_RUN") != "1" {
		return errors.New("paid AICost text probe disabled")
	}
	token, model := getenv("AICOST_TOKEN"), getenv("AICOST_TEST_MODEL")
	if !safeIdentifier(token, 4096) || !safeIdentifier(model, 200) {
		return errProbe
	}
	body, err := json.Marshal(struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Stream        bool `json:"stream"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		MaxTokens int `json:"max_tokens"`
	}{Model: model, Messages: []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}{{Role: "user", Content: "Invent a name for a tiny fictional blue planet. Answer in five words or fewer."}}, Stream: true, StreamOptions: struct {
		IncludeUsage bool `json:"include_usage"`
	}{true}, MaxTokens: 32})
	if err != nil {
		return errProbe
	}
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errProbe
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if transport == nil {
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.Proxy = nil
		base.ResponseHeaderTimeout = 10 * time.Second
		transport = base
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req) // exactly one POST; no automatic retry on a fresh request body
	if err != nil {
		return errProbe
	}
	defer resp.Body.Close()
	// The only diagnostics are bounded numeric status and boolean presence flags.
	status := resp.StatusCode
	if status < 100 || status > 599 {
		return errProbe
	}
	requestIDPresent := resp.Header.Get("X-Oneapi-Request-Id") != ""
	usagePresent := false
	valid := false
	if status == http.StatusOK && strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "text/event-stream") && resp.ContentLength <= maxResponseBytes {
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		if readErr == nil && len(data) <= maxResponseBytes {
			usagePresent, valid = inspectStream(data)
		}
	}
	fmt.Fprintf(output, "aicost-text-test status=%d usage=%t request_id=%t\n", status, usagePresent, requestIDPresent)
	if !valid {
		return errProbe
	}
	return nil
}

func safeIdentifier(s string, max int) bool {
	if len(s) == 0 || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func inspectStream(data []byte) (bool, bool) {
	// Delimit complete SSE events only; never retain or log response content.
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasSuffix(normalized, []byte("\n\n")) {
		return false, false
	}
	frames := bytes.Split(normalized[:len(normalized)-2], []byte("\n\n"))
	usage := false
	done := false
	for _, frame := range frames {
		if len(frame) > 64<<10 || done {
			return false, false
		}
		var payload []byte
		for _, line := range bytes.Split(frame, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("event:")) && strings.TrimSpace(string(line[6:])) == "error" {
				return false, false
			}
			if bytes.HasPrefix(line, []byte("data:")) {
				if len(payload) > 0 {
					payload = append(payload, '\n')
				}
				payload = append(payload, bytes.TrimPrefix(line[5:], []byte(" "))...)
			}
		}
		if bytes.Equal(payload, []byte("[DONE]")) {
			done = true
			continue
		}
		if len(payload) == 0 {
			continue
		}
		var event struct {
			Error json.RawMessage `json:"error"`
			Usage json.RawMessage `json:"usage"`
		}
		if json.Unmarshal(payload, &event) != nil || len(event.Error) > 0 && string(event.Error) != "null" {
			return false, false
		}
		if len(event.Usage) > 0 && string(event.Usage) != "null" {
			counts := make(map[string]int64, 3)
			var fields map[string]json.RawMessage
			if json.Unmarshal(event.Usage, &fields) != nil || fields == nil {
				return false, false
			}
			for _, key := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
				if len(fields[key]) == 0 {
					return false, false
				}
				var n int64
				if json.Unmarshal(fields[key], &n) != nil || n < 0 {
					return false, false
				}
				counts[key] = n
			}
			if counts["prompt_tokens"] > counts["total_tokens"] || counts["completion_tokens"] > counts["total_tokens"] {
				return false, false
			}
			usage = true
		}
	}
	return usage, done
}
