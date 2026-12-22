package jobs

import (
	"context"

	"ai-drama-studio-server/internal/jobstate"
	"github.com/jackc/pgx/v5"
)

type closeRepository struct {
	tx pgx.Tx
}

func (r closeRepository) lockReviewedBatchOwners(ctx context.Context, ordered []string) error {
	_, err := r.tx.Exec(ctx, `SELECT u.id FROM public.users u WHERE u.id IN (
		SELECT user_id FROM public.generation_jobs WHERE id::text=ANY($1::text[])) ORDER BY u.id FOR NO KEY UPDATE`, ordered)
	return err
}

func (r closeRepository) isReviewedForClose(ctx context.Context, id string) (bool, error) {
	var reviewed bool
	err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.generation_jobs j
		JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		JOIN public.unconfirmed_submission_checks a ON a.call_id=c.id AND a.matched_at IS NOT NULL
		WHERE j.id=$1 AND j.status='submit_unknown' AND j.capability='text'
		AND a.matched_at >= a.checked_at AND a.consume_amount=a.refund_amount
		AND j.updated_at < statement_timestamp()-interval '15 minutes')`, id).Scan(&reviewed)
	return reviewed, err
}

func (r closeRepository) lockOwner(ctx context.Context, id string) (string, error) {
	var owner string
	err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u JOIN public.generation_jobs j ON j.user_id=u.id
		WHERE j.id=$1 FOR NO KEY UPDATE OF u`, id).Scan(&owner)
	return owner, err
}

func (r closeRepository) lockJob(ctx context.Context, id, owner string) (status, code string, err error) {
	err = r.tx.QueryRow(ctx, `SELECT status,COALESCE(error_code,'') FROM public.generation_jobs
		WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, owner).Scan(&status, &code)
	return status, code, err
}

func (r closeRepository) lockCalls(ctx context.Context, id string) error {
	_, err := r.tx.Exec(ctx, `SELECT id FROM public.upstream_calls WHERE job_id=$1 ORDER BY sequence_no FOR UPDATE`, id)
	return err
}

const closeEligibleSQL = `(j.status='submit_unknown' AND j.completed_at IS NULL
	AND j.reservation_id IS NULL AND j.reserved_points=0 AND j.result_reference IS NULL
	AND NULLIF(j.upstream_task_id,'') IS NULL
	AND ( ` + closeWithoutChargeSQL + ` OR ` + closeWithPostedChargeSQL + `))`

const closeWithoutChargeSQL = `(j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
	AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1)
	AND NOT EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND (
	  c.status<>'unknown' OR c.reconciliation_status<>'pending' OR c.completed_at IS NOT NULL
	  OR c.observed_result IS NOT NULL OR c.inline_result IS NOT NULL OR NULLIF(c.upstream_task_id,'') IS NOT NULL
	  OR c.consume_raw<>0 OR c.refund_raw<>0
	  OR ((NULLIF(c.upstream_request_id,'') IS NOT NULL OR NULLIF(j.upstream_request_id,'') IS NOT NULL)
	    AND NOT EXISTS (SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id
	      AND a.matched_at >= a.checked_at AND a.consume_amount=a.refund_amount))))
	AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
	AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id
	  AND l.entry_type IN ('generation_charge','generation_reserve','generation_release','generation_refund')))`

// Closing a verified, charged but undeliverable request changes delivery
// only. Unknown or unpaid liabilities require reconciliation instead.
const closeWithPostedChargeSQL = `(j.due_points=j.charged_points AND EXISTS (
 SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id
 AND l.entry_type='generation_charge' AND -(l.delta_available+l.delta_reserved)=j.charged_points
 ) AND EXISTS (
 SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
 AND c.status='unknown' AND c.reconciliation_status='matched' AND NULLIF(c.upstream_request_id,'') IS NOT NULL
 AND COALESCE(c.submitted_at,j.created_at) <= statement_timestamp()-interval '15 minutes'
 ) AND NOT EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND (
   c.observed_result IS NOT NULL OR c.inline_result IS NOT NULL OR NULLIF(c.upstream_task_id,'') IS NOT NULL OR c.completed_at IS NOT NULL
 )))`

const closeGenerationSQL = `UPDATE public.generation_jobs j SET status='expired',error_code='OPERATOR_CLOSED',
	updated_at=clock_timestamp(),completed_at=clock_timestamp()
	WHERE j.id=$1 AND ` + closeEligibleSQL + `
	AND NOT EXISTS (SELECT 1 FROM public.upstream_calls state_call
	  WHERE state_call.job_id=j.id AND state_call.sequence_no=1 AND ` + jobstate.TextLedgerDelivery + `)
	RETURNING j.id::text`

func (r closeRepository) expireEligibleJob(ctx context.Context, id string) error {
	var closedID string
	return r.tx.QueryRow(ctx, closeGenerationSQL, id).Scan(&closedID)
}

func (r closeRepository) insertAudit(ctx context.Context, id, reason, actorType, actorID, code string) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome,metadata)
		VALUES(gen_random_uuid(),$1,NULLIF($2,'')::uuid,'generation.closed','generation_job',$3,'succeeded',
		jsonb_build_object('reason',$4::text,'previous_status','submit_unknown','previous_error_code',NULLIF($5::text,''),
			'upstream_canceled',false,'platform_billing_changed',false))`, actorType, actorID, id, reason, code)
	return err
}
