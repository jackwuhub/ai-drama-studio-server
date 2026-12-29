package generation

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

func receiveScheduler[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not respond")
		var zero T
		return zero
	}
}

func TestReconciliationSchedulerImmediateBoundedFairAndCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time)
	started := make(chan string, 20)
	scanned := make(chan string, 20)
	done := make(chan struct{})
	monitor := new(workermetrics.Reconciliation)
	var active, maximum atomic.Int32
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, ticks, reconciliationScheduler{
			concurrency: 2, capacity: 2, timeout: time.Minute, monitor: monitor,
			scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
				scanned <- cursor
				var items []pendingDispatch
				for i := 1; i <= 8; i++ {
					id := fmt.Sprintf("%02d", i)
					if id > cursor {
						items = append(items, pendingDispatch{JobID: id})
					}
				}
				return items, nil
			},
			refresh: func(ctx context.Context, item pendingDispatch) error {
				n := active.Add(1)
				defer active.Add(-1)
				for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
				}
				started <- item.JobID
				<-ctx.Done()
				return nil
			},
		})
	}()
	if cursor := receiveScheduler(t, scanned); cursor != "" {
		t.Fatalf("initial cursor %q", cursor)
	}
	first, second := receiveScheduler(t, started), receiveScheduler(t, started)
	if first == second {
		t.Fatal("same job executing twice")
	}
	// Slow active work must not prevent the next scan. It fills only the bounded queue.
	ticks <- time.Now()
	cursor := receiveScheduler(t, scanned)
	if cursor == "" || cursor > "02" {
		t.Fatalf("cursor skipped queued capacity: %q", cursor)
	}
	ticks <- time.Now()
	cursor = receiveScheduler(t, scanned)
	if cursor != "02" {
		t.Fatalf("expected two admitted jobs, got cursor %q", cursor)
	}
	if s := monitor.Read(time.Now()); s.Active != 2 || s.State != "busy" {
		t.Fatalf("concurrent metrics %+v", s)
	}
	cancel()
	receiveScheduler(t, done)
	if maximum.Load() != 2 || active.Load() != 0 {
		t.Fatalf("max=%d remaining=%d", maximum.Load(), active.Load())
	}
	if s := monitor.Read(time.Now()); s.Active != 0 {
		t.Fatalf("active after cancel: %+v", s)
	}
}

func TestReconciliationSchedulerWrapDoesNotRepeatPendingJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time)
	scanned := make(chan string, 20)
	started := make(chan string, 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, ticks, reconciliationScheduler{
			concurrency: 2, capacity: 2, timeout: time.Minute,
			scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
				scanned <- cursor
				if cursor == "" {
					return []pendingDispatch{{JobID: "a"}}, nil
				}
				return nil, nil
			},
			refresh: func(ctx context.Context, item pendingDispatch) error { started <- item.JobID; <-ctx.Done(); return nil },
		})
	}()
	receiveScheduler(t, scanned)
	receiveScheduler(t, started)
	for _, want := range []string{"a", "", "a", ""} {
		ticks <- time.Now()
		if got := receiveScheduler(t, scanned); got != want {
			t.Fatalf("cursor got %q want %q", got, want)
		}
	}
	cancel()
	receiveScheduler(t, done)
	if len(started) != 0 {
		t.Fatal("pending job was submitted to multiple workers")
	}
}

func TestReconciliationSchedulerManualSignalScansThroughSameLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manual := make(chan time.Time, 1)
	scanned := make(chan string, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, make(chan time.Time), reconciliationScheduler{
			concurrency: 1, capacity: 1, manual: manual,
			scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
				scanned <- cursor
				return nil, nil
			},
		})
	}()
	if got := receiveScheduler(t, scanned); got != "" {
		t.Fatalf("initial scan cursor %q", got)
	}
	manual <- time.Now()
	if got := receiveScheduler(t, scanned); got != "" {
		t.Fatalf("manual scan cursor %q", got)
	}
	cancel()
	receiveScheduler(t, done)
}

func TestReconciliationSchedulerTaskTimeoutReleasesWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 2)
	ticks := make(chan time.Time, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, ticks, reconciliationScheduler{
			concurrency: 1, capacity: 2, timeout: 10 * time.Millisecond,
			scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
				switch cursor {
				case "":
					return []pendingDispatch{{JobID: "a"}, {JobID: "b"}}, nil
				case "a":
					return []pendingDispatch{{JobID: "b"}}, nil
				}
				return nil, nil
			},
			refresh: func(ctx context.Context, _ pendingDispatch) error { <-ctx.Done(); finished <- ctx.Err(); return nil },
		})
	}()
	for i := 0; i < 2; i++ {
		if err := receiveScheduler(t, finished); err != context.DeadlineExceeded {
			t.Fatalf("timeout: %v", err)
		}
		if i == 0 {
			ticks <- time.Now()
		}
	}
	cancel()
	receiveScheduler(t, done)
}

func TestManualReconciliationAlsoSignalsLedgerAudit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	manual := make(chan time.Time, 1)
	scanned := make(chan struct{}, 2)
	audited := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, make(chan time.Time), reconciliationScheduler{
			manual: manual, onManual: func() { audited <- struct{}{} },
			scan: func(context.Context, string) ([]pendingDispatch, error) { scanned <- struct{}{}; return nil, nil },
		})
	}()
	receiveScheduler(t, scanned)
	manual <- time.Now()
	receiveScheduler(t, audited)
	receiveScheduler(t, scanned)
	cancel()
	receiveScheduler(t, done)
}

func TestBillingDBSlotsLimitOnlyBillingWork(t *testing.T) {
	ctx := context.WithValue(t.Context(), billingDBSlotsKey{}, make(chan struct{}, billingDBConcurrency))
	var releases []func()
	for range billingDBConcurrency {
		release, err := acquireBillingDBSlot(ctx)
		if err != nil || release == nil {
			t.Fatalf("could not reserve slot: %v", err)
		}
		releases = append(releases, release)
	}
	blocked, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := acquireBillingDBSlot(blocked); err != context.DeadlineExceeded {
		t.Fatalf("billing work exceeded DB budget: %v", err)
	}
	if release, err := acquireBillingDBSlot(t.Context()); release != nil || err != nil {
		t.Fatalf("foreground work uses billing slots: %v", err)
	}
	for _, release := range releases {
		release()
	}
}

func runTestReconciliationScheduler(ctx context.Context, ticks <-chan time.Time, cfg reconciliationScheduler) {
	n := max(1, cfg.concurrency)
	if cfg.priority != nil {
		n += min(4, n)
	}
	limits := map[taskKind]int{taskProcessing: n, taskProcessingFailed: n, taskBilling: n, taskBillingFailed: n}
	e := newTaskExecutor(ctx, limits, nil)
	defer e.stop()
	cfg.executor, cfg.kind = e, taskProcessing
	runReconciliationScheduler(ctx, ticks, cfg)
}
