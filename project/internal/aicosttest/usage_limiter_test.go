package aicosttest

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUsageLimiterSharedClientsFailFastAndHonor429(t *testing.T) {
	var calls atomic.Int32
	client := testUsageClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	other := *client
	_, err := client.ReconcileUsage(t.Context(), "req_one", "model-one")
	if !errors.Is(err, ErrUsageRateLimited) || !errors.Is(err, ErrStatus) {
		t.Fatalf("429 classification lost: %v", err)
	}
	if delay, upstream := UsageRetryAfter(err); !upstream || delay != 120*time.Second {
		t.Fatalf("upstream retry delay lost: %v %v", delay, upstream)
	}
	if _, upstream := UsageRetryAfter(ErrUsageRateLimited); upstream {
		t.Fatal("local throttling incorrectly classified as upstream 429")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, err := other.ReconcileUsage(t.Context(), "req_two", "model-one")
			if !errors.Is(err, ErrUsageRateLimited) {
				t.Errorf("concurrent call did not defer: %v", err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 || time.Until(client.usage.next) < 119*time.Second {
		t.Fatalf("cooldown bypassed: calls=%d remaining=%v", calls.Load(), time.Until(client.usage.next))
	}
}

func TestUsageLimiterBackoffRecoveryAndCancellation(t *testing.T) {
	l := &usageLimiter{}
	now := time.Now()
	for i, delay := range []time.Duration{30, 60, 120, 240, 300, 300} {
		l.result(now, &usageRateLimitError{})
		if got := l.next.Sub(now); got != delay*time.Second {
			t.Fatalf("strike %d: %v", i, got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(l.wait(ctx), context.Canceled) {
		t.Fatal("pagination wait ignored cancellation")
	}
	l.result(now, nil)
	if l.strikes != 0 || l.next.Sub(now) != 2*time.Second {
		t.Fatal("successful GET did not restore normal spacing")
	}
	if err := l.claim(now); !errors.Is(err, ErrUsageRateLimited) {
		t.Fatal("spacing gate ignored")
	}
	if err := l.claim(now.Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(l.claim(now.Add(time.Hour)), ErrUsageRateLimited) {
		t.Fatal("inflight query not serialized")
	}
	l.release()
}

func TestRetryAfterBounds(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for raw, want := range map[string]time.Duration{
		"bad": 0, "-1": 0, "0": 0, "90": 90 * time.Second,
		"999999999": 24 * time.Hour,
		now.Add(time.Minute).Format(http.TimeFormat): time.Minute,
	} {
		if got := parseRetryAfter(raw, now); got != want {
			t.Errorf("Retry-After %q: %v != %v", raw, got, want)
		}
	}
}
