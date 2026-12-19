package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// No expiry for a known provider ID or any result or billing evidence. This is
// a platform timeout, not a claim that an unidentifiable provider call is free.
const unconfirmedTimeoutPredicate = `j.api_key_id IS NOT NULL AND j.reservation_id IS NULL
 AND ((j.status='submit_unknown' AND c.status='unknown') OR (j.status='submitting' AND c.status='submitting'))
 AND COALESCE(c.submitted_at,j.updated_at) <= statement_timestamp()-CASE
  WHEN j.status='submit_unknown' AND j.capability='text' AND j.reserved_points=0 THEN interval '2 minutes'
  WHEN j.status='submitting' AND j.capability='text' AND j.reserved_points=0 THEN interval '5 minutes'
  ELSE interval '15 minutes' END
 AND NULLIF(j.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
 AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(c.upstream_task_id,'') IS NULL
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND c.completed_at IS NULL AND c.consume_raw=0 AND c.refund_raw=0 AND c.reconciliation_status='pending'
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)`

func (r repository) unconfirmedTimeouts(ctx context.Context) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE `+unconfirmedTimeoutPredicate+`
 ORDER BY j.updated_at,j.id LIMIT 12`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingDispatch, error) {
		var item pendingDispatch
		err := row.Scan(&item.JobID, &item.UserID)
		return item, err
	})
}

func (r repository) expireUnconfirmed(ctx context.Context, item pendingDispatch) (bool, error) {
	var owner, held, callID string
	if err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE SKIP LOCKED`, item.UserID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	err := r.tx.QueryRow(ctx, `SELECT j.reserved_points::text,c.id::text FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE j.id=$1 AND j.user_id=$2 AND `+unconfirmedTimeoutPredicate+`
 FOR UPDATE OF j,c SKIP LOCKED`, item.JobID, owner).Scan(&held, &callID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	hold, err := wallet.ParseAmount(held)
	if err != nil {
		return false, err
	}
	if err = wallet.ReleasePostpayTx(ctx, r.tx, owner, item.JobID, hold); err != nil {
		return false, err
	}
	// Preserve unknown and pending on the provider record: no provider outcome
	// was established. The local job is terminal and no longer holds funds.
	if _, err = r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status='unknown' WHERE id=$1`, callID); err != nil {
		return false, err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='expired',error_code='SUBMIT_TIMEOUT_UNCONFIRMED',
 reserved_points=0,updated_at=clock_timestamp(),completed_at=clock_timestamp() WHERE id=$1`, item.JobID)
	return err == nil, err
}
