package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// Only an undelivered, financially unconfirmed failure can expire. A verified
// zero bill is evidence too. The original provider call is retained unchanged.
const unverifiedSettlementSQL = `j.status='failed' AND j.reservation_id IS NULL
 AND j.completed_at IS NOT NULL AND j.completed_at <= statement_timestamp()-interval '30 minutes'
 AND j.error_code IS DISTINCT FROM 'DELIVERY_TIMEOUT_SETTLEMENT_ABORTED'
 AND to_jsonb(c)->>'billing_disposition' IS DISTINCT FROM 'failed'
 AND j.task_completed_at IS NULL AND j.result_reference IS NULL
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
 AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND c.reconciliation_status IN ('pending','mismatch')
 AND COALESCE(c.consume_raw,0)=0 AND COALESCE(c.refund_raw,0)=0
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
 AND NOT EXISTS (SELECT 1 FROM public.aicost_original_bills b WHERE b.call_id=c.id)
 AND NOT EXISTS (SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id
   AND (a.matched_at IS NOT NULL OR a.consume_amount IS NOT NULL OR a.refund_amount IS NOT NULL))
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id
   AND l.entry_type IN ('generation_charge','generation_refund','generation_statement_adjustment'))
 AND NOT EXISTS (SELECT 1 FROM public.upstream_calls other WHERE other.job_id=j.id AND other.sequence_no<>1)`

func (r repository) pendingUnverifiedSettlementDeadlines(ctx context.Context, cursor string) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE `+unverifiedSettlementSQL+`
 AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid) ORDER BY j.id LIMIT $2`, cursor, reconciliationBatchSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingDispatch, error) {
		var item pendingDispatch
		err := row.Scan(&item.JobID, &item.UserID)
		return item, err
	})
}

func (r repository) finishUnverifiedSettlement(ctx context.Context, item pendingDispatch) error {
	// Settlement takes the user lock before the job and call locks.
	var owner, held, previousCode string
	err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE SKIP LOCKED`, item.UserID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	err = r.tx.QueryRow(ctx, `SELECT j.reserved_points::text,COALESCE(j.error_code,'') FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.id=$1 AND j.user_id=$2 AND `+unverifiedSettlementSQL+` FOR UPDATE OF j,c SKIP LOCKED`, item.JobID, owner).Scan(&held, &previousCode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	hold, err := wallet.ParseAmount(held)
	if err != nil {
		return err
	}
	if err = wallet.ReleasePostpayTx(ctx, r.tx, owner, item.JobID, hold); err != nil {
		return err
	}
	if _, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,error_code=$2,updated_at=clock_timestamp() WHERE id=$1`, item.JobID, jobstate.SettlementAbortedCode); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.audit_events(id,actor_type,action,resource_type,resource_id,outcome,metadata)
 VALUES(gen_random_uuid(),'system','generation.settlement_aborted','generation_job',$1,'succeeded',
 jsonb_build_object('reason','delivery_failed_30_minutes','previous_error_code',$2::text,'upstream_cost_verified',false,'wallet_release',$3::boolean))`, item.JobID, previousCode, hold.Sign() > 0)
	return err
}
