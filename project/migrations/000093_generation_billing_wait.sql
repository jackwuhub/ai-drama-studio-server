-- Persist the clock when the result / amount first becomes actionable.
-- Progress updates and retries must not restart the SLA.
ALTER TABLE public.generation_jobs ADD COLUMN billing_pending_since timestamptz;

UPDATE public.generation_jobs j
SET billing_pending_since=COALESCE(c.completed_at,c.submitted_at,j.updated_at)
FROM public.upstream_calls c
WHERE c.job_id=j.id AND c.sequence_no=1
  AND j.status IN ('running','submit_unknown','settlement_pending')
  AND (j.due_points IS NOT NULL OR c.observed_result IS NOT NULL);

-- Before this release, successful media observation could be stored before
-- the corresponding job became downloadable. Restore only server-written,
-- valid, still-live references; the content service validates them again.
WITH observations AS (
  SELECT j.id,c.observed_result->>'Reference' AS ref,
    CASE WHEN pg_input_is_valid(c.observed_result->>'Expires','timestamptz')
         THEN (c.observed_result->>'Expires')::timestamptz END AS expires_at
  FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
  WHERE j.status='running' AND j.capability IN ('image_generation','image_edit','video_generation')
    AND j.result_reference IS NULL AND j.result_expires_at IS NULL
    AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
    AND c.observed_result->>'Reference' ~ '^(https://|aicost-(image|video):)'
)
UPDATE public.generation_jobs j SET result_reference=o.ref,result_expires_at=o.expires_at
FROM observations o WHERE j.id=o.id AND o.expires_at BETWEEN clock_timestamp() AND clock_timestamp()+interval '3 days';

CREATE FUNCTION public.mark_generation_due_since() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
  IF NEW.due_points IS NOT NULL AND OLD.due_points IS NULL THEN
    NEW.billing_pending_since := clock_timestamp();
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER generation_due_since BEFORE UPDATE OF due_points ON public.generation_jobs
FOR EACH ROW EXECUTE FUNCTION public.mark_generation_due_since();
