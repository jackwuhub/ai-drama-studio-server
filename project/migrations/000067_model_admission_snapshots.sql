-- An admission snapshot belongs to one quote or task. Re-saving a model does
-- not write an admission snapshot. Legacy foreign keys still protect all old
-- task / quote evidence, and the two provenance paths are mutually exclusive.
ALTER TABLE public.quotes
    ALTER COLUMN price_version_id DROP NOT NULL,
    ADD COLUMN model_quote_snapshot jsonb,
    ADD CONSTRAINT quotes_model_price_provenance CHECK (
        num_nonnulls(price_version_id, model_quote_snapshot)=1);

ALTER TABLE public.generation_jobs
    ALTER COLUMN price_version_id DROP NOT NULL,
    ADD COLUMN model_billing_snapshot jsonb,
    ADD CONSTRAINT generation_jobs_model_price_provenance CHECK (
        num_nonnulls(price_version_id, model_billing_snapshot)=1);

COMMENT ON COLUMN public.quotes.model_quote_snapshot IS
    '报价提交时的模型配置校验标记、售价和有限用量依据；仅用于验价，不是模型配置历史。';
COMMENT ON COLUMN public.generation_jobs.model_billing_snapshot IS
    '任务接单时冻结的计费单位、计算规则、来源和上限；后续结算不得读取当前模型售价。';

CREATE FUNCTION public.check_current_model_quote() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
    doc jsonb := NEW.model_quote_snapshot;
    dim text;
    expected numeric;
    maximum numeric;
    has_usage boolean := false;
BEGIN
    IF doc IS NULL THEN RETURN NEW; END IF;
    SELECT c.* INTO cfg FROM public.model_current_configurations c
    JOIN public.model_offerings o ON o.id=c.offering_id
    WHERE c.offering_id=NEW.offering_id AND o.status='published' AND o.published_at<=statement_timestamp()
    FOR SHARE OF o,c;
    IF NOT FOUND OR NOT NEW.evidence_eligible OR cfg.public_price_rule IS NULL
       OR cfg.max_points IS NULL OR NEW.max_points>cfg.max_points
       OR (cfg.execution_constraints->>'publication_only')='true'
       OR cfg.billing_unit NOT IN ('request','image','second','token')
       OR jsonb_typeof(doc) IS DISTINCT FROM 'object'
       OR doc->>'config_token' IS DISTINCT FROM cfg.config_token::text
       OR doc->'pricing_rule' IS DISTINCT FROM cfg.pricing_rule
       OR COALESCE(doc->>'parameters_fingerprint','') !~ '^[0-9a-f]{64}$'
       OR jsonb_typeof(doc->'expected_usage') IS DISTINCT FROM 'object'
       OR jsonb_typeof(doc->'maximum_usage') IS DISTINCT FROM 'object'
    THEN RAISE EXCEPTION 'current model quote requires matching bounded configuration'; END IF;
    IF (SELECT count(*) FROM jsonb_object_keys(doc->'expected_usage'))<>7
       OR (SELECT count(*) FROM jsonb_object_keys(doc->'maximum_usage'))<>7
    THEN RAISE EXCEPTION 'invalid current model quote usage dimensions'; END IF;
    FOREACH dim IN ARRAY ARRAY['requests','images','seconds','uncached_input','output','cache_read','cache_write'] LOOP
        IF jsonb_typeof(doc->'expected_usage'->dim) IS DISTINCT FROM 'number'
           OR jsonb_typeof(doc->'maximum_usage'->dim) IS DISTINCT FROM 'number'
           OR COALESCE(doc->'expected_usage'->>dim,'') !~ '^(0|[1-9][0-9]*)$'
           OR COALESCE(doc->'maximum_usage'->>dim,'') !~ '^(0|[1-9][0-9]*)$'
        THEN RAISE EXCEPTION 'invalid current model quote usage dimension'; END IF;
        expected := (doc->'expected_usage'->>dim)::numeric;
        maximum := (doc->'maximum_usage'->>dim)::numeric;
        IF expected>maximum OR maximum>18446744073709551615
           OR (maximum>0 AND ((cfg.billing_unit='request' AND dim<>'requests')
                          OR (cfg.billing_unit='image' AND dim<>'images')
                          OR (cfg.billing_unit='second' AND dim<>'seconds')
                          OR (cfg.billing_unit='token' AND dim IN ('requests','images','seconds'))))
        THEN RAISE EXCEPTION 'current model quote usage exceeds bounds'; END IF;
        has_usage := has_usage OR maximum>0;
    END LOOP;
    IF NOT has_usage THEN RAISE EXCEPTION 'zero maximum usage cannot authorize a call'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER quotes_check_current_model BEFORE INSERT ON public.quotes
    FOR EACH ROW EXECUTE FUNCTION public.check_current_model_quote();

CREATE FUNCTION public.freeze_current_model_quote() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.model_quote_snapshot IS DISTINCT FROM OLD.model_quote_snapshot
    THEN RAISE EXCEPTION 'quote model snapshot is immutable'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER quotes_current_model_immutable BEFORE UPDATE ON public.quotes
    FOR EACH ROW EXECUTE FUNCTION public.freeze_current_model_quote();

CREATE FUNCTION public.check_current_model_job() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
    q public.quotes%ROWTYPE;
    doc jsonb := NEW.model_billing_snapshot;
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
    IF NOT FOUND OR cfg.public_price_rule IS NULL OR (cfg.execution_constraints->>'publication_only')='true'
       OR doc IS DISTINCT FROM jsonb_build_object('config_token',cfg.config_token, 'billing_unit',cfg.billing_unit,
           'pricing_rule',cfg.pricing_rule, 'upstream_reference',cfg.upstream_reference, 'max_points',cfg.max_points)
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

CREATE TRIGGER generation_jobs_current_model_evidence BEFORE INSERT OR UPDATE ON public.generation_jobs
    FOR EACH ROW EXECUTE FUNCTION public.check_current_model_job();

CREATE FUNCTION public.check_current_model_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cfg public.model_current_configurations%ROWTYPE;
    j public.generation_jobs%ROWTYPE;
    o public.model_offerings%ROWTYPE;
    source_scope text;
BEGIN
    IF TG_OP='UPDATE' THEN
        IF ROW(NEW.job_id,NEW.sequence_no,NEW.credential_scope,NEW.upstream_model_id,
               NEW.request_fingerprint,NEW.dispatch_review_id,NEW.dispatch_activation_id,
               NEW.dispatch_constraints,NEW.dispatch_pricing)
            IS DISTINCT FROM ROW(OLD.job_id,OLD.sequence_no,OLD.credential_scope,OLD.upstream_model_id,
               OLD.request_fingerprint,OLD.dispatch_review_id,OLD.dispatch_activation_id,
               OLD.dispatch_constraints,OLD.dispatch_pricing)
           AND EXISTS (SELECT 1 FROM public.generation_jobs
               WHERE id IN (OLD.job_id,NEW.job_id) AND model_billing_snapshot IS NOT NULL)
        THEN RAISE EXCEPTION 'job dispatch model snapshot is immutable'; END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO j FROM public.generation_jobs WHERE id=NEW.job_id;
    IF NOT FOUND OR j.model_billing_snapshot IS NULL THEN RETURN NEW; END IF;
    SELECT * INTO o FROM public.model_offerings WHERE id=j.offering_id AND status='published' FOR SHARE;
    SELECT * INTO cfg FROM public.model_current_configurations WHERE offering_id=o.id FOR SHARE;
    SELECT r.source_scope INTO source_scope FROM public.model_source_receipts r
        WHERE r.id=o.upstream_snapshot_id AND r.fetch_status='succeeded';
    IF cfg.config_token IS NULL OR source_scope IS NULL
       OR NEW.dispatch_review_id IS NOT NULL OR NEW.dispatch_activation_id IS NOT NULL
       OR j.model_billing_snapshot->>'config_token' IS DISTINCT FROM cfg.config_token::text
       OR NEW.dispatch_constraints IS DISTINCT FROM cfg.execution_constraints
       OR NEW.dispatch_pricing IS DISTINCT FROM cfg.upstream_reference->'upstream_spec'
       OR NEW.credential_scope IS DISTINCT FROM COALESCE(o.channel_scope,source_scope)
       OR NEW.upstream_model_id IS DISTINCT FROM o.upstream_model_id
       OR NEW.request_fingerprint IS DISTINCT FROM j.request_fingerprint
    THEN RAISE EXCEPTION 'job dispatch must agree with its admitted model configuration'; END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER upstream_calls_current_model_evidence BEFORE INSERT OR UPDATE ON public.upstream_calls
    FOR EACH ROW EXECUTE FUNCTION public.check_current_model_dispatch();
