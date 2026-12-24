package textstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestTextTransportUsesCallerLifetimeWithoutResponseTimers(t *testing.T) {
	started := make(chan struct{})
	var posts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	})
	transport := c.http.Transport.(*http.Transport)
	if c.http.Timeout != 0 || transport.ResponseHeaderTimeout != 0 || transport.TLSHandshakeTimeout == 0 {
		t.Fatal("text transport must keep handshake safeguards without imposing a response deadline")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Stream(ctx, []byte(validBody), func([]byte) error { return nil })
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream did not receive the request")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrTransport) || errors.Is(err, ErrNotSent) || posts.Load() != 1 {
			t.Fatalf("canceled original must be ambiguous and not retry: %v, posts=%d", err, posts.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("caller cancellation did not stop the transport")
	}
}

func TestStreamRetriesOnlyUndeliveredDial(t *testing.T) {
	for _, tc := range []struct {
		name, path, payload string
		stream              func(*Client, context.Context, []byte, func([]byte) error) (Result, error)
	}{
		{"chat", chatPath, validBody, (*Client).Stream},
		{"messages", messagesPath, claudeBody, (*Client).StreamMessages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials, posts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || len(body) == 0 || r.Method != http.MethodPost || r.URL.Path != tc.path {
					t.Errorf("retry did not send the original endpoint and payload: %s %s %v", r.Method, r.URL.Path, err)
				}
				w.Header().Set("X-Oneapi-Request-Id", "single-post")
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.path == chatPath {
					fmt.Fprint(w, "data: [DONE]\n\n")
					return
				}
				fmt.Fprint(w, messagesPrefix()+messagesEvent("message_delta", msgDelta)+messagesEvent("message_stop", ""))
			})
			transport := c.http.Transport.(*http.Transport)
			dial := transport.DialContext
			transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if dials.Add(1) == 1 {
					return nil, &net.OpError{Op: "dial", Err: errors.New("private diagnostic")}
				}
				return dial(ctx, network, addr)
			}
			got, err := tc.stream(c, t.Context(), []byte(tc.payload), func([]byte) error { return nil })
			if got.RequestID != "single-post" || dials.Load() != 2 || posts.Load() != 1 || err != nil || !got.Complete {
				t.Fatalf("result=%+v err=%v dials=%d posts=%d", got, err, dials.Load(), posts.Load())
			}
		})
	}
}

func TestStreamDoesNotRetryAfterConnectionOrRepeatDial(t *testing.T) {
	for _, send := range []bool{false, true} {
		t.Run(fmt.Sprint(send), func(t *testing.T) {
			var dials, posts atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close() // Accepted the request; close before response headers.
			})
			transport := c.http.Transport.(*http.Transport)
			dial := transport.DialContext
			transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				if !send {
					return nil, &net.OpError{Op: "dial", Err: errors.New("private diagnostic")}
				}
				return dial(ctx, network, addr)
			}
			got, _, err := stream(c)
			if !errors.Is(err, ErrTransport) || errors.Is(err, ErrNotSent) == send || got.RequestID != "" || (send && (dials.Load() != 1 || posts.Load() != 1)) ||
				(!send && (dials.Load() != 2 || posts.Load() != 0 || got.Diagnostic != "transport_failed_after_dial_retry")) {
				t.Fatalf("result=%+v err=%v dials=%d posts=%d", got, err, dials.Load(), posts.Load())
			}
		})
	}
}

func TestStreamingReconnectStillLeavesSecondPostAmbiguous(t *testing.T) {
	var posts, dials atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	})
	transport := c.http.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return nil, &net.OpError{Op: "dial", Err: errors.New("private diagnostic")}
		}
		return dial(ctx, network, addr)
	}
	_, _, err := stream(c)
	if !errors.Is(err, ErrTransport) || errors.Is(err, ErrNotSent) || dials.Load() != 2 || posts.Load() != 1 {
		t.Fatalf("err=%v dials=%d posts=%d", err, dials.Load(), posts.Load())
	}
}

func TestNonStreamingPreSendFailureDoesNotReconnect(t *testing.T) {
	var dials atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected POST") })
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		return nil, &net.OpError{Op: "dial", Err: errors.New("private diagnostic")}
	}
	body := []byte(`{"model":"x","messages":[{"role":"user","content":"test"}],"stream":false}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Native(ctx, body, false, false, func([]byte) error { return nil }); !errors.Is(err, ErrNotSent) || dials.Load() != 0 {
		t.Fatalf("pre-canceled: err=%v dials=%d", err, dials.Load())
	}
	if _, err := c.Native(t.Context(), body, false, false, func([]byte) error { return nil }); !errors.Is(err, ErrNotSent) || dials.Load() != 1 {
		t.Fatalf("dial failed: err=%v dials=%d", err, dials.Load())
	}
}
