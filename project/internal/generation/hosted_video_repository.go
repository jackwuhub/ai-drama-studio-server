package generation

import (
	"context"
	"encoding/json"
	"time"
)

// Persist billing evidence without a public reference, expiry, or delivery
// completion in the job row. Lock job before its call, like the other writers.
func (r repository) savePendingVideo(ctx context.Context, owner string, d dispatchRecord, o observedGeneration) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	tag, err := r.tx.Exec(ctx, `WITH locked AS (
  SELECT id FROM public.generation_jobs WHERE id=$1 AND user_id=$2 AND capability='video_generation'
  AND status IN ('running','submit_unknown','settlement_pending') FOR UPDATE
 ), recorded AS (
  UPDATE public.upstream_calls c SET observed_result=$5::jsonb
  FROM locked k,public.generation_jobs j WHERE c.id=$3 AND c.job_id=k.id AND j.id=k.id AND c.sequence_no=1
  AND c.status IN ('accepted','running','unknown','succeeded') AND c.observed_result IS NULL
  AND `+dispatchStatementPricedSQL+` AND `+mediaTaskIDSQL+`=$4 RETURNING c.job_id
 ) UPDATE public.generation_jobs j SET status=CASE WHEN status='submit_unknown' THEN 'running' ELSE status END,
  error_code=CASE WHEN status='submit_unknown' THEN NULL ELSE error_code END,
  billing_pending_since=COALESCE(billing_pending_since,clock_timestamp()),updated_at=clock_timestamp()
  FROM recorded c WHERE j.id=c.job_id`, d.JobID, owner, d.CallID, d.TaskID, raw)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrTransition
	}
	return err
}

// Update only delivery fields on the original observation and job. In
// particular, a terminal resource error must not erase billing evidence.
func (r repository) finishPendingVideo(ctx context.Context, owner string, d dispatchRecord, o observedGeneration, expired bool) error {
	var deliveryFields []byte
	if !expired {
		if o.HostedURL == "" || o.HostedExpires == nil || !o.HostedExpires.After(time.Now()) {
			return ErrEvidence
		}
		expiry := o.HostedExpires.UTC().Truncate(time.Microsecond)
		var err error
		deliveryFields, err = json.Marshal(struct {
			HostedURL     string    `json:"hosted_url"`
			HostedExpires time.Time `json:"hosted_expires"`
			Expires       time.Time
		}{o.HostedURL, expiry, expiry})
		if err != nil {
			return err
		}
	}
	if expired {
		deliveryFields = []byte(`{}`)
	}
	tag, err := r.tx.Exec(ctx, `WITH locked AS (
  SELECT id FROM public.generation_jobs WHERE id=$1 AND user_id=$2 AND capability='video_generation'
  AND status IN ('running','submit_unknown','settlement_pending','succeeded') FOR UPDATE
 ), recorded AS (
  UPDATE public.upstream_calls c SET observed_result=(c.observed_result-'video_cache_pending') || $7::jsonb,
   status=CASE WHEN $6 THEN 'failed' ELSE 'succeeded' END,completed_at=COALESCE(c.completed_at,clock_timestamp())
  FROM locked k,public.generation_jobs j WHERE c.id=$3 AND c.job_id=k.id AND j.id=k.id AND c.sequence_no=1
  AND c.observed_result->>'video_cache_pending'='true' AND c.observed_result->>'video_completion_verified'='true'
  AND c.observed_result->>'Reference'=$5 AND `+mediaTaskIDSQL+`=$4 RETURNING c.job_id,c.observed_result
 ) UPDATE public.generation_jobs j SET status=CASE WHEN $6 THEN 'failed' ELSE 'succeeded' END,
  error_code=CASE WHEN $6 THEN 'VIDEO_RESULT_EXPIRED' END,
  result_reference=CASE WHEN NOT $6 THEN c.observed_result->>'Reference' END,
  result_expires_at=CASE WHEN NOT $6 THEN (c.observed_result->>'Expires')::timestamptz END,
  task_completed_at=CASE WHEN NOT $6 THEN COALESCE(j.task_completed_at,clock_timestamp()) ELSE j.task_completed_at END,
  completed_at=COALESCE(j.completed_at,clock_timestamp()),updated_at=clock_timestamp()
  FROM recorded c WHERE j.id=c.job_id`, d.JobID, owner, d.CallID, d.TaskID, o.Reference, expired, deliveryFields)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrTransition
	}
	return err
}
