-- Deploy alongside compact-aware current-configuration readers. Existing rows
-- are not rewritten. Successful saves can discard their duplicate price input
-- after the immutable version has been selected or appended in the same tx.
ALTER TABLE public.model_current_configurations
    DROP CONSTRAINT model_current_configurations_check1,
    ADD CONSTRAINT model_current_configuration_serving_shape CHECK (
        (endpoint_type IS NULL AND execution_constraints IS NULL AND public_parameters IS NULL
            AND public_price_rule IS NULL AND max_points IS NULL)
        OR ((billing_unit IS NOT NULL OR price_version_id IS NOT NULL)
            AND nullif(btrim(endpoint_type),'') IS NOT NULL
            AND jsonb_typeof(execution_constraints) IS NOT DISTINCT FROM 'object'
            AND jsonb_typeof(public_parameters) IS NOT DISTINCT FROM 'object'
            AND nullif(btrim(public_price_rule),'') IS NOT NULL)) NOT VALID;

-- Recover the immutable payload in trigger guards after locking the actual
-- config row. Historical unlinked rows retain their prior local evidence.
CREATE FUNCTION public.current_configuration_with_price(cfg public.model_current_configurations)
RETURNS public.model_current_configurations LANGUAGE plpgsql STABLE AS $$
DECLARE p public.price_versions%ROWTYPE;
BEGIN
    IF cfg.price_version_id IS NULL THEN RETURN cfg; END IF;
    SELECT * INTO p FROM public.price_versions
    WHERE id=cfg.price_version_id AND offering_id=cfg.offering_id AND currency_or_unit='points';
    IF NOT FOUND OR (cfg.billing_unit IS NOT NULL AND
        ROW(cfg.billing_unit,cfg.pricing_rule,cfg.upstream_reference,cfg.verified_channel_scope)
        IS DISTINCT FROM ROW(p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope))
    THEN RAISE EXCEPTION 'current model price data disagrees with its version' USING ERRCODE='23514'; END IF;
    cfg.billing_unit := p.billing_unit;
    cfg.pricing_rule := p.pricing_rule;
    cfg.upstream_reference := p.upstream_reference;
    cfg.verified_channel_scope := p.verified_channel_scope;
    RETURN cfg;
END $$;

-- A verified price remains evidence after the old config columns are emptied.
-- A scope is freshly earned by a receipt or by the same previously pinned
-- provider/receipt/model/spec, never by trusting arbitrary supplied scope.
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
    SELECT s.source_scope INTO verified_scope
    FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
    WHERE o.id=NEW.offering_id AND s.fetch_status='succeeded'
      AND s.source_scope=COALESCE(o.channel_scope,s.source_scope)
      AND s.id::text=NEW.upstream_reference->>'snapshot_id'
      AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
      AND (EXISTS (SELECT 1 FROM public.model_current_configurations c
             CROSS JOIN LATERAL public.current_configuration_with_price(c) old_cfg
             WHERE c.offering_id=o.id AND old_cfg.verified_channel_scope=s.source_scope
             AND old_cfg.upstream_reference->>'provider'='aicost'
             AND old_cfg.upstream_reference->>'snapshot_id'=s.id::text
             AND old_cfg.upstream_reference->>'model_id'=o.upstream_model_id
             AND old_cfg.upstream_reference->'upstream_spec'=NEW.upstream_reference->'upstream_spec')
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

-- Keep the existing price selector. This second BEFORE trigger runs after it
-- (PostgreSQL trigger name order), stripping only a fully verified match. The
-- selector discards caller-supplied pointers when price inputs are absent.
CREATE FUNCTION public.strip_current_model_price_terms() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.price_version_id IS NULL OR NEW.billing_unit IS NULL THEN RETURN NEW; END IF;
    IF NOT EXISTS (SELECT 1 FROM public.price_versions p
        WHERE p.id=NEW.price_version_id AND p.offering_id=NEW.offering_id AND p.currency_or_unit='points'
          AND ROW(p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope)
              IS NOT DISTINCT FROM ROW(NEW.billing_unit,NEW.pricing_rule,NEW.upstream_reference,NEW.verified_channel_scope))
    THEN RAISE EXCEPTION 'cannot discard unverified current model price terms' USING ERRCODE='23514'; END IF;
    NEW.billing_unit := NULL;
    NEW.pricing_rule := NULL;
    NEW.upstream_reference := NULL;
    NEW.verified_channel_scope := NULL;
    RETURN NEW;
END $$;

CREATE TRIGGER model_current_configuration_price_terms_compact BEFORE INSERT OR UPDATE OF
    price_version_id,offering_id,billing_unit,pricing_rule,upstream_reference,verified_channel_scope
    ON public.model_current_configurations FOR EACH ROW EXECUTE FUNCTION public.strip_current_model_price_terms();

-- Keep the established guard bodies (including their ordering and locks) and
-- inject hydration just after each reads the underlying configuration. Fail
-- rather than install a partial migration if an earlier guard has changed.
DO $$
DECLARE
    guard regprocedure;
    original text;
    modified text;
    anchor text;
BEGIN
    FOREACH guard IN ARRAY ARRAY[
        'public.check_current_model_quote()'::regprocedure,
        'public.check_current_model_job()'::regprocedure,
        'public.check_current_model_dispatch()'::regprocedure,
        'public.check_single_model_publication()'::regprocedure
    ] LOOP
        original := pg_get_functiondef(guard);
        IF guard='public.check_current_model_quote()'::regprocedure THEN
            anchor := 'FOR SHARE OF o,c;';
        ELSIF guard='public.check_current_model_job()'::regprocedure THEN
            anchor := 'FOR SHARE OF o,c;';
        ELSIF guard='public.check_current_model_dispatch()'::regprocedure THEN
            anchor := 'WHERE offering_id=o.id FOR SHARE;';
        ELSE
            anchor := 'WHERE offering_id=NEW.id FOR SHARE;';
        END IF;
        modified := replace(original, anchor, anchor || E'\n    cfg := public.current_configuration_with_price(cfg);');
        IF modified=original THEN RAISE EXCEPTION 'price hydration anchor not found: %', guard; END IF;
        EXECUTE modified;
    END LOOP;
END $$;

CREATE OR REPLACE FUNCTION public.check_snapshot_job_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.model_current_configurations c JOIN public.price_versions p
        ON p.offering_id=c.offering_id AND p.id=c.price_version_id
        WHERE c.offering_id=NEW.offering_id AND c.price_version_id=NEW.price_version_id
          AND p.effective_at<=NEW.created_at AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND p.currency_or_unit='points'
          AND (c.billing_unit IS NULL OR
            ROW(p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope)
            IS NOT DISTINCT FROM ROW(c.billing_unit,c.pricing_rule,c.upstream_reference,c.verified_channel_scope)))
       OR (NEW.quote_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.quotes q WHERE q.id=NEW.quote_id
            AND q.price_version_id IS NOT NULL AND q.price_version_id<>NEW.price_version_id))
    THEN RAISE EXCEPTION 'job price link must match the admitted model price' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;

COMMENT ON COLUMN public.model_current_configurations.pricing_rule IS
    '仅供尚未迁移的旧配置；正常保存后价格以不可变版本引用为准。';
