-- Connectivity receipts are diagnostics, not admission to publication. Keep
-- the existing trigger, activation contracts, historical publications, and
-- all probe records and reporting functions intact.
CREATE OR REPLACE FUNCTION public.gate_model_connectivity_publication() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    activation public.model_activation_contracts%ROWTYPE;
BEGIN
    IF NEW.status <> 'published' THEN RETURN NEW; END IF;
    IF TG_OP = 'UPDATE' THEN
        -- Unrelated updates to existing publications are not republication.
        IF OLD.status = 'published' AND NEW.published_at IS NOT DISTINCT FROM OLD.published_at
           AND NEW.upstream_snapshot_id IS NOT DISTINCT FROM OLD.upstream_snapshot_id
           AND NEW.upstream_model_id IS NOT DISTINCT FROM OLD.upstream_model_id
           AND NEW.capability IS NOT DISTINCT FROM OLD.capability THEN RETURN NEW; END IF;
    END IF;
    SELECT * INTO activation FROM public.model_activation_contracts
    WHERE id=public.current_model_activation_id(NEW.id, NEW.upstream_snapshot_id,
        NEW.upstream_model_id, NEW.published_at, clock_timestamp());
    IF NOT FOUND OR activation.endpoint_type IS DISTINCT FROM (CASE WHEN NEW.capability='text' THEN 'chat' ELSE NEW.capability END) THEN
        RAISE EXCEPTION 'model publication requires a matching current activation contract';
    END IF;
    RETURN NEW;
END $$;
