package generation

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

type postpayJob struct {
	status, callStatus, keyID, requestID, billingUnit string
	due, charged                                      *string
	priceRule                                         []byte
	priceSource                                       models.PriceSource
	hold, executionGroup                              string
}

func (r repository) lockPostpayJob(ctx context.Context, req PostpaySettlementRequest) (postpayJob, error) {
	var userID string
	// Existing liabilities remain payable after user deactivation. Use the same
	// user-first lock order as admission and wallet recharge.
	err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE`, req.UserID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return postpayJob{}, ErrTransition
	}
	if err != nil {
		return postpayJob{}, err
	}
	var j postpayJob
	err = r.tx.QueryRow(ctx, `SELECT j.status,c.status,COALESCE(j.api_key_id::text,''),
		COALESCE(c.upstream_request_id,j.upstream_request_id,''),
		COALESCE(`+jobBillingSnapshotSQL+`->>'billing_unit',p.billing_unit),
		COALESCE(`+jobBillingSnapshotSQL+`->'pricing_rule',p.pricing_rule),j.due_points::text,j.charged_points::text,
		`+dispatchPriceSourceSQL+`,j.reserved_points::text,
		COALESCE(c.dispatch_constraints #>> '{aicost_billing,group}','')
		FROM public.generation_jobs j
		JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON `+legacyDispatchPriceSQL+` AND p.offering_id=j.offering_id
		WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND j.reservation_id IS NULL
		AND `+dispatchPriceAvailableSQL+` AND (j.reserved_points=0 OR `+dispatchLedgerPricedSQL+`)
		AND (j.status='succeeded' OR j.refunded_points=0) AND c.request_fingerprint=j.request_fingerprint
		AND (c.upstream_request_id IS NULL OR j.upstream_request_id IS NULL OR c.upstream_request_id=j.upstream_request_id)
		AND (c.upstream_task_id IS NULL OR j.upstream_task_id IS NULL OR c.upstream_task_id=j.upstream_task_id)
		FOR UPDATE OF j,c`, req.JobID, req.UserID, req.CallID).
		Scan(&j.status, &j.callStatus, &j.keyID, &j.requestID, &j.billingUnit, &j.priceRule, &j.due, &j.charged, &j.priceSource, &j.hold, &j.executionGroup)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, ErrTransition
	}
	return j, err
}

func (r repository) checkPostpayReplay(ctx context.Context, req PostpaySettlementRequest, job postpayJob, usage []byte, e PostpayEvidence, charge wallet.Amount) error {
	if job.callStatus != "succeeded" || job.charged == nil {
		return ErrTransition
	}
	posted := charge.String()
	if job.due == nil || *job.due != posted {
		return ErrStoreConflict
	}
	if job.status == string(SettlementPending) {
		posted = wallet.Amount{}.String()
	}
	if *job.charged != posted {
		return ErrStoreConflict
	}
	var same bool
	err := r.tx.QueryRow(ctx, `SELECT u.usage_dimensions=$3::jsonb AND u.source=$4
		AND u.upstream_event_id IS NOT DISTINCT FROM NULLIF($5,'')
		AND c.consume_raw=$6::text::numeric AND c.refund_raw=$7::text::numeric
		AND u.user_charged_points=$8::text::numeric
		AND j.result_reference IS NOT DISTINCT FROM NULLIF($9,'')
		AND j.result_expires_at IS NOT DISTINCT FROM $10::timestamptz
		FROM public.usage_records u JOIN public.generation_jobs j ON j.id=u.job_id
		JOIN public.upstream_calls c ON c.id=u.upstream_call_id
		WHERE u.job_id=$1 AND u.sequence_no=1 AND u.upstream_call_id=$2`,
		req.JobID, req.CallID, usage, e.Source, e.UpstreamEventID, e.ConsumeRaw, e.RefundRaw, posted,
		e.ResultReference, e.ResultExpiresAt).Scan(&same)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !same {
		return ErrStoreConflict
	}
	return err
}

func (r repository) recordPostpayUsage(ctx context.Context, req PostpaySettlementRequest, requestID string, usage []byte, e PostpayEvidence) error {
	reconciliation := "pending"
	if e.Source == "upstream_log" {
		reconciliation = "matched"
	}
	_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status='succeeded',
		consume_raw=$2::text::numeric,refund_raw=$3::text::numeric,reconciliation_status=$4,
		completed_at=clock_timestamp() WHERE id=$1`, req.CallID, e.ConsumeRaw, e.RefundRaw, reconciliation)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.usage_records
		(id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,
		usage_dimensions,upstream_consume,upstream_refund,reconciliation_status,occurred_at)
		VALUES (gen_random_uuid(),$1,$2,1,$3,NULLIF($4,''),NULLIF($5,''),$6::jsonb,
		trunc($7::text::numeric,6),trunc($8::text::numeric,6),$9,clock_timestamp())`,
		req.JobID, req.CallID, e.Source, requestID, e.UpstreamEventID, usage, e.ConsumeRaw, e.RefundRaw, reconciliation)
	return err
}

func (r repository) setPostpayUsageCharge(ctx context.Context, req PostpaySettlementRequest, charge wallet.Amount) error {
	tag, err := r.tx.Exec(ctx, `UPDATE public.usage_records SET user_charged_points=$3::text::numeric
		WHERE job_id=$1 AND upstream_call_id=$2 AND sequence_no=1`, req.JobID, req.CallID, charge.String())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrTransition
	}
	return err
}

func (r repository) finishPostpayJob(ctx context.Context, jobID string, status Phase, charge wallet.Amount, e PostpayEvidence) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status=$2::text,
		due_points=$3::text::numeric,
		charged_points=CASE WHEN $2='succeeded' THEN $3::text::numeric ELSE 0 END,
		reserved_points=CASE WHEN $2='succeeded' THEN 0 ELSE reserved_points END,
		result_reference=NULLIF($4,''),result_expires_at=$5,error_code=NULL,
		completed_at=CASE WHEN $2='succeeded' THEN clock_timestamp() ELSE NULL END,
		updated_at=clock_timestamp() WHERE id=$1`, jobID, string(status), charge.String(), e.ResultReference, e.ResultExpiresAt)
	return err
}
