package textstream

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

type requestGateTransport func(*http.Request) (*http.Response, error)

func (f requestGateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRequestGateObserves429AfterExistingDialReconnect(t *testing.T) {
	var sequence []string
	ctx := WithRequestGate(t.Context(), RequestGate{
		BeforeAttempt: func(context.Context) error {
			sequence = append(sequence, "permit")
			return nil
		},
		Observe429: func(_ context.Context, delay time.Duration) {
			sequence = append(sequence, "observe")
			if delay != 7*time.Second {
				t.Errorf("Retry-After=%s", delay)
			}
		},
	})
	attempts := 0
	c := &Client{http: &http.Client{Transport: requestGateTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		attempts++
		sequence = append(sequence, "http")
		if got, err := io.ReadAll(req.Body); err != nil || string(got) != "payload" || req.GetBody != nil {
			t.Fatalf("attempt=%d body=%q err=%v", attempts, got, err)
		}
		if attempts == 1 {
			httptrace.ContextClientTrace(req.Context()).GetConn("example.invalid")
			return nil, &net.OpError{Op: "dial", Err: errors.New("dial failed")}
		}
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"7"}}, Body: io.NopCloser(strings.NewReader("limited"))}, nil
	})}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	resp, _, err := c.doText(req, true)
	if err != nil || resp == nil || resp.StatusCode != 429 {
		t.Fatalf("response=%v err=%v", resp, err)
	}
	resp.Body.Close()
	if got := strings.Join(sequence, " "); got != "permit http permit http observe" || attempts != 2 {
		t.Fatalf("sequence=%q attempts=%d", got, attempts)
	}
}

func TestRejectedRequestGateErrorIsNotSent(t *testing.T) {
	denied := errors.New("private quota diagnostic")
	for _, reconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "initial", true: "reconnect"}[reconnect], func(t *testing.T) {
			permits, attempts := 0, 0
			ctx := WithRequestGate(t.Context(), RequestGate{BeforeAttempt: func(context.Context) error {
				permits++
				if reconnect && permits == 1 {
					return nil
				}
				return denied
			}})
			c := &Client{http: &http.Client{Transport: requestGateTransport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				attempts++
				httptrace.ContextClientTrace(req.Context()).GetConn("example.invalid")
				return nil, &net.OpError{Op: "dial", Err: errors.New("dial failed")}
			})}}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid", strings.NewReader("payload"))
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = c.doText(req, true)
			err = transportFailure(err)
			wantAttempts := 0
			if reconnect {
				wantAttempts = 1
			}
			if !errors.Is(err, denied) || !errors.Is(err, ErrNotSent) || !errors.Is(err, ErrTransport) || strings.Contains(err.Error(), denied.Error()) || permits != wantAttempts+1 || attempts != wantAttempts {
				t.Fatalf("err=%v permits=%d attempts=%d", err, permits, attempts)
			}
		})
	}
}

func TestRetryAfterDuration(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", 0}, {"garbage", 0}, {"+10", 0}, {"0", 0}, {" 12 ", 12 * time.Second},
		{now.Add(-time.Second).Format(http.TimeFormat), 0},
		{now.Add(42 * time.Second).Format(http.TimeFormat), 42 * time.Second},
		{"99999999999999999999999999", time.Duration(math.MaxInt64)},
	} {
		if got := retryAfterDuration(tc.value, now); got != tc.want {
			t.Errorf("retryAfterDuration(%q)=%s want %s", tc.value, got, tc.want)
		}
	}
}
