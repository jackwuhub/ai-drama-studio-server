package generation

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

// Exercise real executor slots and bounded queues without upstream requests.
func TestTaskExecutorCapacityAndBacklog(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	monitor := new(workermetrics.Reconciliation)
	executor := newTaskExecutor(ctx, taskLimits, monitor)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		executor.stop()
	}()
	started := make(chan struct{}, 240)
	finished := make(chan struct{}, 480)
	var seen [480]atomic.Int32
	kinds := []taskKind{taskProcessing, taskBilling, taskProcessingFailed, taskBillingFailed}
	id := 0
	task := func(id int, block bool) func() {
		return func() {
			seen[id].Add(1)
			if block {
				started <- struct{}{}
				<-release
			}
			finished <- struct{}{}
		}
	}
	submit := func(kind taskKind, priority bool, run func()) {
		t.Helper()
		for !executor.submit(kind, priority, run) {
			select {
			case <-ctx.Done():
				t.Fatal("executor admission timed out")
			case <-time.After(time.Millisecond):
			}
		}
	}
	for _, kind := range kinds {
		for slot := range taskLimits[kind] {
			priority := kind == taskBilling && slot < 4
			submit(kind, priority, task(id, true))
			id++
		}
	}
	for range 240 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("capacity not reached")
		}
	}
	for _, pool := range monitor.Read(time.Now()).Workers {
		if pool.Active != taskLimits[taskKind(pool.Kind)] {
			t.Fatalf("unexpected active count: %+v", pool)
		}
	}
	for _, kind := range kinds {
		for range taskLimits[kind] {
			submit(kind, false, task(id, false))
			id++
		}
		if executor.submit(kind, false, func() {}) {
			t.Fatalf("%s queue exceeded bound", kind)
		}
	}
	close(release)
	for range 480 {
		select {
		case <-finished:
		case <-ctx.Done():
			t.Fatal("backlog did not drain")
		}
	}
	for i := range seen {
		if n := seen[i].Load(); n != 1 {
			t.Fatalf("task %d executions=%d", i, n)
		}
	}
}
