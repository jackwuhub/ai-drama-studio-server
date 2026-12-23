package generation

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestRealtimeTextQueueAbsorbsBurstWithSharedPermits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Two API processes contend for the same provider-wide quota in this fake.
		queues := []*realtimeTextQueue{newRealtimeTextQueue(512), newRealtimeTextQueue(512)}
		const spacing = 5 * time.Millisecond
		permits := make(chan struct{}, 1)
		next := time.Time{}
		starts := 0
		try := func(context.Context) (time.Duration, error) {
			permits <- struct{}{}
			defer func() { <-permits }()
			if delay := time.Until(next); delay > 0 {
				return delay, nil
			}
			starts++
			next = time.Now().Add(spacing)
			return 0, nil
		}
		begin := time.Now()
		results := make(chan error, 400)
		for i := 0; i < cap(results); i++ {
			go func(q *realtimeTextQueue) { results <- q.wait(t.Context(), t.Context(), realtimeTextWait, try) }(queues[i%len(queues)])
		}
		for i := 0; i < cap(results); i++ {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if starts != 400 || time.Since(begin) < 399*spacing {
			t.Fatalf("starts=%d duration=%v", starts, time.Since(begin))
		}
	})
}

func TestRealtimeTextQueueCapacityAndDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newRealtimeTextQueue(2)
		caller, disconnect := context.WithCancel(t.Context())
		defer disconnect()
		head, release := context.WithCancel(t.Context())
		defer release()
		result := make(chan error, 2)
		go func() {
			result <- q.wait(t.Context(), head, realtimeTextWait, func(ctx context.Context) (time.Duration, error) {
				<-ctx.Done()
				return 0, ctx.Err()
			})
		}()
		synctest.Wait()
		called := false
		try := func(context.Context) (time.Duration, error) { called = true; return 0, nil }
		go func() { result <- q.wait(t.Context(), caller, realtimeTextWait, try) }()
		synctest.Wait()
		if err := q.wait(t.Context(), t.Context(), realtimeTextWait, try); !errors.Is(err, ErrTextQuota) {
			t.Fatalf("full queue: %v", err)
		}
		disconnect()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("disconnected waiter: %v", err)
		}
		release()
		if err := <-result; !errors.Is(err, context.Canceled) || called {
			t.Fatalf("unexpected upstream permit attempt: called=%v err=%v", called, err)
		}
		if err := q.wait(t.Context(), t.Context(), realtimeTextWait, try); err != nil || !called {
			t.Fatalf("queue capacity not released: %v", err)
		}
	})
}

func TestRealtimeTextQueueReturnsThrottlingAndFailsClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newRealtimeTextQueue(1)
		var quota *TextQuotaError
		err := q.wait(t.Context(), t.Context(), realtimeTextWait, func(context.Context) (time.Duration, error) {
			return 8 * time.Second, nil
		})
		if !errors.As(err, &quota) || quota.RetryAfter != 8*time.Second {
			t.Fatalf("provider cooldown must be passed to client without retry: %v", err)
		}
		err = q.wait(t.Context(), t.Context(), realtimeTextWait, func(context.Context) (time.Duration, error) {
			return 0, errors.New("shared storage unavailable")
		})
		if !errors.Is(err, ErrServiceUnavailable) {
			t.Fatalf("must fail closed: %v", err)
		}
	})
}
