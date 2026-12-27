-- Remove superseded editor templates only after the published offering has
-- a platform configuration and a usable saved price. Preserve templates
-- referenced by historical execution or review evidence. When the version
-- is unknown, retain the offering's templates for review.
ALTER TABLE public.model_capability_template_versions
    DISABLE TRIGGER model_capability_templates_append;

DELETE FROM public.model_capability_template_versions t
USING public.model_offerings o, public.model_current_configurations c, public.price_versions p
WHERE c.offering_id=o.id AND p.id=c.price_version_id AND p.offering_id=o.id
  AND o.status='published'
  AND p.upstream_reference->>'provider'='xiaoxiao'
  AND p.upstream_reference->>'model_id'=o.upstream_model_id
  AND c.specification->>'platform_owned'='true'
  AND (p.upstream_reference->>'billing_mode' IS DISTINCT FROM 'xiaoxiao_statement'
       OR jsonb_typeof(p.upstream_reference->'platform_reference_rule')='object')
  AND (t.offering_id=o.id OR (t.offering_id IS NULL AND t.model_id=public.offering_legacy_model_key(o.id)))
  AND NOT EXISTS (
      SELECT 1 FROM public.model_activation_contracts a
      WHERE a.offering_id=o.id AND (
          COALESCE(NULLIF(a.constraints_json->>'platform_text_config_version',''),
                   NULLIF(a.constraints_json->>'platform_media_config_version','')) IS NULL
          OR COALESCE(NULLIF(a.constraints_json->>'platform_text_config_version',''),
                      NULLIF(a.constraints_json->>'platform_media_config_version',''))=t.version::text))
  AND NOT EXISTS (
      SELECT 1 FROM public.model_publication_reviews r
      WHERE r.offering_id=o.id AND (
          COALESCE(NULLIF(r.reviewed_constraints->>'platform_text_config_version',''),
                   NULLIF(r.reviewed_constraints->>'platform_media_config_version','')) IS NULL
          OR COALESCE(NULLIF(r.reviewed_constraints->>'platform_text_config_version',''),
                      NULLIF(r.reviewed_constraints->>'platform_media_config_version',''))=t.version::text));

ALTER TABLE public.model_capability_template_versions
    ENABLE TRIGGER model_capability_templates_append;
