package xiaoxiao

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBillingConcurrent = 100
	defaultBillingDelay  = time.Minute
	maxBillingDelay      = 24 * time.Hour
)

var (
	ErrBillingBusy      = errors.New("xiaoxiao billing lookup capacity reached")
	ErrBillingRateLimit = errors.New("xiaoxiao billing lookup temporarily rate limited")
)

// BillingRateLimitError describes an upstream 429 or a local cooldown from a
// previous 429. RetryAfter is relative to when this error was returned.
type BillingRateLimitError struct {
	RetryAfter time.Duration
}

func (*BillingRateLimitError) Error() string { return ErrBillingRateLimit.Error() }
func (*BillingRateLimitError) Unwrap() error { return ErrBillingRateLimit }

// panelBillingLane limits only new billing evidence and status calls. It is
// purposely nonblocking and local to the client, not a distributed job lease.
type panelBillingLane struct {
	mu            sync.Mutex
	inFlight      int
	cooldownUntil time.Time
}

func (l *panelBillingLane) acquire(now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if after := l.cooldownUntil.Sub(now); after > 0 {
		return &BillingRateLimitError{RetryAfter: after}
	}
	if l.inFlight >= maxBillingConcurrent {
		return ErrBillingBusy
	}
	l.inFlight++
	return nil
}

func (l *panelBillingLane) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inFlight--
}

func (l *panelBillingLane) observe429(now time.Time, header string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	until := now.Add(billingRetryAfter(now, header))
	if until.After(l.cooldownUntil) {
		l.cooldownUntil = until
	}
	return &BillingRateLimitError{RetryAfter: l.cooldownUntil.Sub(now)}
}

func billingRetryAfter(now time.Time, header string) time.Duration {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 64); err == nil && seconds > 0 {
		return time.Duration(min(seconds, uint64(maxBillingDelay/time.Second))) * time.Second
	}
	if date, err := http.ParseTime(header); err == nil && date.After(now) {
		return min(date.Sub(now), maxBillingDelay)
	}
	return defaultBillingDelay
}
