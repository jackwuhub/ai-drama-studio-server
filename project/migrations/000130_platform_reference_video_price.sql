-- Allow a server-derived reference video presence dimension.
CREATE OR REPLACE FUNCTION public.valid_xiaoxiao_catalog_price(capability text, unit text, rule jsonb)
RETURNS boolean LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog AS $$
DECLARE
    base jsonb := rule - 'media_prices';
    schedule jsonb := rule->'media_prices';
    field jsonb;
    row jsonb;
    field_name text;
    fields text[] := ARRAY[]::text[];
    seen jsonb[] := ARRAY[]::jsonb[];
    ceiling text;
BEGIN
    IF jsonb_typeof(rule) IS DISTINCT FROM 'object' THEN RETURN false; END IF;
    IF unit='image' AND capability IN ('image_generation','image_edit') THEN
        IF base->>'unit' IS DISTINCT FROM 'image' OR
           base - ARRAY['unit','per_image'] <> '{}'::jsonb OR
           jsonb_typeof(base->'per_image') IS DISTINCT FROM 'string' OR
           (base->>'per_image') !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN RETURN false; END IF;
    ELSIF NOT public.valid_xiaoxiao_legacy_catalog_price(capability, unit, base) THEN
        RETURN false;
    END IF;
    IF schedule IS NULL THEN RETURN true; END IF;
    IF capability NOT IN ('image_generation','image_edit','video_generation') OR unit NOT IN ('request','image','second') OR
       jsonb_typeof(schedule) IS DISTINCT FROM 'object' OR
       schedule - ARRAY['fields','rows'] <> '{}'::jsonb OR
       jsonb_typeof(schedule->'fields') IS DISTINCT FROM 'array' OR
       jsonb_typeof(schedule->'rows') IS DISTINCT FROM 'array' THEN RETURN false; END IF;
    IF jsonb_array_length(schedule->'fields') NOT BETWEEN 1 AND 6 OR
       jsonb_array_length(schedule->'rows') NOT BETWEEN 1 AND 256 THEN RETURN false; END IF;
    FOR field IN SELECT value FROM jsonb_array_elements(schedule->'fields') LOOP
        field_name := field #>> '{}';
        IF jsonb_typeof(field) <> 'string' OR field_name NOT IN ('size','resolution','aspect_ratio','quality','duration_seconds','reference_video')
           OR field_name=ANY(fields) THEN RETURN false; END IF;
        fields := array_append(fields,field_name);
    END LOOP;
    IF 'reference_video'=ANY(fields) AND capability <> 'video_generation' THEN RETURN false; END IF;
    ceiling := base->>CASE unit WHEN 'image' THEN 'per_image' WHEN 'second' THEN 'per_second' ELSE 'per_request' END;
    IF ceiling IS NULL OR ceiling !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN RETURN false; END IF;
    FOR row IN SELECT value FROM jsonb_array_elements(schedule->'rows') LOOP
        IF jsonb_typeof(row) IS DISTINCT FROM 'object' OR row - ARRAY['values','rate'] <> '{}'::jsonb OR
           jsonb_typeof(row->'values') IS DISTINCT FROM 'object' OR
           jsonb_typeof(row->'rate') IS DISTINCT FROM 'string' OR
           (row->>'rate') !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN RETURN false; END IF;
        IF NOT ((row->'values') ?& fields) OR (row->'values') - fields <> '{}'::jsonb OR
           (row->'values')=ANY(seen) THEN RETURN false; END IF;
        FOREACH field_name IN ARRAY fields LOOP
            IF jsonb_typeof(row->'values'->field_name) IS DISTINCT FROM 'string' OR
               length(row->'values'->>field_name) NOT BETWEEN 1 AND 256 THEN RETURN false; END IF;
        END LOOP;
        IF 'reference_video'=ANY(fields) AND row->'values'->>'reference_video' NOT IN ('true','false') THEN RETURN false; END IF;
        IF 'duration_seconds'=ANY(fields) AND
           ((row->'values'->>'duration_seconds') !~ '^([1-9][0-9]{0,2})$' OR
            (row->'values'->>'duration_seconds')::numeric > 120) THEN RETURN false; END IF;
        IF (row->>'rate')::numeric > ceiling::numeric THEN RETURN false; END IF;
        seen := array_append(seen,row->'values');
    END LOOP;
    RETURN true;
END $$;
