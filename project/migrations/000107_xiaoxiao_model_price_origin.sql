-- Pin independent operator prices to the exact Xiaoxiao catalog receipt or
-- previously pinned immutable evidence. This does not modify existing prices,
-- turn public rates into sale prices, or bypass the AiCost origin guards.
DO $$
DECLARE fn text; updated text;
BEGIN
    fn := pg_get_functiondef('public.pin_model_price_origin()'::regprocedure);
    updated := replace(fn,
        $anchor$IF NEW.upstream_reference->>'provider' IS DISTINCT FROM 'aicost' THEN RETURN NEW; END IF;$anchor$,
        $branch$IF NEW.upstream_reference->>'provider' = 'xiaoxiao' THEN
        SELECT s.source_scope INTO verified_scope
        FROM public.model_offerings o JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
        WHERE o.id=NEW.offering_id AND s.fetch_status='succeeded' AND s.source_scope='channel:xiaoxiao'
          AND o.channel_scope=s.source_scope AND s.manual_spec_digest IS NULL
          AND s.id::text=NEW.upstream_reference->>'snapshot_id'
          AND o.upstream_model_id=NEW.upstream_reference->>'model_id'
          AND o.upstream_model_id=NEW.upstream_reference#>>'{upstream_spec,model_name}'
          AND NEW.upstream_reference->>'billing_mode'='response_usage'
          AND NOT (NEW.upstream_reference ?| ARRAY['aicost_billing','price_multiplier','ledger_only'])
          AND CASE o.upstream_model_id
                WHEN 'glm-5.3-flash' THEN o.capability='text' AND NEW.billing_unit='token'
                WHEN 'gpt-image-2.6' THEN o.capability='image_generation' AND NEW.billing_unit='request'
                WHEN 'h3-video' THEN o.capability='video_generation' AND NEW.billing_unit='second'
                ELSE false END
          AND (EXISTS (SELECT 1 FROM public.price_versions p WHERE p.offering_id=o.id
                AND p.version_no=NEW.version_no-1 AND p.verified_channel_scope=s.source_scope
                AND p.billing_unit=NEW.billing_unit AND p.upstream_reference=NEW.upstream_reference)
            OR EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots u
                CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(u.payload#>'{data,models}')='array'
                    THEN u.payload#>'{data,models}' ELSE '[]'::jsonb END) spec(model)
                WHERE u.id=s.id AND u.source_scope=s.source_scope AND u.fetch_status='succeeded'
                  AND model=NEW.upstream_reference->'upstream_spec'));
        IF NOT FOUND THEN
            RAISE EXCEPTION 'Xiaoxiao model price must match its source receipt' USING ERRCODE='23514';
        END IF;
        NEW.verified_channel_scope := verified_scope;
        RETURN NEW;
    END IF;
    IF NEW.upstream_reference->>'provider' IS DISTINCT FROM 'aicost' THEN RETURN NEW; END IF;$branch$);
    IF updated=fn THEN RAISE EXCEPTION 'price origin provider anchor not found'; END IF;
    EXECUTE updated;
END $$;
