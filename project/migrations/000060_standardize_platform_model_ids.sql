-- Current vendor is AICost. Use the same UTF-8 byte layout as PlatformModelID.
-- Re-key references without changing offering/price/activation/job UUIDs.
LOCK TABLE public.model_offerings, public.model_capability_template_versions,
    public.model_execution_probe_attempts, public.model_publication_reviews IN ACCESS EXCLUSIVE MODE;

CREATE TEMP TABLE platform_model_rekey ON COMMIT DROP AS
SELECT o.id, o.public_model_id AS old_id,
    'mdl-' || substr(encode(sha256(convert_to('aicost','UTF8') || decode('00','hex') ||
        convert_to(COALESCE(o.channel_scope,r.source_scope,'primary-token'),'UTF8') || decode('00','hex') ||
        convert_to(o.upstream_model_id,'UTF8')), 'hex'),1,32) AS new_id
FROM public.model_offerings o LEFT JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id;

DO $$ BEGIN
    IF EXISTS (SELECT new_id FROM platform_model_rekey GROUP BY new_id HAVING count(*)>1)
       OR EXISTS (SELECT 1 FROM platform_model_rekey a JOIN platform_model_rekey b ON a.new_id=b.old_id AND a.id<>b.id)
       OR EXISTS (SELECT 1 FROM platform_model_rekey a JOIN public.model_capability_template_versions t
          ON t.model_id=a.new_id WHERE a.old_id<>a.new_id) THEN
        RAISE EXCEPTION 'platform model rekey requires resolution of ambiguous bindings';
    END IF;
END $$;

ALTER TABLE public.model_execution_probe_attempts
    ALTER CONSTRAINT model_execution_probe_attempts_model_id_template_version_fkey DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_channel_identity;
ALTER TABLE public.model_capability_template_versions DISABLE TRIGGER model_capability_templates_append;
ALTER TABLE public.model_execution_probe_attempts DISABLE TRIGGER model_execution_probe_lifecycle;
ALTER TABLE public.model_publication_reviews DISABLE TRIGGER model_publication_reviews_immutable;

UPDATE public.model_capability_template_versions t SET model_id=m.new_id,
    specification=jsonb_set(t.specification, '{model_id}', to_jsonb(m.new_id))
FROM platform_model_rekey m WHERE t.model_id=m.old_id AND m.old_id<>m.new_id;
UPDATE public.model_execution_probe_attempts t SET model_id=m.new_id
FROM platform_model_rekey m WHERE t.model_id=m.old_id AND m.old_id<>m.new_id;
UPDATE public.model_publication_reviews r SET reviewed_public_model_id=m.new_id
FROM platform_model_rekey m WHERE r.offering_id=m.id AND r.reviewed_public_model_id=m.old_id AND m.old_id<>m.new_id;
UPDATE public.model_offerings o SET public_model_id=m.new_id
FROM platform_model_rekey m WHERE o.id=m.id AND m.old_id<>m.new_id;

SET CONSTRAINTS model_execution_probe_attempts_model_id_template_version_fkey IMMEDIATE;
ALTER TABLE public.model_execution_probe_attempts
    ALTER CONSTRAINT model_execution_probe_attempts_model_id_template_version_fkey NOT DEFERRABLE;
ALTER TABLE public.model_capability_template_versions ENABLE TRIGGER model_capability_templates_append;
ALTER TABLE public.model_execution_probe_attempts ENABLE TRIGGER model_execution_probe_lifecycle;
ALTER TABLE public.model_publication_reviews ENABLE TRIGGER model_publication_reviews_immutable;
ALTER TABLE public.model_offerings ENABLE TRIGGER model_offerings_channel_identity;
ALTER TABLE public.model_offerings ADD CONSTRAINT platform_model_id_format CHECK (public_model_id ~ '^mdl-[0-9a-f]{32}$');
