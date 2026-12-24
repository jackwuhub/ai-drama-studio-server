-- Admit the explicit two-rate per-million shape for Xiaoxiao text only.
-- Keep the existing origin binding, historical tariff and all price rows.
CREATE OR REPLACE FUNCTION public.valid_xiaoxiao_catalog_price(capability text, unit text, rule jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog AS $$
DECLARE
    rate_keys text[];
    rate_key text;
    rate_pattern text := '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$';
BEGIN
    rate_keys := CASE
        WHEN capability='text' AND unit='token' THEN
            ARRAY['per_1000_uncached_input','per_1000_output','per_1000_cache_read','per_1000_cache_write']
        WHEN capability IN ('image_generation','image_edit') AND unit='request' THEN ARRAY['per_request']
        WHEN capability='video_generation' AND unit='second' THEN ARRAY['per_second']
    END;
    IF capability='text' AND unit='token' AND rule ?| ARRAY['per_1000000_input','per_1000000_output'] THEN
        rate_keys := ARRAY['per_1000000_input','per_1000000_output'];
        rate_pattern := '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$';
    END IF;
    IF rate_keys IS NULL OR jsonb_typeof(rule) IS DISTINCT FROM 'object' OR rule->>'unit' IS DISTINCT FROM unit
       OR NOT (rule ?& rate_keys) OR rule - (rate_keys || ARRAY['unit']) <> '{}'::jsonb THEN
        RETURN false;
    END IF;
    FOREACH rate_key IN ARRAY rate_keys LOOP
        IF jsonb_typeof(rule->rate_key) IS DISTINCT FROM 'string' OR (rule->>rate_key) !~ rate_pattern THEN
            RETURN false;
        END IF;
    END LOOP;
    RETURN true;
END $$;
