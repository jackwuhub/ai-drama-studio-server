-- A platform declaration identifies a route without asserting that a supplier
-- catalog contains it. Existing receipts and price versions remain immutable.
DO $$
DECLARE original text; updated text;
BEGIN
    original := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(original,
        $anchor$OR EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots u
                CROSS JOIN LATERAL$anchor$,
        $replacement$OR (s.catalog_version='platform-owned-v1'
                AND NEW.upstream_reference->'upstream_spec'=jsonb_build_object('model_name',o.upstream_model_id))
            OR EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots u
                CROSS JOIN LATERAL$replacement$);
    IF updated=original THEN RAISE EXCEPTION 'platform price origin anchor missing'; END IF;
    EXECUTE updated;
END $$;

DO $$
DECLARE original text; updated text;
BEGIN
    original := pg_get_functiondef('public.valid_xiaoxiao_catalog_price(text,text,jsonb)'::regprocedure);
    updated := replace(original,
        $anchor$WHEN capability='text' AND unit='token' THEN$anchor$,
        $replacement$WHEN capability='text' AND unit='request' THEN ARRAY['per_request']
        WHEN capability='text' AND unit='token' THEN$replacement$);
    IF updated=original THEN RAISE EXCEPTION 'platform text price anchor missing'; END IF;
    EXECUTE updated;
END $$;
