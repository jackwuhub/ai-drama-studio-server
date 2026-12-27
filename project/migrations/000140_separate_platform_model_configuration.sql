-- A platform-owned price is verified against the saved model identity only.
-- Supplier catalog payloads and prices do not constrain operator settings.
-- Historical price versions retain their original pinned evidence.
DO $$
DECLARE original text; updated text;
BEGIN
    original := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(original,
        $anchor$IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$anchor$,
        $branch$IF NEW.upstream_reference->>'catalog_version' = 'platform-owned-v1' THEN
        SELECT s.source_scope INTO verified_scope
        FROM public.model_offerings o
        JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.fetch_status='succeeded'
          AND s.source_scope=COALESCE(o.channel_scope,s.source_scope)
          AND s.id::text=NEW.upstream_reference->>'snapshot_id'
          AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
          AND NEW.upstream_reference->'upstream_spec'=jsonb_build_object('model_name',o.upstream_model_id);
        IF NOT FOUND THEN
            RAISE EXCEPTION 'platform model price must match its saved identity' USING ERRCODE='23514';
        END IF;
        NEW.verified_channel_scope := verified_scope;
        RETURN NEW;
    END IF;
    IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN$branch$);
    IF updated=original THEN RAISE EXCEPTION 'platform price origin anchor not found'; END IF;
    EXECUTE updated;
END $$;
