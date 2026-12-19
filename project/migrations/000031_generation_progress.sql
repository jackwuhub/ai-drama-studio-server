-- Optional observed progress only; old jobs remain unknown rather than guessed.
ALTER TABLE public.generation_jobs ADD COLUMN progress jsonb
    CHECK (progress IS NULL OR (jsonb_typeof(progress) = 'object' AND octet_length(progress::text) <= 1024));

COMMENT ON COLUMN public.generation_jobs.progress IS
    'Observed generation progress: optional percent (0..100), stage (queued/generating/fetching_result/reconciling), updated_at (RFC3339). Never store raw upstream responses.';
