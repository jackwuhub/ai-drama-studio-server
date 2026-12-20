-- Reuse the version table; earlier editor saves could predate a model row.
ALTER TABLE public.model_capability_template_versions ADD COLUMN offering_id uuid
    REFERENCES public.model_offerings(id) ON DELETE RESTRICT;

-- Migrations execute in a transaction with an exclusive ALTER lock. Only the
-- new identity column is populated; enable the existing append guard again
-- before allowing application writes.
ALTER TABLE public.model_capability_template_versions DISABLE TRIGGER model_capability_templates_append;
UPDATE public.model_capability_template_versions v SET offering_id=o.id
FROM public.model_offerings o WHERE o.public_model_id=v.model_id;
ALTER TABLE public.model_capability_template_versions ENABLE TRIGGER model_capability_templates_append;

CREATE UNIQUE INDEX model_configuration_offering_version_idx
    ON public.model_capability_template_versions(offering_id,version)
    WHERE offering_id IS NOT NULL;

CREATE FUNCTION public.guard_model_configuration_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.offering_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM public.model_offerings o WHERE o.id=NEW.offering_id AND o.public_model_id=NEW.model_id
    ) THEN
        RAISE EXCEPTION 'model configuration identity mismatch' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_configuration_identity BEFORE INSERT
    ON public.model_capability_template_versions FOR EACH ROW EXECUTE FUNCTION public.guard_model_configuration_identity();

COMMENT ON TABLE public.model_capability_template_versions IS
    '运营确认的模型标准配置追加版本。关联平台型号；早期无平台型号的编辑器记录保留为兼容历史。';
