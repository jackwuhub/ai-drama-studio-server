package opsstats

import (
	"strings"

	"ai-drama-studio-server/internal/jobstate"
)

const lockRefreshSQL = `SELECT pg_try_advisory_xact_lock($1)`
const cutoffSQL = `SELECT COALESCE($1::timestamptz,clock_timestamp())`
const clearStatsSQL = `DELETE FROM public.ops_stats_half_hour`
const clearModelsSQL = `DELETE FROM public.ops_stats_model_half_hour`
const clearActiveUsersSQL = `DELETE FROM public.ops_stats_active_users_daily`
const writeCutoffSQL = `INSERT INTO public.ops_stats_refresh (generated_at) VALUES ($1)
  ON CONFLICT (singleton) DO UPDATE SET generated_at=EXCLUDED.generated_at`
const readCutoffSQL = `SELECT (SELECT generated_at FROM public.ops_stats_refresh WHERE singleton)`

// Epoch bucketing has no session time zone dependence; modern Shanghai
// calendar midnight is on a half-hour boundary.
// Financial eligibility is a whole-job decision. Matching just one of several
// provider calls would mix the full wallet charge with a partial supplier cost.
// Cost is net of the supplier's refund; points are independently net of actual
// wallet refund entries (including partial credits), not release of holds.
// Both providers' nominal amounts correspond to base points 1:1.
const refreshSQL = `WITH bounds AS (
  SELECT (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date - ($2::integer - 1))::timestamp
      AT TIME ZONE 'Asia/Shanghai' AS start_at, $1::timestamptz AS end_at
), evidence AS (
  SELECT to_timestamp(floor(extract(epoch FROM j.created_at) / 1800) * 1800) AS bucket_start,
    j.offering_id, j.capability, j.status, j.charged_points, j.refunded_points,
    charge.points + COALESCE(adjustment.debits,0) AS charge_points,
    COALESCE(credit.points, 0) + COALESCE(adjustment.credits,0) AS refund_points, upstream.n AS call_count,
    upstream.matched_cost, upstream.net_usd,
    CASE WHEN upstream.only_xiaoxiao OR upstream.only_aicost THEN 1::numeric END AS rate
  FROM bounds b
  JOIN public.generation_jobs j ON j.created_at >= b.start_at AND j.created_at < b.end_at
  LEFT JOIN public.price_versions state_price ON state_price.id=j.price_version_id AND state_price.offering_id=j.offering_id
  LEFT JOIN LATERAL (
    SELECT -(l.delta_available + l.delta_reserved) AS points
    FROM public.wallet_ledger l WHERE l.entry_type='generation_charge'
      AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id
  ) charge ON true
  LEFT JOIN LATERAL (
    SELECT sum(l.delta_available + l.delta_reserved) AS points
    FROM public.audit_events a JOIN public.wallet_ledger l ON l.source_id=a.id
      AND l.entry_type='generation_refund' AND l.user_id=j.user_id
    WHERE a.action='generation.refunded' AND a.resource_type='generation_job'
      AND a.resource_id=j.id AND a.outcome='succeeded'
  ) credit ON true
  LEFT JOIN LATERAL (
     SELECT sum(greatest(-delta,0)) AS debits,sum(greatest(delta,0)) AS credits FROM (
       SELECT l.delta_available+l.delta_reserved AS delta FROM public.xiaoxiao_billing_adjustments a JOIN public.wallet_ledger l
         ON l.source_id=a.id AND l.entry_type='generation_statement_adjustment' AND l.user_id=j.user_id
       WHERE a.job_id=j.id
       UNION ALL SELECT l.delta_available+l.delta_reserved FROM public.wallet_ledger l
       WHERE l.entry_type='generation_aicost_adjustment' AND l.user_id=j.user_id AND to_jsonb(l)->>'settled_ledger_job_id'=j.id::text
     ) deltas
  ) adjustment ON true
  LEFT JOIN LATERAL (
    SELECT count(*) AS n, sum(state_call.consume_raw - state_call.refund_raw) AS net_usd,
      bool_and(state_call.provider='xiaoxiao') AS only_xiaoxiao,
       bool_and(state_call.provider='aicost') AS only_aicost,
       bool_and(state_call.provider='aicost' AND to_jsonb(state_call)->>'aicost_credential_ref' IS NOT NULL) AS only_configured_aicost,
      bool_and(COALESCE((state_call.provider='aicost' OR (state_call.provider='xiaoxiao'
        AND state_call.credential_scope='channel:xiaoxiao' AND EXISTS (
          SELECT 1 FROM public.xiaoxiao_statement_confirmations f
          WHERE f.call_id=state_call.id AND f.request_id=state_call.upstream_request_id
            AND ((f.provider_model=state_call.upstream_model_id AND f.quota_per_cny=state_call.xiaoxiao_statement_quota_per_cny)
              OR (` + jobstate.XiaoxiaoLegacyAuthorizationMatch + ` AND f.final_points=j.charged_points-COALESCE(adjustment.credits,0)))
        ))) AND state_call.reconciliation_status='matched'
        AND state_call.consume_raw >= state_call.refund_raw AND state_call.refund_raw >= 0
        AND state_call.consume_raw < 'NaN'::numeric AND state_call.refund_raw < 'NaN'::numeric AND EXISTS (
          SELECT 1 FROM public.usage_records u
          WHERE u.upstream_call_id=state_call.id AND u.job_id=j.id
          AND u.source='upstream_log' AND u.reconciliation_status='matched'
        ),false)) AS matched_cost
    FROM public.upstream_calls state_call WHERE state_call.job_id=j.id
  ) upstream ON true
), amounts AS (
  SELECT bucket_start, offering_id, capability, status, net_usd, rate,
    COALESCE(charge_points, 0) AS charged_points, refund_points,
    COALESCE(charge_points, 0) - refund_points AS net_points,
    (call_count > 0 OR status IN ('succeeded','settlement_pending','submit_unknown')
      OR charge_points IS NOT NULL OR charged_points <> 0 OR refunded_points <> 0 OR refund_points <> 0) AS candidate,
    COALESCE(status='succeeded' AND matched_cost AND rate>0
      AND charge_points=charged_points AND refund_points=refunded_points
      AND refund_points>=0 AND refund_points<=charge_points, false) AS matched
  FROM evidence
), inserted AS (
  INSERT INTO public.ops_stats_half_hour (bucket_start,jobs,succeeded,failed,submit_unknown,settlement_pending,
    charged_points,refunded_points,net_points,matched_net_points,unknown_net_points,
    matched_jobs,unknown_jobs,matched_upstream_usd,matched_points_usd)
  SELECT bucket_start, count(*), count(*) FILTER (WHERE status='succeeded'), count(*) FILTER (WHERE status='failed'),
    count(*) FILTER (WHERE status='submit_unknown'), count(*) FILTER (WHERE status='settlement_pending'),
    sum(charged_points), sum(refund_points), sum(net_points),
    COALESCE(sum(net_points) FILTER (WHERE matched),0), COALESCE(sum(net_points) FILTER (WHERE NOT matched),0),
    count(*) FILTER (WHERE matched), count(*) FILTER (WHERE candidate AND NOT matched),
    sum(net_usd) FILTER (WHERE matched), sum(net_points::numeric(50,24) / NULLIF(rate,0)) FILTER (WHERE matched)
  FROM amounts GROUP BY bucket_start
), active_users AS (
  INSERT INTO public.ops_stats_active_users_daily (day,active_users)
  SELECT (COALESCE(c.submitted_at,c.created_at) AT TIME ZONE 'Asia/Shanghai')::date, count(DISTINCT j.user_id)
  FROM bounds b
  JOIN public.upstream_calls c ON COALESCE(c.submitted_at,c.created_at) >= b.start_at
    AND COALESCE(c.submitted_at,c.created_at) < b.end_at
  JOIN public.generation_jobs j ON j.id=c.job_id
  WHERE c.status IN ('accepted','running','succeeded') OR c.upstream_request_id IS NOT NULL OR c.upstream_task_id IS NOT NULL
  GROUP BY 1
), model_activity AS (
  SELECT to_timestamp(floor(extract(epoch FROM c.created_at) / 1800) * 1800) AS bucket_start,
    j.offering_id,j.capability,count(*) AS calls,0::bigint AS jobs,0::bigint AS succeeded,0::bigint AS failed,0::numeric AS net_points
  FROM bounds b
  JOIN public.upstream_calls c ON c.created_at >= b.start_at AND c.created_at < b.end_at
  JOIN public.generation_jobs j ON j.id=c.job_id
  GROUP BY 1,2,3
  UNION ALL
  SELECT bucket_start,offering_id,capability,0::bigint,count(*),count(*) FILTER (WHERE status='succeeded'),
    count(*) FILTER (WHERE status='failed'),sum(net_points)
  FROM amounts GROUP BY 1,2,3
)
INSERT INTO public.ops_stats_model_half_hour (bucket_start,offering_id,capability,calls,jobs,succeeded,failed,net_points)
SELECT bucket_start,offering_id,capability,sum(calls),sum(jobs),sum(succeeded),sum(failed),sum(net_points)
FROM model_activity GROUP BY 1,2,3`

const readBounds = `WITH bounds AS (
  SELECT day - ($1::integer - 1) AS first_date,
    (day - ($1::integer - 1))::timestamp AT TIME ZONE 'Asia/Shanghai' AS start_at,
    (day + 1)::timestamp AT TIME ZONE 'Asia/Shanghai' AS end_at
  FROM (SELECT (transaction_timestamp() AT TIME ZONE 'Asia/Shanghai')::date AS day) t
)`

// Use the same finance expressions for the period and each day: same
// job-creation cohort. Legacy *_usd response names are retained, but AiCost
// net amounts and matched wallet points are both RMB, independent of the
// price version's old charge multiplier. Read matched_net_points so even a
// cached rollup from the previous release uses the correct reporting basis.
const financeTotalColumns = `
  COALESCE(round(sum(net_points),6),0.000000)::text, round(sum(matched_upstream_usd),12)::text,
  round(sum(matched_net_points)-sum(matched_upstream_usd),12)::text`

const financeColumns = financeTotalColumns + `,
  COALESCE(round(sum(charged_points),6),0.000000)::text, COALESCE(round(sum(refunded_points),6),0.000000)::text,
  CASE WHEN sum(matched_jobs)>0 THEN round(sum(matched_net_points),12)::text END,
  sum(matched_jobs)::double precision / NULLIF(sum(matched_jobs)+sum(unknown_jobs),0)::double precision`

const trendSQL = readBounds + `, days AS (
  SELECT b.first_date + n AS day FROM bounds b CROSS JOIN generate_series(0,$1::integer-1) n
  WHERE b.first_date + n <= ($2::timestamptz AT TIME ZONE 'Asia/Shanghai')::date
), calls_by_type AS (
  SELECT (a.bucket_start AT TIME ZONE 'Asia/Shanghai')::date AS day, capability, sum(a.calls)::bigint AS calls
  FROM bounds b JOIN public.ops_stats_model_half_hour a ON a.bucket_start >= b.start_at AND a.bucket_start < b.end_at
  WHERE a.calls > 0 GROUP BY 1,2
), calls AS (
  SELECT day,sum(calls)::bigint AS calls,jsonb_object_agg(capability,calls) AS calls_by_type FROM calls_by_type
  GROUP BY 1
)
SELECT to_char(d.day,'YYYY-MM-DD'), COALESCE(sum(a.jobs),0)::bigint, COALESCE(c.calls,0),
  COALESCE(sum(a.succeeded),0)::bigint, COALESCE(sum(a.failed),0)::bigint,
  COALESCE(sum(a.submit_unknown),0)::bigint, COALESCE(sum(a.settlement_pending),0)::bigint,
  COALESCE(u.active_users,0), COALESCE(c.calls_by_type,'{}'::jsonb),` + financeColumns + `
FROM days d LEFT JOIN public.ops_stats_half_hour a
  ON a.bucket_start >= d.day::timestamp AT TIME ZONE 'Asia/Shanghai'
  AND a.bucket_start < (d.day + 1)::timestamp AT TIME ZONE 'Asia/Shanghai'
LEFT JOIN calls c USING (day) LEFT JOIN public.ops_stats_active_users_daily u USING (day)
GROUP BY d.day,c.calls,c.calls_by_type,u.active_users ORDER BY d.day`

const modelsSQL = readBounds + `, totals AS (
  SELECT a.offering_id, a.capability, sum(a.calls)::bigint AS calls,
    sum(a.jobs)::bigint AS jobs,sum(a.succeeded)::bigint AS succeeded,sum(a.failed)::bigint AS failed,
    round(sum(a.net_points),6) AS net_points
  FROM bounds b JOIN public.ops_stats_model_half_hour a ON a.bucket_start >= b.start_at AND a.bucket_start < b.end_at
  GROUP BY a.offering_id,a.capability
)
 SELECT t.offering_id::text,o.display_name,t.capability,
   t.calls,t.jobs,t.succeeded,t.failed,t.net_points::text,ranking.metric
FROM (VALUES ('calls'),('failed'),('net_points')) ranking(metric)
CROSS JOIN LATERAL (
  SELECT * FROM totals
  WHERE CASE ranking.metric WHEN 'calls' THEN calls > 0 WHEN 'failed' THEN failed > 0 ELSE jobs > 0 END
  ORDER BY CASE ranking.metric WHEN 'calls' THEN calls WHEN 'failed' THEN failed ELSE net_points END DESC,
     offering_id,capability LIMIT 20
 ) t JOIN public.model_offerings o ON o.id=t.offering_id
ORDER BY ranking.metric,
  CASE ranking.metric WHEN 'calls' THEN t.calls WHEN 'failed' THEN t.failed ELSE t.net_points END DESC,
   t.offering_id,t.capability`

const financeSQL = readBounds + ` SELECT ` + financeTotalColumns + `
 FROM bounds b JOIN public.ops_stats_half_hour a ON a.bucket_start >= b.start_at AND a.bucket_start < b.end_at`

// The shared projection also uses "processing" before delivery while a task is
// merely in flight. Count it here only once there is a result to settle.
const flowSettlingSQL = `(job_state.settlement_status IN ('awaiting_evidence','awaiting_bill','pending')
    OR (job_state.settlement_status='processing' AND
        (job_state.delivery_status='delivered' OR state_evidence.observed)))`

const flowRecentFailureSQL = `(` + jobstate.TaskStatus + `='failed'
    AND j.completed_at > statement_timestamp() - interval '5 seconds' AND j.completed_at <= statement_timestamp())`

const billingWaitStartedSQL = `COALESCE(NULLIF(to_jsonb(j)->>'billing_pending_since','')::timestamptz,state_call.completed_at,state_evidence.submitted_at)`

const queueSQL = `SELECT count(*) FILTER (WHERE j.status='reserved'), count(*) FILTER (WHERE j.status='submitting'),
  count(*) FILTER (WHERE j.status='queued'), count(*) FILTER (WHERE j.status='running'),
  count(*) FILTER (WHERE j.status='submit_unknown' AND job_state.delivery_status='unconfirmed' AND job_state.settlement_status<>'settled'), count(*) FILTER (WHERE j.status='settlement_pending'),
  count(*) FILTER (WHERE j.status='submit_unknown' AND job_state.delivery_status='unconfirmed' AND job_state.settlement_status<>'settled' AND state_evidence.submitted_at < statement_timestamp() - interval '15 minutes'),
  count(*) FILTER (WHERE j.status='settlement_pending' AND ` + billingWaitStartedSQL + ` < statement_timestamp() - interval '30 minutes'),
  min(state_evidence.submitted_at) FILTER (WHERE j.status='submit_unknown' AND job_state.delivery_status='unconfirmed' AND job_state.settlement_status<>'settled'),
  min(` + billingWaitStartedSQL + `) FILTER (WHERE j.status='settlement_pending'),
  count(*) FILTER (WHERE job_state.delivery_status='unconfirmed'),
  count(*) FILTER (WHERE ` + jobstate.DeliveryReview + `),
  count(*) FILTER (WHERE j.error_code IN ('SUBMIT_TIMEOUT_UNCONFIRMED','MEDIA_SUBMIT_TIMEOUT_NO_CHARGE') AND j.completed_at >= statement_timestamp()-interval '24 hours'),
  count(*) FILTER (WHERE ` + flowSettlingSQL + `),
  count(*) FILTER (WHERE ` + jobstate.TaskStatus + `='submitting'),
  count(*) FILTER (WHERE ` + jobstate.TaskStatus + `='running'),
  count(*) FILTER (WHERE ` + flowRecentFailureSQL + `),
   count(*) FILTER (WHERE ` + flowRecentFailureSQL + ` AND to_jsonb(j)->>'failure_source_stage'='submitting'),
   count(*) FILTER (WHERE ` + flowRecentFailureSQL + ` AND to_jsonb(j)->>'failure_source_stage'='running'),
   count(*) FILTER (WHERE ` + flowRecentFailureSQL + ` AND to_jsonb(j)->>'failure_source_stage'='submit_unknown'),
  count(*) FILTER (WHERE job_state.delivery_status='delivered' AND ` + flowSettlingSQL + `),
  count(*) FILTER (WHERE job_state.settlement_status='awaiting_bill' AND ` + billingWaitStartedSQL + ` < statement_timestamp() - interval '30 minutes'),
   count(*) FILTER (WHERE job_review.review_reason='billing_mismatch')
   FROM public.generation_jobs j` + jobstate.Join

// The task may already be delivered or failed while its statement is still
// unverified. The task-list projection treats a zero charge on a succeeded job
// as settled, so the live monitor additionally checks statement confirmation.
func liveQueueProjection() string {
	const settled = "WHEN state_evidence.posted OR (j.status='succeeded' AND j.charged_points=0) THEN 'settled'"
	const statementWait = `WHEN (state_evidence.posted OR j.status='succeeded' OR
	    (j.status='failed' AND (j.error_code='DELIVERY_DEADLINE_EXCEEDED'
	      OR (state_call.status='failed' AND (state_evidence.has_request
	        OR NULLIF(to_jsonb(state_call)->>'upstream_task_id','') IS NOT NULL
	        OR NULLIF(to_jsonb(j)->>'upstream_task_id','') IS NOT NULL)))))
	    AND state_evidence.statement_billing
	    AND state_call.reconciliation_status IS DISTINCT FROM 'not_required'
	    AND NOT ` + jobstate.XiaoxiaoFinalPosted + `
	  THEN CASE WHEN j.due_points IS NOT NULL THEN 'pending'
	            WHEN state_evidence.has_request THEN 'awaiting_bill' ELSE 'awaiting_evidence' END
	  WHEN j.due_points IS NOT NULL AND NOT state_evidence.posted THEN 'pending'
	  ` + settled
	join := strings.Replace(jobstate.Join, settled, statementWait, 1)
	return strings.Replace(queueSQL, jobstate.Join, join, 1)
}

var liveQueueSQL = liveQueueProjection()

// Materialize the live work set before expanding delivery/settlement evidence.
// Terminal jobs can still need a statement or a pending debit at any age.
// Every terminal transition sets updated_at at or after completed_at.
var channelQueueSQL = liveQueueQuery()

// Use the same bounded projection for the all-channel overview without a
// channel restriction. Jobs retain their original offering and evidence.
var allChannelQueueSQL = strings.Replace(channelQueueSQL,
	"   JOIN public.model_offerings o ON o.id=j.offering_id AND o.channel_scope=$1\n", "", 1)

// Completed jobs with a matching base charge and final billing evidence cannot
// contribute to any live counter. Keep uncertain or adjusted jobs in the set
// so the full state projection can determine their status.
const settledLiveJobSQL = `(j.status='succeeded' AND j.due_points IS NULL AND j.charged_points>0
  AND EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge'
    AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id
    AND -(l.delta_available+l.delta_reserved)=j.charged_points)
  AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_billing_adjustments a WHERE a.job_id=j.id)
  AND NOT EXISTS (SELECT 1 FROM public.aicost_settlement_adjustments a WHERE a.job_id=j.id)
  AND NOT EXISTS (SELECT 1 FROM live_aicost_adjustments a WHERE a.job_id=j.id AND a.user_id=j.user_id)
  AND NOT EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1 AND (
    c.observed_result->>'image_cache_pending'='true' OR c.observed_result->>'video_cache_pending'='true'
    OR (c.observed_result->>'operator_confirmed'='true' AND to_jsonb(j)->>'task_completed_at' IS NULL)
    OR (c.xiaoxiao_statement_quota_per_cny IS NOT NULL AND NOT EXISTS (
      SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id
        AND f.request_id=c.upstream_request_id AND f.quota_per_cny=c.xiaoxiao_statement_quota_per_cny
        AND f.final_points=j.charged_points AND c.reconciliation_status='matched'))
    OR (to_jsonb(c)->>'aicost_credential_ref' IS NOT NULL AND c.reconciliation_status IS DISTINCT FROM 'matched'))))`

func liveQueueQuery() string {
	query := `WITH live_aicost_adjustments AS MATERIALIZED (
   SELECT settled_ledger_job_id AS job_id, user_id,
     sum(greatest(-(delta_available+delta_reserved),0)) AS points
   FROM public.wallet_ledger
   WHERE entry_type='generation_aicost_adjustment' AND settled_ledger_job_id IS NOT NULL
   GROUP BY settled_ledger_job_id,user_id
), live_jobs AS MATERIALIZED (
   SELECT j.* FROM public.generation_jobs j
   JOIN public.model_offerings o ON o.id=j.offering_id AND o.channel_scope=$1
   WHERE (j.status IN ('reserved','submitting','queued','running','submit_unknown','settlement_pending')
     OR (j.status IN ('failed','expired') AND j.updated_at>=statement_timestamp()-interval '24 hours')
     OR (j.status='failed' AND j.error_code='DELIVERY_DEADLINE_EXCEEDED')
     OR (j.status='succeeded' AND (j.due_points IS NOT NULL OR j.charged_points IS DISTINCT FROM 0 OR EXISTS (
       SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
         AND (c.xiaoxiao_statement_quota_per_cny IS NOT NULL OR c.aicost_credential_ref IS NOT NULL))))
     OR (j.status='failed' AND (j.due_points IS NOT NULL OR EXISTS (
       SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
         AND (c.observed_result IS NOT NULL OR
           (c.status='failed' AND to_jsonb(c)->>'xiaoxiao_statement_quota_per_cny' IS NOT NULL)))))
   ) AND NOT ` + settledLiveJobSQL + `
) ` + strings.Replace(liveQueueSQL, `FROM public.generation_jobs j`, `FROM live_jobs j`, 1)
	// Aggregate adjustment postings once. Looking them up through to_jsonb
	// for each job scans a large part of the user's ledger repeatedly.
	query = strings.Replace(query, jobstate.AicostPostedAdjustment, "COALESCE(live_adjustment.points,0)", 1)
	query = strings.Replace(query, "FROM live_jobs j", `FROM live_jobs j
   LEFT JOIN live_aicost_adjustments live_adjustment ON live_adjustment.job_id=j.id AND live_adjustment.user_id=j.user_id`, 1)
	// Keep each lateral projection evaluated once per live job. Without the
	// barriers PostgreSQL inlines the expressions into every aggregate filter,
	// repeating correlated ledger and evidence lookups under load.
	for _, alias := range []string{"state_evidence", "job_state", "job_review"} {
		query = strings.ReplaceAll(query, ") "+alias, " OFFSET 0) "+alias)
	}
	return query
}
