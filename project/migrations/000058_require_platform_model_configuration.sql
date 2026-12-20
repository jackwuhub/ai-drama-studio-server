-- Grandfather only offerings with a pre-existing publication contract.
-- This does not rewrite activations or restrict their runtime readers.
ALTER TABLE public.model_offerings ADD COLUMN requires_configuration_revision boolean NOT NULL DEFAULT true;
UPDATE public.model_offerings o SET requires_configuration_revision=false
WHERE EXISTS (SELECT 1 FROM public.model_activation_contracts a WHERE a.offering_id=o.id)
   OR EXISTS (SELECT 1 FROM public.model_publication_reviews r WHERE r.offering_id=o.id AND r.decision='approved');

CREATE FUNCTION public.guard_model_configuration_requirement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        NEW.requires_configuration_revision := true;
    ELSIF NEW.requires_configuration_revision IS DISTINCT FROM OLD.requires_configuration_revision THEN
        RAISE EXCEPTION 'model configuration requirement is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER model_configuration_requirement BEFORE INSERT OR UPDATE OF requires_configuration_revision
    ON public.model_offerings FOR EACH ROW EXECUTE FUNCTION public.guard_model_configuration_requirement();

CREATE FUNCTION public.require_model_activation_configuration() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    config_required boolean;
    capability_name text;
    config_version text;
BEGIN
    SELECT requires_configuration_revision, capability INTO config_required, capability_name
    FROM public.model_offerings WHERE id=NEW.offering_id FOR UPDATE;
    IF NOT config_required THEN RETURN NEW; END IF;
    config_version := NEW.constraints_json->>(CASE WHEN capability_name='text'
        THEN 'platform_text_config_version' ELSE 'platform_media_config_version' END);
    IF NOT EXISTS (SELECT 1 FROM public.model_capability_template_versions v
        WHERE v.offering_id=NEW.offering_id AND v.version::text=config_version) THEN
        RAISE EXCEPTION 'model activation requires a saved configuration revision' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_activation_requires_configuration BEFORE INSERT ON public.model_activation_contracts
    FOR EACH ROW EXECUTE FUNCTION public.require_model_activation_configuration();
