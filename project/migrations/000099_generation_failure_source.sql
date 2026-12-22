-- Remember the incoming flow branch before status is overwritten. Existing
-- terminal rows have no reliable source and are deliberately left unclassified.
ALTER TABLE public.generation_jobs ADD COLUMN failure_source_stage text
    CHECK (failure_source_stage IN ('submitting','running','submit_unknown'));

CREATE FUNCTION public.record_generation_failure_source() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.status NOT IN ('failed','expired') THEN
        NEW.failure_source_stage := NULL;
    ELSIF OLD.status NOT IN ('failed','expired') THEN
        NEW.failure_source_stage := CASE
            WHEN OLD.status IN ('reserved','submitting') THEN 'submitting'
            WHEN OLD.status IN ('queued','running') THEN 'running'
            WHEN OLD.status = 'submit_unknown' THEN 'submit_unknown'
        END;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER generation_failure_source BEFORE UPDATE OF status ON public.generation_jobs
FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status)
EXECUTE FUNCTION public.record_generation_failure_source();
