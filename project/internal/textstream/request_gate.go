package textstream

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RequestGate optionally controls each HTTP attempt and observes upstream 429s.
// A rejected attempt does not reach the transport. Observe429 receives zero
// when Retry-After is missing, invalid, or already elapsed; the caller owns
// the fallback policy. The gate does not cause a retry.
type RequestGate struct {
	BeforeAttempt func(context.Context) error
	Observe429    func(context.Context, time.Duration)
}

type requestGateKey struct{}

// WithRequestGate binds a gate to one logical generation request, including
// any existing, independently proven pre-send reconnect attempt.
func WithRequestGate(ctx context.Context, gate RequestGate) context.Context {
	return context.WithValue(ctx, requestGateKey{}, gate)
}

type requestGateError struct{ cause error }

func (e *requestGateError) Error() string { return "textstream request gate rejected attempt" }
func (e *requestGateError) Unwrap() error { return e.cause }

func retryAfterDuration(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(math.MaxInt64/int64(time.Second)) {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Sub(now)
	}
	return 0
}
