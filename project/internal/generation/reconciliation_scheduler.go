package generation

import (
	"context"
	"errors"
	"sync"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/workermetrics"
)

const (
	reconciliationInterval   = 5 * time.Second
	reconciliationBatchSize  = 48
	deliveryQueryBatchSize   = 128
	deliveryQueryConcurrency = 100
	billingInterval          = time.Second
	billingBatchSize         = 128
	billingConcurrency       = 100
	billingDBConcurrency     = 4
	mediaDeadlineConcurrency = 20
	ledgerAuditConcurrency   = 4
)

// The billing lane waits for upstream replies without owning DB connections.
// Cap its concurrent DB work separately to leave room for foreground calls.
type billingDBSlotsKey struct{}

func acquireBillingDBSlot(ctx context.Context) (func(), error) {
	slots, ok := ctx.Value(billingDBSlotsKey{}).(chan struct{})
	if !ok {
		return nil, nil
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type reconciliationScheduler struct {
	concurrency, capacity int
	timeout               time.Duration
	scan                  func(context.Context, string) ([]pendingDispatch, error)
	beforeScan            func(context.Context)
	refresh               func(context.Context, pendingDispatch) error
	executor              *taskExecutor
	kind                  taskKind
	monitor               *workermetrics.Reconciliation
	manual                <-chan time.Time
	priority              <-chan pendingDispatch
	onManual              func()
}

// Scanners own cursors and deduplication. Execution is shared across sources.
// A failed attempt is retried by the same persistent scan and handler, using
// the failure pool. Restarting simply resumes the authoritative database scan.
func runReconciliationScheduler(ctx context.Context, ticks <-chan time.Time, cfg reconciliationScheduler) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	pending := make(map[string]bool)
	retries := make(map[string]time.Time)
	type slowRetry struct {
		next     time.Time
		attempts int
	}
	slowRetries := make(map[string]slowRetry)
	var cursor string
	enqueue := func(item pendingDispatch, priority bool) bool {
		mu.Lock()
		defer mu.Unlock()
		if pending[item.JobID] {
			return true
		}
		if retry, ok := slowRetries[item.JobID]; ok && time.Now().Before(retry.next) {
			return true // Advance the cursor; the next scan can revisit this job.
		}
		limit := cfg.concurrency
		if priority {
			limit += 4
		}
		if len(pending) >= limit {
			return false
		}
		kind := cfg.kind
		if _, failed := retries[item.JobID]; failed {
			kind = kind.retryKind()
		}
		pending[item.JobID] = true
		if !cfg.executor.submit(kind, priority, func() {
			var err error
			if ctx.Err() == nil {
				cfg.monitor.StartTask(time.Now())
				work, stop := context.WithTimeout(ctx, cfg.timeout)
				err = cfg.refresh(work, item)
				if err == nil && work.Err() != nil {
					err = work.Err()
				}
				stop()
				cfg.monitor.FinishTask(time.Now())
			}
			mu.Lock()
			delete(pending, item.JobID)
			if err != nil && ctx.Err() == nil {
				retries[item.JobID] = time.Now()
				if errors.Is(err, media.ErrSlowImageResult) {
					retry := slowRetries[item.JobID]
					retry.attempts++
					delay := min(5*time.Second*time.Duration(1<<min(retry.attempts-1, 4)), time.Minute)
					retry.next = time.Now().Add(delay)
					slowRetries[item.JobID] = retry
				}
			} else {
				delete(retries, item.JobID)
				delete(slowRetries, item.JobID)
			}
			mu.Unlock()
		}) {
			delete(pending, item.JobID)
			return false
		}
		return true
	}
	scan := func() {
		if ctx.Err() != nil {
			return
		}
		cfg.monitor.Heartbeat(time.Now())
		mu.Lock()
		for id, at := range retries {
			if time.Since(at) > time.Hour {
				delete(retries, id)
				delete(slowRetries, id)
			}
		}
		mu.Unlock()
		if cfg.beforeScan != nil {
			cfg.beforeScan(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		items, err := cfg.scan(ctx, cursor)
		if err != nil {
			if ctx.Err() == nil {
				cfg.monitor.RecordError(workermetrics.ErrorScanFailed, time.Now())
			}
			return
		}
		cfg.monitor.ScanRecovered(workermetrics.ErrorScanFailed, time.Now())
		if len(items) == 0 {
			cursor = ""
			return
		}
		for _, item := range items {
			if !enqueue(item, false) {
				return
			}
			cursor = item.JobID
		}
	}
	scan()
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-cfg.priority:
			if !ok {
				cfg.priority = nil
				continue
			}
			enqueue(item, true)
		case _, ok := <-cfg.manual:
			if !ok {
				return
			}
			if cfg.onManual != nil {
				cfg.onManual()
			}
			scan()
		case _, ok := <-ticks:
			if !ok {
				return
			}
			scan()
		}
	}
}
