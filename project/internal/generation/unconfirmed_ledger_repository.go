package generation

import (
	"context"
	"errors"
	"log/slog"
	"math/big"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/jackc/pgx/v5"
)

type unconfirmedLedgerCall struct{ job, owner, call, request string }

const mediaNoChargeTerminalSQL = `(j.status='failed' AND to_jsonb(j)->>'error_code' IN ('` + mediaSubmitNoChargeCode + `','` + mediaDeliveryNoChargeCode + `','` + mediaDeliveryCostAbsorbedCode + `'))`
const providerFailedSQL = `(j.status='failed' AND c.status='failed' AND c.completed_at IS NOT NULL AND c.observed_result IS NULL
 AND to_jsonb(j)->>'error_code' IN ('UPSTREAM_FAILED','upstream_rejected','upstream_cancelled','content_policy_violation','content_filter',
 'invalid_request_error','invalid_parameter','model_not_found','insufficient_quota','rate_limit_exceeded','server_error')
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge' AND l.source_id=j.id AND l.user_id=j.user_id))`

// Claims are shared across API nodes. Older audit matches still require a
// fresh lookup; they were not checked against the admission quota unit.
const claimUnconfirmedLedgerSQL = `WITH candidate AS (
 SELECT j.id AS job_id,j.user_id AS owner_id,c.id AS call_id,c.upstream_request_id
  FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
  LEFT JOIN public.price_versions p ON ` + dispatchPriceJoinSQL + `
  LEFT JOIN public.unconfirmed_submission_checks a ON a.call_id=c.id
   WHERE j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
     AND ((` + ledgerRecoverableMediaSQL + ` AND c.submitted_at <= statement_timestamp()-interval '5 minutes')
       OR (` + mediaNoChargeTerminalSQL + ` AND GREATEST(j.updated_at,j.completed_at) >= statement_timestamp()-interval '24 hours'
           AND (a.call_id IS NULL OR a.checked_at <= statement_timestamp()-interval '30 minutes'))
        OR ((` + ledgerDeadlineMediaSQL + ` OR ` + providerFailedSQL + `) AND j.completed_at >= statement_timestamp()-interval '24 hours')
       OR (NOT (` + dispatchResponsePricedSQL + `)
     AND ((j.status='submit_unknown' AND c.status='unknown' AND c.submitted_at <= statement_timestamp()-interval '10 minutes')
         OR (j.status='running' AND to_jsonb(c)->>'observed_result' IS NULL AND c.submitted_at <= statement_timestamp()-interval '5 minutes'
             AND NOT (j.capability='text' AND c.status='running' AND j.updated_at > statement_timestamp()-interval '5 minutes'))
        OR (j.status='settlement_pending' AND c.status='succeeded')
         OR (j.status='failed' AND to_jsonb(j)->>'error_code'='DELIVERY_DEADLINE_EXCEEDED' AND NOT (` + ledgerMediaCapabilitySQL + `)))
     AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge' AND l.source_id=j.id AND l.user_id=j.user_id)))
     AND NULLIF(c.upstream_request_id,'') IS NOT NULL
     AND (a.call_id IS NULL OR a.checked_at <= statement_timestamp()-interval '5 minutes')
 ORDER BY CASE WHEN ` + mediaNoChargeTerminalSQL + ` THEN 1 ELSE 0 END,COALESCE(a.checked_at,c.submitted_at,j.created_at),j.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
 ), claimed AS (
 INSERT INTO public.unconfirmed_submission_checks AS a (call_id,checked_at)
 SELECT call_id,statement_timestamp() FROM candidate
 ON CONFLICT (call_id) DO UPDATE SET checked_at=EXCLUDED.checked_at
 WHERE a.checked_at <= statement_timestamp()-interval '5 minutes'
 RETURNING call_id
 ) SELECT job_id::text,owner_id::text,candidate.call_id::text,upstream_request_id
 FROM candidate JOIN claimed USING (call_id)`

const saveUnconfirmedLedgerSQL = `UPDATE public.unconfirmed_submission_checks a SET
 matched_at=clock_timestamp(),consume_amount=$2::text::numeric,refund_amount=$3::text::numeric
 FROM public.upstream_calls c
 WHERE a.call_id=$1 AND a.call_id=c.id AND c.upstream_request_id=$4`

func (s *Service) checkOutstandingLedger(ctx context.Context, logger *slog.Logger, monitors ...*workermetrics.Reconciliation) {
	var monitor *workermetrics.Reconciliation
	if len(monitors) > 0 {
		monitor = monitors[0]
	}
	failed := func(code workermetrics.ErrorCode) {
		if !errors.Is(ctx.Err(), context.Canceled) {
			monitor.RecordError(code, time.Now())
		}
	}
	var call unconfirmedLedgerCall
	err := s.updateDispatch(ctx, func(r repository) error {
		var installed bool
		if err := r.tx.QueryRow(ctx, `SELECT to_regclass('public.unconfirmed_submission_checks') IS NOT NULL`).Scan(&installed); err != nil || !installed {
			return err
		}
		err := r.tx.QueryRow(ctx, claimUnconfirmedLedgerSQL).Scan(&call.job, &call.owner, &call.call, &call.request)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		failed(workermetrics.ErrorScanFailed)
		logger.Warn("outstanding generation ledger scan failed")
		return
	}
	monitor.ScanRecovered(workermetrics.ErrorScanFailed, time.Now())
	if call.call == "" {
		return
	}
	monitor.StartTask(time.Now())
	defer func() { monitor.FinishTask(time.Now()) }()
	d, err := s.lookup(ctx, call.owner, "", call.job, false)
	if err != nil || d.CallID != call.call || d.RequestID != call.request {
		if err != nil {
			failed(workermetrics.ErrorWorkerTaskFailed)
		}
		return
	}
	contract, price, err := readContract(d)
	if err != nil {
		failed(workermetrics.ErrorWorkerTaskFailed)
		return
	}
	responsePriced := contract.BillingMode == models.BillingResponseUsage
	usage, err := s.readOriginalLedger(ctx, d)
	if err != nil {
		if errors.Is(err, ErrServiceUnavailable) {
			failed(workermetrics.ErrorUpstreamScopeUnavailable)
			logger.Warn("outstanding generation ledger unavailable", "job_id", call.job)
			return
		}
		if !responsePriced && errors.Is(err, aicosttest.ErrUsageConflict) {
			s.recordLedgerConflict(ctx, logger, call)
			return
		}
		if errors.Is(err, aicosttest.ErrStatus) {
			failed(workermetrics.ErrorLedgerHTTPStatus)
		}
		logger.Debug("outstanding generation ledger not confirmed", "job_id", call.job,
			"rate_limited", errors.Is(err, aicosttest.ErrUsageRateLimited))
		return
	}
	consume, refund, ok := verifiedLedgerBill(usage, contract.Billing.QuotaPerUSD)
	if !ok {
		if !responsePriced {
			s.recordLedgerConflict(ctx, logger, call)
		}
		return
	}
	if _, err := s.recoverLedgerTask(ctx, call, d, usage); err != nil {
		failed(workermetrics.ErrorWorkerTaskFailed)
		logger.Warn("generation ledger task recovery deferred", "job_id", call.job)
	}
	if d.Status == string(Failed) {
		if verifiedProviderFailureCode(d.ErrorCode) && d.LedgerPriced && contract.BillingMode != models.BillingResponseUsage {
			var settled bool
			if err := s.updateDispatch(ctx, func(r repository) error {
				var err error
				settled, err = r.settleTerminatedMediaLedger(ctx, call, d, PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: consume, RefundRaw: refund})
				return err
			}); err != nil || settled {
				if err != nil {
					failed(workermetrics.ErrorWorkerTaskFailed)
				}
				return
			}
		}
	}
	if d.Status == string(Failed) && isGeneratedMedia(d.Capability) {
		var auditOnly bool
		err := s.updateDispatch(ctx, func(r repository) error {
			var err error
			auditOnly, err = r.auditLateMediaBill(ctx, call, PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: consume, RefundRaw: refund})
			return err
		})
		if err != nil {
			failed(workermetrics.ErrorWorkerTaskFailed)
			logger.Warn("late media bill audit deferred", "job_id", call.job)
		} else if auditOnly && usage.ConsumeUSD.Cmp(usage.RefundUSD) > 0 {
			logger.Info("undelivered media has verified upstream cost", "job_id", call.job)
		}
		return
	}
	if d.BillPosted {
		return
	}
	evidence := PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: consume, RefundRaw: refund}
	if isGeneratedMedia(d.Capability) && (d.Status == string(SubmitUnknown) || d.Status == string(Running)) {
		if err := s.updateDispatch(ctx, func(r repository) error { return r.auditActiveMediaBill(ctx, call, evidence) }); err != nil {
			failed(workermetrics.ErrorWorkerTaskFailed)
			logger.Warn("active media bill audit deferred", "job_id", call.job)
		}
		return
	}
	if responsePriced {
		return
	}
	err = s.updateDispatch(ctx, func(r repository) error {
		return r.applyWorkerBill(ctx, call, d, price, evidence)
	})
	if err != nil {
		failed(workermetrics.ErrorWorkerTaskFailed)
		logger.Warn("generation ledger settlement deferred", "job_id", call.job)
	}
}

func (s *Service) recordLedgerConflict(ctx context.Context, logger *slog.Logger, call unconfirmedLedgerCall) {
	if err := s.updateDispatch(ctx, func(r repository) error {
		// A pending settlement already has matched evidence recorded. A new
		// conflict must be visible without changing its last verified amounts.
		_, err := r.tx.Exec(ctx, `WITH active_job AS (
			 SELECT id,status FROM public.generation_jobs WHERE id=$3 AND status IN ('running','submit_unknown','settlement_pending') FOR UPDATE
			) UPDATE public.upstream_calls c SET reconciliation_status='mismatch'
			FROM active_job j WHERE c.id=$1 AND c.job_id=j.id AND c.upstream_request_id=$2
			AND (c.reconciliation_status='pending' OR (c.reconciliation_status='matched' AND j.status='settlement_pending'))`, call.call, call.request, call.job)
		return err
	}); err != nil {
		logger.Warn("generation ledger conflict persistence deferred", "job_id", call.job)
	}
}

func verifiedLedgerBill(usage aicosttest.UsageSummary, quota uint64) (string, string, bool) {
	if quota == 0 || usage.QuotaPerUSD == nil || usage.QuotaPerUSD.Cmp(new(big.Int).SetUint64(quota)) != 0 {
		return "", "", false
	}
	return unconfirmedLedgerAmounts(usage)
}

func unconfirmedLedgerAmounts(usage aicosttest.UsageSummary) (string, string, bool) {
	if usage.LogCount <= 0 || usage.ConsumeUSD == nil || usage.RefundUSD == nil ||
		usage.RefundUSD.Sign() < 0 || usage.ConsumeUSD.Cmp(usage.RefundUSD) < 0 {
		return "", "", false
	}
	consume, refund := usage.ConsumeUSD.FloatString(12), usage.RefundUSD.FloatString(12)
	c, _ := new(big.Rat).SetString(consume)
	r, _ := new(big.Rat).SetString(refund)
	return consume, refund, postpayRawAmount.MatchString(consume) && postpayRawAmount.MatchString(refund) &&
		c.Cmp(usage.ConsumeUSD) == 0 && r.Cmp(usage.RefundUSD) == 0
}

func (s *Service) runOutstandingLedgerChecks(ctx context.Context, logger *slog.Logger, manual <-chan struct{}, monitor *workermetrics.Reconciliation) {
	defer monitor.Stop()
	monitor.Heartbeat(time.Now())
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-manual:
		}
		monitor.Heartbeat(time.Now())
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		s.checkOutstandingLedger(work, logger, monitor)
		cancel()
	}
}
