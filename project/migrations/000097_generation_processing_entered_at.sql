-- Keep only the most recent processing entry per task, not a flow event log.
ALTER TABLE public.generation_jobs ADD COLUMN processing_entered_at timestamptz;
CREATE INDEX generation_jobs_processing_entered_at_idx ON public.generation_jobs (processing_entered_at)
    WHERE processing_entered_at IS NOT NULL;

CREATE FUNCTION public.stamp_generation_processing_entry() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.status IN ('queued','running') THEN
        IF TG_OP = 'INSERT' THEN
            NEW.processing_entered_at := clock_timestamp();
        ELSIF OLD.status NOT IN ('queued','running') THEN
            NEW.processing_entered_at := clock_timestamp();
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER generation_processing_entry BEFORE INSERT OR UPDATE OF status
ON public.generation_jobs FOR EACH ROW EXECUTE FUNCTION public.stamp_generation_processing_entry();
