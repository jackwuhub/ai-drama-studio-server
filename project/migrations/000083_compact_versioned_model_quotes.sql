-- Linked quotes can omit the duplicate billing rule. Keep the original
-- quote's config token, bounded usage, parameter fingerprint and expiry.
CREATE OR REPLACE FUNCTION public.check_snapshot_quote_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.model_current_configurations c JOIN public.price_versions p
        ON p.offering_id=c.offering_id AND p.id=c.price_version_id
        WHERE c.offering_id=NEW.offering_id AND c.price_version_id=NEW.price_version_id
          AND p.effective_at<=NEW.created_at AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND (NOT (NEW.model_quote_snapshot ? 'pricing_rule') OR p.pricing_rule=NEW.model_quote_snapshot->'pricing_rule'))
    THEN RAISE EXCEPTION 'quote price link must match the admitted model price' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;

DO $$
DECLARE original text; amended text;
BEGIN
    original := pg_get_functiondef('public.check_current_model_quote()'::regprocedure);
    amended := replace(original, 'OR doc->''pricing_rule'' IS DISTINCT FROM cfg.pricing_rule',
        'OR ((NEW.price_version_id IS NULL OR doc ? ''pricing_rule'') AND doc->''pricing_rule'' IS DISTINCT FROM cfg.pricing_rule)');
    IF amended=original THEN RAISE EXCEPTION 'current quote price guard not found'; END IF;
    EXECUTE amended;
END $$;
