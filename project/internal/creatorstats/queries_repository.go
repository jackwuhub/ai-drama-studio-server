package creatorstats

const dbTimeSQL = `SELECT transaction_timestamp()`

const ownKeySQL = `SELECT EXISTS (SELECT 1 FROM public.api_keys WHERE id=$2 AND user_id=$1)`

const keyOptionsSQL = `SELECT k.id::text,k.alias,k.status FROM public.api_keys k
WHERE k.user_id=$1 AND (k.status<>'revoked' OR k.id=$2 OR k.revoked_at >= $3 OR k.id=ANY($4::uuid[]) OR EXISTS (
  SELECT 1 FROM public.creator_stats_hourly s WHERE s.user_id=k.user_id AND s.api_key_id=k.id AND s.bucket_start >= $3
))
ORDER BY (k.id IS NOT DISTINCT FROM $2) DESC,(k.status<>'revoked') DESC,
  (k.id=ANY($4::uuid[])) DESC,COALESCE(k.revoked_at,k.created_at) DESC,k.id LIMIT 100`

const hourlyBucketSQL = `date_trunc('hour', EVENT_TIME AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'`
const dailyBucketSQL = `date_trunc('day', EVENT_TIME AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'`

// The wallet postings are the source of truth. Subtract both ledger deltas
// since reservation settlement can credit available while decreasing reserved.
// For old jobs the ledger source is a reservation; for newer jobs it's the
// job ID. Refunds reference the matching audit event, never its metadata or
// timestamp. Join ledger to jobs by owner as well as source to avoid assigning
// amounts to someone else's model/key. Keep unattributed money for all-method
// totals but never guess a model or include it in API-only results.
const eventRowsSQL = `
  SELECT j.created_at AS event_time,j.user_id,j.offering_id,j.api_key_id,
    1::bigint AS calls,0::numeric AS charged,0::numeric AS refunded
  FROM public.generation_jobs j
  WHERE j.created_at >= $1 AND j.created_at < $2 OWNER_JOBS
  UNION ALL
  SELECT l.occurred_at,l.user_id,COALESCE(legacy.offering_id,j.offering_id),COALESCE(legacy.api_key_id,j.api_key_id),
    0::bigint,-(l.delta_available+l.delta_reserved),0::numeric
  FROM public.wallet_ledger l
  LEFT JOIN public.generation_jobs legacy ON legacy.reservation_id=l.source_id AND legacy.user_id=l.user_id
  LEFT JOIN public.generation_jobs j ON legacy.id IS NULL AND j.reservation_id IS NULL AND j.id=l.source_id AND j.user_id=l.user_id
  WHERE l.occurred_at >= $1 AND l.occurred_at < $2 AND l.entry_type='generation_charge'
    AND l.delta_available+l.delta_reserved < 0 OWNER_WALLET
  UNION ALL
  SELECT l.occurred_at,l.user_id,j.offering_id,j.api_key_id,
    0::bigint,0::numeric,l.delta_available+l.delta_reserved
  FROM public.wallet_ledger l
  LEFT JOIN public.audit_events a ON a.id=l.source_id AND a.action='generation.refunded'
    AND a.resource_type='generation_job' AND a.outcome='succeeded'
  LEFT JOIN public.generation_jobs j ON j.id=a.resource_id AND j.user_id=l.user_id
  WHERE l.occurred_at >= $1 AND l.occurred_at < $2 AND l.entry_type='generation_refund'
    AND l.delta_available+l.delta_reserved > 0 AND l.delta_available+l.delta_reserved < 'NaN'::numeric OWNER_WALLET
  UNION ALL
  SELECT l.occurred_at,l.user_id,j.offering_id,j.api_key_id,0::bigint,
    greatest(-(l.delta_available+l.delta_reserved),0),greatest(l.delta_available+l.delta_reserved,0)
  FROM public.wallet_ledger l JOIN public.xiaoxiao_billing_adjustments a ON a.id=l.source_id
  JOIN public.generation_jobs j ON j.id=a.job_id AND j.user_id=l.user_id
   WHERE l.occurred_at >= $1 AND l.occurred_at < $2 AND l.entry_type='generation_statement_adjustment'
     AND l.delta_available+l.delta_reserved <> 'NaN'::numeric OWNER_WALLET
   UNION ALL
   SELECT l.occurred_at,l.user_id,j.offering_id,j.api_key_id,0::bigint,
     greatest(-(l.delta_available+l.delta_reserved),0),greatest(l.delta_available+l.delta_reserved,0)
   FROM public.wallet_ledger l JOIN public.generation_jobs j
     ON j.id=(to_jsonb(l)->>'settled_ledger_job_id')::uuid AND j.user_id=l.user_id
   WHERE l.occurred_at >= $1 AND l.occurred_at < $2 AND l.entry_type='generation_aicost_adjustment'
    AND l.delta_available+l.delta_reserved <> 'NaN'::numeric OWNER_WALLET`

const dayMarkersSQL = `SELECT bucket_start FROM public.creator_stats_hourly
WHERE user_id IS NULL AND bucket_start >= $1 AND bucket_start < $2`

// Aggregate hourly snapshots plus today's live events into the requested
// slots, rolling up by model/key inside PostgreSQL rather than returning raw
// events. All cross-owner identifiers are excluded before labels are read.
const reportRowsSQL = `WITH rows AS (
  SELECT h.bucket_start AS event_time,h.offering_id,h.api_key_id,h.calls,
    h.charged_points AS charged,h.refunded_points AS refunded
  FROM public.creator_stats_hourly h
  INNER JOIN public.creator_stats_hourly marker
    ON marker.user_id IS NULL AND marker.bucket_start=(date_trunc('day',h.bucket_start AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')
  WHERE h.user_id=$3 AND h.bucket_start >= $5 AND h.bucket_start < $1 AND ($4::uuid IS NULL OR h.api_key_id=$4)
  UNION ALL
  SELECT event_time,offering_id,api_key_id,calls,charged,refunded FROM (LIVE_EVENTS) live
  WHERE ($4::uuid IS NULL OR api_key_id=$4)
), rolled AS (
  SELECT BUCKET AS bucket,offering_id,api_key_id,sum(calls)::bigint AS calls,
    round(sum(charged),6)::text AS charged,round(sum(refunded),6)::text AS refunded
  FROM rows GROUP BY 1,2,3
)
 SELECT r.bucket,COALESCE(r.offering_id::text,''),COALESCE(k.id::text,''),COALESCE(k.alias,''),
   r.calls,r.charged,r.refunded
 FROM rolled r
 LEFT JOIN public.api_keys k ON k.id=r.api_key_id AND k.user_id=$3`

const tryRefreshLockSQL = `SELECT pg_try_advisory_xact_lock(653849256201)`

const trimSnapshotsSQL = `DELETE FROM public.creator_stats_hourly WHERE bucket_start < $1`

// Missing days take priority (newest first); only rescan the two most recent
// completed days for late commits once backfill catches up. Timeouts abort
// the transaction and leave old data and readiness markers intact.
const refreshDaysSQL = `SELECT d.day FROM generate_series(1,$2::integer) AS n(i)
CROSS JOIN LATERAL (SELECT ((($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date-i)::timestamp AT TIME ZONE 'Asia/Shanghai') AS day) d
LEFT JOIN public.creator_stats_hourly m ON m.bucket_start=d.day AND m.user_id IS NULL
WHERE m.generated_at IS NULL OR (n.i <= $3 AND m.generated_at < $4::timestamptz - interval '1 hour')
ORDER BY (m.generated_at IS NULL) DESC,d.day DESC LIMIT $5`

const clearDaySQL = `DELETE FROM public.creator_stats_hourly WHERE bucket_start >= $1 AND bucket_start < $2`

const writeDaySQL = `WITH events AS (EVENTS)
INSERT INTO public.creator_stats_hourly(bucket_start,user_id,offering_id,api_key_id,calls,charged_points,refunded_points,generated_at)
SELECT BUCKET,user_id,offering_id,api_key_id,sum(calls)::bigint,sum(charged),sum(refunded),NULL::timestamptz
FROM events GROUP BY 1,2,3,4
UNION ALL SELECT $1::timestamptz,NULL::uuid,NULL::uuid,NULL::uuid,0::bigint,0::numeric,0::numeric,$3::timestamptz`
