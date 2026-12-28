package generation

import (
	"context"
	"sync"
	"time"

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
	refresh               func(context.Context, pendingDispatch)
	monitor               *workermetrics.Reconciliation
	manual                <-chan time.Time
	priority              <-chan pendingDispatch
	onManual              func()
}

// Fixed workers and a bounded queue separate scans from slow provider reads.
// A job remains in pending while queued or executing, including across cursor
// wraparound. No generation submission is performed by this scheduler.
func runReconciliationScheduler(ctx context.Context, ticks <-chan time.Time, cfg reconciliationScheduler) {
	ctx, cancel := context.WithCancel(ctx)
	queue := make(chan pendingDispatch, cfg.capacity)
	// Keep fresh receipts out of the scan backlog. A full scan queue must
	// never discard a priority notification.
	urgent := make(chan pendingDispatch, cfg.capacity)
	var mu sync.Mutex
	pending := make(map[string]bool)
	var workers sync.WaitGroup
	runWorker := func(input <-chan pendingDispatch) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case item, ok := <-input:
					if !ok || ctx.Err() != nil {
						return
					}
					cfg.monitor.StartTask(time.Now())
					work, cancel := context.WithTimeout(ctx, cfg.timeout)
					cfg.refresh(work, item)
					cancel()
					cfg.monitor.FinishTask(time.Now())
					mu.Lock()
					delete(pending, item.JobID)
					mu.Unlock()
				}
			}
		}()
	}
	for i := 0; i < cfg.concurrency; i++ {
		runWorker(queue)
	}
	if cfg.priority != nil {
		for i := 0; i < min(4, cfg.concurrency); i++ {
			runWorker(urgent)
		}
	}
	defer func() { cancel(); close(queue); close(urgent); workers.Wait() }()
	var cursor string
	scan := func() {
		if ctx.Err() != nil {
			return
		}
		cfg.monitor.Heartbeat(time.Now())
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
		} // Retry the same cursor after transient failure.
		cfg.monitor.ScanRecovered(workermetrics.ErrorScanFailed, time.Now())
		if len(items) == 0 {
			cursor = ""
			return
		}
		for _, item := range items {
			mu.Lock()
			if pending[item.JobID] {
				cursor = item.JobID
				mu.Unlock()
				continue
			}
			select {
			case queue <- item:
				pending[item.JobID] = true
				cursor = item.JobID
				mu.Unlock()
			default:
				mu.Unlock()
				return // Do not skip a job that could not fit in the queue.
			}
		}
	}
	scan() // First scan is immediate, without waiting for the first tick.
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-cfg.priority:
			mu.Lock()
			if !pending[item.JobID] {
				select {
				case urgent <- item:
					pending[item.JobID] = true
				default: // The persistent scan will pick this up if urgent is full.
				}
			}
			mu.Unlock()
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
