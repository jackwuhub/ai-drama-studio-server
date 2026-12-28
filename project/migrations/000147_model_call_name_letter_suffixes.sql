-- Allocate collision names using letters. Existing bindings remain intact until the explicit refresh.
CREATE FUNCTION public.model_call_name_base(input text) RETURNS text
LANGUAGE plpgsql IMMUTABLE STRICT SET search_path = pg_catalog AS $$
DECLARE base text;
BEGIN
    -- Keep recognizable CJK product names (notably the two video upscalers).
    -- Only the collision suffix is required to be ASCII. Bound the base by
    -- bytes so a non-ASCII product cannot exceed the API identifier limit.
    base := btrim(regexp_replace(lower(regexp_replace(input, '^.*[/\\:]' COLLATE "C", '') COLLATE "C"),
        '[^a-z0-9._㐀-鿿-]+' COLLATE "C", '-', 'g'), '-.');
    WHILE octet_length(base)>128 LOOP base := left(base,-1); END LOOP;
    base := rtrim(base, '-.');
    IF base = '' THEN base := 'model'; END IF;
    IF base COLLATE "C" ~ '^(mdl[-_]|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$)' THEN base := 'model-' || base; END IF;
    WHILE octet_length(base)>128 LOOP base := left(base,-1); END LOOP;

    RETURN base;
END $$;

-- Collision suffixes are z, x, w, ... a, then z2, x2, ... .
CREATE FUNCTION public.model_call_name_suffix(ordinal_number bigint) RETURNS text
LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog AS $$
    SELECT '-' || substr('zxwvutsrqponmlkjihgfedcba', ((ordinal_number-1)%25+1)::integer, 1)
      || CASE WHEN ordinal_number>25 THEN ((ordinal_number-1)/25+1)::text ELSE '' END
    WHERE ordinal_number>0
$$;

CREATE OR REPLACE FUNCTION public.allocate_saved_model_call_name(target uuid, allow_reuse boolean DEFAULT true) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE
    model public.model_offerings%ROWTYPE;
    base text;
    candidate text;
    assigned text;
    candidate_owner uuid;
    suffix bigint := 0;
BEGIN
    SELECT * INTO STRICT model FROM public.model_offerings WHERE id=target FOR UPDATE;
    SELECT n.call_name INTO assigned FROM public.model_public_call_names n
      WHERE n.offering_id=target AND n.is_primary;
    IF FOUND THEN RETURN assigned; END IF;

    base := public.model_call_name_base(model.upstream_model_id);

    LOOP
        candidate := base || CASE WHEN suffix=0 THEN '' ELSE public.model_call_name_suffix(suffix) END;
        suffix := suffix + 1;
        -- An old alias of the target is safe to promote if its primary name
        -- was reclaimed. Never turn another active model's name into an alias.
        SELECT n.offering_id INTO candidate_owner FROM public.model_public_call_names n WHERE n.call_name=candidate;
        IF FOUND THEN
            IF candidate_owner <> target THEN
                IF NOT allow_reuse THEN CONTINUE; END IF;
                PERFORM 1 FROM public.model_offerings o WHERE o.id=candidate_owner AND o.status='retired'
                    AND o.upstream_model_id=model.upstream_model_id FOR UPDATE;
                IF NOT FOUND THEN CONTINUE; END IF;
            END IF;
            UPDATE public.model_public_call_names SET offering_id=target, is_primary=true
              WHERE call_name=candidate AND offering_id=candidate_owner RETURNING call_name INTO assigned;
            IF FOUND THEN RETURN assigned; END IF;
            suffix := suffix - 1;
            CONTINUE;
        END IF;

        INSERT INTO public.model_public_call_names (call_name,offering_id,is_primary)
        VALUES (candidate,target,true)
        ON CONFLICT (call_name) DO NOTHING RETURNING call_name INTO assigned;
        IF FOUND THEN RETURN assigned; END IF;
        -- Concurrent insertion won; re-check this exact candidate before skipping it.
        suffix := suffix - 1;
    END LOOP;
END $$;

