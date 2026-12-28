-- Run inside a transaction after migration 147. Preserve every old name as an alias.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';
LOCK TABLE public.model_offerings, public.model_public_call_names IN SHARE ROW EXCLUSIVE MODE;

CREATE TEMP TABLE call_name_refresh_before ON COMMIT DROP AS
SELECT call_name, offering_id, is_primary FROM public.model_public_call_names;

DO $$
DECLARE
    item record;
    candidate text;
    suffix_number bigint;
BEGIN
    FOR item IN
        SELECT n.call_name, n.offering_id, public.model_call_name_base(o.upstream_model_id) AS base
        FROM public.model_public_call_names n
        JOIN public.model_offerings o ON o.id=n.offering_id
        WHERE n.is_primary
          AND left(n.call_name, length(public.model_call_name_base(o.upstream_model_id)) + 8)
              = public.model_call_name_base(o.upstream_model_id) || '-backup-'
          AND substring(n.call_name FROM length(public.model_call_name_base(o.upstream_model_id)) + 9) ~ '^[0-9]+$'
        ORDER BY n.offering_id
    LOOP
        suffix_number := 1;
        LOOP
            candidate := item.base || public.model_call_name_suffix(suffix_number);
            IF NOT EXISTS (SELECT 1 FROM public.model_public_call_names WHERE call_name=candidate) THEN
                EXIT;
            END IF;
            suffix_number := suffix_number + 1;
        END LOOP;
        UPDATE public.model_public_call_names SET is_primary=false WHERE call_name=item.call_name;
        INSERT INTO public.model_public_call_names(call_name,offering_id,is_primary)
        VALUES(candidate,item.offering_id,true);
    END LOOP;
END $$;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM call_name_refresh_before b
        LEFT JOIN public.model_public_call_names n USING(call_name)
        WHERE n.offering_id IS DISTINCT FROM b.offering_id
    ) THEN
        RAISE EXCEPTION 'Existing call name ownership changed';
    END IF;
    IF EXISTS (
        SELECT 1 FROM call_name_refresh_before b
        WHERE b.is_primary AND NOT EXISTS (
            SELECT 1 FROM public.model_public_call_names n
            WHERE n.offering_id=b.offering_id AND n.is_primary
        )
    ) THEN
        RAISE EXCEPTION 'Primary call name missing';
    END IF;
END $$;

SELECT json_build_object('old', b.call_name, 'new', n.call_name, 'offering_id', b.offering_id)
FROM call_name_refresh_before b
JOIN public.model_public_call_names n ON n.offering_id=b.offering_id AND n.is_primary
WHERE b.is_primary AND b.call_name<>n.call_name
ORDER BY b.call_name;
