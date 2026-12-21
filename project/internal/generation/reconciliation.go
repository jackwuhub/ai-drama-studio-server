package generation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/workermetrics"
)

// RunReconciliation retries status and ledger reads for persisted submissions.
// The worker never sends another generation request.
func (s *Service) RunReconciliation(ctx context.Context, logger *slog.Logger) {
	s.RunMonitoredReconciliation(ctx, logger, nil)
}

func (s *Service) RunMonitoredReconciliation(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation) {
	s.runMonitoredReconciliation(ctx, logger, monitor, nil)
}

func (s *Service) runMonitoredReconciliation(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation, manual <-chan time.Time) {
	if s == nil || s.DB == nil {
		return
	}
	var auditRequests chan struct{}
	if s.Ledger != nil || len(s.Exits) != 0 {
		auditRequests = make(chan struct{}, 1)
		auditCtx, cancelAudit := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.runOutstandingLedgerChecks(auditCtx, logger, auditRequests)
		}()
		defer func() { cancelAudit(); <-done }()
	}
	ticker := time.NewTicker(reconciliationInterval)
	defer ticker.Stop()
	monitor.Heartbeat(time.Now())
	defer monitor.Stop()
	logger.Info("generation reconciliation worker started", "interval_seconds", reconciliationInterval.Seconds(),
		"batch_size", reconciliationBatchSize, "concurrency", reconciliationConcurrency)
	defer logger.Info("generation reconciliation worker stopped")
	runReconciliationScheduler(ctx, ticker.C, reconciliationScheduler{
		concurrency: reconciliationConcurrency, capacity: reconciliationBatchSize,
		timeout: 15 * time.Second, monitor: monitor,
		manual: manual,
		onManual: func() {
			if auditRequests != nil {
				select {
				case auditRequests <- struct{}{}:
				default: // Coalesce triggers while an audit is already queued.
				}
			}
		},
		scan: func(ctx context.Context, cursor string) ([]pendingDispatch, error) {
			if s.Ledger == nil && len(s.Exits) == 0 {
				return nil, nil
			}
			items, err := s.pendingReconciliation(ctx, cursor)
			if err != nil {
				logger.Warn("generation reconciliation scan failed")
				monitor.RecordError(workermetrics.ErrorScanFailed, time.Now())
			}
			return items, err
		},
		beforeScan: func(ctx context.Context) { s.expireUnconfirmedSubmissions(ctx, logger, monitor) },
		refresh: func(ctx context.Context, item pendingDispatch) {
			if err := s.Refresh(ctx, item.UserID, "", item.JobID); err != nil {
				// Never log arbitrary upstream errors, prompts, or credentials.
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return
				}
				if errors.Is(err, aicosttest.ErrUsageRateLimited) {
					logger.Debug("generation ledger read deferred", "job_id", item.JobID, "cause", "ledger_rate_limit")
					return
				}
				if errors.Is(err, aicosttest.ErrUnreconciled) {
					logger.Debug("generation reconciliation deferred", "job_id", item.JobID, "cause", "ledger_evidence_pending")
					return
				}
				cause := "reconciliation_pending"
				errorCode := workermetrics.ErrorReconciliationPending
				if errors.Is(err, ErrServiceUnavailable) {
					cause = "upstream_scope_unavailable"
					errorCode = workermetrics.ErrorUpstreamScopeUnavailable
				} else if errors.Is(err, aicosttest.ErrStatus) {
					cause = "ledger_http_status"
					errorCode = workermetrics.ErrorLedgerHTTPStatus
				} else if errors.Is(err, ErrReconciliation) {
					cause = "reconciliation_timeout"
					errorCode = workermetrics.ErrorReconciliationPending
				}
				monitor.RecordError(errorCode, time.Now())
				logger.Warn("generation reconciliation deferred", "job_id", item.JobID, "cause", cause)
			}
		},
	})
}

func (s *Service) expireUnconfirmedSubmissions(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation) {
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var items []pendingDispatch
	err := s.updateDispatch(work, func(r repository) error { var err error; items, err = r.unconfirmedTimeouts(work); return err })
	if err != nil {
		logger.Warn("generation submission timeout scan failed")
		monitor.RecordError(workermetrics.ErrorSubmissionTimeoutScan, time.Now())
		return
	}
	for _, item := range items {
		if work.Err() != nil {
			return
		}
		monitor.StartTask(time.Now())
		var expired bool
		err = s.updateDispatch(work, func(r repository) error { var err error; expired, err = r.expireUnconfirmed(work, item); return err })
		if err != nil {
			logger.Warn("generation submission timeout finalization failed", "job_id", item.JobID)
			monitor.RecordError(workermetrics.ErrorSubmissionTimeoutFinalize, time.Now())
		} else if expired {
			logger.Info("generation submission expired without upstream evidence", "job_id", item.JobID)
		}
		monitor.FinishTask(time.Now())
	}
}

func (s *Service) pendingReconciliation(ctx context.Context, cursor string) ([]pendingDispatch, error) {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.DB.Begin(query)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(query)
	return (repository{tx: tx}).pendingDispatches(query, cursor)
}
