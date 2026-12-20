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

type unconfirmedLedgerCall struct{ job, call, request, model, scope string }

// Claims are shared across API nodes. A failed lookup may be retried after the
// cooldown, and a matched bill is recorded separately from settlement evidence.
const claimUnconfirmedLedgerSQL = `WITH candidate AS (
 SELECT j.id AS job_id,c.id AS call_id,c.upstream_request_id,c.upstream_model_id,c.credential_scope
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 LEFT JOIN public.unconfirmed_submission_checks a ON a.call_id=c.id
 WHERE j.status='submit_unknown' AND j.capability='text' AND c.status='unknown'
   AND c.observed_result IS NULL AND NULLIF(c.upstream_request_id,'') IS NOT NULL
   AND COALESCE(c.submitted_at,j.updated_at) <= statement_timestamp()-interval '5 minutes'
   AND (a.call_id IS NULL OR (a.matched_at IS NULL AND a.checked_at <= statement_timestamp()-interval '5 minutes'))
 ORDER BY a.checked_at NULLS FIRST,j.created_at,j.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
 ), claimed AS (
 INSERT INTO public.unconfirmed_submission_checks AS a (call_id,checked_at)
 SELECT call_id,statement_timestamp() FROM candidate
 ON CONFLICT (call_id) DO UPDATE SET checked_at=EXCLUDED.checked_at
 WHERE a.matched_at IS NULL AND a.checked_at <= statement_timestamp()-interval '5 minutes'
 RETURNING call_id
 ) SELECT job_id::text,candidate.call_id::text,upstream_request_id,upstream_model_id,credential_scope
 FROM candidate JOIN claimed USING (call_id)`

const saveUnconfirmedLedgerSQL = `UPDATE public.unconfirmed_submission_checks a SET
 matched_at=clock_timestamp(),consume_amount=$2::text::numeric,refund_amount=$3::text::numeric
 FROM public.upstream_calls c JOIN public.generation_jobs j ON j.id=c.job_id
 WHERE a.call_id=$1 AND a.call_id=c.id AND a.matched_at IS NULL AND j.status='submit_unknown'
 AND c.status='unknown' AND c.observed_result IS NULL AND c.upstream_request_id=$4`

func (s *Service) checkUnconfirmedLedger(ctx context.Context, logger *slog.Logger) {
	var call unconfirmedLedgerCall
	err := s.updateDispatch(ctx, func(r repository) error {
		var installed bool
		if err := r.tx.QueryRow(ctx, `SELECT to_regclass('public.unconfirmed_submission_checks') IS NOT NULL`).Scan(&installed); err != nil || !installed {
			return err
		}
		err := r.tx.QueryRow(ctx, claimUnconfirmedLedgerSQL).Scan(&call.job, &call.call, &call.request, &call.model, &call.scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		logger.Warn("unconfirmed submission ledger scan failed")
		return
	}
	if call.call == "" {
		return
	}
	clients, ok := s.upstreamClients(call.scope)
	if !ok || clients.Ledger == nil {
		logger.Warn("unconfirmed submission ledger unavailable", "job_id", call.job)
		return
	}
	usage, err := clients.Ledger.ReconcileUsage(ctx, call.request, call.model)
	if err != nil {
		logger.Debug("unconfirmed submission ledger not confirmed", "job_id", call.job,
			"rate_limited", errors.Is(err, aicosttest.ErrUsageRateLimited))
		return
	}
	consume, refund, ok := unconfirmedLedgerAmounts(usage)
	if !ok {
		return
	}
	var recorded bool
	err = s.updateDispatch(ctx, func(r repository) error {
		tag, err := r.tx.Exec(ctx, saveUnconfirmedLedgerSQL, call.call, consume, refund, call.request)
		recorded = tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		logger.Warn("unconfirmed submission ledger evidence not saved", "job_id", call.job)
	} else if recorded {
		logger.Info("unconfirmed submission upstream bill matched; manual review required", "job_id", call.job,
			"upstream_consume_cny", consume, "upstream_refund_cny", refund)
	}
}

func unconfirmedLedgerAmounts(usage aicosttest.UsageSummary) (string, string, bool) {
	if usage.LogCount <= 0 || usage.ConsumeUSD == nil || usage.RefundUSD == nil ||
		usage.RefundUSD.Sign() < 0 || usage.ConsumeUSD.Cmp(usage.RefundUSD) < 0 {
		return "", "", false
	}
	consume, refund := usage.ConsumeUSD.FloatString(12), usage.RefundUSD.FloatString(12)
	c, _ := new(big.Rat).SetString(consume)
	r, _ := new(big.Rat).SetString(refund)
	return consume, refund, c.Cmp(usage.ConsumeUSD) == 0 && r.Cmp(usage.RefundUSD) == 0
}

func (s *Service) runUnconfirmedLedgerChecks(ctx context.Context, logger *slog.Logger, manual <-chan struct{}) {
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
		s.checkUnconfirmedLedger(work, logger)
		cancel()
	}
}
