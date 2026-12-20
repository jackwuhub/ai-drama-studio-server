-- A markup-only revision inherits verified provenance from the exact previous
-- price. New source selections still require the existing import verifier.
CREATE OR REPLACE FUNCTION public.pin_model_price_origin() RETURNS trigger LANGUAGE plpgsql AS $$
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
    SELECT p.verified_channel_scope INTO verified_scope
    FROM public.model_offerings o
    JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
    JOIN public.price_versions p ON p.offering_id=o.id AND p.version_no=NEW.version_no-1
    WHERE o.id=NEW.offering_id AND p.verified_channel_scope=o.channel_scope
      AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
      AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND p.billing_unit=NEW.billing_unit
      AND (p.upstream_reference - 'aicost_billing')=(NEW.upstream_reference - 'aicost_billing');
    IF FOUND THEN NEW.verified_channel_scope := verified_scope; RETURN NEW; END IF;
    SELECT o.channel_scope INTO verified_scope FROM public.model_offerings o
    JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND o.upstream_model_id=NEW.upstream_reference#>>'{upstream_spec,model_name}'
      AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
      AND s.manual_spec_digest=sha256(convert_to((NEW.upstream_reference->'upstream_spec')::text,'UTF8'));
    IF FOUND THEN NEW.verified_channel_scope := verified_scope; RETURN NEW; END IF;
    IF EXISTS (SELECT 1 FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.manual_spec_digest IS NOT NULL) THEN
        RAISE EXCEPTION 'manual model price must match its source receipt' USING ERRCODE='23514';
    END IF;
    SELECT o.channel_scope INTO verified_scope
    FROM public.model_offerings o JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
      AND EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
        THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) spec(model)
        WHERE model=NEW.upstream_reference->'upstream_spec' AND model->>'model_name'=o.upstream_model_id);
    NEW.verified_channel_scope := verified_scope;
    RETURN NEW;
END $$;
