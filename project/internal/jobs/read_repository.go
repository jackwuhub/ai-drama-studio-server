package jobs

import (
	"context"

	"ai-drama-studio-server/internal/modelicon"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

const billingColumns = `,CASE WHEN j.status='succeeded' OR j.charged_points>0 THEN j.charged_points::text END,
 j.reserved_points::text,j.due_points::text,j.refunded_points::text`

// The owner condition is applied in SQL, before ordering and pagination; a
// guessed foreign task ID is indistinguishable from a nonexistent ID.
const publishedResultSQL = `(j.capability <> 'text' AND j.status IN ('succeeded','settlement_pending') AND NULLIF(j.result_reference,'') IS NOT NULL
 AND j.result_expires_at IS NOT NULL
   AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
     AND (c.dispatch_review_id IS NOT NULL OR to_jsonb(c)->>'dispatch_activation_id' IS NOT NULL)))`
const downloadAvailableSQL = `(` + publishedResultSQL + ` AND j.result_expires_at > statement_timestamp())`
const resultColumns = `,CASE WHEN j.capability='text' THEN '' WHEN ` + downloadAvailableSQL + ` THEN 'available'
  WHEN ` + publishedResultSQL + ` THEN 'expired' WHEN j.status IN ('succeeded','failed','expired') THEN 'unavailable' ELSE 'pending' END,
  CASE WHEN ` + publishedResultSQL + ` THEN j.result_expires_at END`

const modelIdentityColumns = `,o.public_model_id,COALESCE(left(p.upstream_reference->'upstream_spec'->>'icon',512),'')`

// Whole-row JSON lookup also works before migration 31 has added the column.
const generationColumns = `j.id::text,j.capability,o.display_name,j.status,j.charged_points::text,j.created_at,j.updated_at,` + downloadAvailableSQL + billingColumns + modelIdentityColumns + resultColumns + `,to_jsonb(j)->'progress'`
const userJobsFromSQL = ` FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id LEFT JOIN public.price_versions p ON p.id=j.price_version_id`
const typeFilterSQL = ` AND ($2='' OR CASE WHEN $2='image' THEN j.capability IN ('image_generation','image_edit') WHEN $2='video' THEN j.capability='video_generation' WHEN $2='media' THEN j.capability IN ('image_generation','image_edit','video_generation') ELSE j.capability='text' END)`
const userTypeScopeSQL = ` WHERE j.user_id=$1::uuid AND j.capability IN ('text','image_generation','image_edit','video_generation')` + typeFilterSQL
const userListScopeSQL = userTypeScopeSQL + ` AND (NOT $3::boolean OR ` + downloadAvailableSQL + `)`
const runningMediaSQL = `(j.status IN ('reserved','submitting','queued','running','settlement_pending') AND NOT ` + publishedResultSQL + `)`
const unfinishedMediaSQL = `(j.status IN ('failed','submit_unknown','expired'))`
const userPageFiltersSQL = `
 AND ($4::timestamptz IS NULL OR (j.created_at,j.id)<($4::timestamptz,$5::uuid))
 AND ($7='' OR j.status=$7 OR ($7='in_progress' AND ` + runningMediaSQL + `)
      OR ($7='unfinished' AND ` + unfinishedMediaSQL + `))`
const userOrderSQL = ` ORDER BY j.created_at DESC,j.id DESC LIMIT $6`
const userListSQL = `SELECT ` + generationColumns + userJobsFromSQL + userListScopeSQL + userPageFiltersSQL + userOrderSQL

// Foreign and nonexistent key IDs both match no tasks. The task owner stays
// bound independently of the optional key filter.
const userKeyListSQL = `SELECT ` + generationColumns + userJobsFromSQL + userListScopeSQL + userPageFiltersSQL + ` AND (` +
	`CASE WHEN $8::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($8::text)::uuid END)` + userOrderSQL

const baseDetailSQL = `SELECT ` + generationColumns + userJobsFromSQL + detailOwnerScopeSQL
const detailOwnerScopeSQL = `
 WHERE j.id=$1::uuid AND j.user_id=$2::uuid AND j.capability IN ('text','image_generation','image_edit','video_generation')`

const keyDetailSQL = baseDetailSQL + ` AND j.api_key_id=$3::uuid`

// Project individual keys, never a whole parameter/observation/usage object.
// JSON strings are accepted only for named request dimensions and subsequently
// checked against the presentation allowlist. All other values must be numbers.
const userDetailSQL = `SELECT ` + generationColumns + `,
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'input_tokens')='number' THEN d.observed_result->>'input_tokens' END,''),
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'output_tokens')='number' THEN d.observed_result->>'output_tokens' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.uncached)='number' THEN t.uncached #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.output)='number' THEN t.output #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.cache_read)='number' THEN t.cache_read #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(t.cache_write)='number' THEN t.cache_write #>> '{}' END,''),
 COALESCE(CASE WHEN jsonb_typeof(j.validated_parameters->'size')='string' AND length(j.validated_parameters->>'size') <= 24 THEN j.validated_parameters->>'size' END,''),
 COALESCE(CASE WHEN jsonb_typeof(j.validated_parameters->'resolution')='string' AND length(j.validated_parameters->>'resolution') <= 24 THEN j.validated_parameters->>'resolution' END,''),
 COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'result_width')='number' THEN d.observed_result->>'result_width' END,''),
  COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'result_height')='number' THEN d.observed_result->>'result_height' END,''),
  COALESCE(CASE WHEN jsonb_typeof(j.validated_parameters->'count')='number' THEN j.validated_parameters->>'count' END,''),
  COALESCE(CASE WHEN jsonb_typeof(d.observed_result->'actual_seconds')='number' THEN d.observed_result->>'actual_seconds' END,'')` + userJobsFromSQL + `
 LEFT JOIN public.upstream_calls d ON d.job_id=j.id AND d.sequence_no=1
 LEFT JOIN public.usage_records u ON j.capability='text' AND u.job_id=j.id AND u.upstream_call_id=d.id AND u.sequence_no=1
   AND u.source IN ('upstream_response','upstream_log') AND d.status='succeeded' AND j.status IN ('succeeded','settlement_pending')
 LEFT JOIN LATERAL (SELECT
   COALESCE(u.usage_dimensions->'uncached_input',d.observed_result #> '{Usage,UncachedInput}') AS uncached,
   COALESCE(u.usage_dimensions->'output',d.observed_result #> '{Usage,Output}') AS output,
   COALESCE(u.usage_dimensions->'cache_read',d.observed_result #> '{Usage,CacheRead}') AS cache_read,
   COALESCE(u.usage_dimensions->'cache_write',d.observed_result #> '{Usage,CacheWrite}') AS cache_write
 ) t ON true` + detailOwnerScopeSQL

const adminJobsFromSQL = ` FROM public.generation_jobs j JOIN public.users u ON u.id=j.user_id
 JOIN public.model_offerings o ON o.id=j.offering_id LEFT JOIN public.price_versions p ON p.id=j.price_version_id`
const adminListScopeSQL = ` WHERE ($1='' OR u.account_normalized=lower($1))` + typeFilterSQL + `
  AND ($3::timestamptz IS NULL OR j.created_at >= $3)
  AND ($4::timestamptz IS NULL OR j.created_at < $4)
  AND ($5='' OR o.public_model_id=$5)`

const adminListSQL = `SELECT j.id::text,u.account,j.capability,o.display_name,j.status,j.charged_points::text,j.created_at` + billingColumns + `,
  (j.refunded_points<j.charged_points AND ` + postedChargeSQL + `),upstream.consume_raw,upstream.refund_raw,upstream.net_usd` + modelIdentityColumns + `
` + adminJobsFromSQL + `
LEFT JOIN LATERAL (
  SELECT (sum(c.consume_raw) FILTER (WHERE c.reconciliation_status='matched' OR c.consume_raw<>0 OR c.refund_raw<>0))::text AS consume_raw,
    (sum(c.refund_raw) FILTER (WHERE c.reconciliation_status='matched' OR c.consume_raw<>0 OR c.refund_raw<>0))::text AS refund_raw,
    CASE WHEN bool_and(c.reconciliation_status='matched' AND EXISTS (
      SELECT 1 FROM public.usage_records u WHERE u.upstream_call_id=c.id AND u.job_id=j.id
      AND u.source='upstream_log' AND u.reconciliation_status='matched'
    )) THEN sum(c.consume_raw-c.refund_raw)::text END AS net_usd
  FROM public.upstream_calls c WHERE c.job_id=j.id
 ) upstream ON true` + adminListScopeSQL + `
 AND ($6='' OR j.status=$6)
 AND ($8::timestamptz IS NULL OR (j.created_at,j.id)<($8::timestamptz,$9::uuid))
 ORDER BY j.created_at DESC,j.id DESC LIMIT $7`

const userStatusCountsSQL = `SELECT j.status,count(*)` + userJobsFromSQL + userListScopeSQL + ` GROUP BY j.status`
const userKeyStatusCountsSQL = `SELECT j.status,count(*)` + userJobsFromSQL + userListScopeSQL +
	` AND (CASE WHEN $4::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($4::text)::uuid END) GROUP BY j.status`
const userGenerationSummarySQL = `SELECT count(*),count(*) FILTER (WHERE ` + runningMediaSQL + `),count(*) FILTER (WHERE ` + downloadAvailableSQL +
	`),count(*) FILTER (WHERE ` + unfinishedMediaSQL + `)` + userJobsFromSQL + userTypeScopeSQL +
	` AND (CASE WHEN $3::text='' THEN true WHEN $3::text='none' THEN j.api_key_id IS NULL ELSE j.api_key_id=($3::text)::uuid END)`
const adminStatusCountsSQL = `SELECT j.status,count(*)` + adminJobsFromSQL + adminListScopeSQL + ` GROUP BY j.status`

// readRepository owns only the SQL projections and scans. Validation, public
// capability mapping, error translation and pagination remain Service policy.
type readRepository struct{ q Queryer }

func scanGeneration(row pgx.Row, destinations ...any) (Generation, error) {
	var j Generation
	var progress []byte
	base := []any{&j.ID, &j.Type, &j.Model, &j.Status, &j.ChargedPoints, &j.CreatedAt, &j.UpdatedAt, &j.DownloadAvailable,
		&j.ActualChargedPoints, &j.ReservedPoints, &j.DuePoints, &j.RefundedPoints, &j.ModelID, &j.Icon, &j.ResultState, &j.ResultExpiresAt, &progress}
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
		j, err := scanGeneration(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, j)
	}
	return items, rows.Err()
}

func (r readRepository) generationSummary(ctx context.Context, owner string, f UserFilter) (GenerationSummary, error) {
	var v GenerationSummary
	err := r.q.QueryRow(ctx, userGenerationSummarySQL, owner, f.Type, f.APIKeyID).Scan(&v.All, &v.InProgress, &v.DownloadAvailable, &v.Unfinished)
	return v, err
}

func (r readRepository) userDetail(ctx context.Context, owner, id string) (Generation, error) {
	var evidence detailEvidence
	j, err := scanGeneration(r.q.QueryRow(ctx, userDetailSQL, id, owner), evidence.scanTargets()...)
	if err == nil {
		j.Details = generationDetails(j.Type, evidence)
	}
	return j, err
}

func (r readRepository) keyDetail(ctx context.Context, owner, key, id string) (Generation, error) {
	return scanGeneration(r.q.QueryRow(ctx, keyDetailSQL, id, owner, key))
}

func (r readRepository) adminList(ctx context.Context, f AdminFilter, anchor *pageAnchor, fetchLimit int) ([]AdminJob, error) {
	afterTime, afterID := anchorArgs(anchor)
	rows, err := r.q.Query(ctx, adminListSQL, f.Username, f.Type, f.From, f.To, f.ModelID, f.Status, fetchLimit, afterTime, afterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AdminJob{}
	for rows.Next() {
		var j AdminJob
		if err := rows.Scan(&j.ID, &j.Username, &j.Type, &j.Model, &j.Status, &j.ChargedPoints, &j.CreatedAt,
			&j.ActualChargedPoints, &j.ReservedPoints, &j.DuePoints, &j.RefundedPoints, &j.Refundable,
			&j.UpstreamConsumeRaw, &j.UpstreamRefundRaw, &j.UpstreamNetUSD, &j.ModelID, &j.Icon); err != nil {
			return nil, err
		}
		j.Icon = modelicon.Public(j.Icon)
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
