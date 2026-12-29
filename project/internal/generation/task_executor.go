package generation

import (
	"context"
	"sync"

	"ai-drama-studio-server/internal/workermetrics"
)

type taskKind string

const (
	taskProcessing       taskKind = "processing"
	taskBilling          taskKind = "billing"
	taskProcessingFailed taskKind = "processing_failed"
	taskBillingFailed    taskKind = "billing_failed"
)

var taskLimits = map[taskKind]int{
	taskProcessing: 100, taskBilling: 100, taskProcessingFailed: 20, taskBillingFailed: 20,
}

func (k taskKind) retryKind() taskKind {
	if k == taskBilling || k == taskBillingFailed {
		return taskBillingFailed
	}
	return taskProcessingFailed
}

// The executor runs the same handlers regardless of the source of a task.
// Scanners retain their own cursors and upstream rate limits.
type taskExecutor struct {
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	queues  map[taskKind]chan func()
	urgent  map[taskKind]chan func()
	monitor *workermetrics.Reconciliation
}

func newTaskExecutor(ctx context.Context, limits map[taskKind]int, monitor *workermetrics.Reconciliation) *taskExecutor {
	ctx, cancel := context.WithCancel(ctx)
	e := &taskExecutor{ctx: ctx, cancel: cancel, queues: make(map[taskKind]chan func()), urgent: make(map[taskKind]chan func()), monitor: monitor}
	for kind, limit := range limits {
		if limit <= 0 {
			continue
		}
		queue, urgent := make(chan func(), limit), make(chan func(), limit)
		e.queues[kind], e.urgent[kind] = queue, urgent
		monitor.ConfigurePool(string(kind), limit)
		reserved := 0
		if kind == taskBilling && limit >= 8 {
			reserved = 4
		}
		for slot := range limit {
			priorityOnly := slot < reserved
			e.wg.Add(1)
			go func() {
				defer e.wg.Done()
				for {
					var run func()
					if priorityOnly {
						select {
						case <-ctx.Done():
							return
						case run = <-urgent:
						}
					} else if reserved > 0 {
						select {
						case <-ctx.Done():
							return
						case run = <-queue:
						}
					} else {
						select {
						case <-ctx.Done():
							return
						case run = <-urgent:
						default:
							select {
							case <-ctx.Done():
								return
							case run = <-urgent:
							case run = <-queue:
							}
						}
					}
					if ctx.Err() != nil {
						return
					}
					monitor.PoolTask(string(kind), 1)
					run()
					monitor.PoolTask(string(kind), -1)
				}
			}()
		}
	}
	return e
}

func (e *taskExecutor) submit(kind taskKind, priority bool, run func()) bool {
	if e == nil || e.ctx.Err() != nil {
		return false
	}
	queue := e.queues[kind]
	if priority {
		queue = e.urgent[kind]
	}
	if queue == nil {
		return false
	}
	select {
	case <-e.ctx.Done():
		return false
	case queue <- run:
		return true
	default:
		return false
	}
}

func (e *taskExecutor) stop() {
	e.cancel()
	e.wg.Wait()
	for kind := range e.queues {
		e.monitor.ConfigurePool(string(kind), 0)
	}
}
