package generation

import (
	"context"
	"errors"
	"log/slog"
	"math/big"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"github.com/jackc/pgx/v5"
)

type unconfirmedLedgerCall struct{ job, owner, call, request string }

// Claims are shared across API nodes. Older audit matches still require a
// fresh lookup; they were not checked against the admission quota unit.
const claimUnconfirmedLedgerSQL = `WITH candidate AS (
 SELECT j.id AS job_id,j.user_id AS owner_id,c.id AS call_id,c.upstream_request_id
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 LEFT JOIN public.unconfirmed_submission_checks a ON a.call_id=c.id
 WHERE j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
    AND ((j.status='submit_unknown' AND c.status='unknown' AND c.submitted_at <= statement_timestamp()-interval '10 minutes')
      OR (j.status='running' AND c.submitted_at <= statement_timestamp()-interval '5 minutes')
      OR (j.status='settlement_pending' AND c.status='succeeded'))
    AND NULLIF(c.upstream_request_id,'') IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge' AND l.source_id=j.id AND l.user_id=j.user_id)
    AND (a.call_id IS NULL OR a.checked_at <= statement_timestamp()-interval '5 minutes')
 ORDER BY COALESCE(a.checked_at,c.submitted_at,j.created_at),j.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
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

func (s *Service) checkOutstandingLedger(ctx context.Context, logger *slog.Logger) {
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
		logger.Warn("outstanding generation ledger scan failed")
		return
	}
	if call.call == "" {
		return
	}
	d, err := s.lookup(ctx, call.owner, "", call.job, false)
	if err != nil || d.CallID != call.call || d.RequestID != call.request {
		return
	}
	contract, price, err := readContract(d)
	if err != nil {
		return
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok || clients.Ledger == nil {
		logger.Warn("outstanding generation ledger unavailable", "job_id", call.job)
		return
	}
	usage, err := clients.Ledger.ReconcileUsage(ctx, call.request, d.Model)
	if err != nil {
		logger.Debug("outstanding generation ledger not confirmed", "job_id", call.job,
			"rate_limited", errors.Is(err, aicosttest.ErrUsageRateLimited))
		return
	}
	consume, refund, ok := verifiedLedgerBill(usage, contract.Billing.QuotaPerUSD)
	if !ok {
		return
	}
	evidence := PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: consume, RefundRaw: refund}
	err = s.updateDispatch(ctx, func(r repository) error {
		return r.applyWorkerBill(ctx, call, d, price, evidence)
	})
	if err != nil {
		logger.Warn("generation ledger settlement deferred", "job_id", call.job)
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

func (s *Service) runOutstandingLedgerChecks(ctx context.Context, logger *slog.Logger, manual <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-manual:
		}
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		s.checkOutstandingLedger(work, logger)
		cancel()
	}
}
