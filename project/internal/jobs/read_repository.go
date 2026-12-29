package jobs

import (
	"context"
	"strings"

	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/modelicon"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

const billingColumns = `,CASE WHEN job_state.settlement_status='settled' THEN j.charged_points::text END,
 j.reserved_points::text,j.due_points::text,j.refunded_points::text`

// A current-config job has no review or activation ID on its upstream call.
// Whole-row JSON extraction returns SQL NULL for missing or unset columns.
const jobBillingSnapshotSQL = `to_jsonb(j)->'model_billing_snapshot'`
const hasJobBillingSnapshotSQL = `to_jsonb(j)->>'model_billing_snapshot' IS NOT NULL`

// The owner condition is applied in SQL, before ordering and pagination; a
// guessed foreign task ID is indistinguishable from a nonexistent ID.
const publishedResultSQL = `(j.capability <> 'text' AND j.status IN ('succeeded','settlement_pending','running') AND state_evidence.observed
    AND state_call.observed_result->>'image_cache_pending' IS DISTINCT FROM 'true'
    AND state_call.observed_result->>'video_cache_pending' IS DISTINCT FROM 'true'
   AND state_call.observed_result->>'Reference'=j.result_reference AND NULLIF(j.result_reference,'') IS NOT NULL
 AND j.result_expires_at IS NOT NULL
   AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
     AND (` + hasJobBillingSnapshotSQL + ` OR c.dispatch_review_id IS NOT NULL OR to_jsonb(c)->>'dispatch_activation_id' IS NOT NULL)))`
const downloadAvailableSQL = `(` + publishedResultSQL + ` AND j.result_expires_at > statement_timestamp())`
const resultColumns = `,CASE WHEN j.capability='text' THEN '' WHEN ` + downloadAvailableSQL + ` THEN 'available'
   WHEN ` + publishedResultSQL + ` THEN 'expired' WHEN j.status IN ('succeeded','failed','expired') AND job_state.delivery_status<>'pending' THEN 'unavailable' ELSE 'pending' END,
  CASE WHEN ` + publishedResultSQL + ` THEN j.result_expires_at END`

const modelIdentityColumns = `,j.offering_id::text,COALESCE(left(CASE WHEN p.id IS NOT NULL THEN p.upstream_reference #>> '{upstream_spec,icon}'
  ELSE ` + jobBillingSnapshotSQL + ` #>> '{upstream_reference,upstream_spec,icon}' END,512),'')`

// Whole-row JSON lookup also works before migration 31 has added the column.
const generationColumns = `j.id::text,j.capability,o.display_name,j.status,j.charged_points::text,j.created_at,j.updated_at,` + downloadAvailableSQL + billingColumns + modelIdentityColumns + resultColumns + `,to_jsonb(j)->'progress',job_state.delivery_status,job_state.settlement_status`
const userJobsFromSQL = ` FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id` + jobstate.Join
const typeFilterSQL = ` AND ($2='' OR CASE WHEN $2='image' THEN j.capability IN ('image_generation','image_edit') WHEN $2='video' THEN j.capability='video_generation' WHEN $2='media' THEN j.capability IN ('image_generation','image_edit','video_generation') ELSE j.capability='text' END)`
const userTypeScopeSQL = ` WHERE j.user_id=$1::uuid
 AND j.capability IN ('text','image_generation','image_edit','video_generation')` + typeFilterSQL
const userListScopeSQL = userTypeScopeSQL + ` AND (NOT $3::boolean OR ` + downloadAvailableSQL + `)`
const runningMediaSQL = `(job_state.delivery_status='pending')`
const unfinishedMediaSQL = `(job_state.delivery_status IN ('failed','unconfirmed','closed'))`

// Match the public media status used by list/detail projections. Text and
// operator accounting statuses retain their existing vocabulary.
const userPublicStatusSQL = `(CASE WHEN j.capability='text' THEN j.status
 WHEN job_state.delivery_status='delivered' THEN 'completed'
 WHEN job_state.delivery_status IN ('failed','closed') THEN 'failed'
 WHEN job_state.delivery_status='unconfirmed' OR j.status='submit_unknown' THEN 'unknown'
 WHEN j.status IN ('failed','expired') THEN 'failed'
 WHEN j.status IN ('reserved','submitting','queued') THEN 'queued'
 ELSE 'in_progress' END)`

const userPageFiltersSQL = `
 AND ($4::timestamptz IS NULL OR (j.created_at,j.id)<($4::timestamptz,$5::uuid))
 AND ($7='' OR ` + userPublicStatusSQL + `=$7 OR j.status=$7 OR ($7='in_progress' AND ` + runningMediaSQL + `)
      OR ($7='unfinished' AND ` + unfinishedMediaSQL + `))`
const userOrderSQL = ` ORDER BY j.created_at DESC,j.id DESC LIMIT $6`
const userListSQL = `SELECT ` + generationColumns + mediaListColumns + userJobsFromSQL + mediaRequestJoin + userListScopeSQL + userPageFiltersSQL + userOrderSQL

// Foreign and nonexistent key IDs both match no tasks. The task owner stays
// bound independently of the optional key filter.
const userKeyListSQL = `SELECT ` + generationColumns + mediaListColumns + userJobsFromSQL + mediaRequestJoin + userListScopeSQL + userPageFiltersSQL + ` AND (` +
	`CASE WHEN $8::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($8::text)::uuid END)` + userOrderSQL

const baseDetailSQL = `SELECT ` + generationColumns + userJobsFromSQL + detailOwnerScopeSQL
const detailOwnerScopeSQL = `
 WHERE j.id=$1::uuid AND j.user_id=$2::uuid
 AND j.capability IN ('text','image_generation','image_edit','video_generation')`

const keyDetailSQL = baseDetailSQL + ` AND j.api_key_id=$3::uuid`

// Project individual keys, never a whole parameter/observation/usage object.
// The whole-row lookup here allows rolling deployment before migration 35.
// A present snapshot (including {}) takes precedence over old billing data.
// A historical video count of 1 may describe a fixed-price billing unit, not
// an actual duration. There is no historical evidence of reference counts.
const mediaDetailJoins = `
 LEFT JOIN public.upstream_calls d ON d.job_id=j.id AND d.sequence_no=1` + mediaRequestJoin

const mediaRequestJoin = `
 LEFT JOIN LATERAL (SELECT CASE
   WHEN j.capability='text' THEN '{}'::jsonb
   WHEN jsonb_typeof(to_jsonb(j)->'media_request_settings')='object' THEN to_jsonb(j)->'media_request_settings'
   WHEN j.capability='video_generation' THEN jsonb_build_object(
     'requested_resolution',COALESCE(j.validated_parameters->'resolution',j.validated_parameters->'size'),
     'requested_aspect_ratio',j.validated_parameters->'aspect_ratio',
     'requested_seconds',COALESCE(j.validated_parameters->'duration',j.validated_parameters->'seconds',NULLIF(j.validated_parameters->'count','1'::jsonb)),
     'requested_fps',j.validated_parameters->'fps')
   ELSE jsonb_build_object(
     'requested_image_size',COALESCE(j.validated_parameters->'size',j.validated_parameters->'resolution'),
     'requested_image_count',COALESCE(j.validated_parameters->'n',j.validated_parameters->'count'),
     'requested_aspect_ratio',j.validated_parameters->'aspect_ratio',
	     'requested_quality',j.validated_parameters->'quality',
     'requested_image_format',j.validated_parameters->'output_format')
   END AS media_request) m ON true`

// The list only reads the small set of request fields needed for its summary.
// Values are validated by MediaRequestSettings.Sanitized before returning.
const mediaListColumns = `,
 COALESCE(m.media_request->>'requested_image_size',''),
 COALESCE(m.media_request->>'requested_resolution',''),
 COALESCE(m.media_request->>'requested_aspect_ratio',''),
 COALESCE(m.media_request->>'requested_seconds',''),
 COALESCE(m.media_request->>'requested_image_count','')`

const mediaDetailColumns = `,
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_image_size')='string' AND length(m.media_request->>'requested_image_size') <= 24 THEN m.media_request->>'requested_image_size' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_resolution')='string' AND length(m.media_request->>'requested_resolution') <= 24 THEN m.media_request->>'requested_resolution' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_aspect_ratio')='string' AND length(m.media_request->>'requested_aspect_ratio') <= 8 THEN m.media_request->>'requested_aspect_ratio' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_seconds')='number' THEN m.media_request->>'requested_seconds' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_image_count')='number' THEN m.media_request->>'requested_image_count' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_quality')='string' AND length(m.media_request->>'requested_quality') <= 8 THEN m.media_request->>'requested_quality' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_image_format')='string' AND length(m.media_request->>'requested_image_format') <= 8 THEN m.media_request->>'requested_image_format' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'requested_fps')='number' THEN m.media_request->>'requested_fps' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'reference_image_count')='number' THEN m.media_request->>'reference_image_count' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'reference_video_count')='number' THEN m.media_request->>'reference_video_count' END,''),
 COALESCE(CASE WHEN jsonb_typeof(m.media_request->'reference_audio_count')='number' THEN m.media_request->>'reference_audio_count' END,''),
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'result_width')='number' THEN d.observed_result->>'result_width' END,''),
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'result_height')='number' THEN d.observed_result->>'result_height' END,''),
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'actual_seconds')='number' THEN d.observed_result->>'actual_seconds' END,''),
 COALESCE((SELECT cfg.specification FROM public.model_current_configurations cfg WHERE cfg.offering_id=j.offering_id),'{}'::jsonb),
 COALESCE((SELECT jsonb_object_agg(k,v) FROM jsonb_each(CASE WHEN jsonb_typeof(j.validated_parameters)='object'
   THEN j.validated_parameters ELSE '{}'::jsonb END) AS p(k,v)
   WHERE jsonb_typeof(v) IN ('number','boolean','string')),'{}'::jsonb)`

const userDetailSQL = `SELECT ` + generationColumns + `,
 COALESCE(CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions #>> '{xiaoxiao_statement,prompt_tokens}'
 WHEN jsonb_typeof(d.observed_result->'input_tokens')='number' THEN d.observed_result->>'input_tokens' END,''),
 COALESCE(CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions #>> '{xiaoxiao_statement,completion_tokens}'
 WHEN jsonb_typeof(d.observed_result->'output_tokens')='number' THEN d.observed_result->>'output_tokens' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.uncached)='number' THEN t.uncached #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.output)='number' THEN t.output #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.cache_read)='number' THEN t.cache_read #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.cache_write)='number' THEN t.cache_write #>> '{}' END,'')` + mediaDetailColumns + userJobsFromSQL + mediaDetailJoins + `
 LEFT JOIN public.usage_records u ON j.capability='text' AND u.job_id=j.id AND u.upstream_call_id=d.id AND u.sequence_no=1
   AND u.source IN ('upstream_response','upstream_log') AND d.status='succeeded' AND j.status IN ('succeeded','settlement_pending')
 LEFT JOIN LATERAL (SELECT
   CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions->'uncached_input' ELSE COALESCE(u.usage_dimensions->'uncached_input',d.observed_result #> '{Usage,UncachedInput}') END AS uncached,
   CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions->'output' ELSE COALESCE(u.usage_dimensions->'output',d.observed_result #> '{Usage,Output}') END AS output,
   CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions->'cache_read' ELSE COALESCE(u.usage_dimensions->'cache_read',d.observed_result #> '{Usage,CacheRead}') END AS cache_read,
   CASE WHEN u.usage_dimensions ? 'xiaoxiao_statement' THEN u.usage_dimensions->'cache_write' ELSE COALESCE(u.usage_dimensions->'cache_write',d.observed_result #> '{Usage,CacheWrite}') END AS cache_write
 ) t ON true` + detailOwnerScopeSQL

const adminMediaDetailSQL = `SELECT j.id::text,j.capability` + mediaDetailColumns + ` FROM public.generation_jobs j` + mediaDetailJoins + `
 WHERE j.id=$1::uuid AND j.capability IN ('image_generation','image_edit','video_generation')`

const adminUpstreamDetailSQL = `SELECT j.id::text,j.capability,
 COALESCE(NULLIF(d.upstream_request_id,''),j.upstream_request_id,''),
	  COALESCE(j.status IN ('running','submit_unknown','settlement_pending') AND j.reservation_id IS NULL
	    AND to_jsonb(d)->>'xiaoxiao_statement_quota_per_cny' IS NULL
   AND NULLIF(d.upstream_request_id,'') IS NOT NULL
   AND (jsonb_typeof(d.observed_result)='object' OR (j.status='submit_unknown' AND d.observed_result IS NULL AND
      j.capability='text' AND COALESCE(COALESCE(p.upstream_reference,to_jsonb(j)->'model_billing_snapshot'->'upstream_reference')->>'price_multiplier','') <> ''))
    AND NOT EXISTS (
      SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge'),false), (` + closeEligibleSQL + ` AND job_state.delivery_status<>'delivered'),
   ` + jobstate.TaskStatus + `,job_state.delivery_status,` + adminStatusReasonSQL + `,job_review.review_reason,
   ` + adminBillingStageSQL + `,job_state.settlement_status` + adminBillingColumns + `
 FROM public.generation_jobs j LEFT JOIN public.upstream_calls d ON d.job_id=j.id AND d.sequence_no=1
 LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id` + jobstate.Join + `
 WHERE j.id=$1::uuid`

const adminJobsFromSQL = ` FROM public.generation_jobs j JOIN public.users u ON u.id=j.user_id
  JOIN public.model_offerings o ON o.id=j.offering_id LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id` + jobstate.Join
const adminListScopeSQL = ` WHERE ($1='' OR u.account_normalized=lower($1))` + typeFilterSQL + `
  AND ($3::timestamptz IS NULL OR j.created_at >= $3)
  AND ($4::timestamptz IS NULL OR j.created_at < $4)
  AND ($5='' OR j.offering_id=(SELECT n.offering_id FROM public.model_public_call_names n WHERE n.call_name=$5))
  AND (NULLIF($6::text,'') IS NULL OR j.offering_id=NULLIF($6::text,'')::uuid)`

// Keep historical terminal states in storage; the operator list groups them as failures.
const adminDisplayStatusSQL = `(CASE WHEN j.status='expired' THEN 'failed' ELSE j.status END)`

// Filter by the same delivery outcome that appears in the task list, without
// changing the raw workflow state used by operator actions or older callers.
const adminTaskFilterStatusSQL = jobstate.TaskStatus

const adminStatusReasonSQL = `CASE WHEN job_state.delivery_status='delivered' THEN ''
         WHEN j.status='failed' AND j.error_code='MEDIA_SUBMIT_TIMEOUT_NO_CHARGE' THEN 'media_submit_timeout_no_charge'
          WHEN j.status='failed' AND j.error_code='MEDIA_DELIVERY_TIMEOUT_NO_CHARGE' THEN 'media_delivery_timeout_no_charge'
          WHEN j.status='failed' AND j.error_code='MEDIA_DELIVERY_TIMEOUT_COST_ABSORBED' THEN 'media_delivery_timeout_cost_absorbed'
          WHEN j.status='failed' AND j.error_code='DELIVERY_DEADLINE_EXCEEDED' THEN 'delivery_deadline_exceeded'
          WHEN j.status='failed' AND j.error_code='` + jobstate.SettlementAbortedCode + `' THEN 'delivery_deadline_exceeded'
         WHEN j.status='expired' AND j.error_code='OPERATOR_CLOSED' THEN 'operator_closed'
        WHEN j.status='expired' AND j.error_code='SUBMIT_TIMEOUT_UNCONFIRMED' THEN 'submit_timeout_unconfirmed'
        WHEN j.status='expired' THEN 'legacy_expired'
        WHEN j.status='failed' AND j.error_code='UPSTREAM_FAILED' THEN 'upstream_failed'
        WHEN j.status='failed' AND j.error_code IN ('content_policy_violation','content_filter','invalid_request_error',
          'invalid_parameter','model_not_found','insufficient_quota','rate_limit_exceeded','server_error',
          'upstream_rejected','upstream_cancelled') THEN j.error_code
        WHEN j.status='failed' AND j.error_code='UPSTREAM_BAD_GATEWAY' THEN 'upstream_rejected'
         WHEN j.status='submit_unknown' AND j.error_code='UPSTREAM_RESPONSE_INCOMPLETE' THEN 'response_incomplete'
          WHEN j.status='submit_unknown' AND j.error_code='UPSTREAM_RESULT_UNTRACEABLE' THEN 'result_unverified' ELSE '' END`

// Keep the original settlement_status and stage filter tokens for existing
// clients. A Xiaoxiao response debit is posted, but it does not finalize the
// original statement. Cost-only historical evidence does not finalize it either.
const adminBillingStageSQL = `(CASE
 WHEN job_state.settlement_status IN ('failed','not_applicable') THEN job_state.settlement_status
 WHEN to_jsonb(state_call)->>'billing_disposition'='awaiting_verification' AND NOT state_evidence.posted THEN 'awaiting_accounting'
 WHEN job_state.delivery_status='failed' AND job_state.settlement_status IN ('awaiting_bill','awaiting_evidence')
   AND j.due_points IS NULL AND NOT state_evidence.posted THEN 'awaiting_accounting'
 WHEN state_call.provider='xiaoxiao' THEN CASE
   WHEN ` + jobstate.XiaoxiaoFinalPosted + ` THEN 'settled'
   WHEN state_evidence.posted THEN 'awaiting_accounting'
   ELSE 'awaiting_calculation' END
 WHEN job_state.settlement_status='settled' THEN 'settled'
 WHEN job_state.settlement_status IN ('awaiting_bill','pending') THEN 'awaiting_accounting'
 ELSE 'awaiting_calculation' END)`

const adminBillingFilterSQL = `(FILTER_PARAM='' OR (job_state.settlement_status=FILTER_PARAM
 AND (FILTER_PARAM<>'settled' OR ` + adminBillingStageSQL + `='settled'))
 OR (FILTER_PARAM='failed' AND job_state.settlement_status='not_applicable' AND job_state.delivery_status='failed')
 OR (FILTER_PARAM='processing' AND job_state.settlement_status IN ('awaiting_evidence','awaiting_bill','pending'))
 OR (FILTER_PARAM IN ('awaiting_calculation','awaiting_accounting') AND ` + adminBillingStageSQL + `=FILTER_PARAM))`

const historicalTextCostSQL = `(j.capability='text' AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao'
    AND c.xiaoxiao_statement_quota_per_cny IS NULL AND EXISTS (
      SELECT 1 FROM public.audit_events e WHERE e.resource_type='upstream_call' AND e.resource_id=c.id
        AND e.action='xiaoxiao.legacy_statement_cost_verified' AND e.outcome='succeeded'))`

var adminListBodySQL = `SELECT j.id::text,u.account,j.capability,o.display_name,` + adminDisplayStatusSQL + `,j.charged_points::text,j.created_at` + billingColumns + `,
  (j.refunded_points<j.charged_points AND ` + verifiedPostedChargeSQL + `),upstream.consume_raw,upstream.refund_raw,upstream.net_usd` + modelIdentityColumns + `,o.upstream_model_id,` +
	adminStatusReasonSQL + `,job_state.delivery_status,job_state.settlement_status,job_review.review_reason,` + adminBillingStageSQL + `
` + adminJobsFromSQL + `
LEFT JOIN LATERAL (
  SELECT sum(COALESCE(posted.consume_raw,a.consume_amount))::text AS consume_raw,
    sum(COALESCE(posted.refund_raw,a.refund_amount))::text AS refund_raw,
    CASE WHEN bool_and((posted.consume_raw IS NULL AND a.matched_at IS NOT NULL) OR (c.reconciliation_status='matched' AND EXISTS (
      SELECT 1 FROM public.usage_records u WHERE u.upstream_call_id=c.id AND u.job_id=j.id
      AND u.source='upstream_log' AND u.reconciliation_status='matched'
    ))) THEN sum(COALESCE(posted.consume_raw-posted.refund_raw,a.consume_amount-a.refund_amount))::text END AS net_usd
  FROM public.upstream_calls c
  LEFT JOIN public.unconfirmed_submission_checks a ON a.call_id=c.id
    AND (j.capability IN ('image_generation','image_edit','video_generation') OR ` + historicalTextCostSQL + `)
    LEFT JOIN LATERAL (SELECT c.consume_raw,c.refund_raw
      WHERE (c.reconciliation_status='matched' OR c.consume_raw<>0 OR c.refund_raw<>0)
        AND (j.capability<>'text' OR a.matched_at IS NULL OR (c.id=state_call.id AND ` + jobstate.XiaoxiaoFinalPosted + ` AND EXISTS (
          SELECT 1 FROM public.usage_records u WHERE u.upstream_call_id=c.id AND u.job_id=j.id
            AND u.source='upstream_log' AND u.reconciliation_status='matched')))) posted ON true
  WHERE c.job_id=j.id
 ) upstream ON true` + adminListScopeSQL + `
    AND ($7='' OR ` + adminTaskFilterStatusSQL + `=$7 OR ($7 IN ('expired','settlement_pending','queued','reserved') AND j.status=$7))
   AND ` + strings.ReplaceAll(adminBillingFilterSQL, "FILTER_PARAM", "$11") + `
   AND (NOT $12::boolean OR ` + jobstate.DeliveryReview + `)
   AND (NULLIF($13::text,'') IS NULL OR j.id=NULLIF($13::text,'')::uuid)
   AND ($9::timestamptz IS NULL OR (j.created_at,j.id)<($9::timestamptz,$10::uuid))`

var adminListSQL = adminListBodySQL + ` ORDER BY j.created_at DESC,j.id DESC LIMIT $8`

const userStatusCountsSQL = `SELECT ` + userPublicStatusSQL + `,count(*)` + userJobsFromSQL + userListScopeSQL + ` GROUP BY ` + userPublicStatusSQL
const userKeyStatusCountsSQL = `SELECT ` + userPublicStatusSQL + `,count(*)` + userJobsFromSQL + userListScopeSQL +
	` AND (CASE WHEN $4::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($4::text)::uuid END) GROUP BY ` + userPublicStatusSQL
const userGenerationSummarySQL = `SELECT count(*),count(*) FILTER (WHERE ` + runningMediaSQL + `),count(*) FILTER (WHERE ` + downloadAvailableSQL +
	`),count(*) FILTER (WHERE ` + unfinishedMediaSQL + `)` + userJobsFromSQL + userTypeScopeSQL +
	` AND (CASE WHEN $3::text='' THEN true WHEN $3::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($3::text)::uuid END)`

var adminStatusCountsSQL = `SELECT ` + adminTaskFilterStatusSQL + `,count(*)` + adminJobsFromSQL + adminListScopeSQL + `
  AND ` + strings.ReplaceAll(adminBillingFilterSQL, "FILTER_PARAM", "$7") + `
  AND (NOT $8::boolean OR ` + jobstate.DeliveryReview + `)
  AND (NULLIF($9::text,'') IS NULL OR j.id=NULLIF($9::text,'')::uuid) GROUP BY ` + adminTaskFilterStatusSQL

// Prevent PostgreSQL from inlining the lateral projections repeatedly when a
// billing filter uses them. Keep the unfiltered plan available because it can
// avoid evaluating the expensive accounting evidence altogether.
func billingFilteredSQL(sql string) string {
	join := strings.Replace(jobstate.Join, ") state_evidence", " OFFSET 0) state_evidence", 1)
	join = strings.Replace(join, ") job_state", " OFFSET 0) job_state", 1)
	return strings.Replace(sql, jobstate.Join, join, 1)
}

var adminBillingListSQL = billingFilteredSQL(adminListSQL)
var adminBillingStatusCountsSQL = billingFilteredSQL(adminStatusCountsSQL)

// readRepository owns only the SQL projections and scans. Validation, public
// capability mapping, error translation and pagination remain Service policy.
type readRepository struct{ q Queryer }

func scanGeneration(row pgx.Row, destinations ...any) (Generation, error) {
	var j Generation
	var progress []byte
	base := []any{&j.ID, &j.Type, &j.Model, &j.Status, &j.ChargedPoints, &j.CreatedAt, &j.UpdatedAt, &j.DownloadAvailable,
		&j.ActualChargedPoints, &j.ReservedPoints, &j.DuePoints, &j.RefundedPoints, &j.OfferingID, &j.Icon, &j.ResultState, &j.ResultExpiresAt, &progress,
		&j.DeliveryStatus, &j.SettlementStatus}
	err := row.Scan(append(base, destinations...)...)
	if err == nil {
		j.Model = models.PublicModelDisplayName(j.Model)
		j.Icon = modelicon.Public(j.Icon)
		j.Progress = generationProgress(progress)
	}
	return j, err
}

func (r readRepository) userList(ctx context.Context, owner string, f UserFilter, anchor *pageAnchor, fetchLimit int) ([]Generation, error) {
	afterTime, afterID := anchorArgs(anchor)
	query, args := userListSQL, []any{owner, f.Type, f.DownloadAvailable, afterTime, afterID, fetchLimit, f.Status}
	if f.APIKeyID != "" {
		query, args = userKeyListSQL, append(args, f.APIKeyID)
	}
	rows, err := r.q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Generation{}
	for rows.Next() {
		var evidence mediaDetailEvidence
		j, err := scanGeneration(rows, &evidence.requestedSize, &evidence.requestedResolution,
			&evidence.requestedAspectRatio, &evidence.requestedSeconds, &evidence.requestedImageCount)
		if err != nil {
			return nil, err
		}
		settings := evidence.requestSettings(j.Type)
		if settings != (MediaRequestSettings{}) {
			j.MediaSummary = &settings
		}
		items = append(items, j)
	}
	return items, rows.Err()
}

func (r readRepository) generationSummary(ctx context.Context, owner string, f UserFilter) (GenerationSummary, error) {
	var v GenerationSummary
	query := userGenerationSummarySQL
	targets := []any{&v.All, &v.InProgress, &v.DownloadAvailable, &v.Unfinished}
	err := r.q.QueryRow(ctx, query, owner, f.Type, f.APIKeyID).Scan(targets...)
	return v, err
}

func (r readRepository) userDetail(ctx context.Context, owner, id string) (Generation, error) {
	var evidence detailEvidence
	query := userDetailSQL
	j, err := scanGeneration(r.q.QueryRow(ctx, query, id, owner), evidence.scanTargets()...)
	if err == nil {
		j.Details = configuredGenerationDetails(j.Type, evidence)
	}
	return j, err
}

func (r readRepository) keyDetail(ctx context.Context, owner, key, id string) (Generation, error) {
	query := keyDetailSQL
	return scanGeneration(r.q.QueryRow(ctx, query, id, owner, key))
}

func (r readRepository) adminMediaDetail(ctx context.Context, id string) (AdminMediaDetail, error) {
	var j AdminMediaDetail
	var evidence detailEvidence
	err := r.q.QueryRow(ctx, adminMediaDetailSQL, id).Scan(append([]any{&j.ID, &j.Type}, evidence.mediaDetailEvidence.scanTargets()...)...)
	if err == nil {
		j.Details = configuredGenerationDetails(j.Type, evidence)
	}
	return j, err
}

func (r readRepository) adminUpstreamDetail(ctx context.Context, id string) (AdminMediaDetail, error) {
	var j AdminMediaDetail
	var evidence adminBillingEvidence
	query, targets := adminUpstreamDetailSQL, []any{&j.ID, &j.Type, &j.UpstreamRequestID, &j.CanManuallySettle, &j.CanClose,
		&j.Status, &j.DeliveryStatus, &j.StatusReason, &j.ReviewReason, &j.BillingStage, &j.SettlementStatus}
	err := r.q.QueryRow(ctx, query, id).Scan(append(targets, evidence.scanTargets()...)...)
	if err == nil {
		j.BillingDetails, j.SettlementReason = evidence.project(j.Type, j.UpstreamRequestID, j.SettlementStatus, j.BillingStage)
	}
	return j, err
}

func (r readRepository) adminList(ctx context.Context, f AdminFilter, anchor *pageAnchor, fetchLimit int) ([]AdminJob, error) {
	afterTime, afterID := anchorArgs(anchor)
	query := adminListSQL
	if f.SettlementStatus != "" {
		query = adminBillingListSQL
	}
	rows, err := r.q.Query(ctx, query, f.Username, f.Type, f.From, f.To, f.ModelID, f.OfferingID, f.Status, fetchLimit, afterTime, afterID, f.SettlementStatus, f.NeedsReview, f.TaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AdminJob{}
	for rows.Next() {
		var j AdminJob
		var upstreamModel string
		targets := []any{&j.ID, &j.Username, &j.Type, &j.Model, &j.Status, &j.ChargedPoints, &j.CreatedAt,
			&j.ActualChargedPoints, &j.ReservedPoints, &j.DuePoints, &j.RefundedPoints, &j.Refundable,
			&j.UpstreamConsumeRaw, &j.UpstreamRefundRaw, &j.UpstreamNetUSD, &j.ModelID, &j.Icon, &upstreamModel, &j.StatusReason,
			&j.DeliveryStatus, &j.SettlementStatus, &j.ReviewReason, &j.BillingStage}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		// Platform IDs are opaque. Use the upstream name only to choose a known icon.
		j.Icon = modelicon.ForModel(j.Icon, upstreamModel)
		items = append(items, j)
	}
	return items, rows.Err()
}

func (r readRepository) statusCounts(ctx context.Context, sql string, args ...any) (map[string]int64, error) {
	rows, err := r.q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int64)
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		counts[status] = count
	}
	return counts, rows.Err()
}
