// Package jobstate defines the operational projection shared by task lists and counters.
package jobstate

// The job remains a delivery failure. This distinct reason terminates only
// the outstanding settlement; it is not evidence of zero upstream cost.
const SettlementAbortedCode = "DELIVERY_TIMEOUT_SETTLEMENT_ABORTED"

// XiaoxiaoLegacySettlementAuthorized is a per-call audit action used only
// for explicitly authorized settlement of historical response-priced jobs.
const XiaoxiaoLegacySettlementAuthorized = "xiaoxiao.legacy_statement_settlement_authorized"

// Match the original request and frozen settlement terms. The billed model
// can differ from the requested model, so it is not an identity key here.
// These expressions expect generation_jobs as j, the first upstream call as
// state_call, the frozen price as state_price, and immutable confirmation as f.
// Only the separately authorized legacy path can match a call without a
// frozen quota factor. Historical cost-only checks are not proof.
const XiaoxiaoStatementMatch = `f.call_id=state_call.id
  AND f.request_id=(to_jsonb(state_call)->>('upstream_'||'request_id'))
  AND state_call.reconciliation_status='matched'
  AND (f.quota_per_cny=state_call.xiaoxiao_statement_quota_per_cny OR ` + XiaoxiaoLegacyAuthorizationMatch + `)`

// XiaoxiaoLegacyAuthorizationMatch supplements, but does not replace, the
// call/request/reconciliation checks for a statement-backed result.
const XiaoxiaoLegacyAuthorizationMatch = `(state_call.xiaoxiao_statement_quota_per_cny IS NULL
    AND state_call.sequence_no=1
    AND state_call.provider='xiaoxiao' AND state_call.credential_scope='channel:xiaoxiao'
    AND j.capability='text' AND j.status='succeeded'
    AND f.request_id=to_jsonb(j)->>('upstream_'||'request_id')
    AND (to_jsonb(state_price)->('upstream_'||'reference'))->>'billing_mode'='response_usage'
    AND EXISTS (SELECT 1 FROM public.audit_events a
      WHERE a.resource_type='upstream_call' AND a.resource_id=state_call.id
        AND a.actor_type='system' AND a.action='` + XiaoxiaoLegacySettlementAuthorized + `' AND a.outcome='succeeded'
        AND a.request_id=f.request_id AND a.metadata->>'job_id'=j.id::text
        AND a.metadata->>'log_id'=f.log_id::text
        AND a.metadata->>'quota_per_cny'=f.quota_per_cny::text))`

// The base ledger and extra debits are checked by state_evidence.posted.
// Subtract credits from statement adjustments only, not operator refunds:
// an operator refund does not invalidate a previously settled statement.
const XiaoxiaoFinalPosted = `(state_evidence.posted AND EXISTS (
  SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE ` + XiaoxiaoStatementMatch + `
  AND f.final_points=j.charged_points-COALESCE((
    SELECT sum(greatest(a.delta_available+a.delta_reserved,0))
    FROM public.xiaoxiao_billing_adjustments x JOIN public.wallet_ledger a
      ON a.source_id=x.id AND a.entry_type='generation_statement_adjustment' AND a.user_id=j.user_id
    WHERE x.job_id=j.id AND x.call_id=f.call_id AND x.request_id=f.request_id
  ),0)))`

// AicostPostedAdjustment calculates additional debits for a job.
const AicostPostedAdjustment = `COALESCE((
       SELECT sum(greatest(-(a.delta_available+a.delta_reserved),0))
       FROM public.wallet_ledger a WHERE a.entry_type='generation_aicost_adjustment' AND a.user_id=j.user_id
         AND to_jsonb(a)->>'settled_ledger_job_id'=j.id::text
     ),0)`

// A submission timeout can close locally without establishing an upstream
// outcome. Only terminate billing when no financial or result evidence exists.
// This rule applies to every provider.
const ClosedUnbilledSubmission = `(j.status='expired' AND to_jsonb(j)->>'error_code'='SUBMIT_TIMEOUT_UNCONFIRMED'
 AND j.due_points IS NULL AND j.charged_points=0 AND j.refunded_points=0 AND j.reserved_points=0
 AND NULLIF(to_jsonb(j)->>('upstream_'||'request_id'),'') IS NULL
 AND NULLIF(to_jsonb(j)->>('upstream_'||'task_id'),'') IS NULL
 AND NULLIF(to_jsonb(state_call)->>('upstream_'||'request_id'),'') IS NULL
 AND NULLIF(to_jsonb(state_call)->>('upstream_'||'task_id'),'') IS NULL
 AND to_jsonb(state_call)->>'observed_result' IS NULL
 AND to_jsonb(state_call)->>'inline_result' IS NULL
 AND COALESCE((to_jsonb(state_call)->>'consume_raw')::numeric,0)=0 AND COALESCE((to_jsonb(state_call)->>'refund_raw')::numeric,0)=0
 AND (to_jsonb(j)->>('result_'||'reference')) IS NULL
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 AND NOT EXISTS (SELECT 1 FROM public.upstream_calls other WHERE other.job_id=j.id AND other.sequence_no<>1
   AND (NULLIF(to_jsonb(other)->>('upstream_'||'request_id'),'') IS NOT NULL
     OR NULLIF(to_jsonb(other)->>('upstream_'||'task_id'),'') IS NOT NULL
     OR to_jsonb(other)->>'observed_result' IS NOT NULL OR to_jsonb(other)->>'inline_result' IS NOT NULL
     OR COALESCE((to_jsonb(other)->>'consume_raw')::numeric,0)<>0
     OR COALESCE((to_jsonb(other)->>'refund_raw')::numeric,0)<>0))
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id
   AND l.entry_type='generation_charge' AND (l.source_id=j.id OR l.source_id=j.reservation_id))
 AND COALESCE(to_jsonb(state_call)->>'billing_disposition','')='')`

// Join expects generation_jobs aliased j. Delivery and settlement still use
// separate evidence: a confirmed upstream bill need not be posted locally yet.
const Join = `
  LEFT JOIN public.upstream_calls state_call ON state_call.job_id=j.id AND state_call.sequence_no=1
  LEFT JOIN public.price_versions state_price ON state_price.id=j.price_version_id AND state_price.offering_id=j.offering_id
 CROSS JOIN LATERAL (SELECT EXISTS (
  SELECT 1 FROM public.wallet_ledger state_ledger
  WHERE state_ledger.entry_type='generation_charge' AND state_ledger.user_id=j.user_id
    AND state_ledger.source_id=COALESCE(j.reservation_id,j.id)
    AND -(state_ledger.delta_available+state_ledger.delta_reserved)+COALESCE((
      SELECT sum(greatest(-(a.delta_available+a.delta_reserved),0))
      FROM public.xiaoxiao_billing_adjustments x JOIN public.wallet_ledger a
        ON a.source_id=x.id AND a.entry_type='generation_statement_adjustment' AND a.user_id=j.user_id
      WHERE x.job_id=j.id
     ),0)+CASE WHEN to_jsonb(state_call)->>'aicost_credential_ref' IS NOT NULL THEN ` + AicostPostedAdjustment + ` ELSE 0 END=j.charged_points
 ) AS posted,
 (jsonb_typeof(state_call.observed_result)='object'
   AND state_call.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true') AS observed,
  COALESCE(state_call.submitted_at,j.created_at) AS submitted_at,
  COALESCE(to_jsonb(state_price)->('upstream_'||'reference'),to_jsonb(j)->'model_billing_snapshot'->('upstream_'||'reference'))->>'billing_mode'='response_usage' AS response_billing,
  COALESCE(to_jsonb(state_price)->>'billing_unit',to_jsonb(j)->'model_billing_snapshot'->>'billing_unit') AS billing_unit,
   NULLIF(to_jsonb(state_call)->>('upstream_'||'request_id'),'') IS NOT NULL AS has_request,
    to_jsonb(state_call)->>'xiaoxiao_statement_quota_per_cny' IS NOT NULL AS statement_billing,
    to_jsonb(state_call)->>'aicost_credential_ref' IS NOT NULL AS aicost_statement_billing) state_evidence
 CROSS JOIN LATERAL (SELECT
  CASE WHEN j.status='expired' THEN 'closed' WHEN j.status='failed' THEN 'failed'
        WHEN state_call.observed_result->>'image_cache_pending'='true' OR state_call.observed_result->>'video_cache_pending'='true' THEN 'pending'
       WHEN to_jsonb(j)->>'task_completed_at' IS NOT NULL OR state_evidence.observed OR (j.status='succeeded' AND state_call.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true') THEN 'delivered'
      WHEN j.status IN ('submit_unknown','succeeded') THEN 'unconfirmed' ELSE 'pending' END AS delivery_status,
   CASE WHEN to_jsonb(state_call)->>'billing_disposition'='failed' AND NOT state_evidence.posted THEN 'failed'
        WHEN ` + ClosedUnbilledSubmission + ` THEN 'not_applicable'
        WHEN to_jsonb(j)->>'error_code'='` + SettlementAbortedCode + `' THEN 'failed'
        WHEN state_evidence.aicost_statement_billing THEN CASE
          WHEN state_call.reconciliation_status='not_required' THEN 'not_applicable'
          WHEN state_call.reconciliation_status='matched' AND state_evidence.posted THEN 'settled'
          WHEN state_evidence.has_request THEN 'awaiting_bill'
          ELSE 'awaiting_evidence' END
           WHEN state_evidence.posted THEN 'settled'
       WHEN to_jsonb(state_call)->>'billing_disposition'='awaiting_verification' THEN
         CASE WHEN state_evidence.has_request THEN 'awaiting_bill' ELSE 'awaiting_evidence' END
       WHEN j.status='succeeded' AND j.charged_points=0 THEN 'settled'
       WHEN j.status='failed' AND state_call.reconciliation_status='not_required' THEN 'not_applicable'
	        WHEN j.due_points IS NOT NULL THEN 'pending'
	        WHEN state_evidence.observed AND state_evidence.statement_billing THEN
	          CASE WHEN state_evidence.has_request THEN 'awaiting_bill' ELSE 'awaiting_evidence' END
       WHEN state_evidence.observed AND state_evidence.response_billing AND state_evidence.billing_unit='token' AND
         (state_call.observed_result->>'usage_unavailable'='true' OR state_call.observed_result->>'input_tokens' IS NULL OR state_call.observed_result->>'output_tokens' IS NULL) THEN 'awaiting_evidence'
       WHEN state_evidence.observed AND state_evidence.response_billing THEN 'processing'
       WHEN j.status='failed' AND to_jsonb(j)->>'error_code' IN ('DELIVERY_DEADLINE_EXCEEDED','TEXT_STREAM_INCOMPLETE') THEN
         CASE WHEN state_evidence.response_billing OR NOT state_evidence.has_request THEN 'awaiting_evidence' ELSE 'awaiting_bill' END
       WHEN j.status='failed' AND state_evidence.statement_billing AND state_evidence.has_request
         AND state_call.status='failed' THEN 'awaiting_bill'
       WHEN state_evidence.observed THEN CASE WHEN state_evidence.has_request THEN 'awaiting_bill' ELSE 'awaiting_evidence' END
       WHEN j.status='expired' AND to_jsonb(j)->>'error_code'='SUBMIT_TIMEOUT_UNCONFIRMED' AND
         (state_evidence.has_request OR NULLIF(to_jsonb(j)->>('upstream_'||'request_id'),'') IS NOT NULL) THEN 'awaiting_bill'
       WHEN j.status='expired' AND to_jsonb(j)->>'error_code'='SUBMIT_TIMEOUT_UNCONFIRMED' AND
         (NULLIF(to_jsonb(state_call)->>('upstream_'||'task_id'),'') IS NOT NULL OR
          NULLIF(to_jsonb(j)->>('upstream_'||'task_id'),'') IS NOT NULL OR
          to_jsonb(state_call)->>'inline_result' IS NOT NULL OR
          COALESCE((to_jsonb(state_call)->>'consume_raw')::numeric,0)<>0 OR COALESCE((to_jsonb(state_call)->>'refund_raw')::numeric,0)<>0 OR
          EXISTS (SELECT 1 FROM public.upstream_calls other WHERE other.job_id=j.id AND other.sequence_no<>1
            AND (NULLIF(to_jsonb(other)->>('upstream_'||'request_id'),'') IS NOT NULL
              OR NULLIF(to_jsonb(other)->>('upstream_'||'task_id'),'') IS NOT NULL
              OR to_jsonb(other)->>'observed_result' IS NOT NULL OR to_jsonb(other)->>'inline_result' IS NOT NULL
              OR COALESCE((to_jsonb(other)->>'consume_raw')::numeric,0)<>0
              OR COALESCE((to_jsonb(other)->>'refund_raw')::numeric,0)<>0)) OR
          EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)) THEN 'awaiting_evidence'
       WHEN j.status IN ('failed','expired') THEN 'not_applicable' ELSE 'processing' END AS settlement_status
 ) job_state
 CROSS JOIN LATERAL (SELECT CASE
   WHEN job_state.delivery_status IN ('unconfirmed','pending') AND state_evidence.posted
     AND (NOT state_evidence.aicost_statement_billing OR state_call.reconciliation_status='matched') THEN 'charged_undelivered'
  WHEN job_state.delivery_status='unconfirmed' AND state_evidence.submitted_at <= statement_timestamp()-interval '15 minutes' THEN 'submission_unconfirmed'
  WHEN job_state.delivery_status='pending' AND j.status IN ('running','queued','submitting','reserved') AND
       state_evidence.submitted_at <= statement_timestamp()-CASE WHEN j.capability='text' THEN interval '15 minutes' ELSE interval '60 minutes' END THEN 'result_unverified'
  WHEN job_state.settlement_status IN ('awaiting_bill','pending') AND state_call.reconciliation_status='mismatch' THEN 'billing_mismatch'
  WHEN job_state.settlement_status IN ('awaiting_bill','pending') AND
        COALESCE(NULLIF(to_jsonb(j)->>'billing_pending_since','')::timestamptz,state_call.completed_at,state_evidence.submitted_at) <= statement_timestamp()-interval '30 minutes' THEN 'billing_overdue'
  ELSE '' END AS review_reason) job_review`

const DeliveryReview = `(job_review.review_reason IN ('charged_undelivered','submission_unconfirmed','result_unverified'))`

// TaskStatus is the public task classification. Reservations and upstream
// queueing are internal details, not extra task states.
const TaskStatus = `(CASE
  WHEN job_state.delivery_status='delivered' THEN 'succeeded'
  WHEN job_state.delivery_status IN ('failed','closed') THEN 'failed'
  WHEN job_state.delivery_status='unconfirmed' THEN 'submit_unknown'
  WHEN j.status IN ('reserved','submitting') THEN 'submitting'
  ELSE 'running' END)`
