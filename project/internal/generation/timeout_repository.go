package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

// No expiry for a known provider ID or any result or billing evidence. This is
// a platform timeout, not a claim that an unidentifiable provider call is free.
const unconfirmedTimeoutPredicate = `j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
 AND ((j.status='submit_unknown' AND c.status='unknown') OR (j.status='submitting' AND c.status='submitting'))
 AND NOT (j.status='submit_unknown' AND ` + mediaCapabilitySQL + `)
 AND CASE WHEN j.error_code='UPSTREAM_RESULT_UNTRACEABLE' OR j.status='submitting' THEN GREATEST(c.submitted_at,j.updated_at)
  ELSE COALESCE(c.submitted_at,j.updated_at) END <= statement_timestamp()-CASE
  WHEN j.status='submit_unknown' AND j.capability='text' THEN interval '0 seconds'
  WHEN j.status='submitting' AND j.capability='text' AND j.reserved_points=0 THEN interval '5 minutes'
  ELSE interval '15 minutes' END
 AND NULLIF(j.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
 AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(c.upstream_task_id,'') IS NULL
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND c.completed_at IS NULL AND c.consume_raw=0 AND c.refund_raw=0 AND c.reconciliation_status='pending'
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)`

// A persisted upstream ID is proof of traceability, not delivery or a charge.
// Live synchronous text and image dispatches advance updated_at while
// waiting for the upstream connection.
const recoverableSubmissionPredicate = `j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
 AND j.status='submitting' AND c.status='submitting'
 AND GREATEST(c.submitted_at,j.updated_at) <= statement_timestamp()-CASE
  WHEN j.capability='text' AND j.reserved_points=0 THEN interval '5 minutes'
  ELSE interval '15 minutes' END
 AND COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),NULLIF(c.upstream_task_id,''),NULLIF(j.upstream_task_id,'')) IS NOT NULL
 AND (NULLIF(c.upstream_request_id,'') IS NULL OR NULLIF(j.upstream_request_id,'') IS NULL OR c.upstream_request_id=j.upstream_request_id)
 AND (NULLIF(c.upstream_task_id,'') IS NULL OR NULLIF(j.upstream_task_id,'') IS NULL OR c.upstream_task_id=j.upstream_task_id)
 AND c.completed_at IS NULL`

// Old acknowledged rows with no path to a result enter the same uncertainty
// workflow, but retain their accounting evidence. A usable media task or any
// observed result is never demoted by elapsed time alone.
const recoverableRunningPredicate = `j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
 AND j.status='running' AND c.status IN ('accepted','running','unknown')
 AND j.capability='text'
 AND GREATEST(c.submitted_at,j.updated_at) <= statement_timestamp()-interval '15 minutes'
 AND c.observed_result IS NULL AND c.inline_result IS NULL AND j.result_reference IS NULL
 AND j.completed_at IS NULL AND c.completed_at IS NULL`

const deliveryDeadlineCode = "DELIVERY_DEADLINE_EXCEEDED"
const textStreamIncompleteCode = "TEXT_STREAM_INCOMPLETE"

// A synchronous text response cannot be fetched again after its stream ends.
// Keep the original call open for accounting when it has a request ID.
func (r repository) finishIncompleteText(ctx context.Context, d dispatchRecord) (bool, error) {
	var owner string
	if err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u
 JOIN public.generation_jobs j ON j.user_id=u.id WHERE j.id=$1 FOR NO KEY UPDATE OF u`, d.JobID).Scan(&owner); err != nil {
		return false, err
	}
	tag, err := r.tx.Exec(ctx, `WITH active AS (
 SELECT j.id FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND j.capability='text' AND j.reservation_id IS NULL
 AND j.status IN ('running','submit_unknown') AND c.status IN ('running','unknown','accepted')
 AND NULLIF(c.upstream_request_id,'') IS NOT NULL AND NULLIF(c.upstream_task_id,'') IS NULL
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND j.completed_at IS NULL AND c.completed_at IS NULL FOR UPDATE OF j,c
 ) UPDATE public.generation_jobs j SET status='failed',error_code=$4,
 completed_at=clock_timestamp(),updated_at=clock_timestamp() FROM active a WHERE j.id=a.id`,
		d.JobID, owner, d.CallID, textStreamIncompleteCode)
	return err == nil && tag.RowsAffected() == 1, err
}

func definitivePreSendFailure(d dispatchRecord, err error) bool {
	if d.RequestID != "" || d.TaskID != "" {
		return false
	}
	if d.Capability == "text" {
		return errors.Is(err, textstream.ErrNotSent) || errors.Is(err, textstream.ErrRequest) || errors.Is(err, textstream.ErrCredential)
	}
	return errors.Is(err, upstreammedia.ErrVideoInput) || errors.Is(err, upstreammedia.ErrImageInput) || errors.Is(err, upstreammedia.ErrImageRequestTooLarge) || errors.Is(err, upstreammedia.ErrCredential)
}

// Use the original submission time, never updated_at: progress, ledger reads,
// and retries of status GETs must not extend the delivery window.
const deliveryDeadlineElapsedSQL = `COALESCE(c.submitted_at,j.created_at) <= statement_timestamp()-CASE
  WHEN j.capability='text' THEN interval '15 minutes' ELSE interval '30 minutes' END`

func (r repository) expireTraceableDeliveries(ctx context.Context) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `WITH candidates AS (
 SELECT j.id, CASE WHEN j.capability='text' AND j.status='submit_unknown' THEN $2::text ELSE $1::text END AS code
 FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.reservation_id IS NULL AND `+dispatchProvenanceSQL+` AND NOT (`+mediaCapabilitySQL+`)
 AND ((j.status='running' AND c.status IN ('accepted','running','unknown')) OR (j.status='submit_unknown' AND c.status='unknown'))
 AND COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),NULLIF(c.upstream_task_id,''),NULLIF(j.upstream_task_id,'')) IS NOT NULL
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND j.completed_at IS NULL AND c.completed_at IS NULL
 AND ((j.capability='text' AND j.status='submit_unknown') OR `+deliveryDeadlineElapsedSQL+`)
  AND NOT (j.capability='text' AND j.status='running' AND c.status='running'
    AND j.updated_at > statement_timestamp()-interval '5 minutes')
 ORDER BY COALESCE(c.submitted_at,j.created_at),j.id LIMIT 12 FOR UPDATE OF j,c SKIP LOCKED
 ) UPDATE public.generation_jobs j SET status='failed',error_code=x.code,completed_at=clock_timestamp(),updated_at=clock_timestamp()
 FROM candidates x WHERE j.id=x.id RETURNING j.id::text,j.user_id::text`, deliveryDeadlineCode, textStreamIncompleteCode)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingDispatch, error) {
		var item pendingDispatch
		err := row.Scan(&item.JobID, &item.UserID)
		return item, err
	})
}

// failUnsentDispatch is only for a local failure or an authoritative transport
// signal proving no attempt reached the upstream. Recheck persisted evidence
// while locking in the same order as settlement before releasing any hold.
func (r repository) failUnsentDispatch(ctx context.Context, d dispatchRecord) error {
	var owner, held string
	if err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u JOIN public.generation_jobs j ON j.user_id=u.id
 WHERE j.id=$1 FOR NO KEY UPDATE OF u`, d.JobID).Scan(&owner); err != nil {
		return err
	}
	err := r.tx.QueryRow(ctx, `SELECT j.reserved_points::text FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.id=$1 AND c.id=$2 AND j.user_id=$3 AND j.reservation_id IS NULL
 AND j.status='submitting' AND c.status='submitting'
 AND NULLIF(j.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
 AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(c.upstream_task_id,'') IS NULL
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
 AND c.consume_raw=0 AND c.refund_raw=0 AND c.reconciliation_status='pending'
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 FOR UPDATE OF j,c`, d.JobID, d.CallID, owner).Scan(&held)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	hold, err := wallet.ParseAmount(held)
	if err != nil {
		return err
	}
	if err := wallet.ReleasePostpayTx(ctx, r.tx, owner, d.JobID, hold); err != nil {
		return err
	}
	if _, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status='failed',reconciliation_status='not_required',
 completed_at=clock_timestamp() WHERE id=$1`, d.CallID); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code='UPSTREAM_NOT_SENT',
 reserved_points=0,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`, d.JobID)
	return err
}

func (r repository) recoverSubmitting(ctx context.Context) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `WITH candidates AS (
 SELECT j.id,j.user_id,j.updated_at,c.id AS call_id,
  CASE WHEN j.status='running' THEN 'UPSTREAM_RESULT_UNTRACEABLE' ELSE 'UPSTREAM_RESPONSE_INCOMPLETE' END AS code,
  COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,'')) AS request_id,
  COALESCE(NULLIF(c.upstream_task_id,''),NULLIF(j.upstream_task_id,'')) AS task_id
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE (`+recoverableSubmissionPredicate+`) OR (`+recoverableRunningPredicate+`)
 ORDER BY j.updated_at,j.id LIMIT 12 FOR UPDATE OF j,c SKIP LOCKED
 ), recovered AS (
 UPDATE public.upstream_calls c SET status='unknown',upstream_request_id=x.request_id,upstream_task_id=x.task_id,
  submitted_at=COALESCE(c.submitted_at,x.updated_at)
 FROM candidates x WHERE c.id=x.call_id
 RETURNING c.job_id,c.upstream_request_id,c.upstream_task_id,x.code
 ) UPDATE public.generation_jobs j SET status='submit_unknown',error_code=c.code,
  upstream_request_id=c.upstream_request_id,upstream_task_id=c.upstream_task_id,updated_at=clock_timestamp()
 FROM recovered c WHERE j.id=c.job_id RETURNING j.id::text,j.user_id::text`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingDispatch, error) {
		var item pendingDispatch
		err := row.Scan(&item.JobID, &item.UserID)
		return item, err
	})
}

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
