-- A statement-priced video can pin per-resolution directory rates solely for
-- provisional quotations. The price rule reserves at the highest selected
-- rate, and settlement continues to use the upstream statement and markup.
CREATE FUNCTION public.valid_xiaoxiao_catalog_video_quote_rates(source jsonb, unit text, rule jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog AS $$
DECLARE
    rates jsonb := source->'xiaoxiao_catalog_video_rates';
    entry record;
    highest numeric := 0;
    rate_count integer := 0;
BEGIN
    IF rates IS NULL THEN
        RETURN true;
    END IF;
    IF source->>'provider' IS DISTINCT FROM 'xiaoxiao' OR source->>'billing_mode' IS DISTINCT FROM 'xiaoxiao_statement'
       OR unit IS DISTINCT FROM 'second' OR NOT public.valid_xiaoxiao_statement_price_source(source)
       OR jsonb_typeof(rates) IS DISTINCT FROM 'object' THEN
        RETURN false;
    END IF;
    FOR entry IN SELECT key, value FROM jsonb_each(rates) LOOP
        IF entry.key !~ '^[1-9][0-9]{2,3}p$|^[124]k$' OR jsonb_typeof(entry.value) IS DISTINCT FROM 'string'
           OR (entry.value #>> '{}') !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN
            RETURN false;
        END IF;
        highest := greatest(highest, (entry.value #>> '{}')::numeric);
        rate_count := rate_count + 1;
    END LOOP;
    IF rate_count NOT BETWEEN 1 AND 32 OR (rule->>'per_second') IS NULL
       OR (rule->>'per_second') !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,6})?$' THEN
        RETURN false;
    END IF;
    RETURN (rule->>'per_second')::numeric = ceil(highest * (1 + (source->>'xiaoxiao_statement_markup_percent')::numeric / 100) * 1000000) / 1000000;
END $$;

DO $$
DECLARE fn text; updated text;
BEGIN
    fn := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(fn, $anchor$IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$anchor$,
        $branch$IF NOT public.valid_xiaoxiao_catalog_video_quote_rates(NEW.upstream_reference, NEW.billing_unit, NEW.pricing_rule) THEN
        RAISE EXCEPTION 'Invalid Xiaoxiao catalog video quote rates' USING ERRCODE='23514';
    END IF;
    IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$branch$);
    IF fn=updated THEN RAISE EXCEPTION 'Xiaoxiao price origin provider guard not found'; END IF;
    fn := replace(updated, $anchor$ARRAY['billing_mode','xiaoxiao_statement_markup_percent']$anchor$,
        $branch$ARRAY['billing_mode','xiaoxiao_statement_markup_percent','xiaoxiao_catalog_video_rates']$branch$);
    IF fn=updated THEN RAISE EXCEPTION 'Xiaoxiao immutable predecessor guard not found'; END IF;
    EXECUTE fn;
END $$;
