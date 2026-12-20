-- Complete the cutover for formal records made by the old editor. Directory
-- and quote-only seeds that were never edited or listed remain candidates.
-- Do not delete or repoint any evidence behind already accepted work.
WITH formal AS (
    SELECT o.* FROM public.model_offerings o
    WHERE o.status<>'retired' AND (o.status='published' OR o.published_at IS NOT NULL OR o.listed_at IS NOT NULL
       OR EXISTS (SELECT 1 FROM public.model_capability_template_versions t
           WHERE t.offering_id=o.id OR (t.offering_id IS NULL AND t.model_id=o.public_model_id)))
), missing AS (
    SELECT o.id,o.updated_by,o.updated_at,
        CASE WHEN a.id IS NOT NULL AND o.status='published' THEN live_template.specification
             ELSE editor.specification END specification,
        p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope,
        CASE WHEN a.id IS NOT NULL AND (o.status='published' OR editor.specification IS NOT DISTINCT FROM live_template.specification)
             THEN a.endpoint_type END endpoint_type,
        a.constraints_json,a.public_parameters,a.public_price_rule,a.max_points
    FROM formal o
    LEFT JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(
        o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,statement_timestamp())
        AND a.endpoint_type=(CASE WHEN o.capability='text' THEN 'chat' ELSE o.capability END)
    LEFT JOIN LATERAL (
        SELECT t.specification FROM public.model_capability_template_versions t
        WHERE t.offering_id=o.id OR (t.offering_id IS NULL AND t.model_id=o.public_model_id)
        ORDER BY t.version DESC LIMIT 1
    ) editor ON true
    LEFT JOIN LATERAL (
        SELECT t.specification FROM public.model_capability_template_versions t
        WHERE (t.offering_id=o.id OR (t.offering_id IS NULL AND t.model_id=o.public_model_id))
          AND t.version::text=COALESCE(a.constraints_json->>'platform_text_config_version',a.constraints_json->>'platform_media_config_version')
        ORDER BY t.version DESC LIMIT 1
    ) live_template ON true
    LEFT JOIN LATERAL (
        SELECT p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope
        FROM public.price_versions p WHERE p.offering_id=o.id
          AND (p.id=a.price_version_id OR (a.id IS NULL AND p.retired_at IS NULL))
          AND p.billing_unit IN ('token','request','image','second','tiered')
          AND jsonb_typeof(p.pricing_rule)='object' AND p.pricing_rule->>'unit'=p.billing_unit
          AND jsonb_typeof(p.upstream_reference)='object'
        ORDER BY p.version_no DESC LIMIT 1
    ) p ON true
    WHERE NOT EXISTS (SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=o.id)
)
INSERT INTO public.model_current_configurations (offering_id,updated_by,updated_at,specification,
    billing_unit,pricing_rule,upstream_reference,verified_channel_scope,endpoint_type,
    execution_constraints,public_parameters,public_price_rule,max_points)
SELECT id,updated_by,updated_at,specification,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,
    CASE WHEN billing_unit IS NOT NULL THEN endpoint_type END,
    CASE WHEN billing_unit IS NOT NULL AND endpoint_type IS NOT NULL THEN constraints_json END,
    CASE WHEN billing_unit IS NOT NULL AND endpoint_type IS NOT NULL THEN public_parameters END,
    CASE WHEN billing_unit IS NOT NULL AND endpoint_type IS NOT NULL THEN public_price_rule END,
    CASE WHEN billing_unit IS NOT NULL AND endpoint_type IS NOT NULL THEN max_points END
FROM missing;

-- A legacy display-only marker is now managed by the ordinary unpublished tab.
-- Historical review-only execution was not a verified current direct contract;
-- retain its editor state and evidence but require saving before re-publication.
UPDATE public.model_offerings o SET status='unpublished',listed_at=NULL,updated_at=clock_timestamp()
FROM public.model_current_configurations c
WHERE c.offering_id=o.id AND o.status<>'retired' AND (o.listed_at IS NOT NULL
    OR (o.status='published' AND c.endpoint_type IS NULL));

-- Archived offerings are no longer operating configurations. Keep their
-- identity and old evidence only as long as dependent records need them.
DELETE FROM public.model_current_configurations c USING public.model_offerings o
WHERE c.offering_id=o.id AND o.status='retired';

DELETE FROM public.model_offerings o WHERE o.status='retired' AND o.published_at IS NULL
    AND NOT EXISTS (SELECT 1 FROM public.model_public_call_names n WHERE n.model_id=o.public_model_id)
    AND NOT EXISTS (SELECT 1 FROM public.price_versions p WHERE p.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.model_capability_template_versions t WHERE t.offering_id=o.id OR t.model_id=o.public_model_id)
    AND NOT EXISTS (SELECT 1 FROM public.model_capabilities c WHERE c.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.model_tests t WHERE t.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.model_activation_contracts a WHERE a.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.model_publication_reviews r WHERE r.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.model_execution_probe_attempts e WHERE e.model_id=o.public_model_id)
    AND NOT EXISTS (SELECT 1 FROM public.model_connectivity_attempts e WHERE e.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.draft_image_probe_attempts e WHERE e.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.api_key_allowed_models k WHERE k.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.generation_jobs j WHERE j.offering_id=o.id)
    AND NOT EXISTS (SELECT 1 FROM public.quotes q WHERE q.offering_id=o.id);

DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM public.model_offerings o
        WHERE o.status<>'retired' AND (o.status='published' OR o.published_at IS NOT NULL OR o.listed_at IS NOT NULL
            OR EXISTS (SELECT 1 FROM public.model_capability_template_versions t
                WHERE t.offering_id=o.id OR (t.offering_id IS NULL AND t.model_id=o.public_model_id)))
          AND NOT EXISTS (SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=o.id))
    THEN RAISE EXCEPTION 'formal models remain outside the current configuration store'; END IF;
END $$;
