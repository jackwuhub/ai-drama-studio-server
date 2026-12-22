-- Task completion is independent of wallet settlement (completed_at is also
-- used by the legacy lifecycle). Preserve the first known completion time.
ALTER TABLE public.generation_jobs ADD COLUMN task_completed_at timestamptz;

UPDATE public.generation_jobs j
SET task_completed_at = COALESCE(LEAST(j.billing_pending_since, c.completed_at), j.completed_at, j.updated_at)
FROM public.upstream_calls c
WHERE c.job_id = j.id AND c.sequence_no = 1
  AND j.status NOT IN ('failed','expired')
  AND jsonb_typeof(c.observed_result) = 'object'
  AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true';

COMMENT ON COLUMN public.generation_jobs.task_completed_at IS
  'First persisted verified generation result, independent of billing; historical values are best available estimates.';
