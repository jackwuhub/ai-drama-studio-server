-- Encapsulate old identifiers used to verify existing history. These helpers
-- never resolve mutable call names and do not grant publication or access.
CREATE FUNCTION public.offering_legacy_model_key(offering uuid) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT COALESCE(o.public_model_id::text, o.id::text) FROM public.model_offerings o WHERE o.id=$1
$$;

CREATE FUNCTION public.offering_id_for_legacy_model_key(model_key text) RETURNS uuid
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT CASE WHEN $1 ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
        THEN (SELECT o.id FROM public.model_offerings o WHERE o.id=$1::uuid)
        ELSE (SELECT o.id FROM public.model_offerings o WHERE o.public_model_id=$1)
    END
$$;

COMMENT ON FUNCTION public.offering_legacy_model_key(uuid) IS 'Compatibility/audit key from a trusted offering UUID; not a public model name.';
COMMENT ON FUNCTION public.offering_id_for_legacy_model_key(text) IS 'Exact internal compatibility lookup. Public requests must resolve the registered calling name.';
