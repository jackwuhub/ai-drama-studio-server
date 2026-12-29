package generation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

type dispatchRecord struct {
	JobID, CallID, Capability, Model, Status, RequestID, TaskID, Scope string
	Catalog, Constraints, RequestParameters, Observation               json.RawMessage
	Inline                                                             []byte // reserved schema field; media results are never persisted
	Consume, Refund                                                    string
	Downloadable, LedgerPriced                                         bool
	BillPosted, NeedsWorkerBill, StatementConfirmed                    bool
	BillingMode                                                        string
	XiaoxiaoTerms                                                      *xiaoxiaoStatementTerms
	AICostTerms                                                        *aicostBillingTerms
	xiaoxiaoProbeCatalog                                               json.RawMessage // Diagnostic evidence only, never used for paid platform dispatch.
}

type pendingDispatch struct{ JobID, UserID string }

const resultAvailabilityPeriod = 3 * 24 * time.Hour

func (r repository) activationAvailable(ctx context.Context) (bool, error) {
	var available bool
	err := r.tx.QueryRow(ctx, `SELECT to_regclass('public.model_activation_contracts') IS NOT NULL
		AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18)`).Scan(&available)
	return available, err
}

// Failed deliveries back off as the billing window ages. Scans and claims
// must use the same interval, including after a process restart.
const failedBillingBackoffSQL = `CASE
 WHEN j.status='failed' AND j.completed_at <= statement_timestamp()-interval '10 minutes' THEN interval '60 seconds'
 WHEN j.status='failed' AND j.completed_at <= statement_timestamp()-interval '1 minute' THEN interval '15 seconds'
 ELSE `
const xiaoxiaoStatementRetryIntervalSQL = `(` + failedBillingBackoffSQL + `interval '5 seconds' END)`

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
const dispatchPriceRuleSQL = `COALESCE(p.pricing_rule,` + jobBillingSnapshotSQL + `->'pricing_rule')`
const dispatchResponsePricedSQL = `COALESCE(` + dispatchPriceSourceSQL + `->>'billing_mode','') = 'response_usage'`
const dispatchStatementPricedSQL = `(to_jsonb(c)->>'xiaoxiao_statement_quota_per_cny' IS NOT NULL)`

// Confirmation alone can precede posting when the wallet or Key lacks
// funds. Only the combination is final for billing.
const dispatchStatementFinalSQL = `(EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
 AND EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge'))`
const dispatchLedgerPricedSQL = `(NOT (` + dispatchResponsePricedSQL + `) AND COALESCE(` + dispatchPriceSourceSQL + `->>'price_multiplier','') <> '')`
const needsWorkerBillSQL = `(j.status='settlement_pending' AND NULLIF(c.upstream_request_id,'') IS NOT NULL
	AND NOT (` + dispatchResponsePricedSQL + ` OR ` + dispatchStatementPricedSQL + `) AND to_regclass('public.unconfirmed_submission_checks') IS NOT NULL)`
const pendingCacheSQL = `(c.observed_result->>'image_cache_pending'='true' OR c.observed_result->>'video_cache_pending'='true')`

const (
	responseBillingLane = "response_billing"
	statementBillLane   = "billing" // Also retains non-Xiaoxiao provider-ledger work.
)

func (r repository) pendingDispatches(ctx context.Context, after string) ([]pendingDispatch, error) {
	return r.pendingDispatchLane(ctx, after, "")
}

func (r repository) pendingDispatchLane(ctx context.Context, after, lane string) ([]pendingDispatch, error) {
	return r.pendingDispatchLaneForScope(ctx, after, lane, "")
}

func (r repository) pendingDispatchLaneForScope(ctx context.Context, after, lane, scope string) ([]pendingDispatch, error) {
	return r.pendingDispatchLaneForScopes(ctx, after, lane, scope, false)
}

func (r repository) pendingDispatchLaneForScopes(ctx context.Context, after, lane, scope string, aicostDelivery bool) ([]pendingDispatch, error) {
	filter := ""
	limit := reconciliationBatchSize
	switch lane {
	case "delivery":
		filter = ` AND (c.observed_result IS NULL OR ` + pendingCacheSQL + `)`
		limit = deliveryQueryBatchSize
	case responseBillingLane:
		filter = ` AND NOT ` + aicostFrozenSQL + ` AND c.observed_result IS NOT NULL AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
		 AND ((` + dispatchStatementPricedSQL + ` AND j.due_points IS NULL
		   AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
		   AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge'))
		  OR (NOT ` + dispatchStatementPricedSQL + ` AND (` + dispatchResponsePricedSQL + `) AND ` + pendingCacheSQL + ` IS NOT TRUE))
		 AND c.observed_result->>'usage_unavailable' IS DISTINCT FROM 'true'`
		limit = billingBatchSize
	case statementBillLane:
		filter = ` AND NOT ` + aicostFrozenSQL + ` AND ((` + dispatchStatementPricedSQL + `
		 AND (NULLIF(c.upstream_request_id,'') IS NOT NULL OR ` + mediaTaskIDSQL + ` IS NOT NULL)
		 AND (c.xiaoxiao_statement_checked_at IS NULL OR c.xiaoxiao_statement_checked_at <= statement_timestamp()-` + xiaoxiaoStatementRetryIntervalSQL + `)
		 AND NOT ` + dispatchStatementFinalSQL + `)
		 OR (NOT ` + dispatchStatementPricedSQL + ` AND NOT (` + dispatchResponsePricedSQL + `)
		  AND c.observed_result IS NOT NULL AND ` + pendingCacheSQL + ` IS NOT TRUE))`
		limit = billingBatchSize
	}
	query := `SELECT j.id AS id,j.user_id AS user_id
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON ` + dispatchPriceJoinSQL + `
		WHERE j.reservation_id IS NULL AND j.error_code IS DISTINCT FROM 'DELIVERY_TIMEOUT_SETTLEMENT_ABORTED'
		AND NOT (j.status='failed' AND c.reconciliation_status='not_required') AND ` + dispatchProvenanceSQL + `
		AND (j.status IN ('running','settlement_pending','submit_unknown') OR (j.status='succeeded' AND $4 IN ('billing','response_billing') AND ` + dispatchStatementPricedSQL + `)
          OR (j.status='succeeded' AND $4='delivery' AND ` + pendingCacheSQL + `)
          OR (j.status='failed' AND (j.error_code IN ('DELIVERY_DEADLINE_EXCEEDED','` + textStreamIncompleteCode + `') OR c.status='failed') AND $4 IN ('billing','response_billing') AND ` + dispatchStatementPricedSQL + `))
		AND NOT ` + needsWorkerBillSQL + `
		AND (c.observed_result IS NOT NULL OR (` + mediaTaskIDSQL + ` IS NOT NULL AND j.capability <> 'text')
		 OR (` + dispatchStatementPricedSQL + ` AND NULLIF(c.upstream_request_id,'') IS NOT NULL AND $4='billing'))` + filter + `
		AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid)
		AND (NOT ` + aicostDispatchSQL + ` OR ($5 AND $4='delivery' AND ` + aicostFrozenSQL + `))
		AND ($3='' OR (c.credential_scope=$3 AND (` + dispatchStatementPricedSQL + ` OR (` + dispatchResponsePricedSQL + `)))
		 OR ($5 AND $4='delivery' AND ` + aicostFrozenSQL + `))
		`
	// The exceptional scan uses its own partial index. Keep the normal scan's
	// plan intact and avoid returning a row from both branches.
	if lane == responseBillingLane {
		query += ` UNION ALL SELECT j.id,j.user_id
		 FROM public.upstream_calls c JOIN public.generation_jobs j ON j.id=c.job_id
		 WHERE c.sequence_no=1 AND NOT ` + aicostFrozenSQL + ` AND ` + billingDecisionCandidateSQL + `
		 AND (c.observed_result IS NULL OR c.observed_result->>'usage_unavailable'='true')
		 AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid)
		 AND ($3='' OR c.credential_scope=$3)
		 `
	}
	rows, err := r.tx.Query(ctx, `SELECT candidate.id::text,candidate.user_id::text FROM (`+query+`) candidate ORDER BY candidate.id LIMIT $2`, after, limit, scope, lane, aicostDelivery)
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
	var responseSource, responseRule json.RawMessage
	d.JobID = jobID
	err := r.tx.QueryRow(ctx, `SELECT c.id::text,j.capability,c.upstream_model_id,j.status,
		COALESCE(NULLIF(c.upstream_request_id,''),NULLIF(j.upstream_request_id,''),''),COALESCE(`+mediaTaskIDSQL+`,''),c.credential_scope,
		c.dispatch_pricing,CASE WHEN `+dispatchResponsePricedSQL+` THEN c.dispatch_constraints || jsonb_build_object(
		 'billing_mode',CASE WHEN `+dispatchStatementPricedSQL+` THEN 'xiaoxiao_statement' ELSE 'response_usage' END,
		 'response_billing_unit',COALESCE(to_jsonb(p)->>'billing_unit',`+jobBillingSnapshotSQL+`->>'billing_unit')) ELSE c.dispatch_constraints END,j.validated_parameters,c.observed_result,
		NULL::bytea,c.consume_raw::text,c.refund_raw::text,
		COALESCE(j.capability IN ('image_generation','image_edit','video_generation') AND j.status IN ('succeeded','settlement_pending','running')
		 AND NULLIF(j.result_reference,'') = (c.observed_result->>'Reference')
		 AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
		 AND `+pendingCacheSQL+` IS NOT TRUE
		 AND j.result_expires_at > statement_timestamp(),false),
		`+dispatchLedgerPricedSQL+`,EXISTS (SELECT 1 FROM public.wallet_ledger l
		 WHERE l.entry_type='generation_charge' AND l.user_id=j.user_id AND l.source_id=j.id),
		`+needsWorkerBillSQL+`,CASE WHEN `+dispatchStatementPricedSQL+` THEN jsonb_build_object(
		 'quota_per_cny',to_jsonb(c)->'xiaoxiao_statement_quota_per_cny','markup_percent',`+dispatchPriceSourceSQL+`->>'xiaoxiao_statement_markup_percent',
		 'configured_provisional',COALESCE(`+dispatchPriceSourceSQL+`->'platform_configured_settlement','false'::jsonb)) END,
		EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id),
		CASE WHEN `+aicostFrozenSQL+` THEN jsonb_build_object('ref',`+aicostFrozenRefSQL+`,'source',`+dispatchPriceSourceSQL+`)
		 WHEN (`+dispatchResponsePricedSQL+`) AND `+dispatchStatementPricedSQL+` THEN `+dispatchPriceSourceSQL+` END,
		CASE WHEN (`+dispatchResponsePricedSQL+`) AND `+dispatchStatementPricedSQL+` OR `+aicostFrozenSQL+` THEN `+dispatchPriceRuleSQL+` END
		FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
		WHERE j.id=$1 AND j.user_id=$2 AND ($3::text='' OR j.api_key_id=NULLIF($3,'')::uuid)
		AND `+dispatchProvenanceSQL+` AND `+dispatchPriceAvailableSQL, jobID, userID, keyID).
		Scan(&d.CallID, &d.Capability, &d.Model, &d.Status, &d.RequestID, &d.TaskID, &d.Scope,
			&d.Catalog, &d.Constraints, &d.RequestParameters, &d.Observation, &d.Inline, &d.Consume, &d.Refund, &d.Downloadable, &d.LedgerPriced, &d.BillPosted, &d.NeedsWorkerBill, &d.XiaoxiaoTerms, &d.StatementConfirmed,
			&responseSource, &responseRule)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, jobs.ErrNotFound
	}
	// A response-priced version with frozen call quota is an admitted
	// statement job. The statement lane uses the frozen markup independently
	// of whether the response tariff can be reproduced.
	if err == nil && d.XiaoxiaoTerms != nil && len(responseSource) != 0 {
		var rule pricing.Rule
		source, fullSource, valid := ledgerPriceSource(responseSource)
		if !valid {
			return d, ErrEvidence
		}
		ledgerSource, ok := statementLedgerSource(d.Scope, d.Constraints, source)
		if !ok {
			return d, ErrEvidence
		}
		if !fullSource || json.Unmarshal(responseRule, &rule) != nil {
			d.XiaoxiaoTerms.ProvisionalBlocked = true
		} else if _, ok := statementSettlementSource(d.Scope, d.Constraints, source, rule); !ok {
			d.XiaoxiaoTerms.ProvisionalBlocked = true
		}
		d.XiaoxiaoTerms.Markup, _ = ledgerSource.XiaoxiaoStatementPercent()
		d.XiaoxiaoTerms.ConfiguredProvisional = ledgerSource.PlatformConfiguredSettlement
	}
	if err == nil && len(responseSource) != 0 && d.Scope == models.AICostCatalogScope {
		// Invalid financial terms are never settled. A separate delivery path
		// still gets the frozen execution contract and can report its result.
		var frozen struct {
			Ref    string          `json:"ref"`
			Source json.RawMessage `json:"source"`
		}
		if json.Unmarshal(responseSource, &frozen) == nil {
			d.AICostTerms = decodeAICostTerms(frozen.Ref, d.Model, frozen.Source, responseRule)
		}
	}
	return d, err
}

func (r repository) touchLiveDispatch(ctx context.Context, d dispatchRecord) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs j SET updated_at=clock_timestamp()
	 WHERE j.id=$1 AND j.capability=$3 AND j.status IN ('submitting','running')
	 AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.id=$2 AND c.job_id=j.id
	 AND c.status IN ('submitting','running') AND c.observed_result IS NULL)`, d.JobID, d.CallID, d.Capability)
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
	  status=$5,submitted_at=COALESCE(c.submitted_at,clock_timestamp()),completed_at=CASE WHEN $5='succeeded' THEN COALESCE(c.completed_at,clock_timestamp()) ELSE c.completed_at END,observed_result=COALESCE(c.observed_result,$7::jsonb),
	  billing_response_unusable=c.billing_response_unusable OR COALESCE($7::jsonb->>'usage_unavailable'='true',false)
	 FROM active_job j WHERE c.id=$2 AND c.job_id=j.id
	 AND ((j.status='submitting' AND c.status='submitting') OR (j.status='running' AND c.status='running' AND c.observed_result IS NULL))
	 RETURNING c.job_id,c.upstream_request_id,c.upstream_task_id,c.observed_result
	) UPDATE public.generation_jobs j SET upstream_request_id=c.upstream_request_id,upstream_task_id=c.upstream_task_id,
	 status=$6::text,completed_at=CASE WHEN $6::text='succeeded' THEN COALESCE(j.completed_at,clock_timestamp()) ELSE j.completed_at END,error_code=CASE WHEN $6::text='submit_unknown' THEN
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
	 UPDATE public.upstream_calls c SET observed_result=$2::jsonb,
		 billing_response_unusable=c.billing_response_unusable OR COALESCE($2::jsonb->>'usage_unavailable'='true',false)
	 WHERE id=$1 AND job_id IN (SELECT id FROM active_job)
	 AND observed_result IS NULL AND status IN ('accepted','running','unknown')
	 RETURNING job_id,observed_result,(`+dispatchStatementPricedSQL+` OR `+aicostFrozenSQL+`) AS statement_billing
	) UPDATE public.generation_jobs j SET result_reference=COALESCE(NULLIF(c.observed_result->>'Reference',''),j.result_reference),
	 result_expires_at=COALESCE((c.observed_result->>'Expires')::timestamptz,j.result_expires_at),
	 status=CASE WHEN c.statement_billing THEN 'succeeded'
   WHEN j.status='submit_unknown' AND NULLIF(c.observed_result->>'Reference','') IS NOT NULL THEN 'running' ELSE j.status END,
	 error_code=CASE WHEN c.statement_billing OR (j.status='submit_unknown' AND NULLIF(c.observed_result->>'Reference','') IS NOT NULL) THEN NULL ELSE j.error_code END,
	 task_completed_at=COALESCE(j.task_completed_at,clock_timestamp()),
	 completed_at=CASE WHEN c.statement_billing THEN COALESCE(j.completed_at,clock_timestamp()) ELSE j.completed_at END,
	 billing_pending_since=COALESCE(j.billing_pending_since,clock_timestamp()),
	 updated_at=clock_timestamp()
	 FROM recorded c WHERE j.id=c.job_id AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'`, d.CallID, observation)
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.upstream_calls c SET status='succeeded',completed_at=COALESCE(c.completed_at,clock_timestamp())
	 FROM public.generation_jobs j WHERE c.id=$1 AND j.id=c.job_id AND j.status='succeeded'
	 AND c.observed_result IS NOT NULL AND (`+dispatchStatementPricedSQL+` OR `+aicostFrozenSQL+`)`, d.CallID)
	return err
}

func (r repository) markMismatch(ctx context.Context, callID string) error {
	_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='mismatch'
		WHERE id=$1 AND reconciliation_status='pending'`, callID)
	return err
}

func (r repository) markDispatchFailed(ctx context.Context, d dispatchRecord, code string) (bool, error) {
	return r.markDispatchFailure(ctx, d, code, false)
}

// explicitRejection is set only for a structured, definitive upstream rejection.
// The persisted financial evidence is checked again under the same locks.
func (r repository) markDispatchFailure(ctx context.Context, d dispatchRecord, code string, explicitRejection bool) (bool, error) {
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
	var preserveForBilling bool
	if explicitRejection {
		tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls c SET reconciliation_status='not_required'
		 FROM public.generation_jobs j WHERE c.id=$1 AND j.id=c.job_id AND j.id=$2
		 AND c.status='failed' AND c.observed_result IS NULL AND c.inline_result IS NULL
		 AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_request_id,'') IS NULL
		 AND NULLIF(c.upstream_task_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
		 AND c.consume_raw=0 AND c.refund_raw=0 AND c.reconciliation_status='pending'
		 AND j.result_reference IS NULL AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0
		 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
		 AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
		 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id
		   AND l.source_id=j.id AND l.entry_type='generation_charge')`, d.CallID, d.JobID)
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() == 1 {
			explicitRejection = true
		} else {
			explicitRejection = false
			preserveForBilling = true
		}
	}
	var statementIdentified bool
	query := `SELECT xiaoxiao_statement_quota_per_cny IS NOT NULL
	 AND (NULLIF(upstream_request_id,'') IS NOT NULL OR NULLIF(upstream_task_id,'') IS NOT NULL) FROM public.upstream_calls WHERE id=$1`
	if d.Scope == models.AICostCatalogScope {
		query = `SELECT ` + aicostFrozenSQL + ` FROM public.upstream_calls c WHERE id=$1`
	}
	if err := r.tx.QueryRow(ctx, query, d.CallID).Scan(&statementIdentified); err != nil {
		return false, err
	}
	if (statementIdentified || preserveForBilling) && !explicitRejection {
		_, err := r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code=$2,
		 completed_at=COALESCE(completed_at,clock_timestamp()),updated_at=clock_timestamp() WHERE id=$1`, d.JobID, code)
		return err == nil, err
	}
	hold, err := wallet.ParseAmount(heldPoints)
	if err != nil {
		return false, err
	}
	if err := wallet.ReleasePostpayTx(ctx, r.tx, userID, d.JobID, hold); err != nil {
		return false, err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status='failed',error_code=$2,
		due_points=CASE WHEN EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge'
		 AND l.user_id=generation_jobs.user_id AND l.source_id=generation_jobs.id) THEN due_points END,
		reserved_points=0,updated_at=clock_timestamp(),completed_at=clock_timestamp() WHERE id=$1`, d.JobID, code)
	return err == nil, err
}

func (r repository) dispatchExpiry(ctx context.Context) (time.Time, error) {
	var expiry time.Time
	err := r.tx.QueryRow(ctx, `SELECT clock_timestamp() + interval '1 hour'`).Scan(&expiry)
	return expiry, err
}

// completeImageCache replaces the pending source observation atomically.
func (r repository) completeImageCache(ctx context.Context, owner string, d dispatchRecord, raw []byte, reference string, expiry time.Time) error {
	tag, err := r.tx.Exec(ctx, `WITH locked AS (
  SELECT id FROM public.generation_jobs WHERE id=$1 AND user_id=$2
  AND status IN ('running','submit_unknown','settlement_pending','succeeded') FOR UPDATE
 ), recorded AS (
  UPDATE public.upstream_calls c SET observed_result=$4::jsonb,
   status=CASE WHEN c.xiaoxiao_statement_quota_per_cny IS NOT NULL THEN 'succeeded' ELSE c.status END,
   completed_at=CASE WHEN c.xiaoxiao_statement_quota_per_cny IS NOT NULL THEN COALESCE(c.completed_at,clock_timestamp()) ELSE c.completed_at END
  FROM locked j WHERE c.id=$3 AND c.job_id=j.id
  AND c.observed_result->>'image_cache_pending'='true'
  AND c.observed_result->'image_sources'=$5::jsonb RETURNING c.job_id,c.xiaoxiao_statement_quota_per_cny IS NOT NULL AS statement_billing
 ) UPDATE public.generation_jobs j SET result_reference=$6,result_expires_at=$7,
  status=CASE WHEN c.statement_billing THEN 'succeeded' ELSE j.status END,
  completed_at=CASE WHEN c.statement_billing THEN COALESCE(j.completed_at,clock_timestamp()) ELSE j.completed_at END,
  updated_at=clock_timestamp() FROM recorded c WHERE j.id=c.job_id`,
		d.JobID, owner, d.CallID, raw, imageSourcesJSON(d.Observation), reference, expiry)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrTransition
	}
	return nil
}

// mediaResultRecords reads only admitted, delivered results for the requested
// owner and optional originating key. One query serves an entire task page.
func (r repository) mediaResultRecords(ctx context.Context, owner, key string, ids []string) ([]dispatchRecord, error) {
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.capability,c.credential_scope,
 COALESCE(`+mediaTaskIDSQL+`,''),c.dispatch_constraints,c.observed_result
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.user_id=$1::uuid AND ($2::text='' OR j.api_key_id=NULLIF($2,'')::uuid)
 AND j.id=ANY($3::uuid[]) AND j.capability IN ('image_generation','image_edit','video_generation')
 AND j.status IN ('succeeded','settlement_pending','running')
 AND NULLIF(j.result_reference,'')=c.observed_result->>'Reference'
 AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
 AND c.observed_result->>'image_cache_pending' IS DISTINCT FROM 'true'
 AND c.observed_result->>'video_cache_pending' IS DISTINCT FROM 'true'
 AND j.result_expires_at>statement_timestamp() AND `+dispatchProvenanceSQL, owner, key, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []dispatchRecord
	for rows.Next() {
		var d dispatchRecord
		if err := rows.Scan(&d.JobID, &d.Capability, &d.Scope, &d.TaskID, &d.Constraints, &d.Observation); err != nil {
			return nil, err
		}
		d.Downloadable = true
		records = append(records, d)
	}
	return records, rows.Err()
}
