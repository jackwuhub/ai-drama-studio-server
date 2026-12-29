package generation

import (
	"context"
	"time"

	"ai-drama-studio-server/internal/xiaoxiao"
)

// Execute real fixture business handlers through the production scheduler.
// The fixture owns the database and upstream doubles.
func runFixtureWorker(ctx context.Context, kind taskKind, item pendingDispatch, handler func(context.Context) error) error {
	work, cancel := context.WithCancel(ctx)
	e := newTaskExecutor(work, map[taskKind]int{kind: 1}, nil)
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		defer close(done)
		scanned := false
		runReconciliationScheduler(work, make(chan time.Time), reconciliationScheduler{
			executor: e, kind: kind, concurrency: 1, timeout: time.Minute,
			scan: func(context.Context, string) ([]pendingDispatch, error) {
				if scanned {
					return nil, nil
				}
				scanned = true
				return []pendingDispatch{item}, nil
			},
			refresh: func(ctx context.Context, _ pendingDispatch) error { err := handler(ctx); result <- err; return err },
		})
	}()
	var err error
	select {
	case err = <-result:
	case <-work.Done():
		err = work.Err()
	}
	cancel()
	<-done
	e.stop()
	return err
}
func scheduledAICostBilling(ctx context.Context, s *Service, item pendingDispatch, final bool) error {
	return runFixtureWorker(ctx, taskBilling, item, func(ctx context.Context) error { return s.refreshAICostBilling(ctx, item, final) })
}
func scheduledDelivery(ctx context.Context, s *Service, owner, key, id string) error {
	return runFixtureWorker(ctx, taskProcessing, pendingDispatch{JobID: id, UserID: owner}, func(ctx context.Context) error { return s.Refresh(ctx, owner, key, id) })
}
func scheduledDispatch(ctx context.Context, s *Service, owner, key string, d dispatchRecord, lane string) (dispatchRecord, error) {
	var result dispatchRecord
	err := runFixtureWorker(ctx, taskBilling, pendingDispatch{JobID: d.JobID, UserID: owner}, func(ctx context.Context) error {
		var err error
		result, err = s.refreshDispatch(ctx, owner, key, d, lane)
		return err
	})
	return result, err
}

// Run the real statement application through the billing executor, including
// isolated transaction failure and idempotent replay tests.
func scheduledXiaoxiaoStatement(ctx context.Context, r repository, owner string, d dispatchRecord, terms xiaoxiaoStatementTerms, evidence *xiaoxiao.BillingEvidence) error {
	return runFixtureWorker(ctx, taskBilling, pendingDispatch{JobID: d.JobID, UserID: owner}, func(ctx context.Context) error {
		return r.applyXiaoxiaoStatement(ctx, owner, d, terms, evidence)
	})
}
