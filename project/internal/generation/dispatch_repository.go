package generation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

type dispatchRecord struct {
	JobID, CallID, Capability, Model, Status, RequestID, TaskID, Scope string
	ErrorCode                                                          string
	Catalog, Constraints, RequestParameters, Observation               json.RawMessage
	Inline                                                             []byte // reserved schema field; media results are never persisted
	Consume, Refund                                                    string
	Downloadable, LedgerPriced                                         bool
	BillPosted, NeedsWorkerBill                                        bool
	LongVideoPoll                                                      bool
	BillingMode                                                        string
}

type pendingDispatch struct{ JobID, UserID string }

const resultAvailabilityPeriod = 3 * 24 * time.Hour

func (r repository) activationAvailable(ctx context.Context) (bool, error) {
	var available bool
	err := r.tx.QueryRow(ctx, `SELECT to_regclass('public.model_activation_contracts') IS NOT NULL
		AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18)`).Scan(&available)
	return available, err
}

// Whole-row JSON lookups work even before the queried columns were added.
// Use ->> for presence: -> returns a JSON null for an existing SQL NULL.
const jobBillingSnapshotSQL = `to_jsonb(j)->'model_billing_snapshot'`
const jobBillingSnapshotTextSQL = `to_jsonb(j)->>'model_billing_snapshot'`
const hasJobBillingSnapshotSQL = jobBillingSnapshotTextSQL + ` IS NOT NULL`
const dispatchProvenanceSQL = `(` + hasJobBillingSnapshotSQL + ` OR c.dispatch_review_id IS NOT NULL
		OR to_jsonb(c)->>'dispatch_activation_id' IS NOT NULL)`

// A referenced immutable version takes precedence. Snapshot-only jobs predate
// real price links and keep their original admission billing terms.
const dispatchPriceJoinSQL = `p.id=j.price_version_id AND p.offering_id=j.offering_id`
const dispatchPriceAvailableSQL = `(` + hasJobBillingSnapshotSQL + ` OR p.id IS NOT NULL)`
const dispatchPriceSourceSQL = `COALESCE(p.upstream_reference,` + jobBillingSnapshotSQL + `->'upstream_reference')`
const dispatchResponsePricedSQL = `COALESCE(` + dispatchPriceSourceSQL + `->>'billing_mode','') = 'response_usage'`
const dispatchLedgerPricedSQL = `(NOT (` + dispatchResponsePricedSQL + `) AND COALESCE(` + dispatchPriceSourceSQL + `->>'price_multiplier','') <> '')`
const needsWorkerBillSQL = `(j.status='settlement_pending' AND NULLIF(c.upstream_request_id,'') IS NOT NULL
	AND NOT (` + dispatchResponsePricedSQL + `) AND to_regclass('public.unconfirmed_submission_checks') IS NOT NULL)`

func (r repository) pendingDispatches(ctx context.Context, after string) ([]pendingDispatch, error) {
	return r.pendingDispatchLane(ctx, after, "")
}

func (r repository) pendingDispatchLane(ctx context.Context, after, lane string) ([]pendingDispatch, error) {
	filter := ""
	limit := reconciliationBatchSize
	switch lane {
	case "delivery":
		filter = ` AND c.observed_result IS NULL AND (NOT (` + longVideoDeliverySQL + `) OR ` + longVideoPollEligibleSQL + `)`
	case "billing":
		filter = ` AND c.observed_result IS NOT NULL`
		limit = billingBatchSize
	}
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
		WHERE j.reservation_id IS NULL AND `+dispatchProvenanceSQL+`
		AND j.status IN ('running','settlement_pending','submit_unknown')
		AND NOT `+needsWorkerBillSQL+`
		AND (c.observed_result IS NOT NULL OR (`+mediaTaskIDSQL+` IS NOT NULL AND j.capability <> 'text'))`+filter+`
		AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid)
		ORDER BY j.id LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []pendingDispatch
	for rows.Next() {
		var item pendingDispatch
		if err := rows.Scan(&item.JobID, &item.UserID); err != nil {
			return nil, err
		}
		pending = append(pending, item)
	}
	return pending, rows.Err()
}

func (r repository) readDispatch(ctx context.Context, userID, keyID, jobID string, _ bool) (dispatchRecord, error) {
	var d dispatchRecord
	d.JobID = jobID
	err := r.tx.QueryRow(ctx, `SELECT c.id::text,j.capability,c.upstream_model_id,j.status,
		COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),''),COALESCE(`+mediaTaskIDSQL+`,''),c.credential_scope,
		c.dispatch_pricing,CASE WHEN `+dispatchResponsePricedSQL+` THEN c.dispatch_constraints || jsonb_build_object('billing_mode','response_usage','response_billing_unit',COALESCE(to_jsonb(p)->>'billing_unit',`+jobBillingSnapshotSQL+`->>'billing_unit')) ELSE c.dispatch_constraints END,j.validated_parameters,c.observed_result,
		NULL::bytea,c.consume_raw::text,c.refund_raw::text,
		COALESCE(j.capability IN ('image_generation','image_edit','video_generation') AND j.status IN ('succeeded','settlement_pending','running')
		 AND NULLIF(j.result_reference,'') = (c.observed_result->>'Reference')
		 AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
		 AND j.result_expires_at > statement_timestamp(),false),
		`+dispatchLedgerPricedSQL+`,EXISTS (SELECT 1 FROM public.wallet_ledger l
		 WHERE l.entry_type='generation_charge' AND l.user_id=j.user_id AND l.source_id=j.id),
		`+needsWorkerBillSQL+`, COALESCE(j.error_code,''), (`+longVideoDeliverySQL+`)
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
		WHERE j.id=$1 AND j.user_id=$2 AND ($3::text='' OR j.api_key_id=NULLIF($3,'')::uuid)
		AND `+dispatchProvenanceSQL+` AND `+dispatchPriceAvailableSQL, jobID, userID, keyID).
		Scan(&d.CallID, &d.Capability, &d.Model, &d.Status, &d.RequestID, &d.TaskID, &d.Scope,
			&d.Catalog, &d.Constraints, &d.RequestParameters, &d.Observation, &d.Inline, &d.Consume, &d.Refund, &d.Downloadable, &d.LedgerPriced, &d.BillPosted, &d.NeedsWorkerBill, &d.ErrorCode, &d.LongVideoPoll)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, jobs.ErrNotFound
	}
	return d, err
}

func (r repository) touchLiveText(ctx context.Context, d dispatchRecord) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs j SET updated_at=clock_timestamp()
	 WHERE j.id=$1 AND j.capability='text' AND j.status IN ('submitting','running')
	 AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.id=$2 AND c.job_id=j.id
	 AND c.status IN ('submitting','running') AND c.observed_result IS NULL)`, d.JobID, d.CallID)
	return err
}

func (r repository) recordRequestID(ctx context.Context, d dispatchRecord, requestID string) error {
	_, err := r.tx.Exec(ctx, `WITH active_job AS (
	 SELECT id FROM public.generation_jobs WHERE id=$2 AND status='submitting' FOR UPDATE
	), recorded AS (
	 UPDATE public.upstream_calls SET upstream_request_id=$3
	 WHERE id=$1 AND job_id IN (SELECT id FROM active_job) AND status='submitting' AND NULLIF(upstream_request_id,'') IS NULL
	 RETURNING job_id
	) UPDATE public.generation_jobs SET upstream_request_id=$3,updated_at=clock_timestamp()
	 WHERE id IN (SELECT job_id FROM recorded) AND status='submitting' AND NULLIF(upstream_request_id,'') IS NULL`, d.CallID, d.JobID, requestID)
	return err
}

func (r repository) recordDispatch(ctx context.Context, d dispatchRecord, callStatus string, observation []byte) error {
	// All state writers acquire the job before the call. The acknowledgement,
	// optional synchronous evidence and its availability commit together. An
	// in-flight text stream can publish running before finalizing this call.
	tag, err := r.tx.Exec(ctx, `WITH active_job AS (
	 SELECT id,status,upstream_request_id,upstream_task_id FROM public.generation_jobs
	 WHERE id=$1 AND (status='submitting' OR (capability='text' AND status='running' AND $5::text<>'running')) FOR UPDATE
	), recorded AS (
	 UPDATE public.upstream_calls c SET
	  upstream_request_id=COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),NULLIF($3,'')),
	  upstream_task_id=COALESCE(NULLIF(c.upstream_task_id,''),NULLIF(j.upstream_task_id,''),NULLIF($4,'')),
	  status=$5,submitted_at=COALESCE(c.submitted_at,clock_timestamp()),observed_result=COALESCE(c.observed_result,$7::jsonb)
	 FROM active_job j WHERE c.id=$2 AND c.job_id=j.id
	 AND ((j.status='submitting' AND c.status='submitting') OR (j.status='running' AND c.status='running' AND c.observed_result IS NULL))
	 RETURNING c.job_id,c.upstream_request_id,c.upstream_task_id,c.observed_result
	) UPDATE public.generation_jobs j SET upstream_request_id=c.upstream_request_id,upstream_task_id=c.upstream_task_id,
	 status=$6::text,error_code=CASE WHEN $6::text='submit_unknown' THEN
	  CASE WHEN c.upstream_request_id IS NOT NULL OR c.upstream_task_id IS NOT NULL THEN 'UPSTREAM_RESPONSE_INCOMPLETE' ELSE 'UPSTREAM_SUBMISSION_UNKNOWN' END
	  ELSE j.error_code END,
	 result_reference=COALESCE(NULLIF(c.observed_result->>'Reference',''),j.result_reference),
	 result_expires_at=COALESCE((c.observed_result->>'Expires')::timestamptz,j.result_expires_at),
	 task_completed_at=CASE WHEN jsonb_typeof(c.observed_result)='object' AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
	  THEN COALESCE(j.task_completed_at,clock_timestamp()) ELSE j.task_completed_at END,
	 billing_pending_since=CASE WHEN c.observed_result IS NOT NULL AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
	  THEN COALESCE(j.billing_pending_since,clock_timestamp()) ELSE j.billing_pending_since END,
	 updated_at=clock_timestamp()
	 FROM recorded c WHERE j.id=c.job_id`, d.JobID, d.CallID, d.RequestID, d.TaskID, callStatus, d.Status, observation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTransition
	}
	return nil
}

// A successful status lookup confirms the original media task was accepted.
func (r repository) confirmRunningMedia(ctx context.Context, d dispatchRecord) (bool, error) {
	tag, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs j
	 SET status='running',error_code=NULL,updated_at=clock_timestamp()
	 FROM public.upstream_calls c WHERE j.id=$1 AND c.id=$2 AND c.job_id=j.id AND c.sequence_no=1
	 AND j.status='submit_unknown' AND j.completed_at IS NULL AND c.completed_at IS NULL
	 AND c.status IN ('unknown','accepted','running') AND c.observed_result IS NULL
	 AND `+mediaCapabilitySQL+` AND `+mediaTaskIDSQL+`=NULLIF($3,'')`, d.JobID, d.CallID, d.TaskID)
	return err == nil && tag.RowsAffected() == 1, err
}

func (r repository) recordObservation(ctx context.Context, d dispatchRecord, observation []byte) error {
	deadline := `AND NOT (NOT (` + mediaCapabilitySQL + `) AND ` + deliveryDeadlineElapsedSQL + ` AND COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(c.upstream_task_id,'')) IS NOT NULL)`
	_, err := r.tx.Exec(ctx, `WITH active_job AS (
		SELECT j.id FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
		WHERE c.id=$1 AND j.status IN ('running','settlement_pending','submit_unknown')
		`+deadline+`
		FOR UPDATE OF j
	), recorded AS (
	 UPDATE public.upstream_calls SET observed_result=$2::jsonb
	 WHERE id=$1 AND job_id IN (SELECT id FROM active_job)
	 AND observed_result IS NULL AND status IN ('accepted','running','unknown')
	 RETURNING job_id,observed_result
	) UPDATE public.generation_jobs j SET result_reference=COALESCE(NULLIF(c.observed_result->>'Reference',''),j.result_reference),
	 result_expires_at=COALESCE((c.observed_result->>'Expires')::timestamptz,j.result_expires_at),
	 status=CASE WHEN j.status='submit_unknown' AND NULLIF(c.observed_result->>'Reference','') IS NOT NULL THEN 'running' ELSE j.status END,
	 error_code=CASE WHEN j.status='submit_unknown' AND NULLIF(c.observed_result->>'Reference','') IS NOT NULL THEN NULL ELSE j.error_code END,
	 task_completed_at=COALESCE(j.task_completed_at,clock_timestamp()),
	 billing_pending_since=COALESCE(j.billing_pending_since,clock_timestamp()),
	 updated_at=clock_timestamp()
	 FROM recorded c WHERE j.id=c.job_id AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'`, d.CallID, observation)
	return err
}

func (r repository) markMismatch(ctx context.Context, callID string) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='mismatch'
		WHERE id=$1 AND reconciliation_status='pending'`, callID)
	return err
}

func (r repository) markDispatchFailed(ctx context.Context, d dispatchRecord, code string) (bool, error) {
	// Match the user, job, and call lock order used by settlement.
	userID, err := r.lockDispatchOwner(ctx, d.JobID)
	if err != nil {
		return false, err
	}
	return r.markDispatchFailedWithOwner(ctx, d, userID, code)
}

func (r repository) lockDispatchOwner(ctx context.Context, jobID string) (string, error) {
	var userID string
	err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u
		JOIN public.generation_jobs j ON j.user_id=u.id WHERE j.id=$1 FOR NO KEY UPDATE OF u`, jobID).Scan(&userID)
	return userID, err
}

// Publish the identity, terminal outcome, and hold disposition in one commit.
// Lock the wallet owner before writing the acknowledgement, as in settlement.
func (r repository) recordFailedMediaSubmit(ctx context.Context, d dispatchRecord, code string) error {
	if (d.Capability != "text" && (!isGeneratedMedia(d.Capability) || d.TaskID == "")) || d.Status != "running" {
		return ErrEvidence
	}
	owner, err := r.lockDispatchOwner(ctx, d.JobID)
	if err != nil {
		return err
	}
	if err := r.recordDispatch(ctx, d, "accepted", nil); err != nil {
		return err
	}
	if failed, err := r.markDispatchFailedWithOwner(ctx, d, owner, code); err != nil {
		return err
	} else if !failed {
		return ErrTransition
	}
	return nil
}

func (r repository) markDispatchFailedWithOwner(ctx context.Context, d dispatchRecord, userID, code string) (bool, error) {
	var heldPoints string
	if err := r.tx.QueryRow(ctx, `SELECT reserved_points::text FROM public.generation_jobs
		WHERE id=$1 AND user_id=$2 AND reservation_id IS NULL AND status IN ('running','submit_unknown')
		AND result_reference IS NULL AND completed_at IS NULL FOR UPDATE`, d.JobID, userID).Scan(&heldPoints); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // Already terminal or being settled.
		}
		return false, err
	}
	tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status='failed',completed_at=clock_timestamp()
		WHERE id=$1 AND job_id=$2 AND sequence_no=1 AND status IN ('accepted','running','unknown')
		AND observed_result IS NULL AND inline_result IS NULL AND completed_at IS NULL
		AND ($3::text='' OR COALESCE(NULLIF(upstream_task_id,''),
		 (SELECT NULLIF(upstream_task_id,'') FROM public.generation_jobs WHERE id=$2))=$3)`, d.CallID, d.JobID, d.TaskID)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	hold, err := wallet.ParseAmount(heldPoints)
	if err != nil {
		return false, err
	}
	if err := wallet.ReleasePostpayTx(ctx, r.tx, userID, d.JobID, hold); err != nil {
		return false, err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code=$2,
		reserved_points=0,updated_at=clock_timestamp(),completed_at=clock_timestamp() WHERE id=$1`, d.JobID, code)
	return err == nil, err
}

func (r repository) dispatchExpiry(ctx context.Context) (time.Time, error) {
	var expiry time.Time
	err := r.tx.QueryRow(ctx, `SELECT clock_timestamp() + interval '3 days'`).Scan(&expiry)
	return expiry, err
}
