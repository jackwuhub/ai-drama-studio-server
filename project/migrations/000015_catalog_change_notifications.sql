ALTER TABLE public.aicost_catalog_changes DROP CONSTRAINT aicost_catalog_changes_kind_check;
ALTER TABLE public.aicost_catalog_changes ADD CONSTRAINT aicost_catalog_changes_kind_check
    CHECK (kind IN ('added', 'changed', 'removed'));
ALTER TABLE public.aicost_catalog_changes ADD COLUMN before_spec jsonb, ADD COLUMN after_spec jsonb;

CREATE OR REPLACE FUNCTION public.record_aicost_catalog_changes(previous_id uuid, current_id uuid) RETURNS void
LANGUAGE sql AS $$
    WITH model_versions AS (
        SELECT s.id, model->>'model_name' AS model_id, model
        FROM public.upstream_catalog_snapshots s
        CROSS JOIN LATERAL jsonb_array_elements(
            CASE WHEN jsonb_typeof(s.payload #> '{data,models}') = 'array'
                 THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END
        ) AS catalog_model(model)
        WHERE s.id IN (previous_id, current_id)
          AND s.source_scope = 'primary-token' AND s.fetch_status = 'succeeded'
          AND jsonb_typeof(model->'model_name') = 'string'
    ), changes AS (
        SELECT model_id, b.model AS before_spec, a.model AS after_spec
        FROM (SELECT * FROM model_versions WHERE id = previous_id) b
        FULL JOIN (SELECT * FROM model_versions WHERE id = current_id) a USING (model_id)
        WHERE b.model IS DISTINCT FROM a.model
    ), differences AS (
        SELECT c.*, (SELECT jsonb_agg(jsonb_build_object('field', field, 'before', c.before_spec->field,
                   'after', c.after_spec->field) ORDER BY field COLLATE "C")
            FROM (SELECT jsonb_object_keys(c.before_spec) AS field
                  UNION SELECT jsonb_object_keys(c.after_spec)) keys
            WHERE (c.before_spec->field) IS DISTINCT FROM (c.after_spec->field)
              AND field NOT IN ('config_updated_at')) AS fields
        FROM changes c
    )
    INSERT INTO public.aicost_catalog_changes (snapshot_id, model_id, kind, fields, before_spec, after_spec)
    SELECT current_id, model_id,
           CASE WHEN after_spec IS NULL THEN 'removed'
                WHEN before_spec IS NULL AND NOT EXISTS (
                    SELECT 1 FROM public.model_offerings o WHERE o.upstream_model_id = differences.model_id
                ) THEN 'added' ELSE 'changed' END,
           fields, before_spec, after_spec
    FROM differences
    WHERE fields IS NOT NULL AND previous_id IS NOT NULL AND current_id IS NOT NULL
    ON CONFLICT (snapshot_id, model_id) DO NOTHING;
$$;
