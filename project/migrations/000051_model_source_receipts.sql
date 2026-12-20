-- Persist the identity of a source separately from the optional import body.
-- IDs are identical to the historical snapshot IDs. No price, offering,
-- activation, test, or task is rewritten.
CREATE TABLE public.model_source_receipts (
    id uuid PRIMARY KEY,
    source_scope varchar(120) NOT NULL,
    catalog_version text,
    fetch_status varchar(16) NOT NULL CHECK (fetch_status IN ('succeeded','failed')),
    fetched_at timestamptz NOT NULL
);

-- Block concurrent snapshot writers between backfill and the trigger install.
LOCK TABLE public.upstream_catalog_snapshots IN SHARE ROW EXCLUSIVE MODE;
INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
SELECT id,source_scope,catalog_version,fetch_status,fetched_at FROM public.upstream_catalog_snapshots;

CREATE FUNCTION public.record_model_source_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
    VALUES(NEW.id,NEW.source_scope,NEW.catalog_version,NEW.fetch_status,NEW.fetched_at);
    RETURN NEW;
END $$;

CREATE TRIGGER upstream_catalog_record_source_receipt
    AFTER INSERT ON public.upstream_catalog_snapshots
    FOR EACH ROW EXECUTE FUNCTION public.record_model_source_receipt();

CREATE TRIGGER model_source_receipts_immutable
    BEFORE UPDATE OR DELETE ON public.model_source_receipts
    FOR EACH ROW EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation();
CREATE TRIGGER model_source_receipts_no_truncate
    BEFORE TRUNCATE ON public.model_source_receipts
    FOR EACH STATEMENT EXECUTE FUNCTION public.prevent_catalog_snapshot_mutation();

ALTER TABLE public.model_offerings
    DROP CONSTRAINT model_offerings_upstream_snapshot_id_fkey,
    ADD CONSTRAINT model_offerings_source_receipt_fkey FOREIGN KEY(upstream_snapshot_id)
        REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT;
ALTER TABLE public.model_activation_contracts
    DROP CONSTRAINT model_activation_contracts_source_snapshot_id_fkey,
    ADD CONSTRAINT model_activation_source_receipt_fkey FOREIGN KEY(source_snapshot_id)
        REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT;
ALTER TABLE public.model_publication_reviews
    DROP CONSTRAINT model_publication_reviews_source_snapshot_id_fkey,
    ADD CONSTRAINT model_review_source_receipt_fkey FOREIGN KEY(source_snapshot_id)
        REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT;
ALTER TABLE public.model_connectivity_attempts
    DROP CONSTRAINT model_connectivity_attempts_source_snapshot_id_fkey,
    ADD CONSTRAINT model_connectivity_source_receipt_fkey FOREIGN KEY(source_snapshot_id)
        REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT;

COMMENT ON TABLE public.model_source_receipts IS
    '不可变的来源身份与状态；不包含目录正文、默认建议、渠道密钥或执行参数。';

CREATE OR REPLACE FUNCTION public.guard_model_channel_identity() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    snapshot_scope text;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.channel_scope IS NOT NULL AND (
            NEW.channel_scope IS DISTINCT FROM OLD.channel_scope OR
            NEW.public_model_id IS DISTINCT FROM OLD.public_model_id OR
            NEW.upstream_model_id IS DISTINCT FROM OLD.upstream_model_id
        ) THEN
            RAISE EXCEPTION 'model channel identity is immutable' USING ERRCODE='23514';
        END IF;
        IF NEW.upstream_snapshot_id IS NOT DISTINCT FROM OLD.upstream_snapshot_id THEN
            RETURN NEW;
        END IF;
    END IF;
    IF NEW.upstream_snapshot_id IS NOT NULL THEN
        SELECT nullif(btrim(source_scope),'') INTO snapshot_scope
        FROM public.model_source_receipts WHERE id=NEW.upstream_snapshot_id;
        IF NEW.channel_scope IS NULL THEN
            NEW.channel_scope := snapshot_scope;
        ELSIF snapshot_scope IS DISTINCT FROM NEW.channel_scope THEN
            RAISE EXCEPTION 'model channel does not match its legacy pricing source' USING ERRCODE='23514';
        END IF;
    END IF;
    RETURN NEW;
END $$;
