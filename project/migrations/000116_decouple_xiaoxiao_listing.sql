-- Listing is an operator action, not permission to quote or dispatch. Leave
-- all current-model quote, job and dispatch guards in place.
CREATE OR REPLACE FUNCTION public.check_single_model_publication() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
BEGIN
    IF NEW.status<>'published' THEN RETURN NEW; END IF;
    IF COALESCE(NEW.channel_scope, (SELECT source_scope FROM public.model_source_receipts
            WHERE id=NEW.upstream_snapshot_id))='channel:xiaoxiao' THEN
        IF NEW.published_at IS NULL OR NEW.published_at>clock_timestamp() THEN
            RAISE EXCEPTION 'published model requires a valid publication time';
        END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO cfg FROM public.model_current_configurations WHERE offering_id=NEW.id FOR SHARE;
    IF NOT FOUND THEN RETURN NEW; END IF;
    cfg := public.current_configuration_with_price(cfg);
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

-- The legacy publication triggers must not require an activation for a
-- Xiaoxiao offering without a current configuration row either.
CREATE FUNCTION public.is_xiaoxiao_offering(scope text, receipt uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT COALESCE(COALESCE($1, (SELECT source_scope FROM public.model_source_receipts WHERE id=$2))='channel:xiaoxiao', false)
$$;

DROP TRIGGER model_offerings_publication_review_gate ON public.model_offerings;
CREATE TRIGGER model_offerings_publication_review_gate BEFORE INSERT OR UPDATE ON public.model_offerings
    FOR EACH ROW WHEN (NOT public.is_xiaoxiao_offering(NEW.channel_scope, NEW.upstream_snapshot_id)
        AND NOT public.has_single_model_configuration(NEW.id))
    EXECUTE FUNCTION public.enforce_model_publication_review();

DROP TRIGGER model_offerings_connectivity_gate ON public.model_offerings;
CREATE TRIGGER model_offerings_connectivity_gate BEFORE INSERT OR UPDATE ON public.model_offerings
    FOR EACH ROW WHEN (NOT public.is_xiaoxiao_offering(NEW.channel_scope, NEW.upstream_snapshot_id)
        AND NOT public.has_single_model_configuration(NEW.id))
    EXECUTE FUNCTION public.gate_model_connectivity_publication();
