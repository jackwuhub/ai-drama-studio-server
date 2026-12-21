-- Write immutable terms on ordinary configuration saves. Existing admission
-- evidence is untouched; a configuration with no proven version can continue
-- to serve through the snapshot path until its next successful save.
CREATE OR REPLACE FUNCTION public.pin_model_price_origin() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE verified_scope text;
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.verified_channel_scope IS DISTINCT FROM OLD.verified_channel_scope THEN
            RAISE EXCEPTION 'verified model price origin is immutable';
        END IF;
        RETURN NEW;
    END IF;
    NEW.verified_channel_scope := NULL;
    IF NEW.upstream_reference->>'provider' IS DISTINCT FROM 'aicost' THEN RETURN NEW; END IF;
    -- A previously verified saved spec remains evidence after directory import
    -- storage is pruned. It must still identify the same receipt, scope and
    -- upstream model; this never trusts fields from a not-yet-written config.
    SELECT s.source_scope INTO verified_scope
    FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.fetch_status='succeeded'
      AND s.source_scope=COALESCE(o.channel_scope,s.source_scope)
      AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND (EXISTS (SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=o.id
             AND c.verified_channel_scope=s.source_scope AND c.upstream_reference->>'provider'='aicost'
             AND c.upstream_reference->>'snapshot_id'=s.id::text AND c.upstream_reference->>'model_id'=o.upstream_model_id
             AND c.upstream_reference->'upstream_spec'=NEW.upstream_reference->'upstream_spec')
        OR EXISTS (SELECT 1 FROM public.price_versions p WHERE p.offering_id=o.id AND p.version_no=NEW.version_no-1
             AND p.verified_channel_scope=s.source_scope AND p.billing_unit=NEW.billing_unit
             AND p.upstream_reference - 'aicost_billing'=NEW.upstream_reference - 'aicost_billing')
        OR (o.upstream_model_id=NEW.upstream_reference#>>'{upstream_spec,model_name}'
             AND s.manual_spec_digest=sha256(convert_to((NEW.upstream_reference->'upstream_spec')::text,'UTF8'))));
    IF FOUND THEN NEW.verified_channel_scope := verified_scope; RETURN NEW; END IF;
    IF EXISTS (SELECT 1 FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.manual_spec_digest IS NOT NULL) THEN
        RAISE EXCEPTION 'manual model price must match its source receipt' USING ERRCODE='23514';
    END IF;
    IF to_regclass('public.upstream_catalog_snapshots') IS NOT NULL THEN
        SELECT s.source_scope INTO verified_scope
        FROM public.model_offerings o JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.id::text=NEW.upstream_reference->>'snapshot_id'
          AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
          AND s.fetch_status='succeeded' AND s.source_scope=COALESCE(o.channel_scope,s.source_scope)
          AND EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
            THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) spec(model)
            WHERE model=NEW.upstream_reference->'upstream_spec' AND model->>'model_name'=o.upstream_model_id);
    END IF;
    NEW.verified_channel_scope := verified_scope;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION public.check_current_model_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    matching public.price_versions%ROWTYPE;
    boundary timestamptz;
    next_number integer;
BEGIN
    -- Editors already lock this row; take the same lock for SQL writers. An
    -- insert-only CAS that will conflict must not append a price first.
    PERFORM 1 FROM public.model_offerings WHERE id=NEW.offering_id FOR UPDATE;
    IF TG_OP='INSERT' AND EXISTS (SELECT 1 FROM public.model_current_configurations WHERE offering_id=NEW.offering_id)
    THEN RETURN NEW; END IF;
    IF NEW.billing_unit IS NULL THEN
        NEW.price_version_id := NULL;
        RETURN NEW;
    END IF;

    SELECT * INTO matching FROM public.price_versions p
    WHERE p.offering_id=NEW.offering_id AND p.retired_at IS NULL FOR UPDATE;
    IF FOUND AND matching.effective_at<=clock_timestamp() AND matching.currency_or_unit='points'
       AND ROW(matching.billing_unit,matching.pricing_rule,matching.upstream_reference,matching.verified_channel_scope)
          IS NOT DISTINCT FROM ROW(NEW.billing_unit,NEW.pricing_rule,NEW.upstream_reference,NEW.verified_channel_scope)
    THEN
        NEW.price_version_id := matching.id;
        RETURN NEW;
    END IF;
    IF matching.id IS NOT NULL AND matching.effective_at>clock_timestamp() THEN
        RAISE EXCEPTION 'cannot supersede a scheduled price version' USING ERRCODE='23514';
    END IF;
    IF matching.id IS NOT NULL THEN
        UPDATE public.price_versions SET retired_at=GREATEST(clock_timestamp(),effective_at+interval '1 microsecond')
        WHERE id=matching.id RETURNING retired_at INTO boundary;
    ELSE
        boundary := clock_timestamp();
    END IF;
    SELECT COALESCE(max(version_no),0)+1 INTO next_number FROM public.price_versions WHERE offering_id=NEW.offering_id;
    INSERT INTO public.price_versions (id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,
        currency_or_unit,effective_at,created_by)
    VALUES (gen_random_uuid(),NEW.offering_id,next_number,NEW.billing_unit,NEW.pricing_rule,NEW.upstream_reference,
        'points',boundary,NEW.updated_by) RETURNING * INTO matching;
    IF matching.verified_channel_scope IS DISTINCT FROM NEW.verified_channel_scope THEN
        RAISE EXCEPTION 'new model price must retain verified provenance' USING ERRCODE='23514';
    END IF;
    NEW.price_version_id := matching.id;
    RETURN NEW;
END $$;

-- The one-row save trigger maintains the pointer; prices and the configuration
-- remain atomically visible to readers. A failed save leaves no orphan price.
COMMENT ON COLUMN public.model_current_configurations.price_version_id IS
    '不可变当前售价；旧配置如无法证明历史匹配则保持空，正常保存后产生版本。';

ALTER TABLE public.quotes DROP CONSTRAINT quotes_model_price_provenance,
    ADD CONSTRAINT quotes_model_price_provenance CHECK (num_nonnulls(price_version_id,model_quote_snapshot)>=1),
    ADD CONSTRAINT quotes_offering_price_fk FOREIGN KEY (offering_id,price_version_id)
        REFERENCES public.price_versions(offering_id,id) ON DELETE RESTRICT NOT VALID;

-- Keep the established bounded usage and parameter checks on the JSON. A dual
-- format quote must additionally name the exact current price, not any version
-- with the same rule. Existing quote evidence and legacy review paths stay put.
CREATE FUNCTION public.check_snapshot_quote_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.model_current_configurations c JOIN public.price_versions p
        ON p.offering_id=c.offering_id AND p.id=c.price_version_id
        WHERE c.offering_id=NEW.offering_id AND c.price_version_id=NEW.price_version_id
          AND p.effective_at<=NEW.created_at AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND p.pricing_rule=NEW.model_quote_snapshot->'pricing_rule')
    THEN RAISE EXCEPTION 'quote price link must match the admitted model price' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER quotes_snapshot_price_link BEFORE INSERT ON public.quotes
    FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL AND NEW.model_quote_snapshot IS NOT NULL)
    EXECUTE FUNCTION public.check_snapshot_quote_price_link();

-- Replacing the phase-one INSERT guard does not affect historical links (they
-- document equivalent terms). New admissions must identify the exact current
-- version and, for dual-format quotes, the very same quote version.
CREATE OR REPLACE FUNCTION public.check_snapshot_job_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.model_current_configurations c JOIN public.price_versions p
        ON p.offering_id=c.offering_id AND p.id=c.price_version_id
        WHERE c.offering_id=NEW.offering_id AND c.price_version_id=NEW.price_version_id
          AND p.effective_at<=NEW.created_at AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND p.billing_unit=NEW.model_billing_snapshot->>'billing_unit'
          AND p.pricing_rule=NEW.model_billing_snapshot->'pricing_rule'
          AND p.upstream_reference=NEW.model_billing_snapshot->'upstream_reference')
       OR (NEW.quote_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.quotes q WHERE q.id=NEW.quote_id
            AND q.price_version_id IS NOT NULL AND q.price_version_id<>NEW.price_version_id))
    THEN RAISE EXCEPTION 'job price link must match the admitted model price' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
