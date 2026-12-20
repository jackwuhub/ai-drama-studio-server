-- A price can be reused by multiple immutable execution revisions. Legacy
-- activations retain their IDs and remain unique per price when unversioned.
ALTER TABLE public.model_activation_contracts DROP CONSTRAINT model_activation_contracts_price_version_id_key;
CREATE UNIQUE INDEX model_activation_legacy_price_idx ON public.model_activation_contracts(price_version_id)
    WHERE NOT (constraints_json ? 'platform_text_config_version');
CREATE UNIQUE INDEX model_activation_text_revision_idx ON public.model_activation_contracts
    (price_version_id, (constraints_json->>'platform_text_config_version'))
    WHERE constraints_json ? 'platform_text_config_version';
CREATE INDEX model_activation_price_time_idx ON public.model_activation_contracts(price_version_id, activated_at DESC, id DESC);

-- Existing task/quote references are activation IDs. Only the current
-- selector changes: choose the newest eligible revision at publication time.
CREATE OR REPLACE FUNCTION public.current_model_activation_id(
    offering_id uuid, source_snapshot_id uuid, upstream_model_id text,
    published_at timestamptz, checked_at timestamptz
) RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT a.id
    FROM (
        SELECT candidate.id, candidate.billing_unit, candidate.pricing_rule, candidate.upstream_reference
        FROM public.price_versions candidate
        WHERE candidate.offering_id = $1 AND candidate.effective_at <= $5
          AND (candidate.retired_at IS NULL OR candidate.retired_at > $5)
        ORDER BY candidate.effective_at DESC, candidate.version_no DESC
        LIMIT 1
    ) p
    JOIN public.model_activation_contracts a ON a.price_version_id = p.id AND a.offering_id = $1
    JOIN public.upstream_catalog_snapshots s ON s.id = a.source_snapshot_id
    WHERE $4 <= $5 AND a.activated_at <= $4
      AND p.billing_unit IN ('token','request','image','second','tiered')
      AND jsonb_typeof(p.pricing_rule) = 'object' AND p.pricing_rule->>'unit' = p.billing_unit
      AND a.source_snapshot_id = $2 AND a.upstream_model_id = $3
      AND p.upstream_reference->>'snapshot_id' = a.source_snapshot_id::text
      AND p.upstream_reference->>'model_id' = a.upstream_model_id
      AND s.fetch_status = 'succeeded' AND s.source_scope = a.credential_scope
    ORDER BY a.activated_at DESC, a.id DESC LIMIT 1;
$$;
