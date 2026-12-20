-- Old instances could create duplicate manual declarations before failing
-- to save an offering. Keep existing evidence, and let new saves reuse it.
CREATE INDEX model_manual_origin_lookup_idx
    ON public.upstream_catalog_snapshots(source_scope,payload_sha256,fetched_at,id)
    WHERE catalog_version='operator-manual-aicost-v1' AND fetch_status='succeeded';
