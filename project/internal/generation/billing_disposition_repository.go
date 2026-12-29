package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/wallet"

	"github.com/jackc/pgx/v5"
)

// A failed delivery alone is insufficient: only terminal failures with an
// original identifier, or explicitly unusable response evidence, are examined.
// Existing charges and confirmed bills always retain their settlement paths.
const billingDecisionCandidateSQL = `j.reservation_id IS NULL
 AND j.error_code IS DISTINCT FROM 'DELIVERY_TIMEOUT_SETTLEMENT_ABORTED'
 AND ` + dispatchProvenanceSQL + `
 AND c.billing_disposition IS NULL AND c.reconciliation_status IN ('pending','mismatch')
 AND (c.billing_response_unusable OR (c.status='failed' AND
   (NULLIF(c.upstream_request_id,'') IS NOT NULL OR NULLIF(c.upstream_task_id,'') IS NOT NULL)))
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
 AND COALESCE(c.consume_raw,0)=0 AND COALESCE(c.refund_raw,0)=0
 AND ((j.status='failed' AND c.status='failed' AND c.observed_result IS NULL
       AND (NULLIF(c.upstream_request_id,'') IS NOT NULL OR NULLIF(c.upstream_task_id,'') IS NOT NULL))
   OR c.billing_response_unusable)
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id
   AND l.source_id=j.id AND l.entry_type='generation_charge')
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
 AND NOT EXISTS (SELECT 1 FROM public.aicost_original_bills b WHERE b.call_id=c.id)`

func (r repository) recordUnusableBillingResponse(ctx context.Context, d dispatchRecord) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET billing_response_unusable=true
	 WHERE id=$1 AND job_id=$2 AND billing_disposition IS NULL`, d.CallID, d.JobID)
	return err
}

func (r repository) decideUnbillableResponse(ctx context.Context, d dispatchRecord) (bool, error) {
	var owner string
	err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u
	 JOIN public.generation_jobs j ON j.user_id=u.id WHERE j.id=$1 FOR NO KEY UPDATE OF u`, d.JobID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var held, reason string
	var supportsVerification bool
	err = r.tx.QueryRow(ctx, `SELECT j.reserved_points::text,
	 (`+dispatchStatementPricedSQL+` OR `+aicostFrozenSQL+` OR `+dispatchLedgerPricedSQL+`),
	 CASE WHEN c.billing_response_unusable THEN 'response_unbillable' ELSE 'upstream_failed' END
	 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
	 LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
	 WHERE j.id=$1 AND c.id=$2 AND `+billingDecisionCandidateSQL+` FOR UPDATE OF j,c`,
		d.JobID, d.CallID).Scan(&held, &supportsVerification, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	disposition := "awaiting_verification"
	if !supportsVerification {
		disposition = "failed"
		hold, err := wallet.ParseAmount(held)
		if err != nil {
			return false, err
		}
		if err = wallet.ReleasePostpayTx(ctx, r.tx, owner, d.JobID, hold); err != nil {
			return false, err
		}
		if _, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,
		 billing_pending_since=NULL,updated_at=clock_timestamp() WHERE id=$1`, d.JobID); err != nil {
			return false, err
		}
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.upstream_calls SET billing_disposition=$2,
	 billing_disposition_reason=$3 WHERE id=$1`, d.CallID, disposition, reason)
	return err == nil, err
}
