-- Activation no longer needs the import body. The price writer verified the
-- original model row and the source receipt preserves its identity/status.
-- Keep the legacy unpinned insert branch for older maintenance clients;
-- application publication requires a verified price origin.
CREATE OR REPLACE FUNCTION public.stamp_model_activation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    o public.model_offerings%ROWTYPE;
    p public.price_versions%ROWTYPE;
BEGIN
    SELECT * INTO o FROM public.model_offerings WHERE id=NEW.offering_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'model activation requires an existing offering'; END IF;
    SELECT * INTO p FROM public.price_versions WHERE id=NEW.price_version_id FOR SHARE;
    IF NOT FOUND OR p.offering_id IS DISTINCT FROM o.id
       OR p.upstream_reference->>'snapshot_id' IS DISTINCT FROM NEW.source_snapshot_id::text
       OR p.upstream_reference->>'model_id' IS DISTINCT FROM NEW.upstream_model_id
       OR o.upstream_snapshot_id IS DISTINCT FROM NEW.source_snapshot_id
       OR o.upstream_model_id IS DISTINCT FROM NEW.upstream_model_id
       OR (o.channel_scope IS NOT NULL AND o.channel_scope IS DISTINCT FROM NEW.credential_scope)
       OR NOT EXISTS (SELECT 1 FROM public.model_source_receipts s WHERE s.id=NEW.source_snapshot_id
                      AND s.fetch_status='succeeded' AND s.source_scope=NEW.credential_scope)
    THEN RAISE EXCEPTION 'model activation requires matching offering, price and catalog source'; END IF;
    IF p.verified_channel_scope IS NOT NULL AND p.verified_channel_scope IS DISTINCT FROM NEW.credential_scope THEN
        RAISE EXCEPTION 'model activation requires matching verified price channel';
    END IF;
    NEW.activated_at := clock_timestamp();
    RETURN NEW;
END $$;
