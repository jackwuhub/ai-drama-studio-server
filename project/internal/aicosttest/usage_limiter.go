package aicosttest

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// ErrUsageRateLimited is safe to log; it never contains request IDs or credentials.
// Callers should defer reconciliation rather than retrying within the same pass.
var ErrUsageRateLimited = errors.New("usage ledger query deferred by rate limit")

// UsageRetryAfter separates an upstream 429 from the in-process gate. A zero
// delay with upstream=true means the response supplied no valid Retry-After.
func UsageRetryAfter(err error) (delay time.Duration, upstream bool) {
	var limited *usageRateLimitError
	if errors.As(err, &limited) {
		return limited.retryAfter, true
	}
	return 0, false
}

type usageRateLimitError struct{ retryAfter time.Duration }

func (*usageRateLimitError) Error() string { return ErrUsageRateLimited.Error() }
func (*usageRateLimitError) Is(target error) bool {
	return target == ErrUsageRateLimited || target == ErrStatus
}

// Shared across clients and scopes: the provider may enforce account/IP limits.
// One reconciliation owns the gate through pagination, with spacing per GET.
// Competing jobs fail fast, leaving the scheduler's cursor to provide fairness.
var sharedUsageLimiter usageLimiter

type usageLimiter struct {
	mu       sync.Mutex
	busy     bool
	next     time.Time
	strikes  uint
	interval time.Duration // zero selects the production default
}

func (l *usageLimiter) claim(now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy || now.Before(l.next) {
		return ErrUsageRateLimited
	}
	l.busy = true
	return nil
}

func (l *usageLimiter) release() {
	l.mu.Lock()
	l.busy = false
	l.mu.Unlock()
}

func (l *usageLimiter) wait(ctx context.Context) error {
	l.mu.Lock()
	delay := time.Until(l.next)
	l.mu.Unlock()
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (l *usageLimiter) result(now time.Time, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	interval := l.interval
	if interval == 0 {
		interval = 2 * time.Second
	}
	l.next = now.Add(interval)
	var limited *usageRateLimitError
	if errors.As(err, &limited) {
		delay := 30 * time.Second * time.Duration(1<<min(l.strikes, 4))
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
		if limited.retryAfter > delay {
			delay = limited.retryAfter
		}
		l.next = now.Add(delay)
		if l.strikes < 4 {
			l.strikes++
		}
	} else if err == nil {
		l.strikes = 0
	}
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil && seconds > 0 {
		// Bound untrusted input before duration arithmetic.
		return time.Duration(min(seconds, 86400)) * time.Second
	}
	if date, err := http.ParseTime(raw); err == nil && date.After(now) {
		return min(date.Sub(now), 24*time.Hour)
	}
	return 0
}
