CREATE INDEX upstream_catalog_snapshots_scope_latest_idx
    ON public.upstream_catalog_snapshots (source_scope, fetched_at DESC, id DESC)
    WHERE fetch_status = 'succeeded';

CREATE TABLE public.aicost_catalog_observations (
    source_scope varchar(120) PRIMARY KEY,
    observed_at timestamptz NOT NULL
);

CREATE TABLE public.aicost_catalog_changes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    snapshot_id uuid NOT NULL REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT,
    model_id varchar(200) NOT NULL,
    kind text NOT NULL CHECK (kind IN ('changed', 'removed')),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'array'),
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL)),
    UNIQUE (snapshot_id, model_id)
);

CREATE INDEX aicost_catalog_changes_pending_idx
    ON public.aicost_catalog_changes (snapshot_id) WHERE acknowledged_at IS NULL;

CREATE FUNCTION public.record_aicost_catalog_changes(previous_id uuid, current_id uuid) RETURNS void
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
          AND jsonb_typeof(model) = 'object' AND jsonb_typeof(model->'model_name') = 'string'
    ), changes AS (
        SELECT model_id, b.model AS before_spec, a.model AS after_spec
        FROM (SELECT * FROM model_versions WHERE id = previous_id) b
        FULL JOIN (SELECT * FROM model_versions WHERE id = current_id) a USING (model_id)
        WHERE b.model IS DISTINCT FROM a.model
    )
    INSERT INTO public.aicost_catalog_changes (snapshot_id, model_id, kind, fields)
    SELECT current_id, c.model_id, CASE WHEN c.after_spec IS NULL THEN 'removed' ELSE 'changed' END,
           (SELECT jsonb_agg(jsonb_build_object('field', field, 'before', c.before_spec->field, 'after', c.after_spec->field)
                             ORDER BY field COLLATE "C")
            FROM (SELECT jsonb_object_keys(c.before_spec) AS field
                  UNION SELECT jsonb_object_keys(c.after_spec)) keys
            WHERE (c.before_spec->field) IS DISTINCT FROM (c.after_spec->field))
    FROM changes c
    WHERE EXISTS (SELECT 1 FROM public.model_offerings o WHERE o.upstream_model_id = c.model_id)
    ON CONFLICT (snapshot_id, model_id) DO NOTHING;
$$;

-- Seed the latest distinct primary transition, which was already visible to operators before this migration.
WITH latest AS (
    SELECT id, payload, fetched_at FROM public.upstream_catalog_snapshots
    WHERE source_scope = 'primary-token' AND fetch_status = 'succeeded'
    ORDER BY fetched_at DESC, id DESC LIMIT 1
)
SELECT public.record_aicost_catalog_changes(previous.id, latest.id)
FROM latest
CROSS JOIN LATERAL (
    SELECT id FROM public.upstream_catalog_snapshots
    WHERE source_scope = 'primary-token' AND fetch_status = 'succeeded'
      AND (fetched_at, id) < (latest.fetched_at, latest.id) AND payload <> latest.payload
    ORDER BY fetched_at DESC, id DESC LIMIT 1
) previous;
