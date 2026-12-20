-- Preserve historical change records and the inspection view if the optional
-- import tables are removed. This migration does not remove any data.
ALTER TABLE public.aicost_catalog_changes
    DROP CONSTRAINT aicost_catalog_changes_snapshot_id_fkey,
    ADD CONSTRAINT aicost_catalog_changes_source_receipt_fkey FOREIGN KEY(snapshot_id)
        REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT;

CREATE OR REPLACE VIEW public.model_catalog_retention_inventory AS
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
FROM public.model_source_receipts s LEFT JOIN counts c ON c.snapshot_id=s.id::text;
