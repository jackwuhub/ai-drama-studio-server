-- Move provable historical prices onto the same pinned-origin path as new
-- prices. Retired prices can point to a previous snapshot, so use the
-- price's immutable reference rather than the offering's current snapshot.
-- Leave unknown or inconsistent rows unmodified; they retain compatibility.
LOCK TABLE public.price_versions IN ACCESS EXCLUSIVE MODE;
ALTER TABLE public.price_versions DISABLE TRIGGER price_versions_verify_origin;

UPDATE public.price_versions p SET verified_channel_scope=o.channel_scope
FROM public.model_offerings o, public.upstream_catalog_snapshots s
WHERE p.offering_id=o.id AND p.verified_channel_scope IS NULL
  AND p.upstream_reference->>'provider'='aicost'
  AND s.id=CASE WHEN p.upstream_reference->>'snapshot_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
      THEN (p.upstream_reference->>'snapshot_id')::uuid END
  AND p.upstream_reference->>'model_id'=o.upstream_model_id
  AND s.fetch_status='succeeded' AND s.source_scope=o.channel_scope
  AND EXISTS (
      SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
          THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) AS spec(model)
      WHERE model=p.upstream_reference->'upstream_spec' AND model->>'model_name'=o.upstream_model_id);

ALTER TABLE public.price_versions ENABLE TRIGGER price_versions_verify_origin;
