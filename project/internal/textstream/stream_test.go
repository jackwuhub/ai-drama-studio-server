package textstream

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/upstream"
)

const validBody = `{"model":"approved-model","stream":true,"messages":[{"role":"user","content":"hello"}],"stream_options":{"include_usage":true}}`

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL, "server-secret")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func stream(c *Client) (Result, string, error) {
	var output strings.Builder
	result, err := c.Stream(context.Background(), []byte(validBody), func(frame []byte) error {
		_, e := output.Write(frame)
		return e
	})
	return result, output.String(), err
}

func TestVerbatimFramesAndUsageTail(t *testing.T) {
	const usage = `{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5,"prompt_tokens_details":{"cached_tokens":1}}`
	const original = ": ping\r\n\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\r\n\r\ndata: {\"choices\":[],\"usage\":" + usage + "}\n\ndata: [DONE]\n\n"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != chatPath || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer server-secret" ||
			r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid fixed-path request")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Oneapi-Request-Id", "req_123")
		fmt.Fprint(w, original)
	})
	result, got, err := stream(c)
	if err != nil || !result.Complete || result.Frames != 4 || result.RequestID != "req_123" || got != original ||
		result.Usage == nil || result.Usage.PromptTokens != 3 || result.Usage.CompletionTokens != 2 || result.Usage.TotalTokens != 5 || string(result.Usage.Raw) != usage {
		t.Fatalf("result=%+v output=%q err=%v", result, got, err)
	}
}

func TestLedgerRequestIDCapturedBeforeIncompleteBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Oneapi-Request-Id", "ledger-early")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\n")
	})
	var got string
	ctx := upstream.WithLedgerRequestObserver(t.Context(), func(id string) { got = id })
	result, err := c.Stream(ctx, []byte(validBody), func([]byte) error {
		if got != "ledger-early" {
			t.Fatalf("body delivered before recording header: %q", got)
		}
		return nil
	})
	if !errors.Is(err, ErrResponse) || result.RequestID != "ledger-early" || got != result.RequestID {
		t.Fatalf("result=%+v err=%v captured=%q", result, err, got)
	}
}

func TestStreamAcceptancePrecedesForwardingAndDoesNotCompletePartialOutput(t *testing.T) {
	const delta = "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set(upstream.LedgerRequestIDHeader, "ledger-early")
		fmt.Fprint(w, ": ping\n\ndata: {\"choices\":[]}\n\n"+delta+delta)
	})
	var id string
	var accepted int
	ctx := upstream.WithLedgerRequestObserver(t.Context(), func(requestID string) { id = requestID })
	ctx = WithStreamAccepted(ctx, func() {
		if id != "ledger-early" {
			t.Fatalf("acceptance before Request ID: %q", id)
		}
		accepted++
	})
	result, err := c.Stream(ctx, []byte(validBody), func(frame []byte) error {
		if string(frame) == delta && accepted != 1 || string(frame) != delta && accepted != 0 {
			t.Fatalf("acceptance=%d while forwarding %q", accepted, frame)
		}
		return nil
	})
	if accepted != 1 || result.Complete || !errors.Is(err, ErrResponse) {
		t.Fatalf("partial stream accepted=%d complete=%t err=%v", accepted, result.Complete, err)
	}
}

func TestIncompleteAndUnknownCannotSettle(t *testing.T) {
	tests := []struct {
		name, body string
		want       error
	}{
		{"disconnect without done", "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n", ErrResponse},
		{"truncated done", "data: [DONE]\n", ErrResponse},
		{"reserved result event", "event: result\ndata: {}\n\ndata: [DONE]\n\n", ErrResponse},
		{"malformed usage", "data: {\"usage\":{\"prompt_tokens\":1}}\n\ndata: [DONE]\n\n", ErrResponse},
		{"null token count", "data: {\"usage\":{\"prompt_tokens\":null,\"completion_tokens\":1,\"total_tokens\":1}}\n\ndata: [DONE]\n\n", ErrResponse},
		{"error event", "event: error\ndata: {\"error\":\"server-secret\"}\n\n", ErrResponse},
		{"after done", "data: [DONE]\n\ndata: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n", ErrResponse},
		{"conflicting usage frames", "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1,\"total_tokens\":3}}\n\ndata: [DONE]\n\n", ErrResponse},
		{"repeated usage frames", "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: [DONE]\n\n", ErrResponse},
		{"oversized", strings.Repeat("x", maxResponseBytes+1), ErrResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, tt.body)
			})
			result, _, err := stream(c)
			if !errors.Is(err, tt.want) || result.Complete || result.Usage != nil || strings.Contains(fmt.Sprint(err), "server-secret") {
				t.Fatalf("unexpected completion or unredacted error: %+v %v", result, err)
			}
		})
	}
}

func TestCompleteWithoutUsageStillNeedsReview(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	})
	result, _, err := stream(c)
	if err != nil || !result.Complete || result.Usage != nil {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestBrokenConnectionAfterUsageRemainsUnknown(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", "9999")
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n")
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	result, got, err := stream(c)
	if !errors.Is(err, ErrResponse) || result.Complete || result.Usage != nil || !strings.Contains(got, "usage") {
		t.Fatalf("broken upstream settled or lost streamed frames: %+v %q %v", result, got, err)
	}
}

func TestErrorStatusRedirectAndDelivery(t *testing.T) {
	var calls int
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Location", "http://attacker.invalid/secret")
		w.WriteHeader(http.StatusTemporaryRedirect)
		fmt.Fprint(w, `{"secret":"server-secret"}`)
	})
	result, _, err := stream(c)
	if !errors.Is(err, ErrStatus) || calls != 1 || result.Complete || strings.Contains(err.Error(), "server-secret") {
		t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
	}
	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Oneapi-Request-Id", "req_delivery")
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\ndata: [DONE]\n\n")
	})
	result, err = c.Stream(context.Background(), []byte(validBody), func([]byte) error { return errors.New("client-secret") })
	if !errors.Is(err, ErrDelivery) || result.Complete || result.Usage != nil || result.RequestID != "req_delivery" || strings.Contains(err.Error(), "client-secret") {
		t.Fatalf("delivery uncertainty: %+v %v", result, err)
	}
}

func TestRequestBoundsAndTimeout(t *testing.T) {
	for _, token := range []string{"", " space", "bad\r\nInjected: true"} {
		if _, err := newClient(trustedOrigin, token); !errors.Is(err, ErrCredential) {
			t.Fatalf("accepted token %q", token)
		}
	}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid request reached upstream") })
	for _, body := range []string{"{}", `{"model":"x","stream":false,"messages":[{}]}`, strings.Repeat("x", maxRequestBytes+1)} {
		_, err := c.Stream(context.Background(), []byte(body), func([]byte) error { return nil })
		if !errors.Is(err, ErrRequest) {
			t.Fatalf("accepted %d-byte request: %v", len(body), err)
		}
	}
	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result, err := c.Stream(ctx, []byte(validBody), func([]byte) error { return nil })
	if !errors.Is(err, ErrResponse) || result.Complete {
		t.Fatalf("timeout: %+v %v", result, err)
	}
}
