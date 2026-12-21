-- Deploy after operators' probe and listing code no longer uses these tables.
-- Diagnostic state is short-lived in the existing operator test journal.
CREATE OR REPLACE VIEW public.model_catalog_retention_inventory AS
WITH refs AS (
    SELECT upstream_snapshot_id::text AS snapshot_id, 'offering'::text AS kind FROM public.model_offerings
    UNION ALL SELECT source_snapshot_id::text, 'activation' FROM public.model_activation_contracts
    UNION ALL SELECT source_snapshot_id::text, 'review' FROM public.model_publication_reviews
    UNION ALL SELECT upstream_reference->>'snapshot_id', 'price' FROM public.price_versions
    UNION ALL SELECT evidence->>'source_snapshot_id', 'test' FROM public.model_tests
    UNION ALL SELECT snapshot_id::text, 'catalog_change' FROM public.aicost_catalog_changes
), counts AS (
    SELECT lower(snapshot_id) AS snapshot_id,
        count(*) FILTER (WHERE kind='offering') AS offerings,
        count(*) FILTER (WHERE kind='activation') AS activations,
        count(*) FILTER (WHERE kind='review') AS reviews,
        count(*) FILTER (WHERE kind='price') AS prices,
        count(*) FILTER (WHERE kind='test') AS tests,
        count(*) FILTER (WHERE kind='catalog_change') AS catalog_changes
    FROM refs WHERE snapshot_id IS NOT NULL GROUP BY lower(snapshot_id)
)
SELECT s.id AS snapshot_id,s.source_scope,s.fetched_at,
    CASE WHEN s.catalog_version='operator-manual-aicost-v1' THEN 'manual' ELSE 'catalog' END AS source_type,
    COALESCE(c.offerings,0) AS offerings,COALESCE(c.activations,0) AS activations,
    COALESCE(c.reviews,0) AS reviews,0::bigint AS connectivity_attempts,
    COALESCE(c.prices,0) AS prices,COALESCE(c.tests,0) AS tests,
    COALESCE(c.catalog_changes,0) AS catalog_changes,
    c.snapshot_id IS NOT NULL AS has_retention_references
FROM public.model_source_receipts s LEFT JOIN counts c ON c.snapshot_id=s.id::text;

CREATE OR REPLACE FUNCTION public.enforce_model_capability_template_append() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        IF NEW.version=(SELECT COALESCE(max(version),0)+1 FROM public.model_capability_template_versions WHERE model_id=NEW.model_id) THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'model capability template versions must be appended in order';
END $$;

CREATE OR REPLACE FUNCTION public.prevent_price_version_removal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'price versions cannot be deleted or truncated';
END $$;
DROP FUNCTION public.model_draft_removal_allowed(uuid);

DROP FUNCTION public.model_execution_connectivity_status(text,text,text,text,jsonb,timestamptz);
DROP FUNCTION public.legacy_model_execution_connectivity_status(text,text,text,text,jsonb,timestamptz);
DROP TABLE public.model_execution_probe_attempts;
DROP TABLE public.model_connectivity_attempts;
DROP FUNCTION public.enforce_model_execution_probe();
DROP FUNCTION public.enforce_model_connectivity_attempt();
