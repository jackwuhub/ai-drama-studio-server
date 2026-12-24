-- The offering category stays stable. Only the current, locked configuration
-- can authorize the other image mode; snapshot/price/quote guards remain intact.
CREATE OR REPLACE FUNCTION public.check_current_model_job() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
    q public.quotes%ROWTYPE;
    doc jsonb := NEW.model_billing_snapshot;
    admission jsonb;
BEGIN
    IF TG_OP='UPDATE' THEN
        IF (OLD.model_billing_snapshot IS NOT NULL OR doc IS NOT NULL)
           AND ROW(NEW.model_billing_snapshot,NEW.price_version_id,NEW.offering_id,NEW.quote_id)
               IS DISTINCT FROM ROW(OLD.model_billing_snapshot,OLD.price_version_id,OLD.offering_id,OLD.quote_id)
        THEN RAISE EXCEPTION 'job model snapshot is immutable'; END IF;
        RETURN NEW;
    END IF;
    IF doc IS NULL THEN RETURN NEW; END IF;
    SELECT c.* INTO cfg FROM public.model_current_configurations c
    JOIN public.model_offerings o ON o.id=c.offering_id
    WHERE c.offering_id=NEW.offering_id AND o.status='published'
      AND CASE WHEN o.capability IN ('image_generation','image_edit') AND c.execution_constraints ? 'platform_image_modes'
          THEN NEW.capability IN ('image_generation','image_edit') AND (c.execution_constraints->'platform_image_modes') ? NEW.capability
          ELSE o.capability=NEW.capability END
      AND o.published_at<=statement_timestamp()
    FOR SHARE OF o,c;
    admission := jsonb_build_object('config_token',cfg.config_token,'max_points',cfg.max_points);
    IF NOT FOUND OR cfg.public_price_rule IS NULL OR (cfg.execution_constraints->>'publication_only')='true'
       OR ((NEW.price_version_id IS NULL OR doc IS DISTINCT FROM admission)
           AND doc IS DISTINCT FROM (admission || jsonb_build_object('billing_unit',cfg.billing_unit,
                'pricing_rule',cfg.pricing_rule,'upstream_reference',cfg.upstream_reference)))
    THEN RAISE EXCEPTION 'job model snapshot requires matching current configuration'; END IF;
    IF NEW.quote_id IS NOT NULL THEN
        SELECT * INTO q FROM public.quotes WHERE id=NEW.quote_id FOR SHARE;
        IF NOT FOUND OR q.consumed_at IS NULL OR q.offering_id IS DISTINCT FROM NEW.offering_id
           OR q.user_id IS DISTINCT FROM NEW.user_id OR q.api_key_id IS DISTINCT FROM NEW.api_key_id
           OR q.model_quote_snapshot->>'config_token' IS DISTINCT FROM cfg.config_token::text
        THEN RAISE EXCEPTION 'job model snapshot requires a matching consumed quote'; END IF;
    END IF;
    RETURN NEW;
END $$;
