-- No historical quote is promoted: an absent evidence row remains untrusted.
-- Execute only after reviewing production state/backup; never auto-backfill.
-- Old rows get false. Only a new, controlled writer may explicitly opt in at
-- INSERT time; an UPDATE cannot later upgrade any historical quote.
ALTER TABLE public.quotes ADD COLUMN evidence_eligible boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN public.quotes.evidence_eligible IS '默认 false；仅新增受审报价 writer 在插入报价时显式置 true，历史报价不可事后升级。';
CREATE TABLE public.quote_usage_evidence_epoch (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    installed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO public.quote_usage_evidence_epoch(singleton) VALUES (true);
COMMENT ON TABLE public.quote_usage_evidence_epoch IS '第 4 版证据门槛的数据库时间；迁移前创建的报价不得补造可信用量。';

CREATE TABLE public.quote_usage_evidence (
    quote_id uuid PRIMARY KEY REFERENCES public.quotes(id) ON DELETE RESTRICT,
    verification_status varchar(16) NOT NULL DEFAULT 'unverified'
        CHECK (verification_status IN ('unverified','verified')),
    expected_usage jsonb NOT NULL,
    maximum_usage jsonb NOT NULL,
    usage_source varchar(32) NOT NULL CHECK (usage_source IN ('reviewed_contract')),
    source_reference varchar(240) NOT NULL CHECK (nullif(btrim(source_reference), '') IS NOT NULL),
    parameters_fingerprint char(64) NOT NULL CHECK (parameters_fingerprint ~ '^[0-9a-f]{64}$'),
    validated_parameters_snapshot jsonb NOT NULL,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    publication_review_id uuid NOT NULL REFERENCES public.model_publication_reviews(id) ON DELETE RESTRICT,
    reviewed_pricing_rule jsonb NOT NULL,
    verified_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.quote_usage_evidence IS '仅受审报价 writer 可建立的逐维预计/最大用量不可变快照；缺行或未核验一律不可预占。历史报价不得补证。';
COMMENT ON COLUMN public.quote_usage_evidence.verification_status IS '默认 unverified；只有数据库核对后的 verified 快照才可能用于预占，不能仅凭布尔断言。';
COMMENT ON COLUMN public.quote_usage_evidence.expected_usage IS 'pricing.Usage 的七个非负整数字段，逐维不超过 maximum_usage。';
COMMENT ON COLUMN public.quote_usage_evidence.maximum_usage IS '受控契约证明的七维有限最大值，不允许全零或跨单位计费维度。';
COMMENT ON COLUMN public.quote_usage_evidence.usage_source IS '受控用量推导来源；客户端参数和报价积分不是用量证明。';
COMMENT ON COLUMN public.quote_usage_evidence.source_reference IS '脱敏受控契约/推导版本引用，不得含商业密钥或用户素材。';
COMMENT ON COLUMN public.quote_usage_evidence.parameters_fingerprint IS 'writer 对规范化服务端参数计算的 SHA-256；数据库只校验格式和参数快照一致，writer 负责重新计算。';
COMMENT ON COLUMN public.quote_usage_evidence.validated_parameters_snapshot IS '与报价已校验参数完全一致的不可变副本。';
COMMENT ON COLUMN public.quote_usage_evidence.offering_id IS '报价模型副本，写入时与报价和价格版本核对。';
COMMENT ON COLUMN public.quote_usage_evidence.price_version_id IS '报价价格版本副本，写入时与已批准审查关联。';
COMMENT ON COLUMN public.quote_usage_evidence.publication_review_id IS '写入时最新批准且匹配模型/价格的审查记录；拒绝后不可重新用于新任务。';
COMMENT ON COLUMN public.quote_usage_evidence.reviewed_pricing_rule IS '已批准价格规则的不可变副本；积分数须由受审 writer 按规则重算。';
COMMENT ON COLUMN public.quote_usage_evidence.verified_at IS '数据库核对完成时间，不接受客户端回填时间。';

CREATE FUNCTION public.verify_quote_usage_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    q public.quotes%ROWTYPE;
    r public.model_publication_reviews%ROWTYPE;
    p public.price_versions%ROWTYPE;
    o public.model_offerings%ROWTYPE;
    dimension text;
    doc jsonb;
    n numeric;
    m numeric;
    positive boolean := false;
    unit varchar(40);
BEGIN
    -- Serialize with quote consumption and with new review insertion/withdrawal.
    SELECT * INTO q FROM public.quotes WHERE id = NEW.quote_id FOR UPDATE;
    IF NOT FOUND OR NOT q.evidence_eligible
       OR q.consumed_at IS NOT NULL OR q.expires_at <= clock_timestamp()
       OR q.created_at > clock_timestamp()
       OR NOT EXISTS (SELECT 1 FROM public.quote_usage_evidence_epoch WHERE singleton
                     AND q.created_at >= installed_at)
       OR NEW.verification_status <> 'verified'
       OR NEW.usage_source <> 'reviewed_contract'
       OR NEW.validated_parameters_snapshot IS DISTINCT FROM q.validated_parameters
       OR NEW.offering_id IS DISTINCT FROM q.offering_id
       OR NEW.price_version_id IS DISTINCT FROM q.price_version_id
    THEN RAISE EXCEPTION 'quote usage evidence requires a fresh, unconsumed, matching quote'; END IF;

    SELECT * INTO o FROM public.model_offerings WHERE id = q.offering_id FOR SHARE;
    SELECT * INTO p FROM public.price_versions WHERE id = q.price_version_id FOR SHARE;
    SELECT * INTO r FROM public.model_publication_reviews
        WHERE offering_id = q.offering_id ORDER BY reviewed_at DESC, id DESC LIMIT 1;
    IF o.status <> 'published' OR NOT FOUND OR r.id IS DISTINCT FROM NEW.publication_review_id
       OR r.decision <> 'approved' OR r.price_version_id IS DISTINCT FROM p.id
       OR r.reviewed_at > q.created_at OR r.max_points IS NULL OR q.max_points > r.max_points
       OR p.offering_id IS DISTINCT FROM q.offering_id
       OR p.pricing_rule IS DISTINCT FROM r.reviewed_pricing_rule
       OR NEW.reviewed_pricing_rule IS DISTINCT FROM p.pricing_rule
       OR p.effective_at > clock_timestamp()
       OR (p.retired_at IS NOT NULL AND p.retired_at <= clock_timestamp())
    THEN RAISE EXCEPTION 'quote usage evidence requires current approved price review'; END IF;

    -- The pricing.Usage wire representation is deliberately fixed: no unknown
    -- dimensions, fractional/negative quantities, overflow or unlimited bounds.
    IF jsonb_typeof(NEW.expected_usage) <> 'object' OR jsonb_typeof(NEW.maximum_usage) <> 'object'
       OR (SELECT count(*) FROM jsonb_object_keys(NEW.expected_usage)) <> 7
       OR (SELECT count(*) FROM jsonb_object_keys(NEW.maximum_usage)) <> 7
    THEN RAISE EXCEPTION 'invalid quote usage dimensions'; END IF;
    unit := p.billing_unit;
    IF unit NOT IN ('request','image','second','token') THEN
        RAISE EXCEPTION 'unsupported quote billing unit';
    END IF;
    FOREACH dimension IN ARRAY ARRAY['requests','images','seconds','uncached_input','output','cache_read','cache_write'] LOOP
        FOREACH doc IN ARRAY ARRAY[NEW.expected_usage,NEW.maximum_usage] LOOP
            IF jsonb_typeof(doc->dimension) IS DISTINCT FROM 'number'
               OR COALESCE((doc->>dimension) !~ '^(0|[1-9][0-9]*)$', true)
            THEN RAISE EXCEPTION 'invalid quote usage dimension %', dimension; END IF;
        END LOOP;
        n := (NEW.expected_usage->>dimension)::numeric;
        m := (NEW.maximum_usage->>dimension)::numeric;
        IF n > m OR m > 18446744073709551615 THEN
            RAISE EXCEPTION 'quote usage dimension exceeds finite maximum';
        END IF;
        IF m > 0 THEN positive := true; END IF;
        IF m > 0 AND ((unit = 'request' AND dimension <> 'requests')
                     OR (unit = 'image' AND dimension <> 'images')
                     OR (unit = 'second' AND dimension <> 'seconds')
                     OR (unit = 'token' AND dimension IN ('requests','images','seconds'))) THEN
            RAISE EXCEPTION 'quote usage dimension mismatches billing unit';
        END IF;
    END LOOP;
    IF NOT positive THEN RAISE EXCEPTION 'zero maximum usage cannot authorize a call'; END IF;
    NEW.verified_at := clock_timestamp();
    RETURN NEW;
END $$;
CREATE TRIGGER quote_usage_evidence_verify BEFORE INSERT ON public.quote_usage_evidence
    FOR EACH ROW EXECUTE FUNCTION public.verify_quote_usage_evidence();

CREATE FUNCTION public.prevent_quote_usage_evidence_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'quote usage evidence is immutable';
END $$;
CREATE TRIGGER quote_usage_evidence_immutable BEFORE UPDATE OR DELETE ON public.quote_usage_evidence
    FOR EACH ROW EXECUTE FUNCTION public.prevent_quote_usage_evidence_mutation();
CREATE TRIGGER quote_usage_evidence_no_truncate BEFORE TRUNCATE ON public.quote_usage_evidence
    FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_quote_usage_evidence_mutation();

-- The epoch is not an adjustable bypass for historical quotes. Missing or
-- changed epoch rows must never make pre-migration quotes eligible.
CREATE TRIGGER quote_usage_evidence_epoch_immutable BEFORE UPDATE OR DELETE ON public.quote_usage_evidence_epoch
    FOR EACH ROW EXECUTE FUNCTION public.prevent_quote_usage_evidence_mutation();
CREATE TRIGGER quote_usage_evidence_epoch_no_truncate BEFORE TRUNCATE ON public.quote_usage_evidence_epoch
    FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_quote_usage_evidence_mutation();

-- Only consumed_at may change after quote creation; otherwise evidence could
-- be detached from the amounts/parameters that the writer originally verified.
CREATE FUNCTION public.freeze_quote_evidence_inputs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.id,NEW.user_id,NEW.api_key_id,NEW.offering_id,NEW.price_version_id,NEW.evidence_eligible,
           NEW.validated_parameters,NEW.quoted_points,NEW.max_points,NEW.expires_at,NEW.created_at)
       IS DISTINCT FROM
       ROW(OLD.id,OLD.user_id,OLD.api_key_id,OLD.offering_id,OLD.price_version_id,OLD.evidence_eligible,
           OLD.validated_parameters,OLD.quoted_points,OLD.max_points,OLD.expires_at,OLD.created_at)
    THEN RAISE EXCEPTION 'quote evidence inputs are immutable'; END IF;
    IF OLD.consumed_at IS NOT NULL AND NEW.consumed_at IS DISTINCT FROM OLD.consumed_at THEN
        RAISE EXCEPTION 'consumed quote cannot be reused';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER quotes_evidence_inputs_immutable BEFORE UPDATE ON public.quotes
    FOR EACH ROW EXECUTE FUNCTION public.freeze_quote_evidence_inputs();

-- INSERT timestamps must come from this database, not an arbitrary caller
-- who could predate the evidence epoch or manufacture a future creation time.
CREATE FUNCTION public.stamp_quote_created_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.created_at := clock_timestamp();
    RETURN NEW;
END $$;
CREATE TRIGGER quotes_server_created_at BEFORE INSERT ON public.quotes
    FOR EACH ROW EXECUTE FUNCTION public.stamp_quote_created_at();
