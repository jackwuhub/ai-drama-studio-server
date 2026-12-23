package generation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/jackc/pgx/v5/pgconn"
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
	defer monitor.Stop()
	deliveryMonitor := monitor.Lane(workermetrics.LaneDelivery)
	if s.Media == nil && len(s.Exits) == 0 {
		// The scheduler still runs its submission recovery prelude; it does
		// not run delivery queries without a media client or configured exit.
		deliveryMonitor = nil
	}
	deadlineMonitor := monitor.Lane(workermetrics.LaneDeadline)
	billingMonitor := monitor.Lane(workermetrics.LaneBilling)
	auditMonitor := monitor.Lane(workermetrics.LaneAudit)
	// The deadline lane is shared by the scheduler and delivery's existing
	// pre-scan cleanup; stop it only after both execution paths drain.
	defer deadlineMonitor.Stop()
	defer billingMonitor.Stop()
	defer deliveryMonitor.Stop()
	if s.EnableSettledLedgerAdjustments && (s.Ledger != nil || len(s.Exits) != 0) {
		logger.Info("settled AICost ledger reconciliation enabled")
		settledCtx, cancelSettled := context.WithCancel(ctx)
		settledDone := make(chan struct{})
		go func() {
			defer close(settledDone)
			s.runSettledLedgerRechecks(settledCtx, logger)
		}()
		defer func() { cancelSettled(); <-settledDone }()
	}
	var auditRequests chan struct{}
	if s.Ledger != nil || len(s.Exits) != 0 {
		auditRequests = make(chan struct{}, 1)
		auditCtx, cancelAudit := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.runOutstandingLedgerChecks(auditCtx, logger, auditRequests, auditMonitor)
		}()
		defer func() { cancelAudit(); <-done }()
	}
	ticker := time.NewTicker(reconciliationInterval)
	defer ticker.Stop()
	billingCtx, cancelBilling := context.WithCancel(context.WithValue(ctx, billingDBSlotsKey{}, make(chan struct{}, billingDBConcurrency)))
	billingDone := make(chan struct{})
	billingRequests := make(chan time.Time, 1)
	go func() {
		defer close(billingDone)
		billingTick := time.NewTicker(billingInterval)
		defer billingTick.Stop()
		runReconciliationScheduler(billingCtx, billingTick.C, reconciliationScheduler{
			concurrency: billingConcurrency, capacity: billingBatchSize, timeout: 15 * time.Second, monitor: billingMonitor, manual: billingRequests,
			scan: func(ctx context.Context, cursor string) ([]pendingDispatch, error) {
				return s.pendingReconciliation(ctx, cursor, "billing")
			},
			refresh: func(ctx context.Context, item pendingDispatch) {
				if _, err := s.refreshDispatch(ctx, item.UserID, "", dispatchRecord{JobID: item.JobID}, "billing"); err != nil && ctx.Err() == nil &&
					!errors.Is(err, aicosttest.ErrUnreconciled) && !errors.Is(err, aicosttest.ErrUsageRateLimited) && !errors.Is(err, ErrEvidence) {
					billingMonitor.RecordError(workermetrics.ErrorWorkerTaskFailed, time.Now())
					logger.Debug("generation billing deferred", "job_id", item.JobID)
				}
			},
		})
	}()
	defer func() { cancelBilling(); <-billingDone }()
	deadlineCtx, cancelDeadlines := context.WithCancel(ctx)
	deadlineDone := make(chan struct{})
	go func() {
		defer close(deadlineDone)
		tick := time.NewTicker(reconciliationInterval)
		defer tick.Stop()
		runReconciliationScheduler(deadlineCtx, tick.C, reconciliationScheduler{
			concurrency: 2, capacity: reconciliationBatchSize, timeout: 16 * time.Second, monitor: deadlineMonitor,
			scan: func(ctx context.Context, cursor string) (items []pendingDispatch, err error) {
				work, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				err = s.updateDispatch(work, func(r repository) error {
					var scanErr error
					items, scanErr = r.pendingMediaDeadlines(work, cursor)
					return scanErr
				})
				if err != nil && ctx.Err() == nil {
					logger.Warn("media deadline scan failed")
				}
				return
			},
			refresh: func(ctx context.Context, item pendingDispatch) {
				s.finalizeMediaDeadline(ctx, logger, item, deadlineMonitor)
			},
		})
	}()
	defer func() { cancelDeadlines(); <-deadlineDone }()
	monitor.Heartbeat(time.Now())
	logger.Info("generation reconciliation worker started", "interval_seconds", reconciliationInterval.Seconds(),
		"batch_size", reconciliationBatchSize, "concurrency", reconciliationConcurrency)
	defer logger.Info("generation reconciliation worker stopped")
	runReconciliationScheduler(ctx, ticker.C, reconciliationScheduler{
		concurrency: reconciliationConcurrency, capacity: reconciliationBatchSize,
		timeout: 15 * time.Second, monitor: deliveryMonitor,
		manual: manual,
		onManual: func() {
			select {
			case billingRequests <- time.Now():
			default:
			}
			if auditRequests != nil {
				select {
				case auditRequests <- struct{}{}:
				default: // Coalesce triggers while an audit is already queued.
				}
			}
		},
		scan: func(ctx context.Context, cursor string) ([]pendingDispatch, error) {
			if s.Media == nil && len(s.Exits) == 0 {
				return nil, nil
			}
			items, err := s.pendingReconciliation(ctx, cursor, "delivery")
			if err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) {
					logger.Warn("generation reconciliation scan failed", "lane", "delivery", "sqlstate", pgErr.Code)
				} else {
					logger.Warn("generation reconciliation scan failed", "lane", "delivery", "timeout", errors.Is(err, context.DeadlineExceeded))
				}
			}
			return items, err
		},
		beforeScan: func(ctx context.Context) {
			s.finalizeDeliveryDeadlines(ctx, logger, deadlineMonitor)
			s.recoverStaleSubmissions(ctx, logger, deadlineMonitor)
			s.expireUnconfirmedSubmissions(ctx, logger, deadlineMonitor)
		},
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
				deliveryMonitor.RecordError(errorCode, time.Now())
				logger.Warn("generation reconciliation deferred", "job_id", item.JobID, "cause", cause)
			}
		},
	})
}

func (s *Service) finalizeDeliveryDeadlines(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation) {
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.updateDispatch(work, func(r repository) error {
		_, err := r.expireTraceableDeliveries(work)
		return err
	}); err != nil {
		logger.Warn("generation delivery deadline scan failed")
		monitor.RecordError(workermetrics.ErrorSubmissionTimeoutFinalize, time.Now())
	}
}

func (s *Service) recoverStaleSubmissions(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation) {
	work, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var items []pendingDispatch
	err := s.updateDispatch(work, func(r repository) error {
		var err error
		items, err = r.recoverSubmitting(work)
		return err
	})
	if err != nil {
		logger.Warn("generation submission recovery failed")
		monitor.RecordError(workermetrics.ErrorSubmissionTimeoutScan, time.Now())
		return
	}
	for _, item := range items {
		logger.Info("generation submission marked unknown for original request reconciliation", "job_id", item.JobID)
	}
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

func (s *Service) pendingReconciliation(ctx context.Context, cursor, lane string) ([]pendingDispatch, error) {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	release, err := acquireBillingDBSlot(query)
	if err != nil {
		return nil, err
	}
	if release != nil {
		defer release()
	}
	tx, err := s.DB.Begin(query)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(query)
	return (repository{tx: tx}).pendingDispatchLane(query, cursor, lane)
}
