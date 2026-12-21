-- Compatibility phase only. Do not insert synthetic price_versions: the old
-- active/latest/group selectors would see them even if they had a new marker.
-- Reuse existing versions only when all available price evidence agrees. The
-- pre-cutover writer and historical JSON readers continue to work unchanged.
ALTER TABLE public.price_versions ADD CONSTRAINT price_versions_offering_id_key
    UNIQUE (offering_id, id);

ALTER TABLE public.model_current_configurations
    ADD COLUMN price_version_id uuid,
    ADD CONSTRAINT model_current_configuration_price_fk
        FOREIGN KEY (offering_id, price_version_id)
        REFERENCES public.price_versions (offering_id, id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE public.generation_jobs
    DROP CONSTRAINT generation_jobs_model_price_provenance,
    ADD CONSTRAINT generation_jobs_model_price_provenance
        CHECK (num_nonnulls(price_version_id, model_billing_snapshot) >= 1);

-- The old single-column FK remains. Enforce the offering on new and changed
-- links without assuming that all pre-existing price-only jobs had that guard.
ALTER TABLE public.generation_jobs ADD CONSTRAINT generation_jobs_offering_price_fk
    FOREIGN KEY (offering_id, price_version_id)
    REFERENCES public.price_versions (offering_id, id) ON DELETE RESTRICT NOT VALID;

-- The active slot is unique. Do not choose a retired/future version for a
-- mutable configuration even when its price payload happens to be identical.
UPDATE public.model_current_configurations c SET price_version_id=p.id
FROM public.price_versions p
WHERE p.offering_id=c.offering_id AND p.retired_at IS NULL
  AND p.effective_at<=statement_timestamp() AND p.currency_or_unit='points'
  AND p.billing_unit=c.billing_unit AND p.pricing_rule=c.pricing_rule
  AND p.upstream_reference=c.upstream_reference
  AND p.verified_channel_scope IS NOT DISTINCT FROM c.verified_channel_scope;

-- Older writers replace the price fields without setting the new pointer.
-- Preserve a usable pointer on non-price edits; clear it on a price change
-- rather than leaving a stale link or rejecting the old writer.
CREATE FUNCTION public.check_current_model_price_link() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.price_version_id IS NOT DISTINCT FROM OLD.price_version_id THEN
            IF ROW(NEW.billing_unit,NEW.pricing_rule,NEW.upstream_reference,NEW.verified_channel_scope)
               IS DISTINCT FROM ROW(OLD.billing_unit,OLD.pricing_rule,OLD.upstream_reference,OLD.verified_channel_scope)
            THEN NEW.price_version_id := NULL; END IF;
        END IF;
    END IF;
    IF NEW.price_version_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM public.price_versions p
        WHERE p.id=NEW.price_version_id AND p.offering_id=NEW.offering_id
          AND p.retired_at IS NULL AND p.effective_at<=statement_timestamp() AND p.currency_or_unit='points'
          AND p.billing_unit=NEW.billing_unit AND p.pricing_rule=NEW.pricing_rule
          AND p.upstream_reference=NEW.upstream_reference
          AND p.verified_channel_scope IS NOT DISTINCT FROM NEW.verified_channel_scope
    ) THEN
        IF TG_OP='UPDATE' THEN
            IF NEW.price_version_id=OLD.price_version_id AND NEW.offering_id=OLD.offering_id THEN
                NEW.price_version_id := NULL;
                RETURN NEW;
            END IF;
        END IF;
        RAISE EXCEPTION 'current model price link must match the active price version' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_current_configuration_price_link BEFORE INSERT OR UPDATE OF
    price_version_id, offering_id, billing_unit, pricing_rule, upstream_reference, verified_channel_scope
    ON public.model_current_configurations FOR EACH ROW EXECUTE FUNCTION public.check_current_model_price_link();

-- Link a snapshot job only where one version already existed and was effective
-- with exactly the frozen terms. The link identifies equivalent price evidence;
-- it does not claim the pre-cutover job read this version to admit the task.
-- The one-time backfill runs with an exclusive table lock (held by the ALTER
-- above). Disable only the trigger that freezes the pre-existing NULL field,
-- then restore it within the same migration transaction.
ALTER TABLE public.generation_jobs DISABLE TRIGGER generation_jobs_current_model_evidence;

WITH exact_matches AS (
    SELECT j.id AS job_id, p.id AS price_id, count(*) OVER (PARTITION BY j.id) AS matches
    FROM public.generation_jobs j
    JOIN public.price_versions p ON p.offering_id=j.offering_id
      AND p.currency_or_unit='points' AND p.created_at<=j.created_at AND p.effective_at<=j.created_at
      AND (p.retired_at IS NULL OR p.retired_at>j.created_at)
      AND p.billing_unit=j.model_billing_snapshot->>'billing_unit'
      AND p.pricing_rule=j.model_billing_snapshot->'pricing_rule'
      AND p.upstream_reference=j.model_billing_snapshot->'upstream_reference'
    WHERE j.price_version_id IS NULL AND j.model_billing_snapshot IS NOT NULL
)
UPDATE public.generation_jobs j SET price_version_id=m.price_id
FROM exact_matches m WHERE j.id=m.job_id AND m.matches=1;

ALTER TABLE public.generation_jobs ENABLE TRIGGER generation_jobs_current_model_evidence;

-- Future dual-form writers must supply exactly the terms frozen by the JSON.
-- The existing admission/quote/dispatch checks and snapshot immutability still
-- apply; having a price link alone never makes a job current-config admission.
CREATE FUNCTION public.check_snapshot_job_price_link() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM public.price_versions p
        WHERE p.id=NEW.price_version_id AND p.offering_id=NEW.offering_id
          AND p.currency_or_unit='points' AND p.created_at<=NEW.created_at AND p.effective_at<=NEW.created_at
          AND (p.retired_at IS NULL OR p.retired_at>NEW.created_at)
          AND p.billing_unit=NEW.model_billing_snapshot->>'billing_unit'
          AND p.pricing_rule=NEW.model_billing_snapshot->'pricing_rule'
          AND p.upstream_reference=NEW.model_billing_snapshot->'upstream_reference'
    ) THEN RAISE EXCEPTION 'job price link must match its admitted billing terms' USING ERRCODE='23514'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER generation_jobs_snapshot_price_link BEFORE INSERT ON public.generation_jobs
    FOR EACH ROW WHEN (NEW.price_version_id IS NOT NULL AND NEW.model_billing_snapshot IS NOT NULL)
    EXECUTE FUNCTION public.check_snapshot_job_price_link();

COMMENT ON COLUMN public.model_current_configurations.price_version_id IS
    '当前完整售价匹配的不可变版本；兼容期旧写入或没有可证明匹配时为空。';
COMMENT ON COLUMN public.generation_jobs.price_version_id IS
    '任务不可变售价版本；兼容旧快照，可与原始计费快照共存，未经证明的快照任务不补引用。';
COMMENT ON COLUMN public.quotes.model_quote_snapshot IS
    '报价原始配置标记、规则、用量与参数指纹；缺少完整上游来源，兼容期不回填价格引用。';
