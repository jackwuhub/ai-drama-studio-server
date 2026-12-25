-- A directory removal is a notice only. It never changes platform listings.
ALTER TABLE public.xiaoxiao_catalog_change_notices
    DROP CONSTRAINT xiaoxiao_catalog_change_notices_kind_check,
    ADD CONSTRAINT xiaoxiao_catalog_change_notices_kind_check CHECK (kind IN ('added', 'changed', 'removed'));

-- Recover removals between the latest accepted observation and the most
-- recent distinct stored Xiaoxiao catalog, if both receipts still exist.
WITH observation AS (
    SELECT o.sequence_no, o.snapshot_id, o.observed_at, cur_snapshot.payload AS current_payload
    FROM public.xiaoxiao_catalog_price_observation o
    JOIN public.upstream_catalog_snapshots cur_snapshot ON cur_snapshot.id = o.snapshot_id
    WHERE o.singleton AND cur_snapshot.source_scope = 'channel:xiaoxiao'
), previous AS (
    SELECT previous_catalog.payload
    FROM observation o
    JOIN LATERAL (
        SELECT u.payload
        FROM public.upstream_catalog_snapshots u
        JOIN public.model_source_receipts r ON r.id = u.id
        WHERE u.source_scope = 'channel:xiaoxiao' AND u.fetch_status = 'succeeded'
          AND r.manual_spec_digest IS NULL AND u.id <> o.snapshot_id AND u.fetched_at < o.observed_at
        ORDER BY u.fetched_at DESC, u.id DESC LIMIT 1
    ) previous_catalog ON true
), missing AS (
    SELECT item AS model
    FROM previous, LATERAL jsonb_array_elements(previous.payload #> '{data,models}') item
    WHERE NOT EXISTS (
        SELECT 1 FROM observation o,
            LATERAL jsonb_array_elements(o.current_payload #> '{data,models}') current_item
        WHERE current_item->>'model_name' = item->>'model_name'
    )
)
INSERT INTO public.xiaoxiao_catalog_change_notices
    (sequence_no, snapshot_id, model_id, kind, fields, observed_at)
SELECT o.sequence_no, o.snapshot_id, m.model->>'model_name', 'removed',
    COALESCE((
        SELECT jsonb_agg(jsonb_build_object('field', field.key, 'before', field.value, 'after', NULL) ORDER BY field.key)
        FROM jsonb_each(m.model) field
        WHERE field.key IN ('catalog_category', 'description', 'endpoint', 'parameters')
    ), '[]'::jsonb), o.observed_at
FROM missing m CROSS JOIN observation o
WHERE length(m.model->>'model_name') BETWEEN 1 AND 200
ON CONFLICT (sequence_no, model_id) DO NOTHING;
