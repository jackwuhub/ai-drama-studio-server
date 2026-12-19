-- Append-only publication approvals. Historical 000001/000002 checksums must not change.
-- Existing published rows have no review provenance: fail closed before installing the gate.
-- Hold writers until the legacy published cleanup and the publication trigger
-- are committed together; otherwise an old writer can slip between the two.
LOCK TABLE public.model_offerings IN SHARE ROW EXCLUSIVE MODE;
UPDATE public.model_offerings SET status = 'unpublished', updated_at = clock_timestamp()
WHERE status = 'published';

CREATE TABLE public.model_publication_reviews (
    id uuid PRIMARY KEY,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    decision varchar(16) NOT NULL DEFAULT 'rejected' CHECK (decision IN ('approved','rejected')),
    source_snapshot_id uuid REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT,
    source_reviewed boolean NOT NULL DEFAULT false,
    public_copy_reviewed boolean NOT NULL DEFAULT false,
    upstream_visible boolean NOT NULL DEFAULT false,
    credential_scope varchar(120),
    upstream_model_id varchar(200),
    reviewed_display_name varchar(160),
    reviewed_public_description text,
    reviewed_public_model_id varchar(160),
    reviewed_capability varchar(32),
    reviewed_endpoint_type varchar(80),
    capability_id uuid REFERENCES public.model_capabilities(id) ON DELETE RESTRICT,
    adapter_reviewed boolean NOT NULL DEFAULT false,
    contract_passed boolean NOT NULL DEFAULT false,
    reviewed_public_parameters jsonb NOT NULL DEFAULT '{}'::jsonb,
    reviewed_request_schema jsonb,
    reviewed_response_schema jsonb,
    reviewed_constraints jsonb,
    test_id uuid REFERENCES public.model_tests(id) ON DELETE RESTRICT,
    test_credential_scope varchar(120),
    test_upstream_model_id varchar(200),
    usage_reconciled boolean NOT NULL DEFAULT false,
    result_verified boolean NOT NULL DEFAULT false,
    price_version_id uuid REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    reviewed_billing_unit varchar(40),
    public_price_rule jsonb NOT NULL DEFAULT '{}'::jsonb,
    reviewed_pricing_rule jsonb,
    max_points numeric(20,6),
    conversion_verified boolean NOT NULL DEFAULT false,
    upper_bound_verified boolean NOT NULL DEFAULT false,
    price_public_copy_reviewed boolean NOT NULL DEFAULT false,
    evidence_summary text NOT NULL DEFAULT '',
    reviewed_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    reviewed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (max_points IS NULL OR max_points >= 0),
    CHECK (decision <> 'approved' OR (
        source_snapshot_id IS NOT NULL AND source_reviewed AND public_copy_reviewed AND upstream_visible
        AND nullif(btrim(credential_scope), '') IS NOT NULL
        AND nullif(btrim(upstream_model_id), '') IS NOT NULL
        AND nullif(btrim(reviewed_display_name), '') IS NOT NULL
        AND nullif(btrim(reviewed_public_model_id), '') IS NOT NULL
        AND reviewed_capability IN ('text','image_generation','image_edit','video_generation')
        AND nullif(btrim(reviewed_endpoint_type), '') IS NOT NULL
        AND capability_id IS NOT NULL AND adapter_reviewed AND contract_passed
        AND jsonb_typeof(reviewed_public_parameters) = 'object' AND reviewed_public_parameters <> '{}'::jsonb
        AND reviewed_request_schema IS NOT NULL AND reviewed_response_schema IS NOT NULL
        AND reviewed_constraints IS NOT NULL
        AND test_id IS NOT NULL AND nullif(btrim(test_credential_scope), '') IS NOT NULL
        AND nullif(btrim(test_upstream_model_id), '') IS NOT NULL AND usage_reconciled AND result_verified
        AND price_version_id IS NOT NULL
        AND reviewed_billing_unit IN ('token','request','image','second','tiered')
        AND jsonb_typeof(public_price_rule) = 'object'
        AND nullif(btrim(public_price_rule->>'rule'), '') IS NOT NULL
        AND reviewed_pricing_rule IS NOT NULL AND max_points IS NOT NULL
        AND conversion_verified AND upper_bound_verified AND price_public_copy_reviewed
        AND nullif(btrim(evidence_summary), '') IS NOT NULL
    ))
);
COMMENT ON TABLE public.model_publication_reviews IS '只追加人工模型上架决策；无记录或最新拒绝均不得发布，目录同步绝不构成审批。';
COMMENT ON COLUMN public.model_publication_reviews.id IS '审查记录 UUID；每次决定新增，不覆盖旧决定。';
COMMENT ON COLUMN public.model_publication_reviews.offering_id IS '被审查的模型商品。';
COMMENT ON COLUMN public.model_publication_reviews.decision IS '默认拒绝；批准须满足全部证据和关联校验。';
COMMENT ON COLUMN public.model_publication_reviews.source_snapshot_id IS '审查时采用的上游成功目录快照。';
COMMENT ON COLUMN public.model_publication_reviews.source_reviewed IS '已核查上游来源而非仅同步目录。';
COMMENT ON COLUMN public.model_publication_reviews.public_copy_reviewed IS '已审核公开名称、描述不泄漏内部信息。';
COMMENT ON COLUMN public.model_publication_reviews.upstream_visible IS '在指定凭证分组实际可见。';
COMMENT ON COLUMN public.model_publication_reviews.credential_scope IS '脱敏凭证分组标识，不存密钥。';
COMMENT ON COLUMN public.model_publication_reviews.upstream_model_id IS '审查时的上游型号，防止配置变更沿用审批。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_display_name IS '经审核公开名称，配置变化后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_public_description IS '经审核公开描述，配置变化后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_public_model_id IS '经审核对外型号 ID，变更后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_capability IS '经审核能力分类，变更后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_endpoint_type IS '经审核端点类型；能力与测试协同变更后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.capability_id IS '经人工审核的能力适配记录。';
COMMENT ON COLUMN public.model_publication_reviews.adapter_reviewed IS '参数及响应适配已审核。';
COMMENT ON COLUMN public.model_publication_reviews.contract_passed IS '能力契约经过测试。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_public_parameters IS '审核过可公开的规格与参数，不存内部提示词。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_request_schema IS '能力请求契约审查快照。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_response_schema IS '能力响应契约审查快照。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_constraints IS '能力限制审查快照。';
COMMENT ON COLUMN public.model_publication_reviews.test_id IS '同型号、同端点的真实测试证据。';
COMMENT ON COLUMN public.model_publication_reviews.test_credential_scope IS '人工核对测试凭证分组；不存密钥。';
COMMENT ON COLUMN public.model_publication_reviews.test_upstream_model_id IS '人工核对测试的上游型号。';
COMMENT ON COLUMN public.model_publication_reviews.usage_reconciled IS '用量与上游消费日志已核对。';
COMMENT ON COLUMN public.model_publication_reviews.result_verified IS '结果与交付形态已验证。';
COMMENT ON COLUMN public.model_publication_reviews.price_version_id IS '明确批准的本商品价格版本。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_billing_unit IS '经审核计费单位；价格版本原地变更后原审查失效。';
COMMENT ON COLUMN public.model_publication_reviews.public_price_rule IS '审核过的公开售价表达式；不得包含上游成本。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_pricing_rule IS '经审核内部价格计算规则快照，变更须重审。';
COMMENT ON COLUMN public.model_publication_reviews.max_points IS '该公开规格一次请求的明确积分上限，六位小数。';
COMMENT ON COLUMN public.model_publication_reviews.conversion_verified IS '汇率与上游单位换算已审核。';
COMMENT ON COLUMN public.model_publication_reviews.upper_bound_verified IS '覆盖实际参数范围的售价上限已审核。';
COMMENT ON COLUMN public.model_publication_reviews.price_public_copy_reviewed IS '公开售价说明经脱敏审核。';
COMMENT ON COLUMN public.model_publication_reviews.evidence_summary IS '不含令牌或素材的审查证据摘要与来源引用。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_by IS '执行人工审查的运营人员。';
COMMENT ON COLUMN public.model_publication_reviews.reviewed_at IS '数据库强制记录审查时间；客户端不能回填以改变最新决策。';
CREATE INDEX model_publication_reviews_latest_idx
    ON public.model_publication_reviews(offering_id, reviewed_at DESC, id DESC);

CREATE FUNCTION public.stamp_model_review_time() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- Serialize a review with publication and other reviews of the same offering.
    PERFORM 1 FROM public.model_offerings WHERE id = NEW.offering_id FOR UPDATE;
    NEW.reviewed_at := clock_timestamp();
    RETURN NEW;
END $$;
CREATE TRIGGER model_publication_reviews_server_time
BEFORE INSERT ON public.model_publication_reviews
FOR EACH ROW EXECUTE FUNCTION public.stamp_model_review_time();

CREATE FUNCTION public.enforce_model_publication_review() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    r public.model_publication_reviews%ROWTYPE;
    gate_now timestamptz := clock_timestamp();
BEGIN
    IF NEW.status <> 'published' THEN RETURN NEW; END IF;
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
COMMENT ON FUNCTION public.enforce_model_publication_review() IS '发布时核对最新人工审查及当前快照、契约测试和有效价格；同步不获发布许可。';
CREATE TRIGGER model_offerings_publication_review_gate
BEFORE INSERT OR UPDATE ON public.model_offerings
FOR EACH ROW EXECUTE FUNCTION public.enforce_model_publication_review();

CREATE FUNCTION public.prevent_model_review_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'model publication reviews are append-only';
END $$;
CREATE TRIGGER model_publication_reviews_immutable
BEFORE UPDATE OR DELETE ON public.model_publication_reviews
FOR EACH ROW EXECUTE FUNCTION public.prevent_model_review_mutation();
CREATE TRIGGER model_publication_reviews_no_truncate
BEFORE TRUNCATE ON public.model_publication_reviews
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_review_mutation();

-- Rejecting a published offering withdraws it immediately; a later approval never automatically republishes.
CREATE FUNCTION public.withdraw_rejected_model_review() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.decision = 'rejected' THEN
        UPDATE public.model_offerings SET status = 'unpublished', updated_at = clock_timestamp()
        WHERE id = NEW.offering_id AND status = 'published';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER model_publication_reviews_rejection_withdraws
AFTER INSERT ON public.model_publication_reviews
FOR EACH ROW EXECUTE FUNCTION public.withdraw_rejected_model_review();

-- Test evidence is append-only, including rows predating this migration. Rejecting
-- every UPDATE/DELETE/TRUNCATE (not just approved references) closes the race where
-- an approval INSERT and a test mutation could otherwise observe stale snapshots.
-- Existing test rows remain readable and new tests may still be inserted; corrections
-- require a new test row rather than editing or removing historical evidence.
CREATE FUNCTION public.prevent_model_test_evidence_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'model test evidence is append-only';
END $$;
CREATE TRIGGER model_tests_evidence_immutable
BEFORE UPDATE OR DELETE ON public.model_tests
FOR EACH ROW EXECUTE FUNCTION public.prevent_model_test_evidence_mutation();
CREATE TRIGGER model_tests_evidence_no_truncate
BEFORE TRUNCATE ON public.model_tests
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_test_evidence_mutation();

-- Capability adapter and test state are review evidence, including legacy rows.
-- Freeze all existing rows to prevent approval INSERT racing a mutation; new
-- capability INSERT remains possible but a second capability on the offering
-- fails the publication gate's NOT EXISTS other_c check until separately resolved.
-- v1 UNIQUE(offering_id, endpoint_type) prevents an append-only replacement for
-- the same endpoint: same-endpoint edits remain blocked pending an isolated
-- migration/versioning design, rather than silently reusing an old approval.
CREATE FUNCTION public.prevent_model_capability_evidence_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'model capability evidence is append-only';
END $$;
CREATE TRIGGER model_capabilities_evidence_immutable
BEFORE UPDATE OR DELETE ON public.model_capabilities
FOR EACH ROW EXECUTE FUNCTION public.prevent_model_capability_evidence_mutation();
CREATE TRIGGER model_capabilities_evidence_no_truncate
BEFORE TRUNCATE ON public.model_capabilities
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_model_capability_evidence_mutation();

-- Catalog snapshots are historical review evidence, including rows inserted before
-- this migration. No existing snapshot may be rewritten or removed.
CREATE FUNCTION public.prevent_catalog_snapshot_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'upstream catalog snapshots are append-only';
END $$;
CREATE TRIGGER upstream_catalog_snapshots_immutable
BEFORE UPDATE OR DELETE ON public.upstream_catalog_snapshots
FOR EACH ROW EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation();
CREATE TRIGGER upstream_catalog_snapshots_no_truncate
BEFORE TRUNCATE ON public.upstream_catalog_snapshots
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation();

-- The price calculation and provenance never change in place, even when no review
-- references a price yet. Retiring only closes the version to new quotations;
-- approved reviews and historical charges keep the exact original price rule.
-- A retirement must be a one-time NULL -> current/future timestamp transition;
-- the existing CHECK also requires retired_at > effective_at. The partial unique
-- index on unretired prices then permits inserting a replacement version.
CREATE FUNCTION public.prevent_price_version_rewrite() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.id, NEW.offering_id, NEW.version_no, NEW.billing_unit,
           NEW.pricing_rule, NEW.upstream_reference, NEW.currency_or_unit,
           NEW.effective_at, NEW.created_by, NEW.created_at)
       IS DISTINCT FROM
       ROW(OLD.id, OLD.offering_id, OLD.version_no, OLD.billing_unit,
           OLD.pricing_rule, OLD.upstream_reference, OLD.currency_or_unit,
           OLD.effective_at, OLD.created_by, OLD.created_at)
       OR (NEW.retired_at IS DISTINCT FROM OLD.retired_at
           AND NOT (OLD.retired_at IS NULL AND NEW.retired_at IS NOT NULL
                    AND NEW.retired_at >= clock_timestamp()))
    THEN
        RAISE EXCEPTION 'price version calculation and provenance are immutable';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER price_versions_core_immutable
BEFORE UPDATE ON public.price_versions
FOR EACH ROW EXECUTE FUNCTION public.prevent_price_version_rewrite();

-- Statement triggers cannot access OLD/NEW; this function handles both DELETE
-- row events and TRUNCATE statement events without referencing either record.
CREATE FUNCTION public.prevent_price_version_removal() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'price versions cannot be deleted or truncated';
END $$;
CREATE TRIGGER price_versions_no_delete
BEFORE DELETE ON public.price_versions
FOR EACH ROW EXECUTE FUNCTION public.prevent_price_version_removal();
CREATE TRIGGER price_versions_no_truncate
BEFORE TRUNCATE ON public.price_versions
FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_price_version_removal();
