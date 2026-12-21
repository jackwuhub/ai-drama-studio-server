-- Use only the recorded admission evidence. This migration installs a
-- bounded owner-only maintenance entry point and does not backfill by itself.
ALTER TABLE public.price_versions
    ADD COLUMN snapshot_job_id uuid,
    ALTER COLUMN version_no DROP NOT NULL,
    ALTER COLUMN effective_at DROP NOT NULL,
    ALTER COLUMN created_by DROP NOT NULL,
    ADD CONSTRAINT price_versions_live_or_job_snapshot CHECK (
        (snapshot_job_id IS NULL AND version_no IS NOT NULL AND effective_at IS NOT NULL AND created_by IS NOT NULL)
        OR (snapshot_job_id IS NOT NULL AND version_no IS NULL AND effective_at IS NULL AND created_by IS NULL
            AND retired_at IS NULL AND verified_channel_scope IS NULL AND currency_or_unit='points')) NOT VALID;

-- Build the revised index before swapping it; archive rows never occupy the
-- active slot. This scans price_versions, not generation_jobs.
CREATE UNIQUE INDEX price_versions_numbered_active_idx ON public.price_versions(offering_id)
WHERE retired_at IS NULL AND version_no IS NOT NULL;
DROP INDEX public.price_versions_active_idx;
ALTER INDEX public.price_versions_numbered_active_idx RENAME TO price_versions_active_idx;

CREATE FUNCTION public.job_snapshot_price_supported(doc jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE STRICT SET search_path=pg_catalog AS $$
DECLARE
    unit text := doc->>'billing_unit';
    rule jsonb := doc->'pricing_rule';
    source jsonb := doc->'upstream_reference';
    rate_keys text[];
    rate_key text;
    rate_value text;
BEGIN
    IF jsonb_typeof(doc) IS DISTINCT FROM 'object'
       OR NOT (doc ?& ARRAY['config_token','max_points','billing_unit','pricing_rule','upstream_reference'])
       OR doc - ARRAY['config_token','max_points','billing_unit','pricing_rule','upstream_reference'] <> '{}'::jsonb
       OR jsonb_typeof(doc->'config_token') IS DISTINCT FROM 'string'
       OR COALESCE(doc->>'config_token','') !~ '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'
       OR jsonb_typeof(doc->'max_points') NOT IN ('number','null')
       OR jsonb_typeof(rule) IS DISTINCT FROM 'object' OR rule->>'unit' IS DISTINCT FROM unit
       OR jsonb_typeof(source) IS DISTINCT FROM 'object' OR source->>'provider' IS DISTINCT FROM 'aicost'
       OR jsonb_typeof(source->'snapshot_id') IS DISTINCT FROM 'string'
       OR COALESCE(source->>'snapshot_id','') !~ '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'
       OR jsonb_typeof(source->'model_id') IS DISTINCT FROM 'string'
       OR nullif(btrim(source->>'model_id'),'') IS NULL
       OR jsonb_typeof(source->'upstream_spec') IS DISTINCT FROM 'object'
       OR jsonb_typeof(source #> '{upstream_spec,model_name}') IS DISTINCT FROM 'string'
       OR source #>> '{upstream_spec,model_name}' IS DISTINCT FROM source->>'model_id'
    THEN RETURN false; END IF;
    IF jsonb_typeof(doc->'max_points')='number' AND (doc->>'max_points')::numeric<0 THEN RETURN false; END IF;
    rate_keys := CASE unit
        WHEN 'request' THEN ARRAY['per_request']
        WHEN 'image' THEN ARRAY['per_image']
        WHEN 'second' THEN ARRAY['per_second']
        WHEN 'token' THEN ARRAY['per_1000_uncached_input','per_1000_output','per_1000_cache_read','per_1000_cache_write']
        WHEN 'tiered' THEN ARRAY[]::text[] ELSE NULL END;
    IF rate_keys IS NULL OR NOT (rule ?& rate_keys)
        OR rule - (rate_keys || ARRAY['unit']) <> '{}'::jsonb THEN RETURN false; END IF;
    FOREACH rate_key IN ARRAY rate_keys LOOP
        rate_value := rule->>rate_key;
        IF jsonb_typeof(rule->rate_key) IS DISTINCT FROM 'string'
            OR rate_value !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN RETURN false; END IF;
    END LOOP;
    RETURN true;
END $$;

CREATE FUNCTION public.is_snapshot_price_maintenance_owner() RETURNS boolean
LANGUAGE sql STABLE SET search_path=pg_catalog AS $$
    SELECT current_user=(SELECT pg_get_userbyid(proowner) FROM pg_proc
      WHERE oid=to_regprocedure('public.backfill_job_snapshot_price_versions(uuid,integer,boolean)'));
$$;

CREATE OR REPLACE FUNCTION public.prevent_price_version_rewrite() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.id,NEW.offering_id,NEW.version_no,NEW.billing_unit,NEW.pricing_rule,NEW.upstream_reference,
           NEW.currency_or_unit,NEW.effective_at,NEW.created_by,NEW.created_at,NEW.snapshot_job_id)
       IS DISTINCT FROM ROW(OLD.id,OLD.offering_id,OLD.version_no,OLD.billing_unit,OLD.pricing_rule,OLD.upstream_reference,
           OLD.currency_or_unit,OLD.effective_at,OLD.created_by,OLD.created_at,OLD.snapshot_job_id)
       OR (NEW.retired_at IS DISTINCT FROM OLD.retired_at
           AND NOT (OLD.snapshot_job_id IS NULL AND OLD.retired_at IS NULL AND NEW.retired_at IS NOT NULL
             AND NEW.retired_at>=statement_timestamp()))
    THEN RAISE EXCEPTION 'price version calculation and provenance are immutable'; END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION public.validate_snapshot_price_version() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF public.is_snapshot_price_maintenance_owner() IS DISTINCT FROM true OR NOT EXISTS (
        SELECT 1 FROM public.generation_jobs j
        WHERE j.id=NEW.snapshot_job_id AND j.offering_id=NEW.offering_id AND j.price_version_id IS NULL
          AND public.job_snapshot_price_supported(j.model_billing_snapshot)
          AND NEW.billing_unit=j.model_billing_snapshot->>'billing_unit'
          AND NEW.pricing_rule=j.model_billing_snapshot->'pricing_rule'
          AND NEW.upstream_reference=j.model_billing_snapshot->'upstream_reference')
    THEN RAISE EXCEPTION 'snapshot price requires matching job evidence and maintenance privileges' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER price_versions_snapshot_evidence BEFORE INSERT ON public.price_versions
FOR EACH ROW WHEN (NEW.snapshot_job_id IS NOT NULL) EXECUTE FUNCTION public.validate_snapshot_price_version();

-- Preserve NULL scope instead of inheriting present-day channel evidence.
-- Exclude archived rows from retirement/active selection for configuration saves.
-- Guard bodies themselves were installed and tested in earlier migrations.
DO $$
DECLARE fn text; updated text;
BEGIN
    fn := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(fn, 'NEW.verified_channel_scope := NULL;',
        E'NEW.verified_channel_scope := NULL;\n    IF NEW.snapshot_job_id IS NOT NULL THEN RETURN NEW; END IF;');
    IF updated=fn THEN RAISE EXCEPTION 'price origin anchor not found'; END IF;
    EXECUTE updated;
    fn := pg_get_functiondef('public.check_current_model_price_link()'::regprocedure);
    updated := replace(fn, 'p.retired_at IS NULL FOR UPDATE;', 'p.retired_at IS NULL AND p.version_no IS NOT NULL FOR UPDATE;');
    IF updated=fn THEN RAISE EXCEPTION 'active price anchor not found'; END IF;
    EXECUTE updated;
    fn := pg_get_functiondef('public.check_current_model_job()'::regprocedure);
    updated := replace(fn, 'IF TG_OP=''UPDATE'' THEN', $guard$IF TG_OP='UPDATE' THEN
        IF NEW.price_version_id IS NOT NULL
           AND (OLD.price_version_id IS NULL OR OLD.price_version_id=NEW.price_version_id)
           AND public.is_snapshot_price_maintenance_owner() IS TRUE
           AND public.job_snapshot_price_supported(OLD.model_billing_snapshot) IS TRUE
           AND (to_jsonb(NEW)-ARRAY['price_version_id','model_billing_snapshot'])
               = (to_jsonb(OLD)-ARRAY['price_version_id','model_billing_snapshot'])
           AND (NEW.model_billing_snapshot=OLD.model_billing_snapshot OR
                NEW.model_billing_snapshot=OLD.model_billing_snapshot-ARRAY['billing_unit','pricing_rule','upstream_reference'])
           AND EXISTS (SELECT 1 FROM public.price_versions p WHERE p.id=NEW.price_version_id
                 AND p.offering_id=OLD.offering_id AND p.snapshot_job_id=OLD.id AND p.currency_or_unit='points'
                 AND p.billing_unit=OLD.model_billing_snapshot->>'billing_unit'
                 AND p.pricing_rule=OLD.model_billing_snapshot->'pricing_rule'
                 AND p.upstream_reference=OLD.model_billing_snapshot->'upstream_reference')
        THEN RETURN NEW; END IF;$guard$);
    IF updated=fn THEN RAISE EXCEPTION 'job immutable guard anchor not found'; END IF;
    EXECUTE updated;
END $$;

-- Archival IDs must never be assigned to newly admitted jobs, quotes,
-- activations or publication reviews even by explicit direct-ID writes.
CREATE FUNCTION public.reject_archived_model_price() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.price_versions WHERE id=NEW.price_version_id AND snapshot_job_id IS NOT NULL)
    THEN RAISE EXCEPTION 'job snapshot price cannot authorize admission or publication' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER quotes_no_archived_price BEFORE INSERT OR UPDATE OF price_version_id ON public.quotes
FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL) EXECUTE FUNCTION public.reject_archived_model_price();
CREATE TRIGGER activations_no_archived_price BEFORE INSERT ON public.model_activation_contracts
FOR EACH ROW EXECUTE FUNCTION public.reject_archived_model_price();
CREATE TRIGGER reviews_no_archived_price BEFORE INSERT ON public.model_publication_reviews
FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL) EXECUTE FUNCTION public.reject_archived_model_price();
CREATE TRIGGER generation_new_jobs_no_archived_price BEFORE INSERT ON public.generation_jobs
FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL) EXECUTE FUNCTION public.reject_archived_model_price();

CREATE FUNCTION public.reject_misattached_archived_price() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF NEW.price_version_id IS DISTINCT FROM OLD.price_version_id
       AND EXISTS (SELECT 1 FROM public.price_versions WHERE id=NEW.price_version_id AND snapshot_job_id IS NOT NULL)
       AND (public.is_snapshot_price_maintenance_owner() IS DISTINCT FROM true OR OLD.price_version_id IS NOT NULL
            OR OLD.model_billing_snapshot IS NULL OR NOT EXISTS (SELECT 1 FROM public.price_versions p
                WHERE p.id=NEW.price_version_id AND p.snapshot_job_id=OLD.id AND p.offering_id=OLD.offering_id))
    THEN RAISE EXCEPTION 'job snapshot price cannot be attached to another admission' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER generation_no_misattached_archived_price BEFORE UPDATE OF price_version_id ON public.generation_jobs
FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL) EXECUTE FUNCTION public.reject_misattached_archived_price();

CREATE FUNCTION public.backfill_job_snapshot_price_versions(after_job_id uuid, batch_size integer, compact boolean DEFAULT false)
RETURNS TABLE(next_job_id uuid, examined integer, linked integer, compacted integer)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE j public.generation_jobs%ROWTYPE; archived_id uuid;
BEGIN
    IF batch_size IS NULL OR batch_size<1 OR batch_size>500 THEN
        RAISE EXCEPTION 'snapshot maintenance batch size must be in [1,500]' USING ERRCODE='22023';
    END IF;
    examined := 0;
    linked := 0;
    compacted := 0;
    -- Bound rows examined, not just candidates matched. A blocked job is not
    -- skipped invisibly; use a short lock timeout and retry the same cursor.
    FOR j IN SELECT g.* FROM public.generation_jobs g
        WHERE g.id>=COALESCE(after_job_id,'00000000-0000-0000-0000-000000000000'::uuid)
          AND g.id IS DISTINCT FROM after_job_id
        ORDER BY g.id LIMIT batch_size
    LOOP
        examined := examined+1;
        next_job_id := j.id;
        IF (j.price_version_id IS NOT NULL AND compact IS DISTINCT FROM true)
           OR public.job_snapshot_price_supported(j.model_billing_snapshot) IS DISTINCT FROM true
        THEN CONTINUE; END IF;

        SELECT * INTO j FROM public.generation_jobs g WHERE g.id=next_job_id FOR UPDATE;
        IF NOT FOUND OR public.job_snapshot_price_supported(j.model_billing_snapshot) IS DISTINCT FROM true
        THEN CONTINUE; END IF;
        IF j.price_version_id IS NULL THEN
            INSERT INTO public.price_versions(id,offering_id,billing_unit,pricing_rule,upstream_reference,currency_or_unit,snapshot_job_id)
            VALUES (gen_random_uuid(),j.offering_id,j.model_billing_snapshot->>'billing_unit',j.model_billing_snapshot->'pricing_rule',
                    j.model_billing_snapshot->'upstream_reference','points',j.id) RETURNING id INTO archived_id;
            linked := linked+1;
        ELSIF compact IS TRUE THEN
            SELECT p.id INTO archived_id FROM public.price_versions p
            WHERE p.id=j.price_version_id AND p.offering_id=j.offering_id AND p.snapshot_job_id=j.id;
            IF NOT FOUND THEN CONTINUE; END IF;
        ELSE
            CONTINUE;
        END IF;
        IF compact IS TRUE THEN
            UPDATE public.generation_jobs SET price_version_id=archived_id,
                model_billing_snapshot=model_billing_snapshot-ARRAY['billing_unit','pricing_rule','upstream_reference']
            WHERE id=j.id;
            compacted := compacted+1;
        ELSE
            UPDATE public.generation_jobs SET price_version_id=archived_id WHERE id=j.id;
        END IF;
    END LOOP;
    RETURN NEXT;
END $$;
REVOKE ALL ON FUNCTION public.backfill_job_snapshot_price_versions(uuid,integer,boolean) FROM PUBLIC;
COMMENT ON COLUMN public.price_versions.snapshot_job_id IS
    '只用于已接单任务的原冻结计费证据；无运营版本号、生效期或已验证渠道，不能用于新请求。';
