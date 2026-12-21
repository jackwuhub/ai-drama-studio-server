-- Preserve the exact historical replay/review key on the owning row. A new
-- offering has no second key; UUID is its sole identity. No business table
-- or association is created, and previously written mdl keys never move.
ALTER TABLE public.model_offerings RENAME COLUMN public_model_id TO historical_model_key;
ALTER TABLE public.model_offerings ALTER COLUMN historical_model_key DROP NOT NULL;

CREATE OR REPLACE FUNCTION public.offering_legacy_model_key(offering uuid) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE(o.historical_model_key::text,o.id::text) FROM public.model_offerings o WHERE o.id=$1
$$;
CREATE OR REPLACE FUNCTION public.offering_id_for_legacy_model_key(model_key text) RETURNS uuid
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT CASE WHEN $1 ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
        THEN (SELECT o.id FROM public.model_offerings o WHERE o.id=$1::uuid)
        ELSE (SELECT o.id FROM public.model_offerings o WHERE o.historical_model_key=$1)
    END
$$;

DO $$
DECLARE proc regprocedure; original text; amended text;
BEGIN
    FOREACH proc IN ARRAY ARRAY[
        'public.guard_model_channel_identity()'::regprocedure,
        'public.guard_model_configuration_identity()'::regprocedure,
        'public.enforce_model_publication_review()'::regprocedure,
        'public.model_public_call_name(text)'::regprocedure,
        'public.resolve_model_public_call_name(text)'::regprocedure
    ] LOOP
        original := pg_get_functiondef(proc);
        amended := regexp_replace(original,'\mpublic_model_id\M','historical_model_key','g');
        IF amended=original THEN RAISE EXCEPTION 'historical model key reference not found: %', proc; END IF;
        IF proc='public.guard_model_configuration_identity()'::regprocedure THEN
            amended := replace(amended,'o.historical_model_key=NEW.model_id',
                '(public.offering_legacy_model_key(o.id)=NEW.model_id OR o.id::text=NEW.model_id)');
        ELSIF proc='public.guard_model_channel_identity()'::regprocedure THEN
            amended := replace(amended, 'IF OLD.channel_scope IS NOT NULL AND (',
                'IF NEW.historical_model_key IS DISTINCT FROM OLD.historical_model_key OR (OLD.channel_scope IS NOT NULL AND (');
            amended := replace(amended, E'        ) THEN\n            RAISE EXCEPTION', E'        )) THEN\n            RAISE EXCEPTION');
        END IF;
        EXECUTE amended;
    END LOOP;
END $$;

-- Disable only the two compatibility guards whose evidence has already been
-- checked (UUID itself is unchanged); keep current publication checks active.
ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_channel_identity;
ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_publication_review_gate;
UPDATE public.model_offerings SET historical_model_key=NULL WHERE historical_model_key=id::text;
ALTER TABLE public.model_offerings ENABLE TRIGGER model_offerings_publication_review_gate;
ALTER TABLE public.model_offerings ENABLE TRIGGER model_offerings_channel_identity;

COMMENT ON COLUMN public.model_offerings.historical_model_key IS
    '兼容已保存的旧请求指纹和审核证据，不作路由键。新正式模型只保存 offering UUID。';
