-- Read-only inventory for a future catalog retirement. A snapshot with no
-- business reference can still be useful to import/diff workflows or links;
-- this view is not permission to delete it. Do not expose via public APIs.
CREATE VIEW public.model_catalog_retention_inventory AS
WITH refs AS (
    SELECT upstream_snapshot_id::text AS snapshot_id, 'offering'::text AS kind FROM public.model_offerings
    UNION ALL SELECT source_snapshot_id::text, 'activation' FROM public.model_activation_contracts
    UNION ALL SELECT source_snapshot_id::text, 'review' FROM public.model_publication_reviews
    UNION ALL SELECT source_snapshot_id::text, 'connectivity' FROM public.model_connectivity_attempts
    UNION ALL SELECT upstream_reference->>'snapshot_id', 'price' FROM public.price_versions
    UNION ALL SELECT evidence->>'source_snapshot_id', 'test' FROM public.model_tests
    UNION ALL SELECT snapshot_id::text, 'catalog_change' FROM public.aicost_catalog_changes
), counts AS (
    SELECT lower(snapshot_id) AS snapshot_id,
        count(*) FILTER (WHERE kind='offering') AS offerings,
        count(*) FILTER (WHERE kind='activation') AS activations,
        count(*) FILTER (WHERE kind='review') AS reviews,
        count(*) FILTER (WHERE kind='connectivity') AS connectivity_attempts,
        count(*) FILTER (WHERE kind='price') AS prices,
        count(*) FILTER (WHERE kind='test') AS tests,
        count(*) FILTER (WHERE kind='catalog_change') AS catalog_changes
    FROM refs WHERE snapshot_id IS NOT NULL GROUP BY lower(snapshot_id)
)
SELECT s.id AS snapshot_id, s.source_scope, s.fetched_at,
    CASE WHEN s.catalog_version='operator-manual-aicost-v1' THEN 'manual' ELSE 'catalog' END AS source_type,
    COALESCE(c.offerings,0) AS offerings, COALESCE(c.activations,0) AS activations,
    COALESCE(c.reviews,0) AS reviews, COALESCE(c.connectivity_attempts,0) AS connectivity_attempts,
    COALESCE(c.prices,0) AS prices, COALESCE(c.tests,0) AS tests,
    COALESCE(c.catalog_changes,0) AS catalog_changes,
    c.snapshot_id IS NOT NULL AS has_retention_references
FROM public.upstream_catalog_snapshots s LEFT JOIN counts c ON c.snapshot_id=s.id::text;

COMMENT ON VIEW public.model_catalog_retention_inventory IS
    '只读快照依赖清单；无引用不代表可删除。统计历史引用，不读取原始目录内容或上游密钥。';
