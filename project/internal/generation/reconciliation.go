package generation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstream"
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
	executor := newTaskExecutor(ctx, taskLimits, monitor)
	defer executor.stop()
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
	var auditRequests chan struct{}
	if !s.XiaoxiaoOnly && (s.Ledger != nil || len(s.Exits) != 0) {
		auditRequests = make(chan struct{}, 1)
		auditCtx, cancelAudit := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.runOutstandingLedgerChecks(auditCtx, logger, auditRequests, auditMonitor, executor)
		}()
		defer func() { cancelAudit(); <-done }()
	}
	ticker := time.NewTicker(reconciliationInterval)
	defer ticker.Stop()
	billingRequests := s.startBillingLanes(ctx, logger, billingMonitor, executor)
	defer billingRequests.stop()
	aicostRequests := s.startAICostBillingLanes(ctx, logger, billingMonitor, executor)
	defer aicostRequests.stop()
	deadlineCtx, cancelDeadlines := context.WithCancel(ctx)
	deadlineDone := make(chan struct{})
	go func() {
		defer close(deadlineDone)
		tick := time.NewTicker(reconciliationInterval)
		defer tick.Stop()
		runReconciliationScheduler(deadlineCtx, tick.C, reconciliationScheduler{
			executor: executor, kind: taskProcessingFailed, concurrency: mediaDeadlineConcurrency, capacity: reconciliationBatchSize, timeout: 16 * time.Second, monitor: deadlineMonitor,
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
			refresh: func(ctx context.Context, item pendingDispatch) error {
				return s.finalizeMediaDeadline(ctx, logger, item, deadlineMonitor)
			},
		})
	}()

	settlementDone := make(chan struct{})
	go func() {
		defer close(settlementDone)
		tick := time.NewTicker(reconciliationInterval)
		defer tick.Stop()
		runReconciliationScheduler(deadlineCtx, tick.C, reconciliationScheduler{
			executor: executor, kind: taskBillingFailed, concurrency: 20, capacity: reconciliationBatchSize, timeout: 15 * time.Second, monitor: billingMonitor,
			scan: func(ctx context.Context, cursor string) (items []pendingDispatch, err error) {
				err = s.updateDispatch(ctx, func(r repository) error {
					var e error
					items, e = r.pendingUnverifiedSettlementDeadlines(ctx, cursor)
					return e
				})
				return
			},
			refresh: func(ctx context.Context, item pendingDispatch) error {
				return s.updateDispatch(ctx, func(r repository) error { return r.finishUnverifiedSettlement(ctx, item) })
			},
		})
	}()
	defer func() { cancelDeadlines(); <-deadlineDone; <-settlementDone }()
	monitor.Heartbeat(time.Now())
	logger.Info("generation reconciliation worker started", "interval_seconds", reconciliationInterval.Seconds(),
		"batch_size", deliveryQueryBatchSize, "concurrency", deliveryQueryConcurrency)
	defer logger.Info("generation reconciliation worker stopped")
	runReconciliationScheduler(ctx, ticker.C, reconciliationScheduler{
		executor: executor, kind: taskProcessing, concurrency: deliveryQueryConcurrency, capacity: deliveryQueryBatchSize,
		timeout: 10 * time.Minute, monitor: deliveryMonitor,
		manual: manual,
		onManual: func() {
			billingRequests.trigger()
			aicostRequests.trigger()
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
		refresh: func(ctx context.Context, item pendingDispatch) error {
			ctx = workermetrics.WithRateLimitObserver(ctx, func() {
				if total, logNow := deliveryMonitor.RecordRateLimit(time.Now()); logNow {
					logger.Warn("generation delivery query rate limited", "count_since_start", total)
				}
			})
			if err := s.Refresh(ctx, item.UserID, "", item.JobID); err != nil {
				// Never log arbitrary upstream errors, prompts, or credentials.
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return nil
				}
				if errors.Is(err, upstream.ErrUsageRateLimited) {
					logger.Debug("generation ledger read deferred", "job_id", item.JobID, "cause", "ledger_rate_limit")
					return nil
				}
				if errors.Is(err, upstream.ErrUnreconciled) {
					logger.Debug("generation reconciliation deferred", "job_id", item.JobID, "cause", "ledger_evidence_pending")
					return nil
				}
				cause := "reconciliation_pending"
				errorCode := workermetrics.ErrorReconciliationPending
				if errors.Is(err, media.ErrSlowVideoResult) {
					cause = "video_download_slow"
				} else if errors.Is(err, media.ErrSlowImageResult) {
					cause = "image_download_slow"
				} else if errors.Is(err, tempassets.ErrQuota) {
					cause = "result_cache_quota"
				} else if errors.Is(err, ErrServiceUnavailable) {
					cause = "upstream_scope_unavailable"
					errorCode = workermetrics.ErrorUpstreamScopeUnavailable
				} else if errors.Is(err, upstream.ErrUsageStatus) {
					cause = "ledger_http_status"
					errorCode = workermetrics.ErrorLedgerHTTPStatus
				} else if errors.Is(err, ErrReconciliation) {
					cause = "reconciliation_timeout"
					errorCode = workermetrics.ErrorReconciliationPending
				}
				deliveryMonitor.RecordError(errorCode, time.Now())
				logger.Warn("generation reconciliation deferred", "job_id", item.JobID, "cause", cause)
				return err
			}
			return nil
		},
	})
}

type billingLaneControls struct {
	manual [2]chan time.Time
	stop   func()
}

func (c billingLaneControls) trigger() {
	for _, requests := range c.manual {
		select {
		case requests <- time.Now():
		default:
		}
	}
}

func (s *Service) startBillingLanes(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation, executor *taskExecutor) billingLaneControls {
	ctx, cancel := context.WithCancel(ctx)
	var controls billingLaneControls
	done := make(chan struct{}, 2)
	for i, lane := range []string{responseBillingLane, statementBillLane} {
		controls.manual[i] = make(chan time.Time, 1)
		manual := controls.manual[i]
		concurrency := billingConcurrency
		var priority <-chan pendingDispatch
		if lane == responseBillingLane {
			concurrency = billingConcurrency
			priority = s.xiaoxiaoBillingQueue()
		}
		// Reserve DB capacity for each lane. A slow panel or a busy scan cannot
		// take every response slot (and vice versa). No slot spans network I/O.
		work := context.WithValue(ctx, billingDBSlotsKey{}, make(chan struct{}, billingDBConcurrency/2))
		go func() {
			defer func() { done <- struct{}{} }()
			tick := time.NewTicker(billingInterval)
			defer tick.Stop()
			runReconciliationScheduler(work, tick.C, reconciliationScheduler{
				executor: executor, kind: taskBilling, concurrency: concurrency, capacity: billingBatchSize, timeout: 15 * time.Second, monitor: monitor, manual: manual, priority: priority,
				scan: func(ctx context.Context, cursor string) ([]pendingDispatch, error) {
					return s.pendingReconciliation(ctx, cursor, lane)
				},
				refresh: func(ctx context.Context, item pendingDispatch) error {
					_, err := s.refreshDispatch(ctx, item.UserID, "", dispatchRecord{JobID: item.JobID}, lane)
					if errors.Is(err, upstream.ErrUnreconciled) || errors.Is(err, upstream.ErrUsageRateLimited) {
						return err
					}
					if err != nil && ctx.Err() == nil && !errors.Is(err, ErrEvidence) {
						monitor.RecordError(workermetrics.ErrorWorkerTaskFailed, time.Now())
						logger.Debug("generation billing deferred", "lane", lane, "job_id", item.JobID)
					}
					return err
				},
			})
		}()
	}
	controls.stop = func() { cancel(); <-done; <-done }
	return controls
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
	if s.XiaoxiaoOnly {
		return (repository{tx: tx}).pendingDispatchLaneForScopes(query, cursor, lane, models.XiaoxiaoCatalogScope, s.AICostEnabled)
	}
	return (repository{tx: tx}).pendingDispatchLaneForScopes(query, cursor, lane, "", s.AICostEnabled)
}
