-- Preserve every existing name and its canonical/alias relationship while
-- switching the binding itself to the offering UUID.
DROP TRIGGER model_public_call_name_on_publication ON public.model_offerings;
DROP FUNCTION public.assign_model_public_call_name_on_publication();
DROP FUNCTION public.allocate_model_public_call_name(text,text);
DROP TABLE public.model_public_call_name_allocator;

ALTER TABLE public.model_public_call_names ADD COLUMN offering_id uuid
    REFERENCES public.model_offerings(id) ON DELETE RESTRICT;
ALTER TABLE public.model_public_call_names ADD COLUMN is_primary boolean NOT NULL DEFAULT false;
UPDATE public.model_public_call_names n SET offering_id=o.id FROM public.model_offerings o
WHERE o.public_model_id=n.model_id;
UPDATE public.model_public_call_names n SET is_primary=true
FROM (SELECT DISTINCT ON (offering_id) call_name FROM public.model_public_call_names
      ORDER BY offering_id,ordinal DESC) p WHERE n.call_name=p.call_name;
ALTER TABLE public.model_public_call_names ALTER COLUMN offering_id SET NOT NULL,
    DROP COLUMN base_name, DROP COLUMN ordinal, DROP COLUMN model_id;
CREATE UNIQUE INDEX model_public_call_names_primary_offering_idx
    ON public.model_public_call_names(offering_id) WHERE is_primary;
CREATE INDEX model_public_call_names_offering_idx ON public.model_public_call_names(offering_id);
CREATE INDEX model_offerings_channel_model_lookup_idx ON public.model_offerings(channel_scope,upstream_model_id);
CREATE INDEX model_offerings_retired_restore_idx ON public.model_offerings
    (channel_scope,upstream_model_id,updated_at DESC,created_at DESC,id) WHERE status='retired';

CREATE OR REPLACE FUNCTION public.model_public_call_name(internal_id text) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE((SELECT n.call_name FROM public.model_offerings o
        JOIN public.model_public_call_names n ON n.offering_id=o.id AND n.is_primary
        WHERE o.public_model_id=$1),$1);
$$;

CREATE OR REPLACE FUNCTION public.resolve_model_public_call_name(input text) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE((SELECT o.public_model_id::text FROM public.model_offerings o WHERE o.public_model_id=$1),
        (SELECT o.public_model_id::text FROM public.model_public_call_names n
        JOIN public.model_offerings o ON o.id=n.offering_id WHERE n.call_name=$1),$1);
$$;

CREATE FUNCTION public.allocate_saved_model_call_name(target uuid, allow_reuse boolean DEFAULT true) RETURNS text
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

    -- Keep recognizable CJK product names (notably the two video upscalers).
    -- Only the collision suffix is required to be ASCII. Bound the base by
    -- bytes so a non-ASCII product cannot exceed the API identifier limit.
    base := btrim(regexp_replace(lower(regexp_replace(model.upstream_model_id, '^.*[/\\:]' COLLATE "C", '') COLLATE "C"),
        '[^a-z0-9._㐀-鿿-]+' COLLATE "C", '-', 'g'), '-.');
    WHILE octet_length(base)>128 LOOP base := left(base,-1); END LOOP;
    base := rtrim(base, '-.');
    IF base = '' THEN base := 'model'; END IF;
    IF base COLLATE "C" ~ '^(mdl[-_]|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$)' THEN base := 'model-' || base; END IF;
    WHILE octet_length(base)>128 LOOP base := left(base,-1); END LOOP;

    LOOP
        candidate := base || CASE WHEN suffix=0 THEN '' ELSE '-backup-' || CASE WHEN suffix<10 THEN '0' ELSE '' END || suffix::text END;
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

-- Fill names for already-saved formal models, without reusing any old binding.
DO $$ DECLARE target uuid;
BEGIN
    FOR target IN SELECT o.id FROM public.model_offerings o
        JOIN public.model_current_configurations c ON c.offering_id=o.id
        WHERE o.status<>'retired' ORDER BY o.created_at,o.id
    LOOP
        PERFORM public.allocate_saved_model_call_name(target,false);
    END LOOP;
END $$;

CREATE FUNCTION public.assign_model_name_on_configuration_save() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    PERFORM public.allocate_saved_model_call_name(NEW.offering_id);
    RETURN NEW;
END $$;
CREATE TRIGGER model_name_on_configuration_save AFTER INSERT ON public.model_current_configurations
    FOR EACH ROW EXECUTE FUNCTION public.assign_model_name_on_configuration_save();
REVOKE EXECUTE ON FUNCTION public.allocate_saved_model_call_name(uuid,boolean) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION public.assign_model_name_on_configuration_save() FROM PUBLIC;

COMMENT ON TABLE public.model_public_call_names IS 'Exact API names mapped to offerings. A saved offering keeps its primary name until that name is reclaimed after removal.';
