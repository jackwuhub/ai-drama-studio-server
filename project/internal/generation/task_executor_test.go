package generation

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

func waitExecutorSignal[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("executor did not respond")
		var zero T
		return zero
	}
}

func submitExecutorTest(t *testing.T, e *taskExecutor, kind taskKind, run func()) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !e.submit(kind, false, run) {
		if time.Now().After(deadline) {
			t.Fatal("executor queue did not accept work")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTaskExecutorConfiguredLimitsAndIndependentPools(t *testing.T) {
	want := map[taskKind]int{taskProcessing: 100, taskBilling: 100, taskProcessingFailed: 20, taskBillingFailed: 20}
	for k, n := range want {
		if taskLimits[k] != n {
			t.Fatalf("%s limit=%d want=%d", k, taskLimits[k], n)
		}
	}
	monitor := new(workermetrics.Reconciliation)
	e := newTaskExecutor(t.Context(), taskLimits, monitor)
	release := make(chan struct{})
	defer func() { close(release); e.stop() }()
	started := make(chan taskKind, 240)
	for kind, limit := range want {
		if kind == taskBilling {
			limit -= 4
			for range 4 {
				for !e.submit(kind, true, func() { started <- kind; <-release }) {
					time.Sleep(time.Millisecond)
				}
			}
		}
		for range limit {
			submitExecutorTest(t, e, kind, func() { started <- kind; <-release })
		}
	}
	for range 240 {
		waitExecutorSignal(t, started)
	}
	s := monitor.Read(time.Now())
	if len(s.Workers) != 4 {
		t.Fatalf("worker snapshots: %+v", s.Workers)
	}
	for _, p := range s.Workers {
		if p.Capacity != want[taskKind(p.Kind)] || p.Active != p.Capacity {
			t.Fatalf("pool snapshot: %+v", p)
		}
	}
	// Saturating a pool does not prevent another pool's running work.
	if e.submit(taskBilling, false, func() {}) == false {
		t.Fatal("bounded queue should accept one pending billing task")
	}
}

func TestTaskExecutorRetriesUseCorrespondingFailurePool(t *testing.T) {
	for _, tc := range []struct{ normal, failed taskKind }{
		{taskProcessing, taskProcessingFailed}, {taskBilling, taskBillingFailed},
	} {
		t.Run(string(tc.normal), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			e := newTaskExecutor(ctx, map[taskKind]int{tc.normal: 1, tc.failed: 1}, nil)
			defer func() { cancel(); e.stop() }()
			ticks := make(chan time.Time)
			scanned := make(chan struct{}, 8)
			attempts := make(chan int32, 8)
			blocked := make(chan struct{})
			done := make(chan struct{})
			var count atomic.Int32
			go func() {
				defer close(done)
				runReconciliationScheduler(ctx, ticks, reconciliationScheduler{
					executor: e, kind: tc.normal, concurrency: 1, timeout: time.Minute,
					scan: func(context.Context, string) ([]pendingDispatch, error) {
						scanned <- struct{}{}
						return []pendingDispatch{{JobID: "job"}}, nil
					},
					refresh: func(context.Context, pendingDispatch) error {
						n := count.Add(1)
						attempts <- n
						if n == 1 {
							return errors.New("temporary failure")
						}
						return nil
					},
				})
			}()
			waitExecutorSignal(t, scanned)
			if n := waitExecutorSignal(t, attempts); n != 1 {
				t.Fatalf("attempt %d", n)
			}
			// The normal worker starts this blocker only after its prior task
			// has recorded the retry and released its deduplication claim.
			submitExecutorTest(t, e, tc.normal, func() { close(blocked); <-ctx.Done() })
			waitExecutorSignal(t, blocked)
			ticks <- time.Now()
			waitExecutorSignal(t, scanned)
			if n := waitExecutorSignal(t, attempts); n != 2 {
				t.Fatalf("attempt %d", n)
			}
			cancel()
			waitExecutorSignal(t, done)
		})
	}
}

func TestTaskExecutorSchedulerDeduplicatesAcrossScans(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := newTaskExecutor(ctx, map[taskKind]int{taskProcessing: 2, taskProcessingFailed: 1}, nil)
	defer func() { cancel(); e.stop() }()
	ticks := make(chan time.Time)
	scanned := make(chan struct{}, 10)
	started := make(chan struct{}, 10)
	done := make(chan struct{})
	var calls atomic.Int32
	go func() {
		defer close(done)
		runReconciliationScheduler(ctx, ticks, reconciliationScheduler{
			executor: e, kind: taskProcessing, concurrency: 2, timeout: time.Minute,
			scan: func(context.Context, string) ([]pendingDispatch, error) {
				scanned <- struct{}{}
				return []pendingDispatch{{JobID: "same"}}, nil
			},
			refresh: func(work context.Context, _ pendingDispatch) error {
				calls.Add(1)
				started <- struct{}{}
				<-work.Done()
				return nil
			},
		})
	}()
	waitExecutorSignal(t, scanned)
	waitExecutorSignal(t, started)
	for range 5 {
		ticks <- time.Now()
		waitExecutorSignal(t, scanned)
	}
	if calls.Load() != 1 {
		t.Fatalf("duplicate executions: %d", calls.Load())
	}
	cancel()
	waitExecutorSignal(t, done)
	if e.submit(taskProcessing, false, func() {}) {
		t.Fatal("accepted work after cancellation")
	}
}

func TestTaskExecutorPreservesHandlerResultsAcrossStates(t *testing.T) {
	states := []string{"submitting", "submit_unknown", "running", "settlement_pending", "succeeded", "failed", "expired"}
	for _, kind := range []taskKind{taskProcessing, taskBilling} {
		for _, state := range states {
			t.Run(string(kind)+"/"+state, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				e := newTaskExecutor(ctx, map[taskKind]int{kind: 1, kind.retryKind(): 1}, nil)
				defer func() { cancel(); e.stop() }()
				// The scheduler must pass the original identity to the same handler.
				item := pendingDispatch{JobID: state, UserID: "owner"}
				handler := func(d pendingDispatch) string { return d.UserID + ":" + d.JobID }
				want := handler(item)
				got := make(chan string, 1)
				done := make(chan struct{})
				go func() {
					defer close(done)
					runReconciliationScheduler(ctx, make(chan time.Time), reconciliationScheduler{
						executor: e, kind: kind, concurrency: 1, timeout: time.Second,
						scan:    func(context.Context, string) ([]pendingDispatch, error) { return []pendingDispatch{item}, nil },
						refresh: func(_ context.Context, d pendingDispatch) error { got <- handler(d); return nil },
					})
				}()
				if result := waitExecutorSignal(t, got); result != want {
					t.Fatalf("got %q want %q", result, want)
				}
				cancel()
				waitExecutorSignal(t, done)
			})
		}
	}
}
