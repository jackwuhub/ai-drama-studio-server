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
	Catalog, Constraints, RequestParameters, Observation               json.RawMessage
	Inline                                                             []byte // reserved schema field; media results are never persisted
	Consume, Refund                                                    string
	Downloadable, LedgerPriced                                         bool
	BillPosted, NeedsWorkerBill                                        bool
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
const dispatchLedgerPricedSQL = `COALESCE(` + dispatchPriceSourceSQL + `->>'price_multiplier','') <> ''`
const needsWorkerBillSQL = `(j.status='settlement_pending' AND NULLIF(c.upstream_request_id,'') IS NOT NULL
	AND to_regclass('public.unconfirmed_submission_checks') IS NOT NULL)`

func (r repository) pendingDispatches(ctx context.Context, after string) ([]pendingDispatch, error) {
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		WHERE j.reservation_id IS NULL AND `+dispatchProvenanceSQL+`
		AND (j.status IN ('running','settlement_pending') OR (j.status='submit_unknown' AND
			(c.observed_result IS NOT NULL OR (j.capability <> 'text' AND c.upstream_task_id IS NOT NULL))))
		AND NOT `+needsWorkerBillSQL+`
		AND (c.observed_result IS NOT NULL OR (c.upstream_task_id IS NOT NULL AND j.capability <> 'text'))
		AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid)
		ORDER BY j.id LIMIT $2`, after, reconciliationBatchSize)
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
		COALESCE(c.upstream_request_id,''),COALESCE(c.upstream_task_id,''),c.credential_scope,
		c.dispatch_pricing,c.dispatch_constraints,j.validated_parameters,c.observed_result,
		NULL::bytea,c.consume_raw::text,c.refund_raw::text,
		(j.status IN ('succeeded','settlement_pending') AND j.result_reference IS NOT NULL AND
		 j.result_expires_at IS NOT NULL AND j.result_expires_at > clock_timestamp()),
		`+dispatchLedgerPricedSQL+`,EXISTS (SELECT 1 FROM public.wallet_ledger l
		 WHERE l.entry_type='generation_charge' AND l.user_id=j.user_id AND l.source_id=j.id),
		`+needsWorkerBillSQL+`
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
		WHERE j.id=$1 AND j.user_id=$2 AND ($3::text='' OR j.api_key_id=NULLIF($3,'')::uuid)
		AND `+dispatchProvenanceSQL+` AND `+dispatchPriceAvailableSQL, jobID, userID, keyID).
		Scan(&d.CallID, &d.Capability, &d.Model, &d.Status, &d.RequestID, &d.TaskID, &d.Scope,
			&d.Catalog, &d.Constraints, &d.RequestParameters, &d.Observation, &d.Inline, &d.Consume, &d.Refund, &d.Downloadable, &d.LedgerPriced, &d.BillPosted, &d.NeedsWorkerBill)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, jobs.ErrNotFound
	}
	return d, err
}

func (r repository) recordDispatch(ctx context.Context, d dispatchRecord, callStatus, jobStatus string) error {
	tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET upstream_request_id=NULLIF($2,''),
		upstream_task_id=NULLIF($3,''),status=$4,submitted_at=clock_timestamp()
		WHERE id=$1 AND job_id=$5 AND status='submitting'`, d.CallID, d.RequestID, d.TaskID, callStatus, d.JobID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTransition
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET upstream_request_id=NULLIF($2,''),upstream_task_id=NULLIF($3,''),
		status=$4::text,error_code=CASE WHEN $4::text='submit_unknown' AND capability='text' THEN
			CASE WHEN NULLIF($2,'') IS NOT NULL THEN 'UPSTREAM_RESPONSE_INCOMPLETE' ELSE 'UPSTREAM_SUBMISSION_UNKNOWN' END
			ELSE error_code END,
		updated_at=clock_timestamp() WHERE id=$1`, d.JobID, d.RequestID, d.TaskID, jobStatus)
	return err
}

func (r repository) recordObservation(ctx context.Context, d dispatchRecord, observation []byte) error {
	_, err := r.tx.Exec(ctx, `WITH active_job AS (
		SELECT j.id FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
		WHERE c.id=$1 AND j.status IN ('running','settlement_pending','submit_unknown') FOR UPDATE OF j
	) UPDATE public.upstream_calls SET observed_result=$2
		WHERE id=$1 AND job_id IN (SELECT id FROM active_job)
		AND observed_result IS NULL AND status IN ('accepted','running','unknown')`, d.CallID, observation)
	return err
}

func (r repository) markMismatch(ctx context.Context, callID string) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='mismatch'
		WHERE id=$1 AND reconciliation_status='pending'`, callID)
	return err
}

func (r repository) markDispatchFailed(ctx context.Context, d dispatchRecord) (bool, error) {
	// Match the user, job, and call lock order used by settlement.
	var userID, heldPoints string
	if err := r.tx.QueryRow(ctx, `SELECT u.id::text FROM public.users u
		JOIN public.generation_jobs j ON j.user_id=u.id WHERE j.id=$1 FOR NO KEY UPDATE OF u`, d.JobID).Scan(&userID); err != nil {
		return false, err
	}
	if err := r.tx.QueryRow(ctx, `SELECT reserved_points::text FROM public.generation_jobs
		WHERE id=$1 AND reservation_id IS NULL AND status IN ('running','submit_unknown') FOR UPDATE`, d.JobID).Scan(&heldPoints); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // Already terminal or being settled.
		}
		return false, err
	}
	tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status='failed',completed_at=clock_timestamp()
		WHERE id=$1 AND status IN ('accepted','running','unknown') AND observed_result IS NULL`, d.CallID)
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
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code='UPSTREAM_FAILED',
		due_points=CASE WHEN EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge'
		 AND l.user_id=generation_jobs.user_id AND l.source_id=generation_jobs.id) THEN due_points END,
		reserved_points=0,updated_at=clock_timestamp(),completed_at=clock_timestamp() WHERE id=$1`, d.JobID)
	return err == nil, err
}

func (r repository) dispatchExpiry(ctx context.Context) (time.Time, error) {
	var expiry time.Time
	err := r.tx.QueryRow(ctx, `SELECT clock_timestamp() + interval '3 days'`).Scan(&expiry)
	return expiry, err
}
