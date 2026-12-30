package generation

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ai-drama-studio-server/internal/media"
)

func TestSlowImageRetryBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ticks := make(chan time.Time, 1)
		done := make(chan struct{})
		var calls atomic.Int32
		go func() {
			defer close(done)
			runTestReconciliationScheduler(ctx, ticks, reconciliationScheduler{
				concurrency: 1, capacity: 1, timeout: time.Minute,
				scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
					if cursor == "" {
						return []pendingDispatch{{JobID: "image"}}, nil
					}
					return nil, nil
				},
				refresh: func(context.Context, pendingDispatch) error { calls.Add(1); return media.ErrSlowImageResult },
			})
		}()
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("missing initial attempt")
		}
		scan := func() { ticks <- time.Now(); synctest.Wait(); ticks <- time.Now(); synctest.Wait() }
		scan()
		if calls.Load() != 1 {
			t.Fatal("retried before backoff")
		}
		time.Sleep(5 * time.Second)
		scan()
		if calls.Load() != 2 {
			t.Fatalf("second attempt: %d", calls.Load())
		}
		time.Sleep(5 * time.Second)
		scan()
		if calls.Load() != 2 {
			t.Fatal("backoff did not increase")
		}
		time.Sleep(5 * time.Second)
		scan()
		if calls.Load() != 3 {
			t.Fatalf("third attempt: %d", calls.Load())
		}
		cancel()
		<-done
	})
}
