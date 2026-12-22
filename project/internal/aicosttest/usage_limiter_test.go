package aicosttest

import (
	"context"
	"errors"
	"fmt"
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
		// The next strike is a new wave after the previous cooldown.
		now = l.next
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l.result(now, nil)
	if l.strikes != 0 || l.next.Sub(now) != 2*time.Second {
		t.Fatal("successful GET did not restore normal spacing")
	}
	l.blockedUntil = time.Time{} // simulated time has reached the end of the cooldown
	if !errors.Is(l.wait(ctx), context.Canceled) {
		t.Fatal("pagination wait ignored cancellation")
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

func TestBillingUsagePacesOneHundredReadsWithConcurrentReplies(t *testing.T) {
	var active, peak, calls atomic.Int32
	client := testUsageClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		if r.Method != http.MethodGet || r.URL.Path != "/api/usage/token/logs" {
			t.Error("billing worker must only read the original ledger")
		}
		time.Sleep(125 * time.Millisecond)
		id := r.URL.Query().Get("request_id")
		fmt.Fprint(w, ledgerPage("["+ledgerItem(42, "consume", id, "model-one", 25, "0.05")+"]", false, 0, "USD", 500))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	ids := make(chan string, 100)
	for i := range 100 {
		ids <- fmt.Sprintf("req_%d", i)
	}
	close(ids)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			for id := range ids {
				usage, err := client.ReconcileBillingUsage(ctx, id, "model-one")
				if err != nil || usage.LogCount != 1 {
					t.Errorf("billing lookup failed: %v", err)
				}
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(start)
	t.Logf("%d reads in %v; peak %d in flight", calls.Load(), elapsed, peak.Load())
	if calls.Load() != 100 || elapsed < 99*billingUsageSpacing || elapsed > 10*time.Second || peak.Load() < 2 || peak.Load() > 32 {
		t.Fatalf("unexpected billing throughput or concurrency")
	}
}

func TestBillingUsageAndLegacyShareUpstreamCooldown(t *testing.T) {
	var calls atomic.Int32
	client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := client.ReconcileBillingUsage(t.Context(), "req_one", "model-one")
	if delay, upstream := UsageRetryAfter(err); !upstream || delay != 120*time.Second {
		t.Fatalf("billing 429 lost Retry-After: %v", err)
	}
	// Another request from the same wave may succeed after the 429.
	client.usage.billingResult(time.Now(), nil)
	for _, read := range []func(context.Context, string, string) (UsageSummary, error){client.ReconcileUsage, client.ReconcileBillingUsage} {
		if _, err := read(t.Context(), "req_two", "model-one"); !errors.Is(err, ErrUsageRateLimited) {
			t.Fatalf("shared cooldown not applied: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("sent %d requests during cooldown", calls.Load())
	}
}
