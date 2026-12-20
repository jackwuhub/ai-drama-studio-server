-- The INSERT trigger has already checked the immutable price and source
-- against the activation. The runtime selector relies on that accepted
-- contract rather than consulting the import catalog a second time.
-- Historical foreign keys and the legacy review path remain in place.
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
    JOIN public.model_offerings o ON o.id = a.offering_id
    WHERE $4 <= $5 AND a.activated_at <= $4
      AND p.billing_unit IN ('token','request','image','second','tiered')
      AND jsonb_typeof(p.pricing_rule) = 'object' AND p.pricing_rule->>'unit' = p.billing_unit
      AND a.source_snapshot_id = $2 AND a.upstream_model_id = $3
      AND p.upstream_reference->>'snapshot_id' = a.source_snapshot_id::text
      AND p.upstream_reference->>'model_id' = a.upstream_model_id
      AND (o.channel_scope IS NULL OR o.channel_scope = a.credential_scope)
    ORDER BY a.activated_at DESC, a.id DESC LIMIT 1;
$$;
