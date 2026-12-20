-- Existing manual prices may be revised without reopening their original
-- pseudo-catalog snapshot. Only previously verified exact sources qualify.
ALTER TABLE public.model_source_receipts DISABLE TRIGGER model_source_receipts_immutable;
UPDATE public.model_source_receipts r SET manual_spec_digest=sha256(convert_to((verified.spec)::text,'UTF8'))
FROM (
    SELECT DISTINCT s.id, entry.model AS spec
    FROM public.upstream_catalog_snapshots s
    CROSS JOIN LATERAL jsonb_array_elements(CASE
        WHEN jsonb_typeof(s.payload #> '{data,models}')='array' THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) entry(model)
    WHERE s.catalog_version='operator-manual-aicost-v1' AND s.fetch_status='succeeded'
      AND CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array' THEN jsonb_array_length(s.payload #> '{data,models}')=1 ELSE false END
      AND jsonb_typeof(entry.model)='object'
      AND EXISTS (SELECT 1 FROM public.price_versions p WHERE p.verified_channel_scope=s.source_scope
          AND p.upstream_reference->>'snapshot_id'=s.id::text
          AND p.upstream_reference->>'catalog_version'=s.catalog_version
          AND p.upstream_reference->'upstream_spec'=entry.model)
) verified
WHERE r.id=verified.id AND r.manual_spec_digest IS NULL;
ALTER TABLE public.model_source_receipts ENABLE TRIGGER model_source_receipts_immutable;
