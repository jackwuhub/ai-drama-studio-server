package generation

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

func TestBillingPriorityStartsWithoutWaitingForTick(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	priority := make(chan pendingDispatch, 1)
	started := make(chan string, 1)
	scanned := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, make(chan time.Time), reconciliationScheduler{
			concurrency: 1, capacity: 1, timeout: time.Second, priority: priority, monitor: new(workermetrics.Reconciliation),
			scan:    func(context.Context, string) ([]pendingDispatch, error) { scanned <- struct{}{}; return nil, nil },
			refresh: func(_ context.Context, d pendingDispatch) error { started <- d.JobID; return nil },
		})
	}()
	receiveScheduler(t, scanned)
	priority <- pendingDispatch{JobID: "job"}
	if got := receiveScheduler(t, started); got != "job" {
		t.Fatalf("job=%s", got)
	}
	cancel()
	receiveScheduler(t, done)
}

func TestBillingPriorityBypassesFullScanQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	priority := make(chan pendingDispatch, 1)
	started := make(chan string, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTestReconciliationScheduler(ctx, make(chan time.Time), reconciliationScheduler{
			concurrency: 1, capacity: 1, timeout: time.Minute, priority: priority, monitor: new(workermetrics.Reconciliation),
			scan: func(context.Context, string) ([]pendingDispatch, error) {
				return []pendingDispatch{{JobID: "scan-1"}, {JobID: "scan-2"}, {JobID: "scan-3"}}, nil
			},
			refresh: func(ctx context.Context, d pendingDispatch) error {
				started <- d.JobID
				if d.JobID != "fresh" {
					<-ctx.Done()
				}
				return nil
			},
		})
	}()
	if got := receiveScheduler(t, started); got != "scan-1" {
		t.Fatalf("first scan job = %s", got)
	}
	priority <- pendingDispatch{JobID: "fresh"}
	if got := receiveScheduler(t, started); got != "fresh" {
		t.Fatalf("priority job = %s", got)
	}
	cancel()
	receiveScheduler(t, done)
}

func TestReconciliationControllerStartsWorker(t *testing.T) {
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	controller := NewReconciliationController(&Service{}, slog.New(slog.NewTextHandler(&logs, nil)), new(workermetrics.Reconciliation))
	controller.runner = func(ctx context.Context, _ <-chan time.Time) { close(started); <-ctx.Done() }
	done := make(chan struct{})
	go func() { defer close(done); controller.Run(ctx) }()
	receiveScheduler(t, started)
	cancel()
	receiveScheduler(t, done)
}
