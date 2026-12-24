package opsruntime

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Reader struct{ db db }

func New(pool db) *Reader { return &Reader{db: pool} }

type QueueTiming struct {
	OldestWaitingAt  *time.Time `json:"oldest_waiting_at,omitempty"`
	SubmitP95Seconds *float64   `json:"submit_p95_seconds,omitempty"`
	SubmitSamples    int64      `json:"submit_samples"`
	ReservedPoints   string     `json:"reserved_points"`
	AvailablePoints  string     `json:"available_points"`
	ReservedJobs     int64      `json:"reserved_jobs"`
	ObservedPending  int64      `json:"observed_pending"`
}

// We record submission to AiCost, not when a provider slot starts. Likewise
// the oldest pending age includes provider queue time but cannot separate it.
const queueTimingSQL = `SELECT
 (SELECT min(created_at) FROM public.generation_jobs WHERE status IN ('reserved','submitting','queued')),
  percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM (submitted_at-created_at))::double precision), count(*),
   (SELECT COALESCE(sum(reserved_points),0)::numeric(20,6)::text FROM public.wallets) AS reserved_points,
   (SELECT COALESCE(sum(available_points),0)::numeric(20,6)::text FROM public.wallets) AS available_points,
   (SELECT count(*) FROM public.generation_jobs WHERE reserved_points>0) AS reserved_jobs,
   (SELECT count(*) FROM public.generation_jobs j WHERE j.status IN ('running','submit_unknown','settlement_pending')
    AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.observed_result IS NOT NULL)) AS observed_pending
 FROM public.generation_jobs WHERE created_at >= statement_timestamp()-interval '24 hours'
 AND submitted_at >= created_at AND submitted_at <= statement_timestamp()`

func (r *Reader) Timing(ctx context.Context) (QueueTiming, error) {
	var out QueueTiming
	err := r.db.QueryRow(ctx, queueTimingSQL).Scan(&out.OldestWaitingAt, &out.SubmitP95Seconds, &out.SubmitSamples,
		&out.ReservedPoints, &out.AvailablePoints, &out.ReservedJobs, &out.ObservedPending)
	return out, err
}

type ModelFailure struct {
	OfferingID string `json:"offering_id"`
	ModelName  string `json:"model_name"`
	Failed     int64  `json:"failed"`
	Finished   int64  `json:"finished"`
}

type ModelStability struct {
	From     time.Time      `json:"from"`
	To       time.Time      `json:"to"`
	Finished int64          `json:"finished"`
	Models   []ModelFailure `json:"models"`
}

// Rank the same created_at cohort used by the drill-down. Count only the
// succeeded and failed generation states; outstanding jobs aren't failures.
const modelStabilitySQL = `WITH grouped AS (
  SELECT j.offering_id,
 count(*) FILTER (WHERE j.status='failed') AS failed, count(*) AS finished
  FROM public.generation_jobs j
 WHERE j.created_at >= $1 AND j.created_at < $2 AND j.status IN ('succeeded','failed')
  GROUP BY j.offering_id
), ranked AS (
  SELECT * FROM grouped WHERE failed > 0 ORDER BY failed DESC,finished DESC,offering_id LIMIT 5
)
SELECT COALESCE((SELECT sum(finished) FROM grouped),0)::bigint,
  COALESCE((SELECT jsonb_agg(jsonb_build_object('offering_id',r.offering_id,
   'model_name',o.display_name,'failed',r.failed,'finished',r.finished)
  ORDER BY r.failed DESC,r.finished DESC,r.offering_id) FROM ranked r JOIN public.model_offerings o ON o.id=r.offering_id),'[]'::jsonb)`

func (r *Reader) Stability(ctx context.Context, now time.Time) (ModelStability, error) {
	out := ModelStability{From: now.UTC().Add(-24 * time.Hour), To: now.UTC()}
	err := r.db.QueryRow(ctx, modelStabilitySQL, out.From, out.To).Scan(&out.Finished, &out.Models)
	return out, err
}

type RecentTask struct {
	ID             string     `json:"id"`
	OfferingID     string     `json:"offering_id"`
	ModelName      string     `json:"model_name"`
	Capability     string     `json:"capability"`
	Status         string     `json:"status"`
	Settlement     string     `json:"settlement_status"`
	CreatedAt      time.Time  `json:"created_at"`
	SubmittedAt    *time.Time `json:"submitted_at,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	ElapsedSeconds *float64   `json:"elapsed_seconds,omitempty"`
	ChargedPoints  *string    `json:"charged_points,omitempty"`
	ReservedPoints string     `json:"reserved_points"`
	PrepaidPoints  string     `json:"prepaid_points"`
}

const recentTasksSQL = `SELECT j.id::text,j.offering_id::text,o.display_name,j.capability,j.status,
	CASE WHEN posted.present IS TRUE THEN 'charged' WHEN j.status='settlement_pending' OR j.due_points IS NOT NULL THEN 'pending'
	      WHEN j.status IN ('running','submit_unknown') AND EXISTS
	       (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.observed_result IS NOT NULL) THEN 'awaiting_bill'
	      WHEN j.status='submit_unknown' AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id
	       AND NULLIF(c.upstream_request_id,'') IS NOT NULL AND c.observed_result IS NULL) THEN 'response_incomplete'
      WHEN j.status IN ('failed','cancelled','expired') AND j.charged_points=0 THEN 'not_charged' ELSE 'unknown' END,
 j.created_at,j.submitted_at,j.completed_at,
 CASE WHEN j.completed_at >= j.created_at THEN extract(epoch FROM j.completed_at-j.created_at)::double precision END,
 posted.points,j.reserved_points::text,
   COALESCE((SELECT sum(l.delta_reserved) FROM public.wallet_ledger l WHERE l.user_id=j.user_id
	  AND l.entry_type IN ('generation_reserve','generation_provisional_hold') AND l.source_id=COALESCE(j.reservation_id,j.id)),0)::numeric(20,6)::text
 FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id
 LEFT JOIN LATERAL (SELECT true AS present, (-(l.delta_available+l.delta_reserved))::text AS points FROM public.wallet_ledger l
  WHERE l.user_id=j.user_id AND l.entry_type='generation_charge' AND l.source_id=COALESCE(j.reservation_id,j.id)) posted ON true
 WHERE ($1='all' OR j.status=$1) ORDER BY j.created_at DESC,j.id DESC LIMIT 10`

func (r *Reader) Recent(ctx context.Context, status string) ([]RecentTask, error) {
	rows, err := r.db.Query(ctx, recentTasksSQL, status)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]RecentTask{}, rows, func(row pgx.CollectableRow) (RecentTask, error) {
		var out RecentTask
		err := row.Scan(&out.ID, &out.OfferingID, &out.ModelName, &out.Capability, &out.Status, &out.Settlement, &out.CreatedAt, &out.SubmittedAt, &out.CompletedAt, &out.ElapsedSeconds, &out.ChargedPoints,
			&out.ReservedPoints, &out.PrepaidPoints)
		return out, err
	})
}
