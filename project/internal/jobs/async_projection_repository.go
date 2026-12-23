package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ai-drama-studio-server/internal/jobstate"
)

const (
	PlatformQueued       = "platform_queued"
	PlatformQueueFailed  = "platform_queue_failed" // Filter only; the task status remains failed.
	MediaOrAsyncText     = "media_or_async_text"
	asyncSchemaAvailable = `SELECT to_regclass('public.async_text_queue') IS NOT NULL AND to_regclass('public.async_text_results') IS NOT NULL`
)

// AsyncTextMetadata excludes the body, its envelope, acceptance snapshot, and
// upstream details. In particular, DownloadAvailable remains a media field.
type AsyncTextMetadata struct {
	AsyncText      bool       `json:"async_text,omitempty"`
	QueuedAt       *time.Time `json:"queued_at,omitempty"`
	QueueExpiresAt *time.Time `json:"queue_expires_at,omitempty"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
}

func (m *AsyncTextMetadata) scanTargets() []any {
	return []any{&m.AsyncText, &m.QueuedAt, &m.QueueExpiresAt, &m.DeliveredAt}
}

func (r *readRepository) detectAsync(ctx context.Context) error {
	return r.q.QueryRow(ctx, asyncSchemaAvailable).Scan(&r.async)
}

// AsyncTextDeliverySQL derives delivery from independent body evidence, not
// from a settled bill. Arguments are trusted, internal SQL expressions.
func AsyncTextDeliverySQL(jobStatus, resultDeliveredAt string) string {
	return fmt.Sprintf(`(CASE WHEN %[2]s IS NOT NULL THEN 'delivered'
		WHEN %[1]s='expired' THEN 'closed' WHEN %[1]s='failed' THEN 'failed'
		WHEN %[1]s IN ('submit_unknown','settlement_pending','succeeded') THEN 'unconfirmed' ELSE 'pending' END)`, jobStatus, resultDeliveredAt)
}

// AsyncTextResultStateSQL keeps completed delivery visible after retention
// cleanup. Arguments are trusted, internal SQL expressions.
func AsyncTextResultStateSQL(jobStatus, resultDeliveredAt, resultExpiresAt, resultHasBody string) string {
	return fmt.Sprintf(`(CASE WHEN %[2]s IS NOT NULL THEN CASE WHEN (%[4]s) AND %[3]s>statement_timestamp() THEN 'available' ELSE 'expired' END
		WHEN %[1]s IN ('expired','failed','settlement_pending','succeeded') THEN 'unavailable' ELSE 'pending' END)`,
		jobStatus, resultDeliveredAt, resultExpiresAt, resultHasBody)
}

var asyncGeneratedJoin = jobstate.Join + `
 LEFT JOIN public.async_text_queue aq ON aq.handoff_job_id=j.id AND j.capability='text'
   AND aq.user_id=j.user_id AND aq.api_key_id=j.api_key_id AND aq.offering_id=j.offering_id
 LEFT JOIN public.async_text_results ar ON ar.job_id=aq.handoff_job_id
 CROSS JOIN LATERAL (SELECT CASE WHEN aq.id IS NULL THEN job_state.delivery_status ELSE ` + AsyncTextDeliverySQL("j.status", "ar.delivered_at") + ` END AS delivery_status) task_delivery
 CROSS JOIN LATERAL (SELECT CASE WHEN aq.id IS NULL THEN job_review.review_reason
  WHEN task_delivery.delivery_status='unconfirmed' AND state_evidence.posted THEN 'charged_undelivered'
  WHEN task_delivery.delivery_status='unconfirmed' AND state_evidence.submitted_at<=statement_timestamp()-interval '15 minutes' THEN 'submission_unconfirmed'
  WHEN job_review.review_reason IN ('billing_mismatch','billing_overdue','result_unverified') THEN job_review.review_reason ELSE '' END AS review_reason) task_review`

const (
	asyncGeneratedMetadata = `,aq.id IS NOT NULL,aq.queued_at,aq.queue_expires_at,ar.delivered_at`
	asyncGeneratedTime     = `COALESCE(aq.queued_at,j.created_at)`
	asyncKeyValidity       = `EXISTS (SELECT 1 FROM public.api_keys ak WHERE ak.id=$3::uuid AND ak.user_id=$2::uuid
 AND ak.status='active' AND (ak.expires_at IS NULL OR ak.expires_at>statement_timestamp()))`
)

var asyncResultProjection = AsyncTextResultStateSQL("j.status", "ar.delivered_at", "ar.expires_at", "ar.body_envelope IS NOT NULL")
var asyncAdminResultColumns = `,CASE WHEN aq.id IS NULL THEN '' ELSE ` + asyncResultProjection + ` END,ar.expires_at`

// Only the branch proven to have the new additive schema uses these joins.
// Rewrite shared expressions rather than keeping two independent versions of
// existing scope, media projections, and billing conditions.
func asyncGeneratedSQL(query string) string {
	return strings.NewReplacer(
		jobstate.Join, asyncGeneratedJoin,
		`job_state.delivery_status`, `task_delivery.delivery_status`,
		`job_review.review_reason`, `task_review.review_reason`,
		`j.created_at`, asyncGeneratedTime,
		`WHEN $2='media' THEN j.capability IN ('image_generation','image_edit','video_generation')`,
		`WHEN $2='media' THEN j.capability IN ('image_generation','image_edit','video_generation')
 WHEN $2='media_or_async_text' THEN (j.capability IN ('image_generation','image_edit','video_generation') OR aq.id IS NOT NULL)`,
		resultColumns, `,CASE WHEN aq.id IS NOT NULL THEN `+asyncResultProjection+` `+
			strings.Replace(strings.TrimPrefix(resultColumns, ",CASE "), `CASE WHEN `+publishedResultSQL+` THEN j.result_expires_at END`,
				`CASE WHEN aq.id IS NOT NULL THEN ar.expires_at WHEN `+publishedResultSQL+` THEN j.result_expires_at END`, 1),
	).Replace(query)
}

// Pending/claimed and terminal-before-handoff rows are a separate source. No
// join to upstream_calls or ledger exists for these rows. Handoff makes the
// queue and generation rows one visible task, sorted by the original intake.
const asyncQueueFrom = ` FROM public.async_text_queue q JOIN public.model_offerings o ON o.id=q.offering_id`
const asyncQueueStatus = `(CASE WHEN q.status='failed' THEN 'failed' ELSE 'platform_queued' END)`
const asyncQueueFailure = `(CASE WHEN q.status<>'failed' THEN ''
 WHEN q.failure_code IN ('ASYNC_QUEUE_TIMEOUT','INVALID_QUEUED_CONFIGURATION','QUEUE_ROUTE_CHANGED','QUEUE_PAYLOAD_UNREADABLE','QUEUE_ADMISSION_CHANGED') THEN q.failure_code
 ELSE 'QUEUE_ADMISSION_CHANGED' END)`
const asyncQueueDelivery = `(CASE WHEN q.status='failed' THEN 'failed' ELSE 'pending' END)`
const asyncQueueResult = `(CASE WHEN q.status='failed' THEN 'unavailable' ELSE 'pending' END)`
const asyncQueueFilter = `q.status IN ('pending','claimed','failed')`
const asyncQueueTypeFilter = ` AND $2 IN ('','text','media_or_async_text')`
const asyncQueueUserScope = ` WHERE ` + asyncQueueFilter + ` AND q.user_id=$1::uuid` + asyncQueueTypeFilter
const asyncQueueKeyFilter = ` AND CASE WHEN $8::text='none' THEN false ELSE q.api_key_id=($8::text)::uuid END`
const asyncQueueUserListScope = asyncQueueUserScope + ` AND NOT $3::boolean`
const asyncQueueUserListFilters = ` AND ($4::timestamptz IS NULL OR (q.queued_at,q.id)<($4::timestamptz,$5::uuid))
 AND ($7='' OR ` + asyncQueueStatus + `=$7 OR ($7 IN ('platform_queue_failed','unfinished') AND q.status='failed')
 OR ($7='in_progress' AND q.status IN ('pending','claimed')))`
const asyncQueueMetadata = `,true,q.queued_at,q.queue_expires_at,NULL::timestamptz`
const asyncQueueGenerationColumns = `q.id::text,'text',o.display_name,` + asyncQueueStatus + `,'0',q.queued_at,COALESCE(q.failed_at,q.queued_at),false,
 NULL::text,'0',NULL::text,'0',q.offering_id::text,'',` + asyncQueueResult + `,NULL::timestamptz,NULL::jsonb,` + asyncQueueDelivery + `,'not_applicable'` + asyncQueueMetadata + `,` + asyncQueueFailure

const asyncAdminQueueScope = ` JOIN public.users u ON u.id=q.user_id WHERE ` + asyncQueueFilter + ` AND ($1='' OR u.account_normalized=lower($1))` + asyncQueueTypeFilter + `
 AND ($3::timestamptz IS NULL OR q.queued_at >= $3) AND ($4::timestamptz IS NULL OR q.queued_at < $4)
 AND ($5='' OR q.offering_id=(SELECT n.offering_id FROM public.model_public_call_names n WHERE n.call_name=$5))
 AND (NULLIF($6::text,'') IS NULL OR q.offering_id=NULLIF($6::text,'')::uuid)`
const asyncQueueAdminColumns = `q.id::text,u.account,'text',o.display_name,` + asyncQueueStatus + `,'0',q.queued_at,NULL::text,'0',NULL::text,'0',false,
 NULL::text,NULL::text,NULL::text,q.offering_id::text,'',o.upstream_model_id,` + asyncQueueFailure + `,` + asyncQueueDelivery + `,'not_applicable',''` + asyncQueueMetadata + `,` + asyncQueueResult + `,NULL::timestamptz`

const asyncGenerationTail = `,''::text` // Pre-handoff failure reason is not an upstream error code.

func asyncUserListSQL(keyScoped bool) string {
	g := userListSQL
	queueKey := ""
	if keyScoped {
		g, queueKey = userKeyListSQL, asyncQueueKeyFilter
	}
	g = strings.TrimSuffix(g, userOrderSQL)
	g = strings.Replace(g, generationColumns, generationColumns+asyncGeneratedMetadata+asyncGenerationTail, 1)
	return asyncGeneratedSQL(g) + ` UNION ALL SELECT ` + asyncQueueGenerationColumns + asyncQueueFrom + asyncQueueUserListScope + asyncQueueUserListFilters + queueKey + ` ORDER BY 6 DESC,1 DESC LIMIT $6`
}

func asyncUserDetailSQL(keyScoped bool) string {
	g, queueKey := userDetailSQL, ""
	if keyScoped {
		g, queueKey = keyDetailSQL, ` AND q.api_key_id=$3::uuid AND `+asyncKeyValidity
		g += ` AND (aq.id IS NULL OR ` + asyncKeyValidity + `)`
	}
	g = strings.Replace(g, generationColumns, generationColumns+asyncGeneratedMetadata+asyncGenerationTail, 1)
	cols := asyncQueueGenerationColumns
	if !keyScoped {
		cols += strings.Repeat(`,''::text`, 20) // Same detail-evidence columns, no request or response for an unsubmitted task.
	}
	return asyncGeneratedSQL(g) + ` UNION ALL SELECT ` + cols + asyncQueueFrom + ` WHERE ` + asyncQueueFilter + ` AND q.id=$1::uuid AND q.user_id=$2::uuid` + queueKey
}

func asyncAdminListSQL() string {
	g := strings.Replace(adminListBodySQL, `job_state.delivery_status,job_state.settlement_status,job_review.review_reason`,
		`job_state.delivery_status,job_state.settlement_status,job_review.review_reason`+asyncGeneratedMetadata+asyncAdminResultColumns, 1)
	return asyncGeneratedSQL(g) + ` UNION ALL SELECT ` + asyncQueueAdminColumns + asyncQueueFrom + asyncAdminQueueScope + `
 AND ($7='' OR ` + asyncQueueStatus + `=$7 OR ($7='platform_queue_failed' AND q.status='failed')) AND ($11 IN ('','not_applicable','settled')) AND NOT $12::boolean
 AND ($9::timestamptz IS NULL OR (q.queued_at,q.id)<($9::timestamptz,$10::uuid)) ORDER BY 7 DESC,1 DESC LIMIT $8`
}

func asyncAdminDetailSQL() string {
	g := strings.Replace(adminUpstreamDetailSQL, `job_review.review_reason`, `job_review.review_reason`+asyncGeneratedMetadata+asyncAdminResultColumns, 1)
	return asyncGeneratedSQL(g) + ` UNION ALL SELECT q.id::text,'text','',false,false,` + asyncQueueStatus + `,` + asyncQueueDelivery + `,` + asyncQueueFailure + `,''` + asyncQueueMetadata + `,` + asyncQueueResult + `,NULL::timestamptz
 FROM public.async_text_queue q WHERE ` + asyncQueueFilter + ` AND q.id=$1::uuid`
}

func asyncCountsSQL(legacy, queueScope string) string {
	return `SELECT status,sum(n)::bigint FROM (` +
		strings.Replace(asyncGeneratedSQL(legacy), ",count(*)", " AS status,count(*) AS n", 1) +
		` UNION ALL SELECT ` + asyncQueueStatus + `,count(*)` + asyncQueueFrom + queueScope + ` GROUP BY ` + asyncQueueStatus +
		` UNION ALL SELECT 'platform_queued',0` + ` UNION ALL SELECT 'platform_queue_failed',count(*)` + asyncQueueFrom + queueScope +
		` AND q.status='failed') counts GROUP BY status`
}

var (
	asyncUserListQuery      = asyncUserListSQL(false)
	asyncUserKeyListQuery   = asyncUserListSQL(true)
	asyncUserDetailQuery    = asyncUserDetailSQL(false)
	asyncKeyDetailQuery     = asyncUserDetailSQL(true)
	asyncAdminListQuery     = asyncAdminListSQL()
	asyncAdminDetailQuery   = asyncAdminDetailSQL()
	asyncUserCountsQuery    = asyncCountsSQL(userStatusCountsSQL, asyncQueueUserListScope)
	asyncUserKeyCountsQuery = asyncCountsSQL(userKeyStatusCountsSQL, asyncQueueUserListScope+` AND CASE WHEN $4::text='none' THEN false ELSE q.api_key_id=($4::text)::uuid END`)
	asyncAdminCountsQuery   = asyncCountsSQL(adminStatusCountsSQL, asyncAdminQueueScope+` AND $7 IN ('','not_applicable','settled') AND NOT $8::boolean`)
	asyncUserSummaryQuery   = `SELECT gen.all_count+queued.all_count,gen.in_progress+queued.in_progress,gen.downloadable,
 gen.unfinished+queued.unfinished,queued.in_progress FROM (` + asyncGeneratedSQL(userGenerationSummarySQL) +
		`) AS gen(all_count,in_progress,downloadable,unfinished) CROSS JOIN (SELECT count(*),count(*) FILTER (WHERE q.status IN ('pending','claimed')),count(*) FILTER (WHERE q.status='failed')` +
		asyncQueueFrom + asyncQueueUserScope + ` AND CASE WHEN $3::text='' THEN true WHEN $3::text='none' THEN false ELSE q.api_key_id=($3::text)::uuid END
 ) AS queued(all_count,in_progress,unfinished)`
)
