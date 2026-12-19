-- Independent operator activation provenance. Do not backfill or promote reviews,
-- quotes, offerings or historical upstream calls.
CREATE TABLE public.model_activation_contracts (
    id uuid PRIMARY KEY,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL UNIQUE REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    source_snapshot_id uuid NOT NULL REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT,
    credential_scope varchar(120) NOT NULL CHECK (nullif(btrim(credential_scope), '') IS NOT NULL),
    upstream_model_id varchar(200) NOT NULL CHECK (nullif(btrim(upstream_model_id), '') IS NOT NULL),
    endpoint_type varchar(80) NOT NULL CHECK (nullif(btrim(endpoint_type), '') IS NOT NULL),
    constraints_json jsonb NOT NULL CHECK (jsonb_typeof(constraints_json) = 'object'),
    public_parameters jsonb NOT NULL CHECK (jsonb_typeof(public_parameters) = 'object'),
    public_price_rule text NOT NULL CHECK (nullif(btrim(public_price_rule), '') IS NOT NULL),
    max_points numeric(20,6) CHECK (max_points >= 0 AND max_points < 'NaN'::numeric),
    activated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    activated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.model_activation_contracts IS '运营直接激活时写入的独立、不可变调用契约；不构造人工审查或实测记录。';
COMMENT ON COLUMN public.model_activation_contracts.credential_scope IS '受控凭证分组标识，不存密钥。';
COMMENT ON COLUMN public.model_activation_contracts.constraints_json IS '服务端调用和用量约束快照；不直接返回给客户端。';
COMMENT ON COLUMN public.model_activation_contracts.public_price_rule IS '公开积分计价说明，不包含上游成本。';
COMMENT ON COLUMN public.model_activation_contracts.max_points IS '可证实的单次积分上限；NULL 表示未知，不能据此预占。';
COMMENT ON COLUMN public.model_activation_contracts.activated_at IS '数据库强制记录的激活时间。';

CREATE FUNCTION public.stamp_model_activation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    o public.model_offerings%ROWTYPE;
    p public.price_versions%ROWTYPE;
BEGIN
    -- Same lock order as the offering/price writers; serialize activation with
    -- edits to the offering, and do not pin a price while it is being retired.
    SELECT * INTO o FROM public.model_offerings WHERE id = NEW.offering_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'model activation requires an existing offering'; END IF;
    SELECT * INTO p FROM public.price_versions WHERE id = NEW.price_version_id FOR SHARE;
    IF NOT FOUND OR p.offering_id IS DISTINCT FROM o.id
       OR p.upstream_reference->>'snapshot_id' IS DISTINCT FROM NEW.source_snapshot_id::text
       OR p.upstream_reference->>'model_id' IS DISTINCT FROM NEW.upstream_model_id
       OR o.upstream_snapshot_id IS DISTINCT FROM NEW.source_snapshot_id
       OR o.upstream_model_id IS DISTINCT FROM NEW.upstream_model_id
       OR NOT EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots s
                      WHERE s.id = NEW.source_snapshot_id AND s.fetch_status = 'succeeded'
                        AND s.source_scope = NEW.credential_scope)
    THEN RAISE EXCEPTION 'model activation requires matching offering, price and catalog source'; END IF;
    NEW.activated_at := clock_timestamp();
    RETURN NEW;
END $$;
CREATE TRIGGER model_activation_contracts_server_time
BEFORE INSERT ON public.model_activation_contracts
FOR EACH ROW EXECUTE FUNCTION public.stamp_model_activation();

CREATE FUNCTION public.prevent_model_activation_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'model activation contracts are immutable';
END $$;
CREATE TRIGGER model_activation_contracts_immutable
BEFORE UPDATE OR DELETE ON public.model_activation_contracts
FOR EACH ROW EXECUTE FUNCTION public.prevent_model_activation_mutation();
CREATE TRIGGER model_activation_contracts_no_truncate
BEFORE TRUNCATE ON public.model_activation_contracts
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_activation_mutation();

-- Select the newest eligible price *before* checking for a contract, so a
-- newer price without a contract cannot fall through to an older contract.
-- Visibility comes from the caller's offering state (the publication trigger
-- must check NEW before it is visible in the table).
CREATE FUNCTION public.current_model_activation_id(
    offering_id uuid, source_snapshot_id uuid, upstream_model_id text,
    published_at timestamptz, checked_at timestamptz
) RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT a.id
    FROM (
        SELECT candidate.id, candidate.billing_unit, candidate.pricing_rule, candidate.upstream_reference
        FROM public.price_versions candidate
        WHERE candidate.offering_id = $1 AND candidate.effective_at <= $5
          AND (candidate.retired_at IS NULL OR candidate.retired_at > $5)
        ORDER BY candidate.effective_at DESC, candidate.version_no DESC
        LIMIT 1
    ) p
    JOIN public.model_activation_contracts a ON a.price_version_id = p.id AND a.offering_id = $1
    JOIN public.upstream_catalog_snapshots s ON s.id = a.source_snapshot_id
    WHERE $4 <= $5 AND a.activated_at <= $4
      AND p.billing_unit IN ('token','request','image','second','tiered')
      AND jsonb_typeof(p.pricing_rule) = 'object' AND p.pricing_rule->>'unit' = p.billing_unit
      AND a.source_snapshot_id = $2 AND a.upstream_model_id = $3
      AND p.upstream_reference->>'snapshot_id' = a.source_snapshot_id::text
      AND p.upstream_reference->>'model_id' = a.upstream_model_id
      AND s.fetch_status = 'succeeded' AND s.source_scope = a.credential_scope;
$$;

-- Keep the original publication gate and add the independent activation path.
CREATE OR REPLACE FUNCTION public.enforce_model_publication_review() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    r public.model_publication_reviews%ROWTYPE;
    gate_now timestamptz := clock_timestamp();
BEGIN
    IF NEW.status <> 'published' THEN RETURN NEW; END IF;
    IF public.current_model_activation_id(NEW.id, NEW.upstream_snapshot_id, NEW.upstream_model_id,
                                          NEW.published_at, gate_now) IS NOT NULL THEN
        RETURN NEW;
    END IF;
    -- A catalogue import cannot set published without a separately inserted approval.
    SELECT * INTO r FROM public.model_publication_reviews
    WHERE offering_id = NEW.id ORDER BY reviewed_at DESC, id DESC LIMIT 1;
    IF NOT FOUND OR r.decision <> 'approved'
       OR NEW.upstream_snapshot_id IS DISTINCT FROM r.source_snapshot_id
       OR NEW.upstream_model_id IS DISTINCT FROM r.upstream_model_id
       OR NEW.display_name IS DISTINCT FROM r.reviewed_display_name
       OR NEW.public_description IS DISTINCT FROM r.reviewed_public_description
       OR NEW.public_model_id IS DISTINCT FROM r.reviewed_public_model_id
       OR NEW.capability IS DISTINCT FROM r.reviewed_capability
       OR NEW.published_at IS NULL OR NEW.published_at > gate_now
       OR NOT EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots s
                      WHERE s.id = r.source_snapshot_id AND s.fetch_status = 'succeeded'
                        AND s.source_scope = r.credential_scope)
       OR NOT EXISTS (SELECT 1 FROM public.model_capabilities c
                      JOIN public.model_tests t ON t.id = r.test_id
                       WHERE c.id = r.capability_id AND c.offering_id = NEW.id
                         AND c.endpoint_type = r.reviewed_endpoint_type
                         AND c.test_status = 'passed' AND c.tested_at IS NOT NULL
                        AND c.request_schema = r.reviewed_request_schema
                         AND c.response_schema = r.reviewed_response_schema
                         AND c.constraints_json = r.reviewed_constraints
                         AND t.offering_id = NEW.id AND t.endpoint_type = c.endpoint_type
                         AND t.test_status = 'passed' AND t.tested_at >= c.tested_at
                         AND nullif(btrim(t.upstream_request_id), '') IS NOT NULL
                         AND r.test_credential_scope = r.credential_scope
                         AND r.test_upstream_model_id = NEW.upstream_model_id
                         AND t.evidence->>'credential_scope' = r.credential_scope
                         AND t.evidence->>'upstream_model_id' = NEW.upstream_model_id
                         AND t.evidence->>'usage_reconciled' = 'true'
                         AND t.evidence->>'result_verified' = 'true'
                         AND NOT EXISTS (SELECT 1 FROM public.model_tests newer_test
                            WHERE newer_test.offering_id = NEW.id AND newer_test.endpoint_type = c.endpoint_type
                              AND (newer_test.tested_at, newer_test.id) > (t.tested_at, t.id)))
       OR EXISTS (SELECT 1 FROM public.model_capabilities other_c
                  WHERE other_c.offering_id = NEW.id AND other_c.id <> r.capability_id)
        OR NOT EXISTS (SELECT 1 FROM public.price_versions p
                       WHERE p.id = r.price_version_id AND p.offering_id = NEW.id
                          AND p.pricing_rule = r.reviewed_pricing_rule
                          AND p.billing_unit IN ('token','request','image','second','tiered')
                          AND p.billing_unit = r.reviewed_billing_unit
                          AND p.effective_at <= gate_now
                         AND (p.retired_at IS NULL OR p.retired_at > gate_now)
                         AND NOT EXISTS (SELECT 1 FROM public.price_versions newer
                             WHERE newer.offering_id = NEW.id AND newer.id <> p.id
                               AND newer.effective_at <= gate_now
                               AND (newer.retired_at IS NULL OR newer.retired_at > gate_now)
                               AND (newer.effective_at, newer.version_no) >= (p.effective_at, p.version_no)))
        OR jsonb_typeof(r.public_price_rule) IS DISTINCT FROM 'object'
        OR EXISTS (SELECT 1 FROM jsonb_object_keys(
            CASE WHEN jsonb_typeof(r.public_price_rule) = 'object' THEN r.public_price_rule ELSE '{}'::jsonb END
        ) AS keys(key) WHERE keys.key <> 'rule')
        OR nullif(btrim(r.public_price_rule->>'rule'), '') IS NULL
        OR r.max_points IS NULL OR r.max_points < 0
        OR r.conversion_verified IS DISTINCT FROM true
        OR r.upper_bound_verified IS DISTINCT FROM true
        OR r.price_public_copy_reviewed IS DISTINCT FROM true
    THEN RAISE EXCEPTION 'model publication requires matching approved review and current evidence'; END IF;
    RETURN NEW;
END $$;
COMMENT ON FUNCTION public.enforce_model_publication_review() IS '发布须具备匹配当前有效价格和来源的直接激活契约，或通过原有人工审查门闸。';

ALTER TABLE public.upstream_calls
    ADD COLUMN dispatch_activation_id uuid REFERENCES public.model_activation_contracts(id) ON DELETE RESTRICT,
    ADD CONSTRAINT upstream_calls_dispatch_provenance_exclusive
        CHECK (num_nonnulls(dispatch_review_id, dispatch_activation_id) <= 1);
COMMENT ON COLUMN public.upstream_calls.dispatch_activation_id IS '提交时固定的直接激活契约；与历史人工审查引用互斥。';

ALTER TABLE public.quote_usage_evidence
    ALTER COLUMN publication_review_id DROP NOT NULL,
    ADD COLUMN activation_id uuid REFERENCES public.model_activation_contracts(id) ON DELETE RESTRICT,
    DROP CONSTRAINT quote_usage_evidence_usage_source_check,
    ADD CONSTRAINT quote_usage_evidence_provenance_xor
        CHECK (num_nonnulls(publication_review_id, activation_id) = 1),
    ADD CONSTRAINT quote_usage_evidence_usage_source_check CHECK (
        (publication_review_id IS NOT NULL AND usage_source = 'reviewed_contract')
        OR (activation_id IS NOT NULL AND usage_source = 'activation_contract'
            AND source_reference = 'model-activation:' || activation_id::text)
    );
COMMENT ON COLUMN public.quote_usage_evidence.activation_id IS '写入时匹配当前价格和来源且具备有限积分上限的直接激活契约；与人工审查引用互斥。';
COMMENT ON COLUMN public.quote_usage_evidence.reviewed_pricing_rule IS '人工审查或直接激活价格规则的不可变副本；积分数须由受控 writer 按规则重算。';

CREATE OR REPLACE FUNCTION public.verify_quote_usage_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    q public.quotes%ROWTYPE;
    r public.model_publication_reviews%ROWTYPE;
    a public.model_activation_contracts%ROWTYPE;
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
       OR NEW.usage_source NOT IN ('reviewed_contract','activation_contract')
       OR NEW.validated_parameters_snapshot IS DISTINCT FROM q.validated_parameters
       OR NEW.offering_id IS DISTINCT FROM q.offering_id
       OR NEW.price_version_id IS DISTINCT FROM q.price_version_id
    THEN RAISE EXCEPTION 'quote usage evidence requires a fresh, unconsumed, matching quote'; END IF;

    SELECT * INTO o FROM public.model_offerings WHERE id = q.offering_id FOR SHARE;
    SELECT * INTO p FROM public.price_versions WHERE id = q.price_version_id FOR SHARE;
    IF NEW.activation_id IS NOT NULL THEN
        SELECT * INTO a FROM public.model_activation_contracts WHERE id = NEW.activation_id;
        IF NOT FOUND OR o.status <> 'published'
           OR NEW.publication_review_id IS NOT NULL
           OR NEW.usage_source IS DISTINCT FROM 'activation_contract'
           OR NEW.source_reference IS DISTINCT FROM 'model-activation:' || a.id::text
           OR a.offering_id IS DISTINCT FROM q.offering_id
           OR a.price_version_id IS DISTINCT FROM q.price_version_id
           OR a.activated_at > q.created_at OR o.published_at > q.created_at
           OR a.max_points IS NULL OR q.max_points > a.max_points
           OR a.id IS DISTINCT FROM public.current_model_activation_id(
                o.id, o.upstream_snapshot_id, o.upstream_model_id, o.published_at, clock_timestamp())
           OR NEW.reviewed_pricing_rule IS DISTINCT FROM p.pricing_rule
        THEN RAISE EXCEPTION 'quote usage evidence requires current bounded activation contract'; END IF;
    ELSE
        SELECT * INTO r FROM public.model_publication_reviews
            WHERE offering_id = q.offering_id ORDER BY reviewed_at DESC, id DESC LIMIT 1;
        IF o.status <> 'published' OR NOT FOUND OR r.id IS DISTINCT FROM NEW.publication_review_id
           OR NEW.usage_source IS DISTINCT FROM 'reviewed_contract'
           OR r.decision <> 'approved' OR r.price_version_id IS DISTINCT FROM p.id
           OR r.reviewed_at > q.created_at OR r.max_points IS NULL OR q.max_points > r.max_points
           OR p.offering_id IS DISTINCT FROM q.offering_id
           OR p.pricing_rule IS DISTINCT FROM r.reviewed_pricing_rule
           OR NEW.reviewed_pricing_rule IS DISTINCT FROM p.pricing_rule
           OR p.effective_at > clock_timestamp()
           OR (p.retired_at IS NOT NULL AND p.retired_at <= clock_timestamp())
        THEN RAISE EXCEPTION 'quote usage evidence requires current approved price review'; END IF;
    END IF;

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
