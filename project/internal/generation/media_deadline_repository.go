package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const mediaSubmitNoChargeCode = "MEDIA_SUBMIT_TIMEOUT_NO_CHARGE"
const mediaDeliveryNoChargeCode = "MEDIA_DELIVERY_TIMEOUT_NO_CHARGE"
const mediaDeliveryReviewCode = "MEDIA_DELIVERY_BILL_REVIEW"
const mediaDeliveryCostAbsorbedCode = "MEDIA_DELIVERY_TIMEOUT_COST_ABSORBED"

const mediaCapabilitySQL = `j.capability IN ('image_generation','image_edit','video_generation')`
const mediaTaskIDSQL = `COALESCE(NULLIF(c.upstream_task_id,''),NULLIF(j.upstream_task_id,''))`

func isGeneratedMedia(capability string) bool {
	return capability == "image_generation" || capability == "image_edit" || capability == "video_generation"
}

const mediaDeadlineCandidateSQL = `(` + mediaCapabilitySQL + `) AND j.reservation_id IS NULL AND ` + dispatchProvenanceSQL + `
 AND j.result_reference IS NULL AND c.observed_result IS NULL AND c.inline_result IS NULL AND c.completed_at IS NULL
 AND ( (j.status IN ('running','submit_unknown') AND j.completed_at IS NULL AND c.status IN ('accepted','running','unknown')
          AND ` + mediaTaskIDSQL + ` IS NULL
          AND (j.error_code IS DISTINCT FROM '` + mediaDeliveryReviewCode + `' OR j.updated_at <= statement_timestamp()-interval '5 minutes')
          AND (COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,'')) IS NULL
               OR GREATEST(COALESCE(c.submitted_at,j.created_at),j.updated_at) <= statement_timestamp()-interval '30 minutes'))
       OR (j.status='failed' AND j.error_code='DELIVERY_DEADLINE_EXCEEDED' AND ` + mediaNoCustomerBillSQL + `))`

// Never release through this path once a customer bill is prepared or posted.
// The separate upstream audit is evidence of our cost, not a wallet charge.
const mediaNoCustomerBillSQL = `j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
	 AND c.reconciliation_status<>'matched'
	 AND NOT EXISTS (SELECT 1 FROM public.aicost_original_bills b WHERE b.call_id=c.id)
	 AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
	 AND NOT (` + aicostFrozenSQL + ` AND EXISTS (
	   SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id AND a.matched_at IS NOT NULL))
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge')
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)`
const mediaNoNetUpstreamCostSQL = `c.consume_raw <= c.refund_raw
 AND NOT EXISTS (SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id AND a.consume_amount>a.refund_amount)`

func (r repository) pendingMediaDeadlines(ctx context.Context, cursor string) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE `+mediaDeadlineCandidateSQL+`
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

// finishMediaDeadline serializes with customer settlement and rechecks all
// persisted evidence. The provider call stays intact: this is a local closure,
// not a statement that the provider rejected or canceled the request.
func (r repository) finishMediaDeadline(ctx context.Context, item pendingDispatch, evidence *PostpayEvidence) (string, error) {
	var owner string
	if err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE SKIP LOCKED`, item.UserID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	var held, status, callID, requestID string
	var hasTask bool
	// Lock first, then take a fresh statement snapshot for the financial check.
	err := r.tx.QueryRow(ctx, `SELECT j.reserved_points::text,j.status,c.id::text,COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),''),`+mediaTaskIDSQL+` IS NOT NULL
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.id=$1 AND j.user_id=$2 AND `+mediaDeadlineCandidateSQL+` FOR UPDATE OF j,c SKIP LOCKED`, item.JobID, owner).
		Scan(&held, &status, &callID, &requestID, &hasTask)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if evidence != nil && requestID != "" && evidence.UpstreamEventID == requestID {
		if err := r.upsertMediaLedgerAudit(ctx, callID, *evidence); err != nil {
			return "", err
		}
	}
	var noNetUpstreamCost, noCustomerBill bool
	if err := r.tx.QueryRow(ctx, `SELECT `+mediaNoNetUpstreamCostSQL+`, `+mediaNoCustomerBillSQL+` FROM public.generation_jobs j
	 JOIN public.upstream_calls c ON c.id=$2 AND c.job_id=j.id WHERE j.id=$1`, item.JobID, callID).Scan(&noNetUpstreamCost, &noCustomerBill); err != nil {
		return "", err
	}
	code := deliveryDeadlineCode
	if noCustomerBill {
		hold, err := wallet.ParseAmount(held)
		if err != nil {
			return "", err
		}
		if err := wallet.ReleasePostpayTx(ctx, r.tx, owner, item.JobID, hold); err != nil {
			return "", err
		}
		// The platform has closed the unconfirmed customer liability. Do not
		// keep polling it as an outstanding bill after releasing the hold.
		if _, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='not_required'
		 WHERE id=$1 AND reconciliation_status IN ('pending','mismatch')`, callID); err != nil {
			return "", err
		}
		code, held = mediaDeliveryNoChargeCode, "0"
		if !hasTask && status != "failed" {
			code = mediaSubmitNoChargeCode
		}
		if !noNetUpstreamCost {
			code = mediaDeliveryCostAbsorbedCode
		}
	} else {
		if status == "failed" {
			return "", nil
		}
		// Existing customer billing is not overridden by delivery expiry.
		// Close delivery, but leave the hold and charge records untouched.
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code=$2,reserved_points=$3::text::numeric,
 completed_at=COALESCE(completed_at,clock_timestamp()),updated_at=clock_timestamp() WHERE id=$1`, item.JobID, code, held)
	return code, err
}

func (r repository) upsertMediaLedgerAudit(ctx context.Context, callID string, e PostpayEvidence) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.unconfirmed_submission_checks (call_id,checked_at,matched_at,consume_amount,refund_amount)
 VALUES ($1,statement_timestamp(),statement_timestamp(),$2::text::numeric,$3::text::numeric)
 ON CONFLICT (call_id) DO UPDATE SET checked_at=EXCLUDED.checked_at,matched_at=EXCLUDED.matched_at,
 consume_amount=EXCLUDED.consume_amount,refund_amount=EXCLUDED.refund_amount`, callID, e.ConsumeRaw, e.RefundRaw)
	return err
}

func (r repository) auditLateMediaBill(ctx context.Context, call unconfirmedLedgerCall, evidence PostpayEvidence) (bool, error) {
	return r.auditMediaBill(ctx, call, evidence, `(`+mediaNoChargeTerminalSQL+` OR `+ledgerDeadlineMediaSQL+`)`)
}

func (r repository) auditActiveMediaBill(ctx context.Context, call unconfirmedLedgerCall, evidence PostpayEvidence) error {
	_, err := r.auditMediaBill(ctx, call, evidence, `(`+mediaCapabilitySQL+` AND j.status IN ('submit_unknown','running'))`)
	return err
}

func (r repository) auditMediaBill(ctx context.Context, call unconfirmedLedgerCall, evidence PostpayEvidence, stateSQL string) (bool, error) {
	var matched bool
	err := r.tx.QueryRow(ctx, `SELECT true FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
 WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND c.sequence_no=1 AND c.upstream_request_id=$4
 AND `+stateSQL+` FOR UPDATE OF j,c`, call.job, call.owner, call.call, call.request).Scan(&matched)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, r.upsertMediaLedgerAudit(ctx, call.call, evidence)
}
