-- Preserve the old publication gates for legacy-only offerings. Models using
-- the single configuration publish by flipping status, never by appending an
-- activation contract. Both paths still require a valid serving projection.
CREATE FUNCTION public.has_single_model_configuration(offering uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=$1)
$$;

DROP TRIGGER model_offerings_publication_review_gate ON public.model_offerings;
CREATE TRIGGER model_offerings_publication_review_gate BEFORE INSERT OR UPDATE ON public.model_offerings
    FOR EACH ROW WHEN (NOT public.has_single_model_configuration(NEW.id))
    EXECUTE FUNCTION public.enforce_model_publication_review();

DROP TRIGGER model_offerings_connectivity_gate ON public.model_offerings;
CREATE TRIGGER model_offerings_connectivity_gate BEFORE INSERT OR UPDATE ON public.model_offerings
    FOR EACH ROW WHEN (NOT public.has_single_model_configuration(NEW.id))
    EXECUTE FUNCTION public.gate_model_connectivity_publication();

CREATE FUNCTION public.check_single_model_publication() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
BEGIN
    IF NEW.status<>'published' THEN RETURN NEW; END IF;
    SELECT * INTO cfg FROM public.model_current_configurations WHERE offering_id=NEW.id FOR SHARE;
    IF NOT FOUND THEN RETURN NEW; END IF;
    IF NEW.published_at IS NULL OR NEW.published_at>clock_timestamp()
       OR cfg.endpoint_type IS DISTINCT FROM (CASE WHEN NEW.capability='text' THEN 'chat' ELSE NEW.capability END)
       OR cfg.upstream_reference->>'snapshot_id' IS DISTINCT FROM NEW.upstream_snapshot_id::text
       OR cfg.upstream_reference->>'model_id' IS DISTINCT FROM NEW.upstream_model_id
       OR NOT EXISTS (SELECT 1 FROM public.model_source_receipts r WHERE r.id=NEW.upstream_snapshot_id
            AND r.fetch_status='succeeded' AND (NEW.channel_scope IS NULL OR NEW.channel_scope=r.source_scope))
       OR (cfg.verified_channel_scope IS NOT NULL AND NEW.channel_scope IS NOT NULL
           AND cfg.verified_channel_scope<>NEW.channel_scope)
    THEN RAISE EXCEPTION 'published model requires matching saved configuration'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_offerings_current_configuration_gate BEFORE INSERT OR UPDATE ON public.model_offerings
    FOR EACH ROW EXECUTE FUNCTION public.check_single_model_publication();
