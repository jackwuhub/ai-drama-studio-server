-- New statement prices pin an explicit operator percentage on the immutable
-- price version. Legacy prices remain readable and are not rewritten.
CREATE FUNCTION public.valid_xiaoxiao_statement_price_source(source jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path=pg_catalog AS $$
    SELECT COALESCE(CASE WHEN jsonb_typeof(source->'xiaoxiao_statement_markup_percent')='string'
        AND (source->>'xiaoxiao_statement_markup_percent') ~ '^(0|[1-9][0-9]{0,4})(\.[0-9]{0,5}[1-9])?$'
        THEN (source->>'xiaoxiao_statement_markup_percent')::numeric BETWEEN 0 AND 10000 ELSE false END, false)
$$;

DO $$
DECLARE fn text; tmp text; updated text;
BEGIN
    fn := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    tmp := replace(fn, $anchor$IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$anchor$,
        $branch$IF (NEW.upstream_reference->>'billing_mode'='xiaoxiao_statement' OR NEW.upstream_reference ? 'xiaoxiao_statement_markup_percent')
        AND NEW.upstream_reference->>'provider' IS DISTINCT FROM 'xiaoxiao' THEN
        RAISE EXCEPTION 'Xiaoxiao statement price requires Xiaoxiao origin' USING ERRCODE='23514';
    END IF;
    IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$branch$);
    IF tmp=fn THEN RAISE EXCEPTION 'Xiaoxiao price origin provider guard not found'; END IF;
    fn := replace(tmp, $anchor$AND NEW.upstream_reference->>'billing_mode'='response_usage'$anchor$,
        $branch$AND ((NEW.upstream_reference->>'billing_mode'='response_usage' AND NOT (NEW.upstream_reference ? 'xiaoxiao_statement_markup_percent'))
              OR (NEW.upstream_reference->>'billing_mode'='xiaoxiao_statement'
                  AND public.valid_xiaoxiao_statement_price_source(NEW.upstream_reference)))$branch$);
    IF tmp=fn THEN RAISE EXCEPTION 'Xiaoxiao price origin billing guard not found'; END IF;
    updated := replace(fn, $anchor$AND p.billing_unit=NEW.billing_unit AND p.upstream_reference=NEW.upstream_reference)$anchor$,
        $branch$AND p.billing_unit=NEW.billing_unit AND (p.upstream_reference=NEW.upstream_reference
                    OR (NEW.upstream_reference->>'billing_mode'='xiaoxiao_statement'
                        AND p.upstream_reference - ARRAY['billing_mode','xiaoxiao_statement_markup_percent']
                          = NEW.upstream_reference - ARRAY['billing_mode','xiaoxiao_statement_markup_percent'])))$branch$);
    IF updated=fn THEN RAISE EXCEPTION 'Xiaoxiao immutable predecessor guard not found'; END IF;
    EXECUTE updated;
END $$;
