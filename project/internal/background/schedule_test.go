package background

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunIndependentJobsWithoutOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var slow, fast, once, active, peak atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx,
				Job{Interval: time.Second, Run: func(ctx context.Context) {
					slow.Add(1)
					n := active.Add(1)
					if n > peak.Load() {
						peak.Store(n)
					}
					defer active.Add(-1)
					select {
					case <-time.After(3 * time.Second):
					case <-ctx.Done():
					}
				}},
				Job{Interval: time.Second, Run: func(context.Context) { fast.Add(1) }},
				Job{Run: func(context.Context) { once.Add(1) }},
			)
		}()
		synctest.Wait()
		if slow.Load() != 1 || fast.Load() != 1 || once.Load() != 1 {
			t.Fatal("jobs did not start immediately")
		}
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if slow.Load() != 1 || fast.Load() != 3 || once.Load() != 1 || peak.Load() != 1 {
			t.Fatalf("unexpected counts slow=%d fast=%d once=%d peak=%d", slow.Load(), fast.Load(), once.Load(), peak.Load())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		cancel()
		<-done
		if active.Load() != 0 || peak.Load() != 1 {
			t.Fatal("shutdown or overlap failure")
		}
	})
}

func TestRunTimeoutAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timed := make(chan error, 1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, Job{Timeout: time.Second, Run: func(work context.Context) {
				<-work.Done()
				timed <- work.Err()
			}})
		}()
		synctest.Wait()
		time.Sleep(time.Second)
		if err := <-timed; err != context.DeadlineExceeded {
			t.Fatalf("timeout: %v", err)
		}
		cancel()
		<-done
	})
}
