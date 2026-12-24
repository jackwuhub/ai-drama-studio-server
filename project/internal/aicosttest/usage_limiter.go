package aicosttest

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"ai-drama-studio-server/internal/upstream"
)

// ErrUsageRateLimited is safe to log; it never contains request IDs or credentials.
// Callers should defer reconciliation rather than retrying within the same pass.
var ErrUsageRateLimited = upstream.ErrUsageRateLimited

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
// Legacy reads remain serial through pagination. The settlement lane paces GET
// starts independently; an upstream cooldown applies to both lanes.
var sharedUsageLimiter usageLimiter

type usageLimiter struct {
	mu   sync.Mutex
	busy bool
	next time.Time
	// Only the ordinary settlement worker uses the faster start-time gate.
	// Both lanes honor the same upstream cooldown, across credentials.
	billingNext  time.Time
	blockedUntil time.Time
	strikes      uint
	interval     time.Duration // zero selects the production default
}

func (l *usageLimiter) claim(now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy || now.Before(l.next) || now.Before(l.blockedUntil) {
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
	for {
		l.mu.Lock()
		if time.Now().Before(l.blockedUntil) {
			l.mu.Unlock()
			return ErrUsageRateLimited
		}
		delay := time.Until(l.next)
		l.mu.Unlock()
		if delay <= 0 {
			return ctx.Err()
		}
		if err := waitUsageSlot(ctx, delay); err != nil {
			return err
		}
	}
}

const billingUsageSpacing = 50 * time.Millisecond // 20 GET starts/sec/process, including pagination.

func (l *usageLimiter) waitBilling(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		if now.Before(l.blockedUntil) {
			l.mu.Unlock()
			return ErrUsageRateLimited
		}
		delay := l.billingNext.Sub(now)
		if delay <= 0 {
			l.billingNext = now.Add(billingUsageSpacing)
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		if err := waitUsageSlot(ctx, delay); err != nil {
			return err
		}
	}
}

func waitUsageSlot(ctx context.Context, delay time.Duration) error {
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
	if l.recordCooldown(now, err) && l.blockedUntil.After(l.next) {
		l.next = l.blockedUntil
	}
}

func (l *usageLimiter) billingResult(now time.Time, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recordCooldown(now, err)
}

// Caller holds mu. Concurrent responses from the same wave must not
// multiply the backoff or let a late success clear an active cooldown.
func (l *usageLimiter) recordCooldown(now time.Time, err error) bool {
	var limited *usageRateLimitError
	if errors.As(err, &limited) {
		if now.Before(l.blockedUntil) {
			if until := now.Add(limited.retryAfter); until.After(l.blockedUntil) {
				l.blockedUntil = until
			}
			return true
		}
		delay := 30 * time.Second * time.Duration(1<<min(l.strikes, 4))
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
		if limited.retryAfter > delay {
			delay = limited.retryAfter
		}
		l.blockedUntil = now.Add(delay)
		if l.strikes < 4 {
			l.strikes++
		}
		return true
	} else if err == nil && !now.Before(l.blockedUntil) {
		l.strikes = 0
	}
	return false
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
