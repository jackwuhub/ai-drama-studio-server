-- Keep the established model IDs and all immutable activation/price records.
-- A channel binding is an opaque runtime connection scope, not a credential.
ALTER TABLE public.model_offerings ADD COLUMN channel_scope text;

UPDATE public.model_offerings o
SET channel_scope = s.source_scope
FROM public.upstream_catalog_snapshots s
WHERE o.upstream_snapshot_id=s.id AND nullif(btrim(s.source_scope),'') IS NOT NULL;

ALTER TABLE public.model_offerings ADD CONSTRAINT model_offerings_channel_scope_check
    CHECK (channel_scope IS NULL OR (octet_length(channel_scope) BETWEEN 1 AND 480 AND btrim(channel_scope)=channel_scope));

CREATE FUNCTION public.guard_model_channel_identity() RETURNS trigger LANGUAGE plpgsql AS $$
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
        FROM public.upstream_catalog_snapshots WHERE id=NEW.upstream_snapshot_id;
        IF NEW.channel_scope IS NULL THEN
            NEW.channel_scope := snapshot_scope;
        ELSIF snapshot_scope IS DISTINCT FROM NEW.channel_scope THEN
            RAISE EXCEPTION 'model channel does not match its legacy pricing source' USING ERRCODE='23514';
        END IF;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_offerings_channel_identity
    BEFORE INSERT OR UPDATE OF channel_scope,public_model_id,upstream_model_id,upstream_snapshot_id
    ON public.model_offerings FOR EACH ROW EXECUTE FUNCTION public.guard_model_channel_identity();

COMMENT ON COLUMN public.model_offerings.channel_scope IS '稳定的渠道连接标识；不存密钥，不依赖可删除的导入建议。NULL 仅用于未绑定的历史型号。';
