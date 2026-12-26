-- Keep the existing scalar and schedule validation for historical prices.
DO $$
DECLARE original text;
BEGIN
    original := pg_get_functiondef('public.valid_xiaoxiao_catalog_price(text,text,jsonb)'::regprocedure);
    IF position('public.valid_xiaoxiao_catalog_price(' IN original) = 0 THEN
        RAISE EXCEPTION 'Xiaoxiao price validator anchor missing';
    END IF;
    EXECUTE replace(original, 'public.valid_xiaoxiao_catalog_price(', 'public.valid_xiaoxiao_schedule_price(');
END $$;

CREATE OR REPLACE FUNCTION public.valid_xiaoxiao_catalog_price(capability text, unit text, rule jsonb)
RETURNS boolean LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog AS $$
DECLARE
    additions jsonb := rule->'additive_prices';
    dimension jsonb;
    item record;
    field_name text;
    seen text[] := ARRAY[]::text[];
    rate_pattern text := '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$';
BEGIN
    IF additions IS NULL THEN
        RETURN public.valid_xiaoxiao_schedule_price(capability, unit, rule);
    END IF;
    IF capability NOT IN ('image_generation','image_edit','video_generation') OR unit NOT IN ('request','image','second')
       OR rule ? 'media_prices' OR jsonb_typeof(additions) IS DISTINCT FROM 'object'
       OR additions - 'dimensions' <> '{}'::jsonb
       OR jsonb_typeof(additions->'dimensions') IS DISTINCT FROM 'array' THEN RETURN false; END IF;
    IF jsonb_array_length(additions->'dimensions') NOT BETWEEN 1 AND 10 OR
       NOT public.valid_xiaoxiao_schedule_price(capability, unit, rule - 'additive_prices') THEN RETURN false; END IF;
    FOR dimension IN SELECT value FROM jsonb_array_elements(additions->'dimensions') LOOP
        field_name := dimension->>'field';
        IF jsonb_typeof(dimension) IS DISTINCT FROM 'object' OR field_name IS NULL OR field_name=ANY(seen) THEN RETURN false; END IF;
        seen := array_append(seen,field_name);
        IF field_name='reference_video_seconds' THEN
            IF dimension - ARRAY['field','unit','rate'] <> '{}'::jsonb OR dimension->>'unit' IS DISTINCT FROM 'second'
               OR jsonb_typeof(dimension->'rate') IS DISTINCT FROM 'string'
               OR dimension->>'rate' !~ rate_pattern THEN RETURN false; END IF;
        ELSE
            IF field_name NOT IN ('size','resolution','aspect_ratio','quality','duration_seconds','first_frame','last_frame','reference_image','reference_audio')
               OR dimension - ARRAY['field','unit','rates'] <> '{}'::jsonb OR dimension->>'unit' IS DISTINCT FROM unit
               OR jsonb_typeof(dimension->'rates') IS DISTINCT FROM 'object' THEN RETURN false; END IF;
            IF (SELECT count(*) FROM jsonb_each(dimension->'rates')) NOT BETWEEN 1 AND 256 THEN RETURN false; END IF;
            FOR item IN SELECT * FROM jsonb_each(dimension->'rates') LOOP
                IF length(item.key) NOT BETWEEN 1 AND 256 OR jsonb_typeof(item.value) IS DISTINCT FROM 'string'
                   OR (item.value #>> '{}') !~ rate_pattern THEN RETURN false; END IF;
                IF field_name IN ('first_frame','last_frame','reference_image','reference_audio') AND item.key NOT IN ('true','false') THEN RETURN false; END IF;
                IF field_name='duration_seconds' THEN
                    IF item.key !~ '^[1-9][0-9]{0,2}$' THEN RETURN false; END IF;
                    IF item.key::integer > 120 THEN RETURN false; END IF;
                END IF;
            END LOOP;
        END IF;
    END LOOP;
    RETURN true;
END $$;
