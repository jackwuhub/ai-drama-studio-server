-- Manual declarations do not go through the distributor importer. Bind the
-- receipt to the exact normalized model row without storing a second copy.
ALTER TABLE public.model_source_receipts ADD COLUMN manual_spec_digest bytea
    CHECK (manual_spec_digest IS NULL OR (catalog_version IS NOT DISTINCT FROM 'operator-manual-aicost-v1' AND octet_length(manual_spec_digest)=32));
CREATE INDEX model_manual_receipt_digest_idx ON public.model_source_receipts(source_scope,manual_spec_digest)
    WHERE manual_spec_digest IS NOT NULL;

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

    SELECT o.channel_scope INTO verified_scope FROM public.model_offerings o
    JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND o.upstream_model_id=NEW.upstream_reference#>>'{upstream_spec,model_name}'
      AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
      AND s.manual_spec_digest=sha256(convert_to((NEW.upstream_reference->'upstream_spec')::text,'UTF8'));
    IF FOUND THEN NEW.verified_channel_scope := verified_scope; RETURN NEW; END IF;

    -- Do not reinterpret a malformed receipt as distributor evidence. The
    -- legacy branch remains only for receipts created by the importer.
    IF EXISTS (SELECT 1 FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.manual_spec_digest IS NOT NULL) THEN
        RAISE EXCEPTION 'manual model price must match its source receipt' USING ERRCODE='23514';
    END IF;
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
