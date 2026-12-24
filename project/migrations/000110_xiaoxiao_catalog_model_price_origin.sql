-- A draft may have an explicit sale price without an executable route. Keep
-- receipt/model binding and the existing publication guards; replace the pilot
-- model whitelist with a strict check of the persisted capability and rates.
CREATE FUNCTION public.valid_xiaoxiao_catalog_price(capability text, unit text, rule jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog AS $$
DECLARE
    rate_keys text[];
    rate_key text;
BEGIN
    rate_keys := CASE
        WHEN capability='text' AND unit='token' THEN
            ARRAY['per_1000_uncached_input','per_1000_output','per_1000_cache_read','per_1000_cache_write']
        WHEN capability IN ('image_generation','image_edit') AND unit='request' THEN ARRAY['per_request']
        WHEN capability='video_generation' AND unit='second' THEN ARRAY['per_second']
    END;
    IF rate_keys IS NULL OR jsonb_typeof(rule) IS DISTINCT FROM 'object' OR rule->>'unit' IS DISTINCT FROM unit
       OR NOT (rule ?& rate_keys) OR rule - (rate_keys || ARRAY['unit']) <> '{}'::jsonb THEN
        RETURN false;
    END IF;
    FOREACH rate_key IN ARRAY rate_keys LOOP
        IF jsonb_typeof(rule->rate_key) IS DISTINCT FROM 'string'
           OR (rule->>rate_key) !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN
            RETURN false;
        END IF;
    END LOOP;
    RETURN true;
END $$;

DO $$
DECLARE fn text; updated text;
BEGIN
    fn := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(fn,
        $anchor$AND CASE o.upstream_model_id
                WHEN 'glm-5.3-flash' THEN o.capability='text' AND NEW.billing_unit='token'
                WHEN 'gpt-image-2.6' THEN o.capability='image_generation' AND NEW.billing_unit='request'
                WHEN 'h3-video' THEN o.capability='video_generation' AND NEW.billing_unit='second'
                ELSE false END$anchor$,
        $branch$AND public.valid_xiaoxiao_catalog_price(o.capability, NEW.billing_unit, NEW.pricing_rule)$branch$);
    IF updated=fn THEN RAISE EXCEPTION 'Xiaoxiao price origin pilot guard not found'; END IF;
    EXECUTE updated;
END $$;
