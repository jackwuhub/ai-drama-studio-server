-- Deploy the compact-aware job, wallet, reporting and worker readers before
-- enabling writes against migration 77. Historical evidence is not rewritten.
-- Only jobs with an immutable price link may omit the duplicate price terms.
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
    WHERE c.offering_id=NEW.offering_id AND o.status='published' AND o.capability=NEW.capability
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

CREATE OR REPLACE FUNCTION public.check_snapshot_job_price_link() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.model_current_configurations c JOIN public.price_versions p
        ON p.offering_id=c.offering_id AND p.id=c.price_version_id
        WHERE c.offering_id=NEW.offering_id AND c.price_version_id=NEW.price_version_id
          AND p.effective_at<=NEW.created_at AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND p.currency_or_unit='points' AND p.billing_unit=c.billing_unit AND p.pricing_rule=c.pricing_rule
          AND p.upstream_reference=c.upstream_reference
          AND p.verified_channel_scope IS NOT DISTINCT FROM c.verified_channel_scope)
       OR (NEW.quote_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.quotes q WHERE q.id=NEW.quote_id
            AND q.price_version_id IS NOT NULL AND q.price_version_id<>NEW.price_version_id))
    THEN RAISE EXCEPTION 'job price link must match the admitted model price' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;

COMMENT ON COLUMN public.generation_jobs.model_billing_snapshot IS
    '接单证据：配置标记与计费上限；仅无价格版本引用的任务依赖其中的售价与来源。保留早期完整快照。';
