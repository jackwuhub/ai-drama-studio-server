-- Current processing uses the live queue, not a time window of entries.
DROP TRIGGER IF EXISTS generation_processing_entry ON public.generation_jobs;
DROP FUNCTION IF EXISTS public.stamp_generation_processing_entry();
ALTER TABLE public.generation_jobs DROP COLUMN IF EXISTS processing_entered_at;
