-- The public call name is an API label, not a replacement for the internal
-- model ID. A published name is reserved indefinitely, including as an alias.
LOCK TABLE public.model_offerings IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE public.model_public_call_names (
    call_name text COLLATE "C" PRIMARY KEY,
    model_id varchar(160) NOT NULL REFERENCES public.model_offerings(public_model_id) ON DELETE RESTRICT,
    base_name text COLLATE "C" NOT NULL,
    ordinal bigint NOT NULL CHECK (ordinal >= 0),
    UNIQUE (base_name, ordinal),
    UNIQUE (model_id, ordinal),
    CHECK (octet_length(call_name) BETWEEN 1 AND 160)
);

-- Different bases can still contend for the same literal name. Serialize new
-- allocations (not reads or routine updates) across the whole namespace. A
-- real row update also detects stale snapshots at higher isolation levels.
CREATE TABLE public.model_public_call_name_allocator (
    singleton boolean PRIMARY KEY CHECK (singleton)
);
INSERT INTO public.model_public_call_name_allocator VALUES (true);

CREATE FUNCTION public.allocate_model_public_call_name(internal_id text, upstream_id text) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
DECLARE
    base text;
    stem text;
    first_model_id text;
    next_ordinal bigint;
    alternative bigint := 0;
    candidate text;
BEGIN
    IF EXISTS (SELECT 1 FROM public.model_public_call_names WHERE model_id=internal_id) THEN RETURN; END IF;

    UPDATE public.model_public_call_name_allocator SET singleton=true WHERE singleton;
    IF EXISTS (SELECT 1 FROM public.model_public_call_names WHERE model_id=internal_id) THEN RETURN; END IF;

    -- Use the upstream product's leaf name, never the channel/credential
    -- scope. Preserve versions, resolution suffixes and established CJK names.
    base := btrim(regexp_replace(lower(regexp_replace(upstream_id, '^.*[/\\:]' COLLATE "C", '') COLLATE "C"),
        '[^a-z0-9.㐀-鿿]+' COLLATE "C", '-', 'g'), '-.');
    IF base = '' THEN base := 'model'; END IF;
    -- Bound by bytes and leave room for a collision marker and bigint ordinal.
    WHILE octet_length(base) > 112 LOOP base := left(base,-1); END LOOP;
    base := rtrim(base, '-.');
    -- Leave generated platform IDs and the first 99 numbered slots available.
    IF base COLLATE "C" ~ '(^mdl-[0-9a-f]{32}$|-[0-9]{2}$)' THEN base := base || '-model'; END IF;

    SELECT n.call_name,n.model_id INTO stem,first_model_id
    FROM public.model_public_call_names n WHERE n.base_name=base AND n.ordinal=0;

    IF NOT FOUND THEN
        stem := base;
        WHILE EXISTS (SELECT 1 FROM public.model_public_call_names n
                      WHERE n.call_name IN (stem,stem||'-01',stem||'-02'))
           OR EXISTS (SELECT 1 FROM public.model_offerings o
                      WHERE o.public_model_id IN (stem,stem||'-01',stem||'-02')) LOOP
            alternative := alternative + 1;
            stem := base || '-m' || alternative::text;
        END LOOP;
        INSERT INTO public.model_public_call_names(call_name,model_id,base_name,ordinal)
        VALUES (stem,internal_id,base,0);
        RETURN;
    END IF;

    SELECT max(n.ordinal) INTO next_ordinal FROM public.model_public_call_names n WHERE n.base_name=base;
    LOOP
        next_ordinal := next_ordinal + 1;
        candidate := stem || CASE WHEN next_ordinal < 10 THEN '-0' ELSE '-' END || next_ordinal::text;
        CONTINUE WHEN EXISTS (SELECT 1 FROM public.model_public_call_names n WHERE n.call_name=candidate)
                   OR EXISTS (SELECT 1 FROM public.model_offerings o WHERE o.public_model_id=candidate);
        IF first_model_id IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM public.model_public_call_names n WHERE n.base_name=base AND n.ordinal>0
        ) THEN
            -- Promote the original model's canonical name without moving or
            -- deleting the unnumbered alias. The second name is atomic with it.
            INSERT INTO public.model_public_call_names(call_name,model_id,base_name,ordinal)
            VALUES (candidate,first_model_id,base,next_ordinal);
            CONTINUE;
        END IF;
        INSERT INTO public.model_public_call_names(call_name,model_id,base_name,ordinal)
        VALUES (candidate,internal_id,base,next_ordinal);
        RETURN;
    END LOOP;
END $$;
REVOKE EXECUTE ON FUNCTION public.allocate_model_public_call_name(text,text) FROM PUBLIC;

DO $$
DECLARE
    model record;
BEGIN
    FOR model IN
        SELECT public_model_id,upstream_model_id FROM public.model_offerings
        WHERE status='published' OR published_at IS NOT NULL
        ORDER BY COALESCE(published_at,created_at),created_at,id
    LOOP
        PERFORM public.allocate_model_public_call_name(model.public_model_id,model.upstream_model_id);
    END LOOP;
END $$;

CREATE FUNCTION public.assign_model_public_call_name_on_publication() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.status='published' OR NEW.published_at IS NOT NULL THEN
        PERFORM public.allocate_model_public_call_name(NEW.public_model_id,NEW.upstream_model_id);
    END IF;
    RETURN NEW;
END $$;
REVOKE EXECUTE ON FUNCTION public.assign_model_public_call_name_on_publication() FROM PUBLIC;

CREATE TRIGGER model_public_call_name_on_publication
AFTER INSERT OR UPDATE OF status,published_at ON public.model_offerings
FOR EACH ROW EXECUTE FUNCTION public.assign_model_public_call_name_on_publication();

CREATE FUNCTION public.model_public_call_name(internal_id text) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE((SELECT n.call_name FROM public.model_public_call_names n
        WHERE n.model_id=$1 ORDER BY n.ordinal DESC LIMIT 1),$1);
$$;

CREATE FUNCTION public.resolve_model_public_call_name(input text) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE((SELECT o.public_model_id::text FROM public.model_offerings o WHERE o.public_model_id=$1),
                    (SELECT n.model_id::text FROM public.model_public_call_names n WHERE n.call_name=$1),$1);
$$;

COMMENT ON TABLE public.model_public_call_names IS 'Permanent public model names. The greatest ordinal per model is canonical; lower ordinals remain aliases.';
COMMENT ON FUNCTION public.resolve_model_public_call_name(text) IS 'Translate an exact public model name to its stable internal ID; eligibility and authorization are separate.';
