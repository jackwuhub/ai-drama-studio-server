-- Verify the origin at price creation, instead of looking up an imported
-- payload on every subsequent publication. NULL preserves the legacy path.
ALTER TABLE public.price_versions ADD COLUMN verified_channel_scope text;

CREATE FUNCTION public.pin_model_price_origin() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    verified_scope text;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.verified_channel_scope IS DISTINCT FROM OLD.verified_channel_scope THEN
            RAISE EXCEPTION 'verified model price origin is immutable';
        END IF;
        RETURN NEW;
    END IF;
    NEW.verified_channel_scope := NULL;
    IF NEW.upstream_reference->>'provider' IS DISTINCT FROM 'aicost' THEN RETURN NEW; END IF;
    SELECT o.channel_scope INTO verified_scope
    FROM public.model_offerings o
    JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
      AND EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
        THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) spec(model)
        WHERE model=NEW.upstream_reference->'upstream_spec' AND model->>'model_name'=o.upstream_model_id);
    NEW.verified_channel_scope := verified_scope;
    RETURN NEW;
END $$;

CREATE TRIGGER price_versions_verify_origin BEFORE INSERT OR UPDATE OF verified_channel_scope
    ON public.price_versions FOR EACH ROW EXECUTE FUNCTION public.pin_model_price_origin();

CREATE OR REPLACE FUNCTION public.stamp_model_activation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    o public.model_offerings%ROWTYPE;
    p public.price_versions%ROWTYPE;
BEGIN
    SELECT * INTO o FROM public.model_offerings WHERE id=NEW.offering_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'model activation requires an existing offering'; END IF;
    SELECT * INTO p FROM public.price_versions WHERE id=NEW.price_version_id FOR SHARE;
    IF NOT FOUND OR p.offering_id IS DISTINCT FROM o.id
       OR p.upstream_reference->>'snapshot_id' IS DISTINCT FROM NEW.source_snapshot_id::text
       OR p.upstream_reference->>'model_id' IS DISTINCT FROM NEW.upstream_model_id
       OR o.upstream_snapshot_id IS DISTINCT FROM NEW.source_snapshot_id
       OR o.upstream_model_id IS DISTINCT FROM NEW.upstream_model_id
       OR (o.channel_scope IS NOT NULL AND o.channel_scope IS DISTINCT FROM NEW.credential_scope)
    THEN RAISE EXCEPTION 'model activation requires matching offering, price and catalog source'; END IF;
    IF p.verified_channel_scope IS NOT NULL THEN
        IF p.verified_channel_scope IS DISTINCT FROM NEW.credential_scope THEN
            RAISE EXCEPTION 'model activation requires matching verified price channel';
        END IF;
    ELSIF NOT EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots s
        WHERE s.id=NEW.source_snapshot_id AND s.fetch_status='succeeded' AND s.source_scope=NEW.credential_scope) THEN
        RAISE EXCEPTION 'model activation requires matching offering, price and catalog source';
    END IF;
    NEW.activated_at := clock_timestamp();
    RETURN NEW;
END $$;
