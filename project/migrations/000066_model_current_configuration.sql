-- One mutable configuration per formal model. Existing price, activation and
-- template tables remain untouched: existing jobs, quotes and diagnostics still
-- point to them. This migration only expands the schema and copies current data;
-- it does not switch public readers or mutate any existing model status.
CREATE TABLE public.model_current_configurations (
    offering_id uuid PRIMARY KEY REFERENCES public.model_offerings(id) ON DELETE CASCADE,
    -- Optimistic concurrency only. Updating this token never creates a new row.
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    config_token uuid NOT NULL DEFAULT gen_random_uuid(),
    specification jsonb CHECK (specification IS NULL OR jsonb_typeof(specification) = 'object'),
    billing_unit varchar(40),
    pricing_rule jsonb,
    upstream_reference jsonb,
    verified_channel_scope text,
    endpoint_type varchar(80),
    execution_constraints jsonb,
    public_parameters jsonb,
    public_price_rule text,
    max_points numeric(20,6) CHECK (max_points >= 0 AND max_points < 'NaN'::numeric),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    CHECK ((billing_unit IS NULL AND pricing_rule IS NULL AND upstream_reference IS NULL)
        OR (billing_unit IS NOT NULL AND billing_unit IN ('token','request','image','second','tiered')
            AND jsonb_typeof(pricing_rule) IS NOT DISTINCT FROM 'object'
            AND pricing_rule->>'unit' IS NOT DISTINCT FROM billing_unit
            AND jsonb_typeof(upstream_reference) IS NOT DISTINCT FROM 'object')),
    CHECK ((endpoint_type IS NULL AND execution_constraints IS NULL AND public_parameters IS NULL
            AND public_price_rule IS NULL AND max_points IS NULL)
        OR (billing_unit IS NOT NULL AND nullif(btrim(endpoint_type),'') IS NOT NULL
            AND jsonb_typeof(execution_constraints) IS NOT DISTINCT FROM 'object'
            AND jsonb_typeof(public_parameters) IS NOT DISTINCT FROM 'object'
            AND nullif(btrim(public_price_rule),'') IS NOT NULL))
);

COMMENT ON TABLE public.model_current_configurations IS
    '每个正式模型只保留一份可编辑的当前配置，含价格及由其派生的执行参数；并发校验号不是历史版本。';

-- Draft and withdrawn models with an explicit saved template may have no
-- executable contract yet. A previously published model is also a formal row.
WITH unlisted AS (
    SELECT o.id, o.updated_at, o.updated_by, t.specification,
           p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope
    FROM public.model_offerings o
    LEFT JOIN LATERAL (
        SELECT specification FROM public.model_capability_template_versions
        WHERE offering_id=o.id ORDER BY version DESC LIMIT 1
    ) t ON true
    LEFT JOIN LATERAL (
        SELECT billing_unit,pricing_rule,upstream_reference,verified_channel_scope FROM public.price_versions
        WHERE offering_id=o.id AND retired_at IS NULL ORDER BY version_no DESC LIMIT 1
    ) p ON true
    WHERE (o.status='draft' AND t.specification IS NOT NULL)
       OR (o.status='unpublished' AND (t.specification IS NOT NULL OR o.published_at IS NOT NULL))
)
INSERT INTO public.model_current_configurations
    (offering_id, specification, billing_unit, pricing_rule, upstream_reference, verified_channel_scope, updated_at, updated_by)
SELECT id,specification,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,updated_at,updated_by FROM unlisted;

-- Copy the actual serving contract for a published model. A newer editor
-- template that the legacy implementation did not activate must not change
-- live traffic during migration. Legacy review-only rows are left for the old
-- reader; they are not treated as direct activations.
INSERT INTO public.model_current_configurations
    (offering_id,specification,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,endpoint_type,
     execution_constraints,public_parameters,public_price_rule,max_points,updated_at,updated_by)
SELECT o.id,t.specification,p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope,a.endpoint_type,
       a.constraints_json,a.public_parameters,a.public_price_rule,a.max_points,o.updated_at,o.updated_by
FROM public.model_offerings o
JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(
    o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,statement_timestamp())
JOIN public.price_versions p ON p.id=a.price_version_id AND p.offering_id=o.id
LEFT JOIN public.model_capability_template_versions t ON t.offering_id=o.id
    AND t.version::text=COALESCE(a.constraints_json->>'platform_text_config_version',
                                 a.constraints_json->>'platform_media_config_version')
WHERE o.status IN ('published','unpublished')
ON CONFLICT (offering_id) DO UPDATE SET
    endpoint_type=EXCLUDED.endpoint_type,
    execution_constraints=EXCLUDED.execution_constraints,
    public_parameters=EXCLUDED.public_parameters,
    public_price_rule=EXCLUDED.public_price_rule,
    max_points=EXCLUDED.max_points
WHERE model_current_configurations.specification IS NOT DISTINCT FROM EXCLUDED.specification
  AND model_current_configurations.pricing_rule IS NOT DISTINCT FROM EXCLUDED.pricing_rule
  AND model_current_configurations.upstream_reference IS NOT DISTINCT FROM EXCLUDED.upstream_reference;
